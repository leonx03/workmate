package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // a picture of a service can be one
	"log"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxToolInput = 32 << 10
	toolText     = 8000 // characters of an answer for a local model whose room is not known
	toolWide     = 1280 // of a picture, in pixels
	toolPixels   = 25_000_000

	toolOff     = "This session may not do this now. The user can change that in Workmate, under Settings, Tools. Go on without it."
	toolNo      = "The user did not allow this. Go on without it, and do not try it again."
	toolUnknown = "Nobody knows whether it was carried out. Look at how things are there before you try again."
)

// Times of tests.
var (
	toolPause = time.Second     // before the server is asked again how a call ended
	toolWaits = 2 * time.Minute // so long without the server
	toolLag   = silence         // so long for the steps before a list or a call to get to the server
)

// toolLists are the actions of tools that each session has, as the server gave them.
type toolLists struct {
	mu  sync.Mutex
	all map[string]toolList
}

type toolList struct {
	offers []toolbox.Offer
	most   int // characters of an answer, if fewer than usual
}

func (t *toolLists) get(session string) (toolList, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.all[session]
	return l, ok
}

func (t *toolLists) put(session string, l toolList) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.all == nil {
		t.all = map[string]toolList{}
	}
	t.all[session] = l
}

func (t *toolLists) drop(session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.all, session)
}

// toolsOffered asks the server what a session may use. A server from before there were tools, and one
// that cannot be reached, gives nothing; with the latter a session keeps what it had, because
// each call is looked at anyway. The server goes by who began the turn, so without the steps before
// this there is no list at all.
func (a *App) toolsOffered(ctx context.Context, session string, w work, room int) toolList {
	if a.toolRules.Load() == 0 || !a.anyHere(w) {
		a.toolLists.drop(session)
		return toolList{}
	}
	lag := toolLag
	if a.LinkState() != Linked {
		lag = 0 // nothing arrives
	}
	if !a.stepsAreThere(ctx, session, lag) {
		if ctx.Err() == nil { // else the message is taken back, and says nothing of the turn that goes on
			a.toolLists.drop(session)
		}
		return toolList{}
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	resp, code, err := a.fetch(ctx, http.MethodGet, "/api/app/tools?session="+url.QueryEscape(session), nil)
	had, _ := a.toolLists.get(session)
	if err != nil && (code == 0 || code >= 500) {
		return had
	}
	l := toolList{}
	if err == nil {
		defer resp.Body.Close()
		var got toolbox.Offers
		if json.NewDecoder(resp.Body).Decode(&got) != nil {
			return had
		}
		l.offers = offersOf(got)
	}
	if a.own(w.Account) {
		l.most = toolText
		if room > 0 {
			l.most = room / 5 * 3 // a fifth of its room, with some three characters in each token
		}
	}
	a.toolLists.put(session, l)
	return l
}

// offersOf gives what a server of part 1 offers the form of now: there a yes was for one sign-in, and
// only what reads could be on.
func offersOf(got toolbox.Offers) []toolbox.Offer {
	for i := range got.Offers {
		if o := &got.Offers[i]; got.Rules < 2 {
			o.Since, o.Group = o.Round, toolbox.Reads
		}
	}
	return got.Offers
}

// stepsAreThere waits at most this long until the server has the steps of a session until now.
func (a *App) stepsAreThere(ctx context.Context, session string, most time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	return a.outbox.hears(ctx, session)
}

// during gives a context that ends with the turn that a session has now, also if a person stops that.
func (a *App) during(session string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	goes := a.opt.Agent.During(session)
	go func() {
		for goes() {
			select {
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				return
			}
		}
		cancel()
	}()
	return ctx, cancel
}

// toolsFor gives an agent the actions that both halves allow.
func (a *App) toolsFor(ctx context.Context, session string, w work, room int) (out []agent.Tool) {
	for _, o := range a.toolsOffered(ctx, session, w, room).offers {
		if a.mayHere(w, o) == toolbox.Off {
			continue
		}
		in := map[string]any{}
		if json.Unmarshal(o.Action.Input, &in) != nil || in["type"] != "object" {
			in = map[string]any{"type": "object"}
		}
		about := o.Name + ", a service outside Workmate that the user added."
		for _, x := range []string{o.Action.Title, o.Action.Text} {
			if x != "" {
				about += " " + x
			}
		}
		out = append(out, agent.Tool{Name: o.As, Description: about, Input: in, Pictures: a.seesTool(w), Sum: o.Tool + ":" + o.Action.Sum})
	}
	return out
}

func (a *App) seesTool(w work) bool {
	for _, x := range a.Config().Accounts {
		if x.ID == w.Account {
			return sees(x, w.Real) && !a.blind(w)
		}
	}
	return false
}

// isToolName reports whether an agent asks for an action of a tool. No tool of Workmate itself
// has two underscores in its name.
func isToolName(name string) bool { return strings.Contains(name, "__") }

// offer finds an action by the name that the agent has for it. After a start of the app the
// list is fetched once more.
func (a *App) offer(ctx context.Context, session string, w work, name string) (o toolbox.Offer, most int, ok bool) {
	l, had := a.toolLists.get(session)
	if !had {
		l = a.toolsOffered(ctx, session, w, 0)
	}
	i := slices.IndexFunc(l.offers, func(x toolbox.Offer) bool { return x.As == name })
	if i < 0 {
		return o, 0, false
	}
	return l.offers[i], l.most, true
}

// sendTool sends a call once, and then only asks how it ended. The code is that of a server that
// refused it, so then it surely was not carried out. The server goes by who began the turn, so it
// first has to have the steps before this, and turn ends that wait.
func (a *App) sendTool(turn context.Context, name string, q wire.ToolCall) (res toolbox.Result, code int) {
	q.ID = strings.ToLower(rand.Text())
	b, err := json.Marshal(q)
	if err != nil {
		return toolbox.Result{Text: err.Error()}, 0
	}
	if !a.stepsAreThere(turn, q.Session, toolLag) {
		return toolbox.Result{Text: a.says("The server of Workmate", "Workmate") + " does not have the last steps of this session yet, so " + name + " did not get this. Try again later.", End: toolbox.NotSent}, 0
	}
	var got atomic.Bool // a connection: without one the server surely has nothing of it
	ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { got.Store(true) }}), silence)
	resp, code, err := a.fetch(ctx, http.MethodPost, "/api/app/tools/calls", bytes.NewReader(b))
	if err == nil {
		resp.Body.Close()
	}
	cancel()
	switch {
	case err == nil:
	case code == 0 && !got.Load():
		return toolbox.Result{Text: a.says("Workmate cannot reach its server", "Workmate cannot open its data") + ", so " + name + " did not get this. Try again later.", End: toolbox.NotSent}, 0
	case code != 0 && code < 500:
		return toolbox.Result{Text: err.Error(), End: toolbox.NotSent}, code
	}
	path := "/api/app/tools/calls/" + q.ID
	for last := time.Now(); ; {
		ctx, cancel := context.WithTimeout(context.Background(), silence)
		resp, code, err := a.fetch(ctx, http.MethodGet, path, nil)
		if err == nil && code == http.StatusOK {
			err = json.NewDecoder(resp.Body).Decode(&res)
			if err == nil {
				resp.Body.Close()
				cancel()
				a.toldTool(path)
				return res, 0
			}
			res = toolbox.Result{}
		}
		if resp != nil {
			resp.Body.Close()
		}
		cancel()
		switch {
		case err == nil: // it goes on
			last = time.Now()
			continue
		case code != 0 && code < 500:
			return toolbox.Result{Text: "The server of Workmate does not say how this ended. " + toolUnknown, End: toolbox.Unsure}, 0
		case time.Since(last) > toolWaits:
			return toolbox.Result{Text: "Workmate lost its server in the middle of this. " + toolUnknown, End: toolbox.Unsure}, 0
		}
		time.Sleep(toolPause)
	}
}

