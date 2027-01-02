package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// siteTest has a private thread that rests, and made-up sites that are all one server on 127.0.0.1.
type siteTest struct {
	*outTest
	leads map[string]string // where a name leads, if not to an address on the internet
	yes   atomic.Value      // the ID of the last one
}

func readyForSites(t *testing.T) *siteTest {
	s := &siteTest{outTest: readyToTake(t), leads: map[string]string{"home.example": "192.168.1.9", "same.example": "203.0.113.5"}}
	s.yes.Store("")
	s.set(func() {
		s.orders = func(o wire.PrivateOrder) {
			if o.Do == wire.PrivateOpen {
				s.yes.Store(o.Site.ID)
			}
			s.orderPrivate(o)
		}
	})
	at := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "begin")
		w.(http.Flusher).Flush()
		if r.URL.Path == "/long" {
			<-r.Context().Done()
		}
	}))
	at.Config.ErrorLog = log.New(io.Discard, "", 0)
	at.StartTLS()
	t.Cleanup(at.Close)
	server, _, _ := strings.Cut(s.Config().host(), ":")
	s.leads[server] = "203.0.113.5"
	s.App.opt.Sites = box.Net{
		Look: func(_ context.Context, host string) ([]netip.Addr, error) {
			if to := s.leads[host]; to != "" {
				return []netip.Addr{netip.MustParseAddr(to)}, nil
			} else if strings.HasSuffix(host, ".example") {
				return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
			}
			return nil, &net.DNSError{IsNotFound: true}
		},
		Dial: func(ctx context.Context, _ netip.Addr) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", at.Listener.Addr().String())
		}}
	return s
}

// shown is what the page gets.
func (s *siteTest) shown() (list []struct{ Site string }) {
	s.t.Helper()
	x := struct{ Sites *[]struct{ Site string } }{&list}
	if code, text := press(s.App, http.MethodGet, "/app/privates", nil); code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		s.t.Fatalf("%d %s", code, text)
	}
	return list
}

func (s *siteTest) shownID() string { return s.yes.Load().(string) }

// press is a person in the window here.
func (s *siteTest) press(do, site string, answer bool) (int, string) {
	s.t.Helper()
	q := map[string]any{"do": do, "thread": s.id.String()}
	if do == "open" {
		q["site"] = map[string]any{"site": site, "answer": answer}
	}
	return press(s.App, http.MethodPost, "/app/privates", q)
}

func (s *siteTest) opens(site string, answer bool) {
	s.t.Helper()
	if code, text := s.press("open", site, answer); code != 200 {
		s.t.Fatalf("%s: %d %s", site, code, text)
	}
}

