package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/toolbox"
)

// The page Tools in the window. Adding a tool, signing in and all that gives more goes by these
// routes, so not by those that an agent or a phone can use, and not while a session has the mouse.

const toolBack = "/tools/back"

var toolSignTime = 5 * time.Minute // that a person has for the page of a service

var (
	errToolOld    = errors.New("this server is too old for tools. Update Workmate there")
	errToolPage   = errors.New("this service gave no safe page to sign in, so Workmate does not open it")
	errToolBusy   = errors.New("another sign-in is still open. Stop it first")
	errToolTime   = errors.New("nobody signed in within 5 minutes. Begin again")
	errToolStop   = errors.New("stopped")
	errToolYes    = errors.New("this computer cannot write down that you said yes, so the tool stays off here")
	errToolWaits  = errors.New("something of this tool that was changed on another computer still waits here. Use it here first, and then switch this on")
	errToolListen = errors.New("Workmate cannot listen for the answer of the browser on this computer")
)

// toolSigning is the one sign-in that is open in this window.
type toolSigning struct {
	mu    sync.Mutex
	stop  context.CancelCauseFunc
	now   toolSign
	count int
}

// toolSign is what the page shows of it. The answer of the browser is never in it.
type toolSign struct {
	Tool string `json:"tool"` // its ID
	Name string `json:"name"`
	New  bool   `json:"new"` // it was added with this, and goes again if this fails
	Is   string `json:"is"`  // waits, done or failed
	Why  string `json:"why,omitempty"`
}

