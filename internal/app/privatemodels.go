package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Which local models may work privately: see "Which local models may work privately" in the
// plan. Each is off until a person in the window of this computer switches it on, and goes off
// again when something changes by which that person knew it. What cannot be read or looked up
// is no. Nothing uses it yet: privateWay is for who does.

// PrivateModel is a local model that a person switched on, with all that they saw of it.
type PrivateModel struct {
	Account string `json:"account"`
	Model   string `json:"model"` // its full name
	URL     string `json:"url"`
	Start   string `json:"start,omitempty"` // what starts its server, as in agent.Account
	Args    string `json:"args,omitempty"`
	Sum     string `json:"sum,omitempty"`
	Mine    bool   `json:"mine,omitempty"`    // it is on another computer, that the person called their own
	Network string `json:"network,omitempty"` // with http: which network that computer is on, and
	Device  string `json:"device,omitempty"`  // its lasting ID there, as box.Near gives them; only for this file
	On      bool   `json:"on"`
	Why     string `json:"why,omitempty"` // why it went off by itself
	Yes     string `json:"yes,omitempty"` // of its own for each time that a person switched it on
}

// Why one went off. It stays off, also if that changes back.
const (
	newAddress = "address"
	newStart   = "start"
	newDevice  = "device"
)

type privateModels []PrivateModel

// UnmarshalJSON never fails, or a damaged setting would keep the app from starting. What it
// cannot read is off.
func (l *privateModels) UnmarshalJSON(b []byte) error {
	*l = nil
	var all []json.RawMessage
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	of := map[[2]string]int{}
	for _, b := range all {
		var p PrivateModel
		if json.Unmarshal(b, &p) != nil || p.Account == "" || p.Model == "" || p.URL == "" || (p.On && p.Why != "") {
			continue
		}
		of[[2]string{p.Account, p.Model}]++
		*l = append(*l, p)
	}
	*l = slices.DeleteFunc(*l, func(p PrivateModel) bool { return of[[2]string{p.Account, p.Model}] > 1 }) // which one is right?
	return nil
}

func (l privateModels) of(account, model string) (PrivateModel, bool) {
	if i := slices.IndexFunc(l, func(p PrivateModel) bool { return p.Account == account && p.Model == model }); i >= 0 {
		return l[i], true
	}
	return PrivateModel{}, false
}

// without gives a list of its own, so that who reads the old one keeps that.
func (l privateModels) without(account, model string) privateModels {
	return slices.DeleteFunc(slices.Clone(l), func(p PrivateModel) bool { return p.Account == account && p.Model == model })
}

// privatesAfter are those that stay with these settings. That of an account that is gone goes
// for good, and one whose account is not the same any more is off.
func privatesAfter(c Config) privateModels {
	var out privateModels
	for _, p := range c.Privates {
		i := slices.IndexFunc(c.Accounts, func(x agent.Account) bool { return x.ID == p.Account && x.Kind == wire.Own })
		if i < 0 {
			continue
		}
		switch x := c.Accounts[i]; {
		case !p.On:
		case p.URL != x.URL:
			p.On, p.Why = false, newAddress
		case p.Start != x.Start || p.Args != x.Args || p.Sum != x.Sum:
			p.On, p.Why = false, newStart
		case p.byDevice() && (p.Network == "" || p.Device == ""): // from before these were kept
			p.On = false
		}
		out = append(out, p)
	}
	return out
}

var (
	errPrivateOff   = errors.New("a person did not switch this model on for private work, or it changed since then")
	errPrivateStart = errors.New("the file that starts this model cannot be read")
	errPrivateAnew  = errors.New("this model changed since you looked at it; look at it again")
	errPrivateGone  = errors.New("this model is not there now; start its server, and look again")
	errPrivateMine  = errors.New("this model is on another computer; say first that it is your own")
	errPrivateWhich = errors.New("Workmate cannot find out which computer that is on its own network")
	errPrivateFind  = errors.New("Workmate cannot find out on which computer this address is")
	errStartChanged = errors.New("the file that starts it was changed since you chose it; look at that file and choose it again first")
)

// private gives the tick of a model if it may work privately now. A changed file or another
// computer switches it off for good, and what cannot be read or seen only as long as that
// lasts.
func (a *App) private(account, model string) (PrivateModel, error) {
	p, off, err := a.lookAtPrivate(account, model)
	if off {
		go a.tellAccounts(context.Background())
	}
	return p, err
}