// toldTool says that the outcome came. If that gets lost, the same call asks a person first.
func (a *App) toldTool(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), silence)
	defer cancel()
	if resp, _, err := a.fetch(ctx, http.MethodDelete, path, nil); err == nil {
		resp.Body.Close()
	} else {
		log.Printf("tools: the server did not hear that an outcome came")
	}
}

var picturing sync.Mutex // one picture at a time, because a large one takes much memory

// smaller makes a picture fit for a model, as a JPEG.
func smaller(b []byte) ([]byte, error) {
	picturing.Lock()
	defer picturing.Unlock()
	about, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if about.Width <= 0 || about.Height <= 0 || about.Width > toolPixels/about.Height {
		return nil, errors.New("this picture is too large")
	}
	in, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	from := in.Bounds()
	w, h := from.Dx(), from.Dy()
	if most := max(w, h); most > toolWide {
		w, h = max(1, w*toolWide/most), max(1, h*toolWide/most)
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := from.Min.Y+y*from.Dy()/h, from.Min.Y+(y+1)*from.Dy()/h
		for x := range w {
			x0, x1 := from.Min.X+x*from.Dx()/w, from.Min.X+(x+1)*from.Dx()/w
			var r, g, bl, n uint64
			for yy := y0; yy < max(y1, y0+1); yy++ {
				for xx := x0; xx < max(x1, x0+1); xx++ {
					cr, cg, cb, ca := in.At(xx, yy).RGBA()
					white := 0xffff - ca // what is see-through becomes white
					r, g, bl, n = r+uint64(cr+white), g+uint64(cg+white), bl+uint64(cb+white), n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	var to bytes.Buffer
	if err := jpeg.Encode(&to, out, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return to.Bytes(), nil
}