// toolAsk sends what somebody does in the window to the server.
func (a *App) toolAsk(ctx context.Context, method, path string, body, out any) (code int, err error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	r, err := a.request(ctx, method, path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	resp, err := a.fromWindow(r)
	if err != nil {
		return 0, a.noServer()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return resp.StatusCode, errors.New(strings.TrimSpace(string(why)))
	}
	if out == nil {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, json.NewDecoder(resp.Body).Decode(out)
}

type toolPage struct {
	Tools  []toolRow         `json:"tools"`
	Places json.RawMessage   `json:"places"` // linked folders by name, with their computers
	All    bool              `json:"all"`    // what is added or changed on another computer may work here too
	Asked  bool              `json:"asked"`  // a person said something about that
	Broken string            `json:"broken,omitempty"`
	Me     string            `json:"me"`    // what the server calls this computer
	Names  map[string]string `json:"names"` // of the linked folders, as the rules of a tool have them
	Sign   *toolSign         `json:"sign,omitempty"`
}

// toolRow is a tool with how it is on each computer, by its ID.
type toolRow struct {
	toolbox.View
	On map[string]toolbox.On `json:"on"`
}

func (a *App) toolPage(ctx context.Context) (p toolPage, code int, err error) {
	if a.toolRules.Load() < 2 && a.LinkState() == Linked {
		return p, http.StatusNotImplemented, errToolOld
	}
	var got struct {
		Tools  []toolRow
		Broken string
		Places json.RawMessage
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	if code, err := a.toolAsk(ctx, http.MethodGet, "/api/tools", nil, &got); err != nil {
		if code == http.StatusNotFound {
			return p, http.StatusNotImplemented, errToolOld
		}
		return p, http.StatusBadGateway, err
	}
	link, half, ids := a.toolLink(), a.toolHalf(), []string{}
	p.Tools, p.Broken, p.Places, p.Names, p.Me = []toolRow{}, got.Broken, got.Places, map[string]string{}, a.ownID()
	for _, x := range got.Tools {
		if ids = append(ids, x.ID); x.On == nil {
			x.On = map[string]toolbox.On{}
		}
		x.On[p.Me] = half.On(x.View, p.Me) // of this computer the server knows it no better
		p.Tools = append(p.Tools, x)
	}
	if got.Broken == "" {
		a.yesHere.only(link, ids)
	}
	f := a.yesHere.of(link)
	p.All, p.Asked = f.All, f.Asked
	list := a.Config().Folders
	for _, f := range list {
		p.Names[f.Path] = rights.Name(list, f.Path)
	}
	a.toolSigns.mu.Lock()
	defer a.toolSigns.mu.Unlock()
	if a.toolSigns.now.Is != "" {
		x := a.toolSigns.now
		p.Sign = &x
	}
	return p, http.StatusOK, nil
}

func (a *App) ownID() string {
	a.comes.mu.Lock()
	defer a.comes.mu.Unlock()
	return a.comes.own
}

// toolNow gives a tool as the server has it now, as the person saw it.
func (a *App) toolNow(ctx context.Context, id string, seen int) (v toolbox.View, code int, err error) {
	p, code, err := a.toolPage(ctx)
	if err != nil {
		return v, code, err
	}
	i := slices.IndexFunc(p.Tools, func(x toolRow) bool { return x.ID == id })
	if i < 0 {
		return v, http.StatusNotFound, toolbox.ErrNoTool
	}
	if v = p.Tools[i].View; v.Seq != seen {
		return v, http.StatusConflict, toolbox.ErrOld
	}
	return v, http.StatusOK, nil
}

// setTool sends what a person chose for a tool in this window, and takes over in the yes of this computer
// what they changed by that. Work directly here has to wait until nothing else does.
func (a *App) setTool(ctx context.Context, id string, q toolbox.Rules) (v toolbox.View, code int, err error) {
	was, code, err := a.toolNow(ctx, id, q.Seen)
	if err != nil {
		return v, code, err
	}
	me, link := a.ownID(), a.toolLink()
	on := a.toolHalf().On(was, me)
	if was.Looked && (on.Is == toolbox.IsWaits || on.Is == toolbox.IsMore) && !on.Direct && slices.Contains(q.Direct, me) {
		return v, http.StatusConflict, errToolWaits
	}
	if code, err := a.toolAsk(ctx, http.MethodPost, "/api/tools/"+url.PathEscape(id), q, &v); err != nil {
		return v, code, err
	}
	// The rules can already count when this fails. Then the tool stays here as it was, and the page says
	// what waits.
	if a.saysYes(link, toolbox.Act{Computer: me, Tool: was, Chose: q}) != nil {
		return v, http.StatusInternalServerError, errToolYes
	}
	go a.tellTools(context.Background())
	return v, http.StatusOK, nil
}

// useHere is the yes of this computer to a tool as the page showed it. That it works directly on this
// computer is never a part of it: a person says that apart.
func (a *App) useHere(ctx context.Context, id string, q toolUse) (code int, err error) {
	if a.guarded() {
		return http.StatusForbidden, errors.New(whyGuarded)
	}
	v, code, err := a.toolNow(ctx, id, q.Seen)
	if err != nil {
		return code, err
	}
	if !v.Looked || !slices.Contains(v.Computers, a.ownID()) {
		return http.StatusConflict, toolbox.ErrOld
	}
	// A folder can have got such a name since, and then the person did not read that it waits.
	if named := a.toolHalf().On(v, a.ownID()).Named; slices.ContainsFunc(named, func(f string) bool { return !slices.Contains(q.Named, f) }) {
		return http.StatusConflict, toolbox.ErrOld
	}
	if a.saysYes(a.toolLink(), toolbox.Act{Computer: a.ownID(), Tool: v, UseHere: true, Named: q.Named}) != nil {
		return http.StatusInternalServerError, errToolYes
	}
	go a.tellTools(context.Background())
	return http.StatusOK, nil
}

// toolUse is a press of Use here.
type toolUse struct {
	Seen  int      `json:"seen"`
	Named []string `json:"named"` // the folders that waited for it because of their name, as the page showed them
}

// allTools sets whether what is added or changed on another computer may work here too. On, it also
// takes what waits here now, but nothing directly on this computer.
func (a *App) allTools(ctx context.Context, on bool) (code int, err error) {
	if a.guarded() {
		return http.StatusForbidden, errors.New(whyGuarded)
	}
	p, code, err := a.toolPage(ctx)
	if err != nil {
		return code, err
	}
	x := toolbox.Act{Computer: p.Me, Switch: &on}
	for _, t := range p.Tools {
		x.Tools = append(x.Tools, t.View)
	}
	if a.saysYes(a.toolLink(), x) != nil {
		return http.StatusInternalServerError, errToolYes
	}
	go a.tellTools(context.Background())
	return http.StatusOK, nil
}

func (a *App) toolRoutes(mux *http.ServeMux, d Desktop) {
	says := func(w http.ResponseWriter, code int, err error, v any) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case err != nil && code == 0:
			http.Error(w, err.Error(), http.StatusBadGateway)
		case err != nil:
			http.Error(w, err.Error(), code)
		default:
			json.NewEncoder(w).Encode(v)
		}
	}
	reads := func(w http.ResponseWriter, r *http.Request, q any) bool {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(q) != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /app/tools", func(w http.ResponseWriter, r *http.Request) {
		p, code, err := a.toolPage(r.Context())
		says(w, code, err, p)
	})
	mux.HandleFunc("POST /app/tools", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Address, Name string }
		if !reads(w, r, &q) {
			return
		}
		if !a.toolSigns.free() {
			says(w, http.StatusConflict, errToolBusy, nil)
			return
		}
		var v toolbox.View
		if code, err := a.toolAsk(r.Context(), http.MethodPost, "/api/tools", q, &v); err != nil {
			says(w, code, err, nil)
			return
		}
		if v.State == toolbox.SignedOut {
			if err := a.signTool(r.Context(), v, true, d.Open); err != nil {
				says(w, http.StatusBadRequest, err, nil)
				return
			}
		}
		says(w, http.StatusOK, nil, map[string]string{"id": v.ID})
	})
	mux.HandleFunc("POST /app/tools/stop", func(w http.ResponseWriter, r *http.Request) {
		a.toolSigns.end()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/tools/{id}/sign", func(w http.ResponseWriter, r *http.Request) {
		p, code, err := a.toolPage(r.Context())
		if err != nil {
			says(w, code, err, nil)
			return
		}
		i := slices.IndexFunc(p.Tools, func(x toolRow) bool { return x.ID == r.PathValue("id") })
		if i < 0 {
			says(w, http.StatusNotFound, toolbox.ErrNoTool, nil)
			return
		}
		if err := a.signTool(r.Context(), p.Tools[i].View, false, d.Open); err != nil {
			says(w, http.StatusBadRequest, err, nil)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/tools/{id}", func(w http.ResponseWriter, r *http.Request) {
		var q toolbox.Rules
		if !reads(w, r, &q) {
			return
		}
		v, code, err := a.setTool(r.Context(), r.PathValue("id"), q)
		says(w, code, err, v)
	})
	mux.HandleFunc("POST /app/tools/{id}/here", func(w http.ResponseWriter, r *http.Request) {
		var q toolUse
		if !reads(w, r, &q) {
			return
		}
		code, err := a.useHere(r.Context(), r.PathValue("id"), q)
		says(w, code, err, struct{}{})
	})
	mux.HandleFunc("POST /app/tools/all", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			On *bool `json:"on"`
		}
		if !reads(w, r, &q) {
			return
		}
		if q.On == nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		code, err := a.allTools(r.Context(), *q.On)
		says(w, code, err, struct{}{})
	})
	mux.HandleFunc("POST /app/tools/{id}/same", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Seen int  `json:"seen"`
			Same bool `json:"same"`
		}
		if !reads(w, r, &q) {
			return
		}
		var v toolbox.View
		id := r.PathValue("id")
		code, err := a.toolAsk(r.Context(), http.MethodPost, "/api/tools/"+url.PathEscape(id)+"/same", q, &v)
		says(w, code, err, v)
	})
	mux.HandleFunc("POST /app/tools/{id}/ended", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Round int `json:"round"`
		}
		if !reads(w, r, &q) {
			return
		}
		var v toolbox.View
		code, err := a.toolAsk(r.Context(), http.MethodPost, "/api/tools/"+url.PathEscape(r.PathValue("id"))+"/ended", q, &v)
		says(w, code, err, v)
	})
	mux.HandleFunc("GET /app/tools/card", func(w http.ResponseWriter, r *http.Request) {
		session := r.URL.Query().Get("session")
		if !a.isCard(session, r.URL.Query().Get("id")) {
			says(w, http.StatusConflict, errCardOver, nil)
			return
		}
		c, _, err := a.cardNow(r.Context(), session)
		says(w, http.StatusConflict, err, c)
	})
	mux.HandleFunc("POST /app/tools/card", func(w http.ResponseWriter, r *http.Request) {
		var q cardAnswer
		if !reads(w, r, &q) {
			return
		}
		code, err := a.answerCard(r.Context(), q, nil)
		says(w, code, err, struct{}{})
	})
	mux.HandleFunc("POST /app/tools/session", func(w http.ResponseWriter, r *http.Request) {
		var q toolInSession
		if !reads(w, r, &q) {
			return
		}
		code, err := a.switchTool(r.Context(), q, nil)
		says(w, code, err, struct{}{})
	})
	pass := func(method, end string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var out json.RawMessage
			code, err := a.toolAsk(r.Context(), method, "/api/tools/"+url.PathEscape(r.PathValue("id"))+end, nil, &out)
			says(w, code, err, out)
		}
	}
	mux.HandleFunc("POST /app/tools/{id}/try", pass(http.MethodPost, "/try"))
	mux.HandleFunc("DELETE /app/tools/{id}", pass(http.MethodDelete, ""))
}

