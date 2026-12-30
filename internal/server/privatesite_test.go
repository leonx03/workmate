package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// withSites has a private thread that rests, on a computer whose app knows sites.
func withSites(t *testing.T) (k *askNet, id string) {
	t.Helper()
	k = newAskNet(t)
	id = k.rests()
	k.hello.Sites = true
	k.links()
	if o := k.order(wire.PrivateOnly); len(o.Sites) != 0 {
		t.Fatalf("a new server knows %q", o.Sites)
	}
	return k, id
}

type siteSaid struct {
	code int
	text string
}

func (k *askNet) opens(where, thread, site string, answer bool) chan siteSaid {
	said := make(chan siteSaid, 1)
	go func() {
		q := map[string]any{"do": "open", "thread": thread, "site": map[string]any{"site": site, "answer": answer}}
		var x siteSaid
		if where == "phone" {
			x.code, x.text = k.text("phone", "POST", "/api/privates", q)
		} else {
			x.code, x.text = k.tells(where, map[string]string{"pc": "key", "other": "key2"}[where], "word", q)
		}
		said <- x
	}()
	return said
}

func (k *askNet) sited(q wire.PrivateSited, want int) {
	k.t.Helper()
	if code, text := k.tells("pc", "key", "site", q); code != want {
		k.t.Errorf("%+v: %d %s", q, code, text)
	}
}

func (k *askNet) sites(where string) (list []shownSite, on []string) {
	k.t.Helper()
	var x struct {
		Sites []shownSite
		Opens []string
	}
	_, text := k.text("phone", "GET", "/api/privates", nil)
	if where != "phone" {
		_, text = k.tells(where, map[string]string{"pc": "key", "other": "key2"}[where], "look", map[string]any{})
	}
	if json.Unmarshal([]byte(text), &x) != nil || x.Sites == nil {
		k.t.Fatal(text)
	}
	return x.Sites, x.Opens
}

// isOpen opens one all the way, and gives the ID of the yes.
func (k *askNet) isOpen(where, thread, site string, answer bool) string {
	k.t.Helper()
	said := k.opens(where, thread, site, answer)
	o := k.order(wire.PrivateOpen)
	if o.Thread != thread || o.Site == nil || o.Site.ID == "" || o.Site.Site != site || o.Site.Answer != answer || o.Account != "o" || o.Model != "zebramodel" {
		k.t.Fatalf("the app hears %+v %+v", o, o.Site)
	}
	k.sited(wire.PrivateSited{ID: o.Site.ID, Thread: thread}, http.StatusNoContent)
	if x := <-said; x.code != 200 {
		k.t.Fatalf("%d %s", x.code, x.text)
	}
	return o.Site.ID
}

