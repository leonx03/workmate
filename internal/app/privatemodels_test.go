package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// withLocal gives an app a made-up server with two local models, and a file that starts it.
func withLocal(t *testing.T, a *App, home string) (came *atomic.Int32, file string) {
	t.Helper()
	came = &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages" { // Workmate itself also asks how it is
			came.Add(1)
		}
	}))
	t.Cleanup(s.Close)
	file = filepath.Join(home, "start-model.sh")
	ok(t, os.WriteFile(file, []byte("a made-up script"), 0o600))
	setLocal(t, a, func(x *agent.Account) { x.URL = s.URL })
	ok(t, a.SetStart("o", file, "--small"))
	hasModels(a, "example-30b-q4", "example-12b-q8")
	return came, file
}

func setLocal(t *testing.T, a *App, do func(*agent.Account)) {
	t.Helper()
	ok(t, a.keep(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		for i := range c.Accounts {
			if c.Accounts[i].ID == "o" {
				do(&c.Accounts[i])
			}
		}
	}))
}

func hasModels(a *App, names ...string) {
	u := wire.Account{SignedIn: true}
	for _, m := range names {
		u.Models = append(u.Models, wire.Model{ID: m, Name: m})
	}
	a.mu.Lock()
	a.usage["o"] = u
	a.mu.Unlock()
}

const local = "example-30b-q4"

func lookFirst(t *testing.T, a *App, model string) (x privateAbout) {
	t.Helper()
	code, text := press(a, http.MethodGet, "/app/accounts/o/private?model="+url.QueryEscape(model), nil)
	if code != http.StatusOK || json.Unmarshal([]byte(text), &x) != nil {
		t.Fatalf("looking at %s: %d %s", model, code, text)
	}
	return x
}