// reaches is a command in the sandbox of a thread that begins to read a long page. It gives the
// connection, or nil if there is none.
func (s *siteTest) reaches(x *PrivateThread, site string) (rest *bufio.Reader, end func()) {
	s.t.Helper()
	g := httptest.NewServer(x.gate())
	p, _ := url.Parse(g.URL)
	via := &http.Transport{Proxy: http.ProxyURL(p), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	resp, err := (&http.Client{Transport: via}).Get("https://" + site + "/long")
	if err != nil {
		g.Close()
		return nil, func() {}
	}
	return bufio.NewReader(resp.Body), func() { resp.Body.Close(); via.CloseIdleConnections(); g.CloseClientConnections(); g.Close() }
}

func (s *siteTest) thread() *PrivateThread {
	s.t.Helper()
	x := s.threads.get(s.id.String())
	if x == nil {
		s.t.Fatal("the thread is not open")
	}
	return x
}

func (s *siteTest) isOpen(what, site string, want bool) {
	s.t.Helper()
	rest, end := s.reaches(s.thread(), site)
	defer end()
	if (rest != nil) != want {
		s.t.Errorf("%s: %s is open: %v", what, site, !want)
	}
}

// noModel is a person who switches its model off for private work.
func (s *siteTest) noModel() {
	if code, text := press(s.App, http.MethodPost, "/app/accounts/o/private", map[string]any{"model": local, "on": false}); code != http.StatusNoContent {
		s.t.Errorf("%d %s", code, text)
	}
}

// ends wants a connection that is under way to end by what this does, and nothing to be open after it.
func (s *siteTest) ends(what string, does func()) {
	s.t.Helper()
	x := s.thread()
	rest, end := s.reaches(x, "shop.example")
	defer end()
	if rest == nil {
		s.t.Fatalf("%s: it was not open", what)
	}
	rest.Discard(len("begin"))
	does()
	over := make(chan error, 1)
	go func() { _, err := rest.ReadByte(); over <- err }()
	select {
	case err := <-over:
		if err == nil {
			s.t.Errorf("%s: more comes", what)
		}
	case <-time.After(5 * time.Second):
		s.t.Errorf("%s: the connection goes on", what)
	}
	if rest, end := s.reaches(x, "shop.example"); rest != nil {
		s.t.Errorf("%s: it is open after it", what)
		end()
	}
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock()
	if len(s.sites.all) != 0 {
		s.t.Errorf("%s: %d are left", what, len(s.sites.all))
	}
}

// One site, for one thread, and no yes counts for anything else.
func TestOneSiteForOneThread(t *testing.T) {
	s := readyForSites(t)
	other := s.starts()
	s.isOpen("before a yes", "shop.example", false)
	s.opens("shop.example", false)
	s.isOpen("after the yes", "shop.example", true)
	for _, site := range []string{"other.example", "www.shop.example", "example", "shop.example.example"} {
		s.isOpen("after the yes", site, false)
	}
	if rest, end := s.reaches(other, "shop.example"); rest != nil {
		t.Error("another thread reaches it")
		end()
	}
	a := s.App
	if kept, now := a.works.get(s.id.String()), len(a.boxes.hosts); len(kept.Hosts)+len(kept.Allow)+now > 0 {
		t.Errorf("it is with the yeses of ordinary sessions: %+v, %d", kept, now)
	}
	if g := a.gate("s", agent.Account{}); g.Site != nil || g.Private != nil {
		t.Error("the gate of an ordinary session has a site of a private thread")
	}
	a.works.change("s", func(w *work) { w.Hosts = []string{"other.example"} })
	s.isOpen("with a yes for an ordinary session", "other.example", false)

	s.opens("other.example", false)
	s.isOpen("after a second yes", "other.example", true)
	s.isOpen("after a second yes", "shop.example", false)
	if code, _ := s.press("open", "home.example", false); code == 200 {
		t.Error("one in the network at home opens")
	}
	s.isOpen("after one that was refused", "other.example", true)

	says := []string{}
	for _, ev := range s.steps(s.id.String()) {
		if ev.Kind == wire.PrivateSiteStep {
			says = append(says, ev.Text+" by "+ev.By)
		}
	}
	if !slices.Equal(says, []string{"shop.example by " + s.Config().Name, "other.example by " + s.Config().Name}) {
		t.Errorf("the thread says %q", says)
	}
	for _, dir := range []string{s.opt.Dir, s.data} {
		for at, text := range allUnder(t, dir) {
			if strings.Contains(text, "shop.example") {
				t.Errorf("the name is in %s", at)
			}
		}
	}
	if strings.Contains(s.logs.String(), ".example") {
		t.Error("the name is in the log")
	}
}

func TestASiteThatIsRefused(t *testing.T) {
	s := readyForSites(t)
	asks := func(what string, id store.PrivateID, account, model, site string, want error) {
		t.Helper()
		x := &privateSite{id: "y", thread: id.String(), at: s.App.ends.now(), box: &box.Site{Name: site, Net: s.opt.Sites}}
		if _, err := s.maySite(id, x, account, model); err != want {
			t.Errorf("%s: %v", what, err)
		}
	}
	asks("a good one", s.id, "o", local, "shop.example", nil)
	server, _, _ := strings.Cut(s.Config().host(), ":")
	for site, want := range map[string]error{"": errSiteName, "Shop.example": errSiteName, "127.0.0.1": errSiteName, "x.localhost": errSiteName, server: errSiteName, "home.example": box.ErrNear, "same.example": box.ErrNear} {
		asks(site, s.id, "o", local, site, want)
	}
	asks("one that is not of this app", newID(t), "o", local, "shop.example", errSiteGone)
	asks("another model", s.id, "o", "x", "shop.example", errSiteMoved)
	s.thread().host.Bare = true
	asks("one that chooses a key", s.id, "o", local, "shop.example", errSiteGone)
	if g := s.thread().gate(); g.Site != nil {
		t.Error("the gate of one that chooses a key can have a site")
	}
	s.thread().host.Bare = false
	s.App.guard(1)
	asks("while a session has the desktop", s.id, "o", local, "shop.example", errSiteDesk)
	s.App.guard(-1)
	s.noModel()
	x := &privateSite{thread: s.id.String(), box: &box.Site{Name: "shop.example", Net: s.opt.Sites}}
	if _, err := s.maySite(s.id, x, "o", local); err == nil {
		t.Error("a model that may not work privately")
	}
}

// Each end, with a connection under way.
func TestWhenASiteIsShut(t *testing.T) {
	s := readyForSites(t)
	for _, x := range []struct {
		what string
		does func()
	}{
		{"Close now", func() {
			if code, text := s.press("shut", "", false); code != 200 {
				t.Errorf("%d %s", code, text)
			}
		}},
		{"Stop", func() { s.says(map[string]any{"do": "stop", "thread": s.id.String()}) }},
		{"after an hour", func() { s.now.Add(int64(time.Hour)) }},
		{"the clock went back", func() { s.now.Add(-int64(2 * time.Minute)) }},
		{"a session takes the desktop", func() { s.App.guard(1); s.App.guard(-1) }},
		{"another server", func() { s.privateLine(true, "x", true); s.privateLine(true, s.pc, true) }},
		{"an older server", func() { s.privateLine(true, s.pc, false); s.privateLine(true, s.pc, true) }},
		{"a server that does not know this computer", func() { s.notKnownAt("x") }},
		{"a server that began anew", func() { s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOnly}) }},
		{"the app stops", func() { s.shutAllSites() }},
	} {
		s.opens("shop.example", false)
		s.ends(x.what, x.does)
		s.until("the server knows of it", func() bool { return len(s.shown()) == 0 })
	}
	s.opens("shop.example", false)
	s.now.Add(int64(time.Hour - time.Minute))
	s.isOpen("just before the hour is over", "shop.example", true)
	s.ends("the thread is deleted", func() { s.deletes(); s.clearPrivates(t.Context()) })

	s = readyForSites(t)
	s.opens("shop.example", false)
	s.ends("its model may not work privately any more", s.noModel)

	s = readyForSites(t)
	s.opens("shop.example", false)
	s.thread().Close() // it goes on with the next message
	s.noModel()
	s.until("that ends the site of a thread that is not open too", func() bool {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		return len(s.sites.all) == 0
	})
}