// lookAtPrivate is private, and says whether it just switched the model off.
func (a *App) lookAtPrivate(account, model string) (p PrivateModel, off bool, err error) {
	p, _ = a.Config().Privates.of(account, model)
	if !p.On {
		return p, false, errPrivateOff
	}
	why := ""
	if p.Start != "" {
		if sum, err := sumOfFile(p.Start); err != nil {
			return p, false, errPrivateStart
		} else if sum != p.Sum {
			why = newStart
		}
	}
	if why == "" && p.byDevice() {
		w, err := a.wayOf(p)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), privateLook)
			defer cancel()
			err = w.Fits(ctx)
		}
		if errors.Is(err, box.ErrOther) {
			why = newDevice
		} else if err != nil {
			return p, false, err
		}
	}
	if why == "" {
		return p, false, nil
	}
	err = a.keep(func(c *Config) {
		c.Privates = slices.Clone(c.Privates)
		for i := range c.Privates {
			if c.Privates[i] == p {
				c.Privates[i].On, c.Privates[i].Why = false, why
			}
		}
	})
	a.yeses.end(p) // also if that could not be written down
	return p, true, errors.Join(errPrivateOff, err)
}

// checkPrivates switches off what changed, before others hear what is on.
func (a *App) checkPrivates() {
	for _, p := range a.Config().Privates {
		a.lookAtPrivate(p.Account, p.Model)
	}
}

// mayPrivately says whether a local model, by its full name, may work privately now. That is
// for a start; whether its server can be reached only privateWay knows.
func (a *App) mayPrivately(account, model string) error {
	_, err := a.private(account, model)
	return err
}

// yeses are those that a way goes by. The channel of one is closed when it is gone.
type yeses struct {
	mu  sync.Mutex
	all map[PrivateModel]chan struct{}
}

func (y *yeses) of(p PrivateModel) <-chan struct{} {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.all[p] == nil {
		if y.all == nil {
			y.all = map[PrivateModel]chan struct{}{}
		}
		y.all[p] = make(chan struct{})
	}
	return y.all[p]
}

func (y *yeses) end(p PrivateModel) {
	y.mu.Lock()
	defer y.mu.Unlock()
	if gone := y.all[p]; gone != nil {
		close(gone)
		delete(y.all, p)
	}
}

// only ends all but these.
func (y *yeses) only(list privateModels) {
	y.mu.Lock()
	defer y.mu.Unlock()
	for p, gone := range y.all {
		if !slices.Contains(list, p) {
			close(gone)
			delete(y.all, p)
		}
	}
}

// privateWay is the only way to the server of a model for private work, for box.Gate.OwnWay.
// It looks again at each request. When the yes that it goes by is gone, the answer that is
// under way is cut off, and the way never works again: a new yes has another number. With it
// comes the name of the other computer, if it is not this one: whoever starts something has to
// name that.
func (a *App) privateWay(account, model string) (way *box.Way, on string, err error) {
	p, err := a.private(account, model)
	if err != nil {
		return nil, "", err
	}
	if way, err = a.wayOf(p); err != nil {
		return nil, "", err
	}
	way.Over = a.yeses.of(p)
	if now, _ := a.Config().Privates.of(account, model); now != p { // it went before Over was there
		return nil, "", errPrivateAnew
	}
	way.May = func() error {
		if now, err := a.private(account, model); err != nil {
			return err
		} else if now != p {
			return errPrivateAnew
		}
		return nil
	}
	return way, p.computer(), nil
}

// computer names the other computer that it is on, and is empty for this one.
func (p PrivateModel) computer() string {
	if u, err := url.Parse(p.URL); err == nil && p.Mine {
		return u.Hostname()
	}
	return ""
}

// byDevice says whether only its place on the network of Workmate tells which computer it is
// on. With https the certificate does.
func (p PrivateModel) byDevice() bool {
	return p.Mine && !strings.HasPrefix(strings.ToLower(p.URL), "https:")
}

func (a *App) wayOf(p PrivateModel) (*box.Way, error) {
	w, err := a.wayTo(p.URL, p.Mine)
	if err == nil {
		w.Network, w.Device = p.Network, p.Device
	}
	return w, err
}

func (a *App) wayTo(address string, mine bool) (*box.Way, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	w := &box.Way{To: &url.URL{Scheme: u.Scheme, Host: u.Host}, Mine: mine, Look: a.lookUp}
	if a.Config().Home == HomeServer {
		w.Near = a.opt.Near
	}
	return w, nil
}

// privateAbout is what a person sees before they switch one on.
type privateAbout struct {
	URL     string `json:"url"`
	On      string `json:"on,omitempty"`      // the other computer that it is on
	Problem string `json:"problem,omitempty"` // why it cannot be switched on
	Seen    string `json:"seen"`              // stands for all of this, for SetPrivate

	network, device string // of that computer, with http; the page does not need them
}

const privateLook = 5 * time.Second // to look up a name, while a person waits

func (a *App) aboutPrivate(ctx context.Context, x agent.Account, model string) privateAbout {
	ctx, cancel := context.WithTimeout(ctx, privateLook)
	defer cancel()
	out := privateAbout{URL: x.URL}
	var err error
	if out.On, out.network, out.device, err = a.whereIs(ctx, x.URL); err == nil && x.Start != "" {
		if sum, no := sumOfFile(x.Start); no != nil {
			err = errPrivateStart
		} else if sum != x.Sum {
			err = errStartChanged
		}
	}
	if err != nil {
		out.Problem = err.Error()
	}
	b, _ := json.Marshal([]string{x.ID, model, x.URL, x.Start, x.Args, x.Sum, out.On, out.network, out.device})
	sum := sha256.Sum256(b)
	out.Seen = hex.EncodeToString(sum[:])
	return out
}