func TestWhoOpensASite(t *testing.T) {
	k, id := withSites(t)
	refused := func(what, where, thread, site string, code int, why string) {
		t.Helper()
		select {
		case x := <-k.opens(where, thread, site, false):
			if x.code != code || !strings.Contains(x.text, why) {
				t.Errorf("%s: %d %s", what, x.code, x.text)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: it goes to the app", what)
		}
	}
	for _, c := range []struct{ peer, key string }{{"browser", ""}, {"pc", "key"}, {"other", "key2"}} {
		if code := k.do(c.peer, c.key, "POST", "/api/privates", map[string]any{"do": "open", "thread": id, "site": map[string]any{"site": "zebra.example"}}); code != http.StatusForbidden {
			t.Errorf("%s: %d", c.peer, code)
		}
	}
	refused("the window of another computer", "other", id, "zebra.example", http.StatusNotFound, errNoPrivate.Error())
	refused("one that is not there", "phone", store.NewID(), "zebra.example", http.StatusNotFound, errNoPrivate.Error())
	for _, name := range []string{"", "Zebra.example", "*.example", "zebra", "zebra.example/x", "zebra.example:443", "127.0.0.1", "x.localhost"} {
		refused(name, "phone", id, name, http.StatusBadRequest, errSiteName.Error())
	}
	for _, q := range []map[string]any{{"do": "open", "thread": id}, {"do": "open", "thread": id, "site": map[string]any{"id": "x", "site": "zebra.example"}}, {"do": "open", "thread": id, "site": map[string]any{"site": "zebra.example", "until": 9}}} {
		if code, _ := k.text("phone", "POST", "/api/privates", q); code != http.StatusBadRequest {
			t.Errorf("%v: %d", q, code)
		}
	}
	// No thread has a word for it, and no session or folder either.
	for _, do := range []string{"open", "site", "shut", wire.PrivateOpen, wire.PrivateOnly} {
		if _, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: do, Text: id}); no == "" {
			t.Errorf("a thread that leads can %s", do)
		}
	}
	refused("an ordinary session", "phone", k.boss, "zebra.example", http.StatusNotFound, errNoPrivate.Error())
	x, err := k.srv.NewPrivate(store.PrivateAbout{Computer: k.pc, Account: "o", Model: "zebramodel", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	refused("one that chooses a key", "phone", x.ID.String(), "zebra.example", http.StatusNotFound, errNoPrivate.Error())

	early := k.says(map[string]any{"do": "start", "once": store.NewID(), "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x", "word": wire.WordPrivate}, 200)[0]
	refused("not begun", "phone", early, "zebra.example", http.StatusConflict, errPrivateSoon.Error())
	k.says(map[string]any{"do": "delete", "thread": early}, 200)
	refused("over", "phone", early, "zebra.example", http.StatusGone, errPrivateGone.Error())
	if _, on := k.sites("phone"); !slices.Equal(on, []string{k.pc}) {
		t.Errorf("the page hears that it can on %q", on)
	}
	k.srv.desks.mu.Lock()
	k.srv.desks.all["s"] = &desktop{Desktop: wire.Desktop{State: wire.DeskLive}, by: k.srv.linkOf(k.pc)}
	k.srv.desks.mu.Unlock()
	refused("while a session has the desktop", "pc", id, "zebra.example", http.StatusForbidden, errPrivateSeen.Error())
	k.hello.Sites = false
	k.links()
	refused("an older app", "phone", id, "zebra.example", http.StatusConflict, errPrivateApp.Error())
	if list, on := k.sites("phone"); len(on)+len(list) != 0 {
		t.Errorf("with an older app the page hears of %q and %v", on, list)
	}
}

// From the yes to the end, and what of it is kept.
func TestASiteOfAPrivateThread(t *testing.T) {
	k, id := withSites(t)
	said := k.opens("phone", id, "zebra.example", false)
	o := k.order(wire.PrivateOpen)
	if list, _ := k.sites("phone"); len(list) != 0 {
		t.Errorf("before the app said something it is open: %+v", list)
	}
	if x := <-k.opens("pc", id, "other.example", false); x.code != http.StatusConflict || !strings.Contains(x.text, errSiteBusy.Error()) {
		t.Errorf("a second one at the same time: %d %s", x.code, x.text)
	}
	if code, _ := k.tells("other", "key2", "site", wire.PrivateSited{ID: o.Site.ID, Thread: id}); code != http.StatusConflict {
		t.Errorf("another computer opens it: %d", code)
	}
	k.sited(wire.PrivateSited{ID: "x", Thread: id}, http.StatusConflict)
	k.sited(wire.PrivateSited{ID: o.Site.ID, Thread: id}, http.StatusNoContent)
	if x := <-said; x.code != 200 {
		t.Fatalf("%d %s", x.code, x.text)
	}
	k.sited(wire.PrivateSited{ID: o.Site.ID, Thread: id}, http.StatusConflict) // it counts once
	hour := time.Now().Add(wire.SiteTime).UnixMilli()
	for where, want := range map[string]int{"phone": 1, "pc": 1, "other": 0} {
		list, _ := k.sites(where)
		if len(list) != want || want == 1 && (list[0].Thread != id || list[0].Site != "zebra.example" || list[0].Answer || list[0].Shuts || list[0].Until > hour || list[0].Until < hour-60_000) {
			t.Errorf("%s sees %+v", where, list)
		}
	}

	// A second one that the app does not open leaves the first, and one that it does takes its place.
	first := o.Site.ID
	said = k.opens("phone", id, "second.example", false)
	o = k.order(wire.PrivateOpen)
	k.sited(wire.PrivateSited{ID: o.Site.ID, Thread: id, Problem: "it leads home"}, http.StatusConflict)
	if x := <-said; x.code != http.StatusConflict || !strings.Contains(x.text, "it leads home") {
		t.Errorf("%d %s", x.code, x.text)
	}
	if list, _ := k.sites("phone"); len(list) != 1 || list[0].Site != "zebra.example" {
		t.Errorf("after one that was not opened: %+v", list)
	}
	second := k.isOpen("pc", id, "second.example", true)
	k.sited(wire.PrivateSited{ID: first, Shut: true}, http.StatusNoContent) // of the one before
	if list, _ := k.sites("phone"); len(list) != 1 || list[0].Site != "second.example" || !list[0].Answer {
		t.Errorf("after the second: %+v", list)
	}

	// Close now: until the app says so, nobody knows.
	k.says(map[string]any{"do": "shut", "thread": id}, 200)
	if o := k.order(wire.PrivateShut); o.Site == nil || o.Site.ID != second || o.Thread != id {
		t.Errorf("the app hears %+v", o)
	}
	if list, _ := k.sites("phone"); len(list) != 1 || !list[0].Shuts {
		t.Errorf("before the app said something: %+v", list)
	}
	if code, _ := k.tells("other", "key2", "site", wire.PrivateSited{ID: second, Shut: true}); code != http.StatusNoContent {
		t.Errorf("another computer: %d", code)
	}
	if list, _ := k.sites("phone"); len(list) != 1 {
		t.Error("another computer says that it is shut")
	}
	k.sited(wire.PrivateSited{ID: second, Shut: true}, http.StatusNoContent)
	if list, _ := k.sites("phone"); len(list) != 0 {
		t.Errorf("after the end: %+v", list)
	}

	// What stays is in the thread alone.
	x, text := k.reads(id, "")
	var steps []string
	for _, ev := range x.Steps {
		if ev.Kind == wire.PrivateSiteStep {
			steps = append(steps, ev.Text+" by "+ev.By)
		}
	}
	if !slices.Equal(steps, []string{"zebra.example by phone", "second.example by pc"}) {
		t.Errorf("the thread says %q: %s", steps, text)
	}
	if strings.Contains(k.log.String(), "zebra") {
		t.Error("the name is in the log")
	}
	filepath.WalkDir(k.srv.opt.Dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "zebra.example") || strings.Contains(string(b), "second.example") {
				t.Errorf("the name is in %s", path)
			}
		}
		return nil
	})
	b, _ := json.Marshal(wire.PrivateSteps{Thread: id})
	for _, kind := range ofPrivate {
		if kind == wire.PrivateSiteStep {
			t.Errorf("an app can say so itself: %s", b)
		}
	}
}