// The time holds over sleep: then the clock on the wall went on and the other one stood still.
func TestTheHourOfASite(t *testing.T) {
	for _, x := range []struct {
		what        string
		awake, wall time.Duration
		late        bool
	}{
		{"at once", 0, 0, false},
		{"within the hour", 59 * time.Minute, 59 * time.Minute, false},
		{"an hour", time.Hour, time.Hour, true},
		{"an hour of sleep", time.Second, time.Hour, true},
		{"an hour while the wall was turned back", time.Hour, time.Minute, true},
		{"the wall says a little less", time.Second, -30 * time.Second, false},
		{"the wall went back", time.Second, -2 * time.Minute, true},
	} {
		if siteLate(x.awake, x.wall) != x.late {
			t.Errorf("%s: %v", x.what, !x.late)
		}
	}
}

// Until the answer is finished: for one at rest that is the next one, and it is shut until then.
func TestASiteForOneAnswer(t *testing.T) {
	s := readyForSites(t)
	s.opens("shop.example", true)
	s.isOpen("at rest", "shop.example", false)
	if list := s.shown(); len(list) != 1 {
		t.Errorf("the page sees %+v", list)
	}
	ok(t, s.thread().Say(t.Context(), "think"))
	s.isOpen("while it answers", "shop.example", true)
	s.ends("the answer ends", func() { s.thread().heard("", wire.Event{Kind: wire.Done}) })
	s.until("the server knows", func() bool { return len(s.shown()) == 0 })

	s.App.siteTurn(s.id.String(), true)
	s.opens("shop.example", true)
	s.isOpen("during an answer", "shop.example", true)
	s.ends("the agent goes away", func() { s.thread().heard("", wire.Event{Kind: wire.Stopped}) })
	s.opens("shop.example", true)
	s.now.Add(int64(time.Hour))
	s.App.siteTurn(s.id.String(), true)
	s.isOpen("an answer after the hour", "shop.example", false)
}

// agree wants the page and the app to have the same site open, or none, and to say the same of when:
// one for an answer is open while the thread is at work for the page, and only then.
func (s *siteTest) agree(what, site string) {
	s.t.Helper()
	page := func() (sites []string, busy bool) {
		for _, x := range s.shown() {
			sites = append(sites, x.Site)
		}
		return sites, s.window().Threads[0].Busy
	}
	here := func() (sites []string, answer bool) {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		for _, x := range s.sites.all {
			sites, answer = append(sites, x.box.Name), x.answer
		}
		return sites, answer
	}
	want := []string{}
	if site != "" {
		want = append(want, site)
	}
	for late := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		shown, busy := page()
		has, answer := here()
		if slices.Equal(shown, want) && slices.Equal(has, want) {
			for _, x := range []string{"shop.example", "other.example"} {
				s.isOpen(what, x, x == site && (!answer || busy))
			}
			return
		} else if time.Now().After(late) {
			s.t.Errorf("%s: the page has %q and the app %q, not %q", what, shown, has, want)
			return
		}
	}
}