// whereIs names the computer behind an address, and nothing for this one. With http it also
// gives which device that is on the network of Workmate.
func (a *App) whereIs(ctx context.Context, address string) (name, network, device string, err error) {
	w, err := a.wayTo(address, false)
	if err != nil {
		return "", "", "", err
	}
	here := w.Fits(ctx)
	if here == nil {
		return "", "", "", nil
	}
	name = w.To.Hostname()
	if w.Near != nil {
		if network, device, err = w.Near.Device(ctx, name); err == nil { // its names are not known elsewhere
			switch {
			case w.To.Scheme == "https":
				return name, "", "", nil
			case network == "" || device == "":
				return name, "", "", errPrivateWhich
			}
			return name, network, device, nil
		}
	}
	if !errors.Is(here, box.ErrNotHere) {
		return "", "", "", errPrivateFind
	}
	w.Mine = true
	return name, "", "", w.Fits(ctx)
}

// SetPrivate switches a model on or off. It is for the window alone. To switch one on it wants
// what aboutPrivate said, so that nobody says yes to something else than they saw.
func (a *App) SetPrivate(ctx context.Context, account, model string, on, mine bool, seen string) error {
	defer func() { go a.tellAccounts(context.Background()) }()
	if !on {
		p, was := a.Config().Privates.of(account, model)
		err := a.keep(func(c *Config) { c.Privates = c.Privates.without(account, model) })
		if was {
			a.yeses.end(p) // also if that could not be written down
		}
		return err
	}
	x, err := a.accountOf(account)
	if err != nil {
		return err
	}
	if !slices.Contains(a.models(account), model) {
		return errPrivateGone
	}
	about := a.aboutPrivate(ctx, x, model)
	switch {
	case about.Seen != seen:
		return errPrivateAnew
	case about.Problem != "":
		return errors.New(about.Problem)
	case about.On != "" && !mine:
		return errPrivateMine
	}
	p := PrivateModel{Account: x.ID, Model: model, URL: x.URL, Start: x.Start, Args: x.Args, Sum: x.Sum, Mine: about.On != "", Network: about.network, Device: about.device, On: true, Yes: store.NewID()}
	if err := a.keep(func(c *Config) { c.Privates = append(c.Privates.without(account, model), p) }); err != nil {
		return err
	}
	// The account can have changed since it was read above: then keep left it off, or out.
	if now, _ := a.Config().Privates.of(account, model); now != p {
		return errPrivateAnew
	}
	return nil
}

// privateShown is one line in the window: a local model that is there, or that was switched on.
type privateShown struct {
	Account  string `json:"account"`
	Model    string `json:"model"`
	URL      string `json:"url"`
	On       bool   `json:"on"`
	Computer string `json:"computer,omitempty"`
	Why      string `json:"why,omitempty"`
	Problem  string `json:"problem,omitempty"` // it is on, and still may not now
}

func (a *App) privateState() []privateShown {
	out := []privateShown{}
	for _, x := range a.Config().Accounts {
		if x.Kind != wire.Own {
			continue
		}
		names := a.models(x.ID)
		for _, p := range a.Config().Privates {
			if p.Account == x.ID && !slices.Contains(names, p.Model) {
				names = append(names, p.Model)
			}
		}
		for _, m := range names {
			_, err := a.private(x.ID, m) // first, because this can switch it off
			p, _ := a.Config().Privates.of(x.ID, m)
			line := privateShown{Account: x.ID, Model: m, URL: x.URL, On: p.On, Why: p.Why}
			if p.On {
				line.Computer = p.computer()
			}
			if p.On && err != nil {
				line.Problem = err.Error()
			}
			out = append(out, line)
		}
	}
	return out
}

// privately is what the other devices see of an account: only what is on.
func (l privateModels) privately(account string) (out []wire.Privately) {
	for _, p := range l {
		if p.Account == account && p.On {
			out = append(out, wire.Privately{Model: p.Model, On: p.computer()})
		}
	}
	return out
}

func (a *App) privateRoutes(mux *http.ServeMux, fail func(http.ResponseWriter, error)) {
	mux.HandleFunc("GET /app/accounts/{id}/private", func(w http.ResponseWriter, r *http.Request) {
		x, err := a.accountOf(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(a.aboutPrivate(r.Context(), x, r.URL.Query().Get("model")))
	})
	mux.HandleFunc("POST /app/accounts/{id}/private", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Model, Seen string
			On, Mine    bool
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&q); err != nil {
			fail(w, fmt.Errorf("unreadable request: %w", err))
			return
		}
		fail(w, a.SetPrivate(r.Context(), r.PathValue("id"), q.Model, q.On, q.Mine, q.Seen))
	})
}