// After each new connection the app hears what may be open, and that is nothing of what is in doubt.
func TestSitesAfterANewConnection(t *testing.T) {
	k, id := withSites(t)
	yes := k.isOpen("phone", id, "zebra.example", false)
	k.links()
	if o := k.order(wire.PrivateOnly); !slices.Equal(o.Sites, []string{yes}) {
		t.Errorf("the app hears %q", o.Sites)
	}
	k.cut()
	k.until("the computer is off", func() bool { return k.srv.linkOf(k.pc) == nil })
	k.says(map[string]any{"do": "shut", "thread": id}, 200)
	if list, _ := k.sites("phone"); len(list) != 1 || !list[0].Shuts {
		t.Errorf("without a connection: %+v", list)
	}
	k.links()
	if o := k.order(wire.PrivateShut); o.Site == nil || o.Site.ID != yes {
		t.Errorf("the app hears %+v", o)
	}
	if o := k.order(wire.PrivateOnly); len(o.Sites) != 0 {
		t.Errorf("the app hears %q", o.Sites)
	}
	k.sited(wire.PrivateSited{ID: yes, Shut: true}, http.StatusNoContent)

	// Stop counts too, and so does a thread that a person deletes.
	yes = k.isOpen("phone", id, "zebra.example", false)
	k.says(map[string]any{"do": "stop", "thread": id}, 200)
	if o := k.order(wire.PrivateShut); o.Site.ID != yes {
		t.Errorf("after Stop the app hears %+v", o)
	}
	k.order(wire.PrivateStop)
	k.sited(wire.PrivateSited{ID: yes, Shut: true}, http.StatusNoContent)
	k.isOpen("phone", id, "zebra.example", false)
	k.says(map[string]any{"do": "delete", "thread": id}, 200)
	if list, _ := k.sites("phone"); len(list) != 0 {
		t.Errorf("after the end of the thread: %+v", list)
	}
	k.links()
	if o := k.order(wire.PrivateOnly); len(o.Sites) != 0 {
		t.Errorf("the app hears %q", o.Sites)
	}
}