// Something ends a second site while that still opens, before or after the yes of the server. The one
// before it is then open for both, or for nobody.
func TestASiteThatGoesWhileItOpens(t *testing.T) {
	s := readyForSites(t)
	look, line := s.App.opt.Sites.Look, s.App.opt.Client.Transport
	var looks atomic.Bool
	var meanwhile atomic.Value // what happens once, at that moment
	meanwhile.Store(func() {})
	now := func() { meanwhile.Swap(func() {}).(func())() }
	s.App.opt.Sites.Look = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if host == "other.example" && looks.Load() {
			now()
		}
		return look(ctx, host)
	}
	s.App.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		opens := false
		if strings.HasSuffix(r.URL.Path, "/site") {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			opens = !strings.Contains(string(b), `"shut"`)
		}
		resp, err := line.RoundTrip(r)
		if opens && !looks.Load() {
			now() // the server said yes, and the app did not hear it yet
		}
		return resp, err
	})
	first := ""
	for _, x := range []struct {
		what  string
		does  func()
		stays bool // the first one, if the server was not asked yet
	}{
		{"the answer ends", func() { s.thread().heard("", wire.Event{Kind: wire.Done}) }, true},
		{"its agent goes away", func() { s.thread().heard("", wire.Event{Kind: wire.Stopped}) }, true},
		{"Stop", func() { s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateStop, Thread: s.id.String()}) }, false},
		{"a session takes the desktop", func() { s.App.guard(1); s.App.guard(-1) }, false},
		{"a new connection", func() { s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOnly, Sites: []string{first}}) }, true},
		{"a server that began anew", func() { s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOnly}) }, false},
	} {
		for _, before := range []bool{true, false} {
			what := x.what + map[bool]string{true: ", while the app looks", false: ", after the yes"}[before]
			s.opens("shop.example", false)
			first = s.shownID()
			s.App.siteTurn(s.id.String(), true)
			meanwhile.Store(x.does)
			looks.Store(before)
			if code, text := s.press("open", "other.example", true); (code == 200) == before {
				t.Errorf("%s: the person hears %d %s", what, code, text)
			}
			if before && x.stays {
				s.agree(what, "shop.example")
			} else {
				s.agree(what, "")
			}
			s.press("shut", "", false)
			s.agree(what+", and Close now", "")
			s.App.siteTurn(s.id.String(), false)
		}
	}

	// The yes for one comes so late that the next one is open already.
	looks.Store(false)
	waits := make(chan struct{})
	meanwhile.Store(func() { <-waits })
	s.opens("other.example", false)
	late := s.shownID()
	s.opens("shop.example", false)
	s.until("the next one is open", func() bool { return s.siteOf(s.id.String()) != nil })
	s.sites.mu.Lock()
	if s.sites.all[late] != nil {
		t.Error("the one of which the yes comes late still waits for it")
	}
	s.sites.mu.Unlock()
	close(waits)
	s.agree("after a yes that came late", "")
	// And one that the server refuses leaves the one before it.
	s.opens("shop.example", false)
	s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOpen, Thread: s.id.String(), Account: "o", Model: local, Site: &wire.PrivateSite{ID: "z", Site: "other.example"}})
	s.agree("after one that the server refuses", "shop.example")
}