func (s *toolSigning) free() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stop == nil
}

func (s *toolSigning) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop(errToolStop)
	} else {
		s.now = toolSign{} // it was read
	}
}

// signTool opens the page of a service in the browser, and waits beside this for the answer. One
// that was just added goes again if it fails, so that nothing half is left.
func (a *App) signTool(ctx context.Context, v toolbox.View, fresh bool, open func(string)) (err error) {
	s := &a.toolSigns
	s.mu.Lock()
	if s.stop != nil {
		s.mu.Unlock()
		return errToolBusy
	}
	life, cancel := context.WithCancelCause(context.Background())
	s.count++
	n := s.count
	s.stop, s.now = cancel, toolSign{Tool: v.ID, Name: v.Name, New: fresh, Is: "waits"}
	s.mu.Unlock()
	ends := func(err error) {
		if fresh && err != nil {
			a.dropTool(v.ID)
		}
		cancel(nil)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.count != n {
			return
		}
		switch s.stop = nil; {
		case err == nil:
			s.now.Is = "done"
		case errors.Is(err, errToolStop):
			s.now = toolSign{}
		default:
			s.now.Is, s.now.Why = "failed", err.Error()
		}
	}
	defer func() {
		if err != nil { // who asked hears it, so the page has nothing left to show
			ends(err)
			s.mu.Lock()
			s.now = toolSign{}
			s.mu.Unlock()
		}
	}()
	// The port of before, because the service knows Workmate by it.
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(v.Port)))
	if err != nil && v.Port != 0 {
		l, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	if err != nil {
		return errToolListen
	}
	var got struct{ Page string }
	if _, err := a.toolAsk(ctx, http.MethodPost, "/api/tools/"+url.PathEscape(v.ID)+"/begin", map[string]string{"back": "http://" + l.Addr().String() + toolBack}, &got); err != nil {
		l.Close()
		return err
	}
	page, err := url.Parse(got.Page)
	if err != nil || page.Scheme != "https" || page.Host == "" || page.User != nil || page.Query().Get("state") == "" {
		l.Close()
		return errToolPage
	}
	back := newToolBack(l.Addr().String(), page.Query().Get("state"))
	srv := &http.Server{Handler: back, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0)} // an address in it has the code
	go srv.Serve(l)
	open(page.String())
	go func() {
		late := time.NewTimer(toolSignTime)
		defer late.Stop()
		var q url.Values
		err := error(nil)
		select {
		case q = <-back.came:
		case <-late.C:
			err = errToolTime
		case <-life.Done():
			err = context.Cause(life)
		}
		shut, done := context.WithTimeout(context.Background(), 2*time.Second) // the browser still gets its page
		srv.Shutdown(shut)
		done()
		if err == nil {
			err = a.finishTool(life, q)
		}
		ends(err)
	}()
	return nil
}