// Its hour is over at the server too, whether the app says something or not.
func TestTheHourOfASiteAtTheServer(t *testing.T) {
	k, id := withSites(t)
	k.isOpen("phone", id, "zebra.example", false)
	k.srv.sites.mu.Lock()
	k.srv.sites.open[id].Until = time.Now().UnixMilli()
	k.srv.sites.mu.Unlock()
	if list, _ := k.sites("phone"); len(list) != 0 {
		t.Errorf("%+v", list)
	}
}

// Who may not do it any more once the app is ready opens nothing, and there is no line in the thread.
func TestARightThatGoesWhileASiteOpens(t *testing.T) {
	was := siteWaits
	siteWaits = 2 * time.Second
	t.Cleanup(func() { siteWaits = was })
	k, id := withSites(t)
	during := func(what, where string, answers bool, does func(), code int, why string) {
		t.Helper()
		said := k.opens(where, id, "zebra.example", false)
		o := k.order(wire.PrivateOpen)
		if does(); answers {
			k.sited(wire.PrivateSited{ID: o.Site.ID, Thread: id}, http.StatusConflict)
		}
		if x := <-said; x.code != code || !strings.Contains(x.text, why) {
			t.Errorf("%s: %d %s", what, x.code, x.text)
		}
		if !answers {
			k.tells("pc", "key", "site", wire.PrivateSited{ID: o.Site.ID, Thread: id}) // too late
		}
		k.srv.sites.mu.Lock()
		defer k.srv.sites.mu.Unlock()
		if len(k.srv.sites.open)+len(k.srv.sites.asks) != 0 {
			t.Errorf("%s: it is open", what)
		}
	}
	removes := func(name string) func() {
		return func() {
			for _, d := range k.srv.Devices() {
				if d.Name == name || d.ID == name {
					if err := k.srv.Remove(d.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	desk := func(on bool) {
		k.srv.desks.mu.Lock()
		defer k.srv.desks.mu.Unlock()
		if delete(k.srv.desks.all, "s"); on {
			k.srv.desks.all["s"] = &desktop{Desktop: wire.Desktop{State: wire.DeskLive}, by: k.srv.linkOf(k.pc)}
		}
	}
	during("the app does not answer", "phone", false, func() {}, http.StatusGatewayTimeout, errSiteLost.Error())
	during("the line is gone", "phone", false, func() { k.links() }, http.StatusGatewayTimeout, errSiteLost.Error())
	k.order(wire.PrivateOnly)
	siteWaits = time.Minute // what comes next is not by that
	during("the app does not know what became of its question", "phone", false, func() {
		k.srv.sites.mu.Lock()
		ask := k.srv.sites.asks[id].ID
		k.srv.sites.mu.Unlock()
		k.sited(wire.PrivateSited{ID: ask, Shut: true}, http.StatusNoContent)
	}, http.StatusGatewayTimeout, errSiteLost.Error())
	during("a session takes the desktop", "pc", true, func() { desk(true) }, http.StatusForbidden, errSiteWho.Error())
	desk(false)
	during("a person shuts it", "phone", true, func() { k.says(map[string]any{"do": "shut", "thread": id}, 200) }, http.StatusConflict, "shut again")
	if x, _ := k.reads(id, ""); slices.ContainsFunc(x.Steps, func(ev store.PrivateStep) bool { return ev.Kind == wire.PrivateSiteStep }) {
		t.Error("the thread says that it was open")
	}
	during("the phone goes", "phone", true, removes("phone"), http.StatusForbidden, errSiteWho.Error())
	during("it is cleared up", "pc", true, func() {
		x, _ := store.ReadPrivateID(id)
		if err := k.srv.EndPrivate(x); err != nil {
			t.Fatal(err)
		}
	}, http.StatusGone, errPrivateGone.Error())
}