// An answer is what the page sees as one, also if its message waited for the end of the one before, or if
// the agent began by itself. This is with the real host.
func TestASiteForAnAnswerThatWaited(t *testing.T) {
	s := readyForSites(t)
	file, err := os.ReadFile(filepath.Join(s.here, "agent"))
	ok(t, err)
	let := func(what string) { ok(t, os.WriteFile(string(file)+what, nil, 0o600)) }
	n := 0
	works := func(what string) { // it says something in one more answer
		t.Helper()
		n++
		s.until(what, func() bool {
			texts := 0
			for _, ev := range s.steps(s.id.String()) {
				if ev.Kind == wire.Text {
					texts++
				}
			}
			return texts == n
		})
	}
	say := func(text string) { // until the host has it
		t.Helper()
		was := s.thread().says.Load()
		s.says(map[string]any{"do": "say", "thread": s.id.String(), "text": text})
		s.until("the host has "+text, func() bool {
			x := s.thread()
			x.saying.Lock()
			defer x.saying.Unlock()
			return x.says.Load() > was
		})
	}

	say("one (works)")
	works("the first answer")
	say("two (works)")
	s.opens("shop.example", true)
	s.agree("in the first answer, while a message waits", "shop.example")
	let(".goes")
	works("the second answer")
	s.agree("in the second answer, after one for the first", "")
	s.opens("shop.example", true)
	s.agree("in the second answer", "shop.example")
	say("three (waits)") // it says nothing, so for the page no answer began
	let(".goes")
	s.agree("after the second answer", "")
	s.until("the page sees it at rest", func() bool { return !s.window().Threads[0].Busy })
	s.opens("shop.example", true)
	s.agree("before the next one says something", "shop.example")
	let(".goes")
	s.rests()
	say("four (works)")
	works("the next answer")
	if s.agree("in the next answer", "shop.example"); !s.window().Threads[0].Busy {
		t.Error("the page does not see that it works")
	}

	// Stop shuts it, and the message that waited begins after that.
	say("five (works)")
	s.says(map[string]any{"do": "stop", "thread": s.id.String()})
	s.agree("after Stop", "")
	let(".goes")
	works("the one that waited")
	s.opens("shop.example", true)
	s.agree("in the one that waited", "shop.example")
	let(".goes")
	s.rests()
	s.agree("after that one", "")

	say("six (works later)")
	s.rests()
	let(".wakes")
	works("it begins by itself")
	s.opens("shop.example", true)
	s.agree("in an answer that it began by itself", "shop.example")
	let(".goes")
	s.rests()
	s.agree("after that", "")

	// The signs are those of atWork at the server, and none counts once the thread is closed.
	x := s.thread()
	on := func() bool {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		return s.sites.turns[x.id]
	}
	for _, kind := range []string{wire.Text, wire.Tool, wire.Result} {
		if x.heard("", wire.Event{Kind: kind}); !on() {
			t.Errorf("%s does not count as at work", kind)
		}
		if x.heard("", wire.Event{Kind: wire.Done}); on() {
			t.Errorf("after the end of %s it counts as at work", kind)
		}
	}
	x.Close()
	if x.heard("", wire.Event{Kind: wire.Text}); on() {
		t.Error("what a closed thread still says counts as an answer")
	}
}

// Without a connection nobody can shut it from elsewhere, and the app counts on by itself.
func TestASiteWithoutAConnection(t *testing.T) {
	s := readyForSites(t)
	s.opens("shop.example", false)
	s.away.Store(true)
	s.privateLine(false, "", false)
	s.isOpen("without a connection", "shop.example", true)
	s.ends("the hour", func() { s.now.Add(int64(time.Hour)) })
	s.away.Store(false)
	s.privateLine(true, s.pc, true)
	s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOnly, Sites: []string{s.shownID()}})
	s.until("the server hears it after all", func() bool { return len(s.shown()) == 0 })

	// The server says yes and the app does not hear that. Then the one before is shut too, as the server
	// can have this one in its place.
	s.opens("other.example", false)
	s.set(func() { s.refuse = `site{"id"` })
	s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOpen, Thread: s.id.String(), Account: "o", Model: local, Site: &wire.PrivateSite{ID: "y", Site: "shop.example"}})
	s.until("all is shut", func() bool {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		return len(s.sites.all) == 0
	})
	s.isOpen("after a yes that did not come through", "shop.example", false)
	s.isOpen("after a yes that did not come through", "other.example", false)
	s.set(func() { s.refuse = "" })
	s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOpen, Thread: s.id.String(), Account: "o", Model: local, Site: &wire.PrivateSite{ID: "x", Site: "shop.example"}})
	s.until("the server refused one of which it does not know", func() bool {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		if x := s.sites.all["x"]; x != nil && x.open {
			t.Fatal("it opens all the same")
		}
		return len(s.sites.all) == 0
	})
}

// Nothing of it is written down, so after a new start it is shut, and the server hears that.
func TestASiteAfterANewStart(t *testing.T) {
	s := readyForSites(t)
	s.opens("shop.example", false)
	was := s.shownID()
	s.privateTest.again(false)
	s.takesOrders()
	if len(s.sites.all) != 0 || s.siteOf(s.id.String()) != nil {
		t.Error("it is open after a new start")
	}
	s.orderPrivate(wire.PrivateOrder{Do: wire.PrivateOnly, Sites: []string{was}})
	s.until("the server hears it", func() bool { return len(s.shown()) == 0 })
	s.says(map[string]any{"do": "say", "thread": s.id.String(), "text": "think"})
	s.until("it goes on", func() bool { return s.threads.has(s.id.String()) })
	s.isOpen("in the same thread", "shop.example", false)
}