func switchOn(t *testing.T, a *App, model string, mine bool) (int, string) {
	t.Helper()
	return press(a, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": model, "on": true, "mine": mine, "seen": lookFirst(t, a, model).Seen})
}

func mustTick(t *testing.T, a *App, model string, mine bool) {
	t.Helper()
	if code, text := switchOn(t, a, model, mine); code != http.StatusNoContent {
		t.Fatalf("switching %s on: %d %s", model, code, text)
	}
	if err := a.mayPrivately("o", model); err != nil {
		t.Fatal(model, err)
	}
}

// goes sends one request to the server of a model, as private work would.
func asPrivate(t *testing.T, a *App, model string) error {
	t.Helper()
	way, _, err := a.privateWay("o", model)
	if err != nil {
		return err
	}
	return over(t, way, way.To.String())
}

func over(t *testing.T, way http.RoundTripper, to string) error {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, to+"/v1/messages", strings.NewReader("a secret"))
	ok(t, err)
	resp, err := way.RoundTrip(r)
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func shownOf(t *testing.T, a *App, model string) privateShown {
	t.Helper()
	var s struct{ Ticks []privateShown }
	if _, text := press(a, http.MethodGet, "/app/status", nil); json.Unmarshal([]byte(text), &s) != nil {
		t.Fatal("unreadable: " + text)
	}
	for _, x := range s.Ticks {
		if x.Model == model {
			return x
		}
	}
	return privateShown{}
}

// openAnew opens the app anew, after something changed its settings, or an older version did.
func openAnew(t *testing.T, a *App, change func(map[string]any)) *App {
	t.Helper()
	path := filepath.Join(a.opt.Dir, "config.json")
	b, err := os.ReadFile(path)
	ok(t, err)
	var c map[string]any
	ok(t, json.Unmarshal(b, &c))
	if change != nil {
		change(c)
	}
	b, err = json.Marshal(c)
	ok(t, err)
	ok(t, os.WriteFile(path, b, 0o600))
	next, err := Open(a.opt)
	ok(t, err)
	t.Cleanup(func() { next.repos.pending.Wait(); next.outbox.file.Close() })
	next.lookUp = a.lookUp
	hasModels(next, local, "example-12b-q8")
	return next
}

func TestALocalModelIsOffUntilATick(t *testing.T) {
	a, home := newApp(t)
	came, _ := withLocal(t, a, home)
	if err := asPrivate(t, a, local); !errors.Is(err, errPrivateOff) || shownOf(t, a, local).On {
		t.Fatalf("before the tick: %v", err)
	}
	mustTick(t, a, local, false)
	if err := asPrivate(t, a, local); err != nil || came.Load() != 1 {
		t.Fatalf("after the tick: %v, %d came", err, came.Load())
	}
	if x := shownOf(t, a, local); !x.On || x.Computer != "" || x.Problem != "" {
		t.Errorf("the window shows %+v", x)
	}
	hasModels(a, local, "example-12b-q8", "new-one")
	for _, m := range []string{"example-12b-q8", "new-one", "", "EXAMPLE-30B-Q4", local + " "} {
		if err := asPrivate(t, a, m); !errors.Is(err, errPrivateOff) || shownOf(t, a, m).On {
			t.Errorf("another model, %q: %v", m, err)
		}
	}
	if err := a.mayPrivately("c", local); !errors.Is(err, errPrivateOff) {
		t.Errorf("the same name at another account: %v", err)
	}
	if code, text := press(a, http.MethodPost, "/app/accounts/c/private", map[string]any{"model": local, "on": true}); code != http.StatusBadRequest {
		t.Errorf("an outside model: %d %s", code, text)
	}
	if code, text := switchOn(t, a, "not-there", false); code != http.StatusBadRequest {
		t.Errorf("a model that is not there: %d %s", code, text)
	}
	if err := openAnew(t, a, nil).mayPrivately("o", local); err != nil {
		t.Errorf("after a restart: %v", err)
	}
	// A way from before ends with the tick, also if there is a new one of another kind.
	way, _, err := a.privateWay("o", local)
	ok(t, err)
	if code, text := press(a, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": false}); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	before := came.Load()
	if err := over(t, way, way.To.String()); !errors.Is(err, errPrivateOff) || came.Load() != before {
		t.Errorf("after the tick went: %v", err)
	}
	if x := shownOf(t, a, local); x.On || x.Why != "" {
		t.Errorf("the window shows %+v", x)
	}
}

// What a person did not see, they did not say yes to. And what changed is off for good.
func TestALocalModelThatChanged(t *testing.T) {
	for _, x := range []struct {
		name, why string
		do, back  func(a *App, file string)
	}{
		{"the address", newAddress, func(a *App, _ string) { setLocal(t, a, func(x *agent.Account) { x.URL += "0" }) },
			func(a *App, _ string) {
				setLocal(t, a, func(x *agent.Account) { x.URL = strings.TrimSuffix(x.URL, "0") })
			}},
		{"what starts it", newStart, func(a *App, file string) {
			ok(t, os.WriteFile(file+"2", []byte("a made-up script"), 0o600))
			ok(t, a.SetStart("o", file+"2", "--small"))
		}, func(a *App, file string) { ok(t, a.SetStart("o", file, "--small")) }},
		{"its options", newStart, func(a *App, _ string) { ok(t, a.SetStart("o", "", "--large")) }, func(a *App, _ string) { ok(t, a.SetStart("o", "", "--small")) }},
		{"nothing starts it any more", newStart, func(a *App, _ string) { ok(t, a.ForgetStart("o")) }, func(a *App, file string) { ok(t, a.SetStart("o", file, "--small")) }},
		{"what is in the file", newStart, func(a *App, file string) { ok(t, os.WriteFile(file, []byte("something else"), 0o600)) },
			func(a *App, file string) { ok(t, os.WriteFile(file, []byte("a made-up script"), 0o600)) }},
	} {
		t.Run(x.name, func(t *testing.T) {
			a, home := newApp(t)
			came, file := withLocal(t, a, home)
			seen := lookFirst(t, a, local).Seen
			x.do(a, file)
			if code, text := press(a, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": true, "seen": seen}); code != http.StatusBadRequest || a.mayPrivately("o", local) == nil {
				t.Errorf("a yes to what was there before: %d %s", code, text)
			}
			x.back(a, file)
			mustTick(t, a, local, false)
			way, _, err := a.privateWay("o", local)
			ok(t, err)
			x.do(a, file)
			if err := over(t, way, way.To.String()); err == nil || came.Load() != 0 {
				t.Errorf("a way from before still goes: %v", err)
			}
			if err := asPrivate(t, a, local); !errors.Is(err, errPrivateOff) {
				t.Errorf("it is on: %v", err)
			}
			if got := shownOf(t, a, local); got.On || got.Why != x.why {
				t.Errorf("the window shows %+v", got)
			}
			x.back(a, file)
			if err := asPrivate(t, a, local); !errors.Is(err, errPrivateOff) {
				t.Errorf("it is on again by itself: %v", err)
			}
			if err := openAnew(t, a, nil).mayPrivately("o", local); !errors.Is(err, errPrivateOff) {
				t.Errorf("after a restart: %v", err)
			}
			mustTick(t, a, local, false)
			if got := shownOf(t, a, local); !got.On || got.Why != "" || came.Load() != 0 {
				t.Errorf("after a new tick the window shows %+v", got)
			}
		})
	}
}

// A file that cannot be read says nothing about what is in it.
func TestALocalModelWithAFileThatIsAway(t *testing.T) {
	a, home := newApp(t)
	_, file := withLocal(t, a, home)
	mustTick(t, a, local, false)
	move := func(from, to string) { // the app can be reading it just now
		eventually(t, "the file moves", func() bool { return os.Rename(from, to) == nil })
	}
	move(file, file+".away")
	if err := asPrivate(t, a, local); !errors.Is(err, errPrivateStart) {
		t.Errorf("without the file: %v", err)
	}
	if x := shownOf(t, a, local); !x.On || x.Problem == "" {
		t.Errorf("the window shows %+v", x)
	}
	if x := lookFirst(t, a, "example-12b-q8"); x.Problem == "" {
		t.Error("another one could be switched on")
	}
	move(file+".away", file)
	if err := asPrivate(t, a, local); err != nil {
		t.Errorf("the file is back: %v", err)
	}
}

func TestAnAccountThatComesBackIsOff(t *testing.T) {
	a, home := newApp(t)
	withLocal(t, a, home)
	mustTick(t, a, local, false)
	was, err := a.accountOf("o")
	ok(t, err)
	ok(t, a.RemoveAccount("o"))
	if n := len(a.Config().Privates); n != 0 {
		t.Errorf("%d are left of an account that is gone", n)
	}
	ok(t, a.keep(func(c *Config) { c.Accounts = append(slices.Clone(c.Accounts), was) }))
	if err := asPrivate(t, a, local); !errors.Is(err, errPrivateOff) {
		t.Errorf("it came back: %v", err)
	}
}

func addressed(t *testing.T, a *App, look func() []netip.Addr, scheme string) {
	t.Helper()
	a.lookUp = func(_ context.Context, host string) ([]netip.Addr, error) {
		if list := look(); list != nil && host == "models.example" {
			return list, nil
		}
		return nil, errors.New("no such name")
	}
	setLocal(t, a, func(x *agent.Account) {
		u, err := url.Parse(x.URL)
		ok(t, err)
		x.URL = scheme + "://" + net.JoinHostPort("models.example", u.Port())
	})
}

var (
	hereAddr = netip.MustParseAddr("127.0.0.1")
	awayAddr = netip.MustParseAddr("192.0.2.7") // kept for examples, so no computer has it
)

func TestALocalModelWhoseNameMoves(t *testing.T) {
	a, home := newApp(t)
	came, _ := withLocal(t, a, home)
	behind := []netip.Addr{hereAddr}
	addressed(t, a, func() []netip.Addr { return behind }, "http")
	mustTick(t, a, local, false)
	ok(t, asPrivate(t, a, local))
	way, _, err := a.privateWay("o", local)
	ok(t, err)
	for _, to := range [][]netip.Addr{{awayAddr}, {hereAddr, awayAddr}, nil} {
		behind = to
		if err := over(t, way, way.To.String()); err == nil || came.Load() != 1 {
			t.Errorf("behind the name is %v: %v", to, err)
		}
	}
}

// tower is another computer on a made-up network of Workmate.
type tower struct {
	to, network, id string
	hosts           []string // its names and addresses
	off             bool
	moves           func(*tower) // once, just before it connects
}

func newTower(to string) *tower {
	return &tower{to: to, network: "a-made-up-network", id: "a-made-up-id", hosts: []string{"tower", "tower.made-up.example", "100.64.0.9"}}
}

func (x *tower) Device(_ context.Context, host string) (string, string, error) {
	switch {
	case x.off:
		return "", "", errors.New("the network is off")
	case !slices.Contains(x.hosts, host):
		return x.network, "", errors.New("not there")
	}
	return x.network, x.id, nil
}

func (x *tower) Dial(ctx context.Context, _, _, _ string, _ uint16) (net.Conn, error) {
	if x.moves != nil {
		x.moves(x)
		x.moves = nil
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", x.to)
}

func TestALocalModelOnAnotherComputer(t *testing.T) {
	a, home := newApp(t)
	came, _ := withLocal(t, a, home)
	x, err := a.accountOf("o")
	ok(t, err)
	at, _ := url.Parse(x.URL)
	behind := []netip.Addr{awayAddr}
	no := func(when string, mine bool) {
		t.Helper()
		if code, text := switchOn(t, a, local, mine); code != http.StatusBadRequest || a.mayPrivately("o", local) == nil {
			t.Errorf("%s: %d %s", when, code, text)
		}
	}
	addressed(t, a, func() []netip.Addr { return behind }, "http")
	no("http", false)
	no("http, called their own", true)

	addressed(t, a, func() []netip.Addr { return behind }, "https")
	if x := lookFirst(t, a, local); x.On != "models.example" || x.Problem != "" {
		t.Errorf("https: %+v", x)
	}
	no("https, and nobody said whose it is", false)
	behind = nil
	no("https, and nobody knows where", true)
	behind = []netip.Addr{awayAddr}
	mustTick(t, a, local, true)
	if x := shownOf(t, a, local); x.Computer != "models.example" {
		t.Errorf("the window names it %+v", x)
	}

	// Over the network of Workmate, and only while this computer uses a server on it.
	a.opt.Near = newTower(at.Host)
	setLocal(t, a, func(x *agent.Account) { x.URL = "http://" + net.JoinHostPort("tower", at.Port()) })
	a.keep(func(c *Config) { c.Home = HomeServer })
	no("over that network, and nobody said whose it is", false)
	mustTick(t, a, local, true)
	if _, on, err := a.privateWay("o", local); err != nil || on != "tower" {
		t.Errorf("it is on %q, %v", on, err)
	}
	if err := asPrivate(t, a, local); err != nil || came.Load() != 1 {
		t.Errorf("over that network: %v, %d came", err, came.Load())
	}
	list := a.accounts()
	if i := slices.IndexFunc(list, func(x wire.Account) bool { return x.ID == "o" }); !slices.Equal(list[i].Private, []wire.Privately{{Model: local, On: "tower"}}) {
		t.Errorf("a phone sees %+v", list[i].Private)
	}
	a.keep(func(c *Config) { c.Home = HomeHere })
	if err := asPrivate(t, a, local); err == nil || came.Load() != 1 {
		t.Errorf("without that network: %v", err)
	}
}

// onTower puts the model of an app on another computer on the network of Workmate.
func onTower(t *testing.T, a *App, home, host string) (*tower, *atomic.Int32) {
	t.Helper()
	came, _ := withLocal(t, a, home)
	x, err := a.accountOf("o")
	ok(t, err)
	at, err := url.Parse(x.URL)
	ok(t, err)
	n := newTower(at.Host)
	a.opt.Near = n
	// Its name is only known there. Windows would look for it for seconds, each time.
	a.lookUp = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such name") }
	setLocal(t, a, func(x *agent.Account) { x.URL = "http://" + net.JoinHostPort(host, at.Port()) })
	ok(t, a.keep(func(c *Config) { c.Home = HomeServer }))
	return n, came
}

// The yes is to one device in one network. With http nothing but its ID there tells that
// device from another one that gets its name or its address.
func TestALocalModelIsOnOneDevice(t *testing.T) {
	for _, host := range []string{"tower", "tower.made-up.example", "100.64.0.9"} {
		for _, x := range []struct {
			name     string
			do, back func(*tower)
			off      bool // for good
		}{
			{"another device has that name or address", func(n *tower) { n.id = "another" }, func(n *tower) { n.id = "a-made-up-id" }, true},
			{"another network has such a device", func(n *tower) { n.network = "another" }, func(n *tower) { n.network = "a-made-up-network" }, true},
			{"another network, without such a device", func(n *tower) { n.network, n.hosts = "another", nil }, func(n *tower) { *n = *newTower(n.to) }, true},
			{"just before the connection it is another device", func(n *tower) { n.moves = func(n *tower) { n.id = "another" } }, func(n *tower) { n.id = "a-made-up-id" }, true},
			{"the network is off", func(n *tower) { n.off = true }, func(n *tower) { n.off = false }, false},
			{"the device is not there", func(n *tower) { n.hosts = nil }, func(n *tower) { *n = *newTower(n.to) }, false},
			{"the network does not say which device it is", func(n *tower) { n.id = "" }, func(n *tower) { n.id = "a-made-up-id" }, false},
			{"nor which network", func(n *tower) { n.network = "" }, func(n *tower) { n.network = "a-made-up-network" }, false},
		} {
			if host != "tower" && !strings.HasPrefix(x.name, "another device") {
				continue
			}
			t.Run(host+"/"+x.name, func(t *testing.T) {
				a, home := newApp(t)
				n, came := onTower(t, a, home, host)
				mustTick(t, a, local, true)
				way, on, err := a.privateWay("o", local)
				if err != nil || on != host {
					t.Fatalf("it is on %q: %v", on, err)
				}
				ok(t, over(t, way, way.To.String()))
				x.do(n)
				if err := over(t, way, way.To.String()); err == nil || came.Load() != 1 {
					t.Errorf("a way from before goes there: %v, %d came", err, came.Load())
				}
				if err := a.mayPrivately("o", local); err == nil || errors.Is(err, errPrivateOff) != x.off {
					t.Errorf("a start: %v", err)
				}
				if s := shownOf(t, a, local); s.On == x.off || x.off && s.Why != newDevice || !x.off && s.Problem == "" {
					t.Errorf("the window shows %+v", s)
				}
				x.back(n)
				if err := asPrivate(t, a, local); (err == nil) == x.off || x.off && !errors.Is(err, errPrivateOff) {
					t.Errorf("as it was again: %v", err)
				}
				if err := openAnew(t, a, nil).mayPrivately("o", local); errors.Is(err, errPrivateOff) != x.off {
					t.Errorf("after a restart: %v", err)
				}
			})
		}
	}
}

func TestADeviceThatNobodyKnows(t *testing.T) {
	a, home := newApp(t)
	n, came := onTower(t, a, home, "tower")
	// The person said yes to the device that they saw.
	seen := lookFirst(t, a, local)
	if seen.On != "tower" || seen.Problem != "" {
		t.Fatalf("it shows %+v", seen)
	}
	for _, change := range []func(){func() { n.id = "another" }, func() { *n = *newTower(n.to); n.network = "another" }} {
		change()
		if code, text := press(a, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": true, "mine": true, "seen": seen.Seen}); code != http.StatusBadRequest || !strings.Contains(text, errPrivateAnew.Error()) {
			t.Errorf("a yes to another device than they saw: %d %s", code, text)
		}
	}
	for _, change := range []func(){func() { n.id = "" }, func() { *n = *newTower(n.to); n.network = "" }} {
		change()
		if x := lookFirst(t, a, local); x.On != "tower" || x.Problem != errPrivateWhich.Error() {
			t.Errorf("without an ID it shows %+v", x)
		}
		if code, text := switchOn(t, a, local, true); code != http.StatusBadRequest || !strings.Contains(text, errPrivateWhich.Error()) || a.mayPrivately("o", local) == nil {
			t.Errorf("without an ID: %d %s", code, text)
		}
	}
	*n = *newTower(n.to)
	mustTick(t, a, local, true)

	// Nobody but this computer needs that ID.
	list, err := json.Marshal(a.accounts())
	ok(t, err)
	_, status := press(a, http.MethodGet, "/app/status", nil)
	_, look := press(a, http.MethodGet, "/app/accounts/o/private?model="+url.QueryEscape(local), nil)
	for what, text := range map[string]string{"the server": string(list), "the window": status, "the question": look} {
		if strings.Contains(text, n.id) || strings.Contains(text, n.network) {
			t.Errorf("%s gets the ID: %s", what, text)
		}
	}

	// One that is kept without an ID, by a build from before that, is off.
	for _, field := range []string{"device", "network"} {
		b := openAnew(t, a, func(c map[string]any) { delete(c["privates"].([]any)[0].(map[string]any), field) })
		if err := asPrivate(t, b, local); !errors.Is(err, errPrivateOff) || shownOf(t, b, local).On {
			t.Errorf("without its %s: %v", field, err)
		}
	}
	if came.Load() != 0 {
		t.Errorf("%d came", came.Load())
	}
}

// With https the certificate is what says who it is, so the ID is not kept and not asked for.
func TestACertificateNeedsNoDevice(t *testing.T) {
	a, home := newApp(t)
	n, _ := onTower(t, a, home, "tower")
	setLocal(t, a, func(x *agent.Account) { x.URL = "https" + strings.TrimPrefix(x.URL, "http") })
	n.id = ""
	mustTick(t, a, local, true)
	if p := a.Config().Privates[0]; p.Device != "" || p.Network != "" {
		t.Errorf("it keeps %+v", p)
	}
	n.id, n.network = "another", "another"
	if err := a.mayPrivately("o", local); err != nil {
		t.Error(err)
	}
	ok(t, openAnew(t, a, nil).mayPrivately("o", local))
}

// Only a person in the window of that computer switches one on.
func TestOnlyTheWindowSaysWhoWorksPrivately(t *testing.T) {
	c := newKeeper(t)
	a := c.app
	ok(t, a.keep(func(c *Config) {
		c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"})
	}))
	hasModels(a, local)
	c.begin("answer me")
	eventually(t, "it answers", func() bool { return c.count(wire.Done) == 1 })
	body := map[string]any{"model": local, "on": true, "seen": lookFirst(t, a, local).Seen}
	for who, client := range map[string]*http.Client{
		"a phone":                          c.phone,
		"a browser on that computer":       {Transport: peer{"pc", c.url}},
		"a browser on another computer":    {Transport: peer{"other-pc", c.url}},
		"the app itself, through a server": a.client(),
	} {
		for _, path := range []string{"/app/accounts/o/private", "/api/app/accounts/o/private", "/api/accounts/o/private"} {
			if code, _ := c.do(client, http.MethodPost, path, body, nil); code/100 != 4 {
				t.Errorf("%s at %s: %d", who, path, code)
			}
		}
	}
	for _, what := range []string{"private", "privates"} {
		for _, here := range []bool{false, true} {
			if a.Change("someone", here, false, wire.Change{Folder: filepath.Join(c.dir, "work"), Account: "o", What: what, To: wire.Yes}) == nil {
				t.Error("it is a right that can be changed")
			}
		}
		if text, ok := a.propose(c.id, a.works.get(c.id), json.RawMessage(`{"reason":"x","changes":[{"account":"Home","what":"`+what+`","to":"yes"}]}`)); ok {
			t.Error("a session can propose it: " + text)
		}
	}
	// A session has the mouse, for the desktop or for a browser, and could press it.
	a.desks.on.Add(1)
	if code, text := press(a, http.MethodPost, "/app/accounts/o/private", body); code != http.StatusForbidden {
		t.Errorf("while a session uses the desktop: %d %s", code, text)
	}
	a.desks.on.Add(-1)
	if n := len(a.Config().Privates); n != 0 {
		t.Fatalf("%d are on", n)
	}
	mustTick(t, a, local, false)
	if text := fmt.Sprint(a.showSetup(a.works.get(c.id))); strings.Contains(text, "\"private") {
		t.Error("a session sees it in the setup: " + text)
	}
	eventually(t, "a phone sees it", func() bool {
		var s struct{ Computers []wire.Computer }
		page, err := c.phone.Get("http://workmate/api/live")
		if err != nil {
			return false
		}
		defer page.Body.Close()
		lines := bufio.NewScanner(page.Body)
		lines.Buffer(nil, 4<<20)
		for lines.Scan() && lines.Text() != "event: state" {
		}
		lines.Scan()
		json.Unmarshal(bytes.TrimPrefix(lines.Bytes(), []byte("data: ")), &s)
		for _, x := range s.Computers {
			for _, y := range x.Accounts {
				if y.ID == "o" {
					return slices.Equal(y.Private, []wire.Privately{{Model: local}})
				}
			}
		}
		return false
	})
}

// What cannot be read is off, and never keeps the app from starting.
func TestADamagedTick(t *testing.T) {
	a, home := newApp(t)
	withLocal(t, a, home)
	mustTick(t, a, local, false)
	mustTick(t, a, "example-12b-q8", false)
	good := func(c map[string]any) (list []any, one map[string]any) {
		list = c["privates"].([]any)
		return list, list[0].(map[string]any)
	}
	for name, change := range map[string]func(map[string]any){
		"an older version dropped it":  func(c map[string]any) { delete(c, "privates") },
		"nothing":                      func(c map[string]any) { c["privates"] = nil },
		"a word":                       func(c map[string]any) { c["privates"] = "all" },
		"yes":                          func(c map[string]any) { c["privates"] = true },
		"one and no list":              func(c map[string]any) { _, one := good(c); c["privates"] = one },
		"no address":                   func(c map[string]any) { _, one := good(c); delete(one, "url") },
		"another address":              func(c map[string]any) { _, one := good(c); one["url"] = "http://192.0.2.7" },
		"on is a word":                 func(c map[string]any) { _, one := good(c); one["on"] = "true" },
		"on is not there":              func(c map[string]any) { _, one := good(c); delete(one, "on") },
		"on, and why it is off":        func(c map[string]any) { _, one := good(c); one["why"] = "something new" },
		"no file that starts it":       func(c map[string]any) { _, one := good(c); delete(one, "start") },
		"no fingerprint":               func(c map[string]any) { _, one := good(c); delete(one, "sum") },
		"an account that is not there": func(c map[string]any) { _, one := good(c); one["account"] = "x" },
		"twice": func(c map[string]any) {
			list, one := good(c)
			c["privates"] = append(list, one)
		},
	} {
		was, err := os.ReadFile(filepath.Join(a.opt.Dir, "config.json"))
		ok(t, err)
		next := openAnew(t, a, change)
		if err := next.mayPrivately("o", local); !errors.Is(err, errPrivateOff) {
			t.Errorf("%s: %v", name, err)
		}
		if shownOf(t, next, local).On {
			t.Errorf("%s: the window shows it as on", name)
		}
		ok(t, os.WriteFile(filepath.Join(a.opt.Dir, "config.json"), was, 0o600))
	}
	if next := openAnew(t, a, nil); next.mayPrivately("o", local) != nil || next.mayPrivately("o", "example-12b-q8") != nil {
		t.Error("whole, it is off too")
	}
}

func TestTwoTicksAtOnce(t *testing.T) {
	a, home := newApp(t)
	withLocal(t, a, home)
	x, err := a.accountOf("o")
	ok(t, err)
	names := []string{}
	for i := range 12 {
		names = append(names, fmt.Sprintf("example-%d", i))
	}
	hasModels(a, names...)
	var all sync.WaitGroup
	for _, m := range names {
		seen := lookFirst(t, a, m).Seen
		all.Go(func() {
			if err := a.SetPrivate(t.Context(), "o", m, true, false, seen); err != nil {
				t.Error(m, err)
			}
		})
	}
	all.Wait()
	for _, m := range names {
		if err := a.mayPrivately("o", m); err != nil {
			t.Errorf("%s was lost: %v", m, err)
		}
	}
	// The address changes at the same moment: either the tick is refused, or it is off.
	for i := range 50 {
		setLocal(t, a, func(y *agent.Account) { y.URL = x.URL })
		seen := lookFirst(t, a, names[0]).Seen
		all.Go(func() { a.SetPrivate(t.Context(), "o", names[0], true, false, seen) })
		all.Go(func() { setLocal(t, a, func(y *agent.Account) { y.URL = "http://127.0.0.1:2" }) })
		all.Wait()
		if err := a.mayPrivately("o", names[0]); !errors.Is(err, errPrivateOff) {
			t.Fatalf("round %d: on for an address that nobody saw: %v", i, err)
		}
	}
}
