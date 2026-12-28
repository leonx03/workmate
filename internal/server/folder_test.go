package server

import (
	"bufio"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

func withFolder(cut *int64) wire.Hello {
	return wire.Hello{Folders: []string{"/home/me/Shop"}, Cut: cut, Live: []string{}, Addrs: []string{},
		Accounts: []wire.Account{{ID: "a", Name: "Claude", Kind: wire.Claude, Models: []wire.Model{{ID: "small", Real: "small-1"}}}, {ID: "b", Name: "Seat 2", Kind: wire.Claude}},
		Rights: []wire.Folder{{Path: "/home/me/Shop", Sandbox: true, Who: map[string]wire.Rule{"a": rights.Default, "b": {Use: wire.No}},
			Models: map[string]map[string]string{"a": {"small-1": wire.No}}}}}
}

func TestTheFolderSaysWhoMayWorkAndWhere(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	cmds, _ := n.connect("pc", "key", withFolder(&zero))
	start := func(folder, account, place string) int {
		return n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": folder, "account": account, "place": place, "text": "go"})
	}
	if got := start("/home/me/Shop", "b", wire.Sandbox); got != 400 {
		t.Errorf("an account that may not work here: %d", got)
	}
	if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/home/me/Shop", "account": "a", "model": "small", "place": wire.Sandbox, "text": "go"}); got != 400 {
		t.Errorf("a model that may not work here: %d", got)
	}
	if got := start("/home/me", "a", ""); got != 400 {
		t.Errorf("another folder: %d", got)
	}
	if got := start("/home/me/Shop", "a", wire.Sandbox); got != 200 {
		t.Fatalf("a good one: %d", got)
	}
	if c := command(t, cmds); c.Place != wire.Sandbox {
		t.Errorf("%+v", c)
	}
}

// A session gets the place that was named, else directly on the computer, and
// never the other one instead.
func TestANewSessionNeverGetsAnotherPlace(t *testing.T) {
	const box, direct = wire.Sandbox, wire.Direct
	const onlyBox, noBox = "this folder only allows work in the sandbox", "this folder does not allow the sandbox"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	who := map[string]wire.Rule{"a": rights.Default}
	both, boxed, open := wire.Folder{Sandbox: true, Direct: true}, wire.Folder{Sandbox: true}, wire.Folder{Direct: true}
	for _, x := range []struct {
		folder           *wire.Folder // none: an app from before the rules
		named, want, why string
	}{
		{&both, "", direct, ""}, {&both, direct, direct, ""}, {&both, box, box, ""},
		{&boxed, "", "", onlyBox}, {&boxed, direct, "", onlyBox}, {&boxed, box, box, ""},
		{&open, "", direct, ""}, {&open, direct, direct, ""}, {&open, box, "", noBox},
		{&both, "elsewhere", "", "this folder does not allow work there"},
		{nil, "", direct, ""}, {nil, direct, direct, ""}, {nil, box, "", noBox},
	} {
		l := &link{hello: wire.Hello{Folders: []string{"/w"}}}
		if x.folder != nil {
			x.folder.Path, x.folder.Who = "/w", who
			l.hello.Rights = []wire.Folder{*x.folder}
		}
		got, err := (&Server{store: st}).place(l, "/w", x.named)
		why := ""
		if err != nil {
			why = err.Error()
		}
		if got != x.want || why != x.why {
			t.Errorf("%+v, named %q: %q %q", x.folder, x.named, got, why)
		}
	}
}