// finishTool passes on what the browser brought. The code in it is worth nothing without the
// secret that is at the server.
func (a *App) finishTool(ctx context.Context, q url.Values) error {
	if a.guarded() { // who presses in the browser could be an agent
		return errors.New(a.guardedText("stop it first, and begin again"))
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err := a.toolAsk(ctx, http.MethodPost, "/api/tools/finish", map[string]string{"state": q.Get("state"), "code": q.Get("code"), "iss": q.Get("iss")}, nil)
	if cause := context.Cause(ctx); err != nil && errors.Is(cause, errToolStop) {
		return cause
	}
	return err
}

func (a *App) dropTool(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), silence)
	defer cancel()
	if _, err := a.toolAsk(ctx, http.MethodDelete, "/api/tools/"+url.PathEscape(id), nil, nil); err != nil {
		log.Printf("tools: one that was not finished is still there")
	}
}

// toolAnswer hears the browser once, on 127.0.0.1.
type toolAnswer struct {
	host, state string
	came        chan url.Values
	mu          sync.Mutex
	over        bool
}

func newToolBack(host, state string) *toolAnswer {
	return &toolAnswer{host: host, state: state, came: make(chan url.Values, 1)}
}

func (t *toolAnswer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	says := func(code int, text string) {
		w.WriteHeader(code)
		io.WriteString(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Workmate</title><p>`+text)
	}
	// By another name it is a page of somebody else that leads its own address to this computer.
	if r.Host != t.host || r.Method != http.MethodGet || path.Clean(r.URL.Path) != toolBack {
		says(http.StatusNotFound, "There is nothing here.")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["iss"]) > 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(t.state)) != 1 {
		says(http.StatusBadRequest, "This is not the sign-in that Workmate waits for. Begin again in Workmate.")
		return
	}
	t.mu.Lock()
	again := t.over
	t.over = true
	t.mu.Unlock()
	if again {
		says(http.StatusGone, "This sign-in is over. You can close this page.")
		return
	}
	says(http.StatusOK, "You can close this page and go back to Workmate.")
	t.came <- q
}