func TestFromAPhoneRightsOnlyGetNarrower(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	zero := int64(0)
	h := withFolder(&zero)
	h.Addrs = []string{"addr-of-browser-on-pc"}
	cmds, _ := n.connect("pc", "key", h)
	set := func(peer, key, what, to string) int {
		return n.do(peer, key, "POST", "/api/folders", map[string]string{"computer": pc, "folder": "/home/me/Shop", "account": "a", "what": what, "to": to})
	}
	for _, c := range []struct {
		name, peer, key, what, to string
		want                      int
	}{
		{"wider", "phone", "", wire.Net, wire.Yes, 403}, {"work without a wall", "phone", "", wire.Direct, wire.Yes, 403},
		{"a folder without a place to work", "phone", "", wire.Sandbox, wire.No, 400},
		{"beside an agent", "browser-on-pc", "", wire.Net, wire.No, 403}, {"the app of another computer", "laptop", "key2", wire.Net, wire.No, 403},
		{"narrower", "phone", "", wire.Net, wire.No, 204},
	} {
		if got := set(c.peer, c.key, c.what, c.to); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	// A narrowing can come twice around connecting; the app passes over that.
	var had int64
	news := func(t *testing.T, r *bufio.Reader) (c wire.Command) {
		t.Helper()
		for c = command(t, r); c.Cut != nil && c.Cut.N <= had; c = command(t, r) {
		}
		return c
	}
	first := command(t, cmds)
	had = first.Cut.N
	if first.Type != wire.Narrow || first.Cut == nil || first.Cut.Folder != "shop" || first.Cut.Account != "Claude" || first.Cut.What != wire.Net || first.Cut.To != wire.No {
		t.Fatalf("%+v %+v", first, first.Cut)
	}

	// A computer that was off gets it later. One that is new does not.
	late, _ := n.connect("laptop", "key2", withFolder(&zero))
	if c := command(t, late); c.Type != wire.Narrow || *c.Cut != *first.Cut {
		t.Errorf("later: %+v", c)
	}
	n.join("new", "key3")
	fresh, _ := n.connect("new", "key3", withFolder(nil))
	if c := command(t, fresh); c.Type != wire.Narrow || c.Cut.Folder != "" || c.Cut.N != first.Cut.N {
		t.Errorf("a new computer: %+v %+v", c, c.Cut)
	}

	// What one computer narrows reaches the others, but not itself. An unlinked
	// folder is only that on its own computer.
	n.do("laptop", "key2", "POST", "/api/app/cuts", []wire.Cut{{Folder: "shop", Kind: wire.Claude, Account: "Claude", What: wire.Push, To: wire.No}})
	c := news(t, cmds)
	if c.Cut == nil || c.Cut.What != wire.Push {
		t.Errorf("%+v", c)
	}
	had = c.Cut.N
	set("phone", "", wire.Link, wire.No)
	if c := news(t, cmds); c.Cut == nil || c.Cut.What != wire.Link || c.Cut.Account != "" || c.Cut.Path != "/home/me/Shop" {
		t.Errorf("%+v", c.Cut)
	}
	again, err := openCuts(filepath.Join(n.srv.opt.Dir, "cuts.jsonl"))
	if err != nil || len(again.all) != 3 {
		t.Fatalf("on disk: %+v %v", again, err)
	}
	laptop := n.srv.cuts.all[1].From
	if list := again.after(laptop, &first.Cut.N); len(list) != 0 {
		t.Errorf("for the laptop: %+v", list)
	}
}

func TestMoreRightsAreOnlyApprovedAtTheComputer(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	n.connect("pc", "key", withFolder(&zero))
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop"}, "hi", "me")
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Ask, ID: "q", Here: true, Src: "r", N: 1}}})
	answer := func(ok bool) int {
		return n.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": ok})
	}
	if got := answer(true); got != 403 {
		t.Errorf("approved on a phone: %d", got)
	}
	if got := answer(false); got != 204 {
		t.Errorf("refused on a phone: %d", got)
	}
}

// A page has to know that a folder went, also while its computer is off and
// after the server started again. A session at work holds it.
func TestUnlinkingAFolder(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	shop := "/home/me/Shop"
	cmds, cut := n.connect("pc", "key", withFolder(&zero))
	at := func(s *Server) wire.Computer {
		for _, c := range s.state().Computers {
			if c.ID == pc {
				return c
			}
		}
		t.Fatal("no computer")
		return wire.Computer{}
	}
	if c := at(n.srv); !slices.Equal(c.Linked, []string{shop}) {
		t.Fatalf("%+v", c)
	}
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": shop, "account": "a", "place": wire.Sandbox, "text": "go"})
	c := command(t, cmds)
	unlink := func() int {
		return n.do("phone", "", "POST", "/api/folders", map[string]string{"computer": pc, "folder": shop, "what": wire.Link, "to": wire.No})
	}
	if got := unlink(); got != 409 {
		t.Errorf("with a session at work: %d", got)
	}
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, Src: "r", N: 1}}, {Session: c.Session, Event: wire.Event{Kind: wire.Done, Src: "r", N: 2}}})
	if got := unlink(); got != 204 {
		t.Errorf("at rest: %d", got)
	}
	if got := n.do("pc", "key", "POST", "/api/app/missing", []string{shop}); got != 204 {
		t.Error(got)
	}
	if c := at(n.srv); !slices.Equal(c.Missing, []string{shop}) {
		t.Errorf("not marked: %+v", c)
	}
	n.do("pc", "key", "POST", "/api/app/missing", []string{})
	n.do("pc", "key", "POST", "/api/app/folders", []wire.Folder{})
	if got := n.do("phone", "", "POST", "/api/sessions/"+c.Session+"/messages", map[string]string{"text": "more"}); got != 409 {
		t.Errorf("a message in an unlinked folder: %d", got)
	}
	cut()
	for range 200 {
		if !at(n.srv).Online {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	n.srv.Close()
	again, err := New(n.srv.opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	for _, s := range []*Server{n.srv, again} {
		if c := at(s); c.Online || c.Linked == nil || len(c.Linked) != 0 || len(c.Missing) != 0 {
			t.Errorf("while it is off: %+v", c)
		}
		if _, err := s.store.Session(c.Session); err != nil {
			t.Error("the session is lost: ", err)
		}
	}
}
