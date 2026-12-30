package server

import (
	"bufio"
	"path/filepath"
	"slices"
	"strings"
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
		got, err := (&Server{store: st, moves: &moves{}}).place(l, "/w", x.named)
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

// Rules of its own that keep a folder for the accounts of now are for the window of the
// computer. Those that say the same as the ones around it go from a phone too.
func TestTheRulesOfAFolderInsideAnother(t *testing.T) {
	for name, x := range map[string]struct {
		set  map[string][]string
		want int
	}{
		"only for the accounts of now": {map[string][]string{"": {wire.Others}}, 403},
		"the same as around it":        {nil, 204},
	} {
		n := newNet(t)
		pc := n.join("pc", "key")
		n.join("phone", "")
		zero := int64(0)
		h := withFolder(&zero)
		in := rights.Clone(h.Rights)[0]
		in.Path, in.Set = "/home/me/Shop/in", x.set
		h.Rights, h.Folders = append(h.Rights, in), append(h.Folders, in.Path)
		n.connect("pc", "key", h)
		if got := n.do("phone", "", "POST", "/api/folders", map[string]string{"computer": pc, "folder": in.Path, "what": wire.Link, "to": wire.No}); got != x.want {
			t.Errorf("%s: %d, want %d", name, got, x.want)
		}
		if cuts := cutsOf(n.srv); (len(cuts) > 0) != (x.want == 204) {
			t.Errorf("%s: %+v", name, cuts)
		}
	}
}

// The same for what asks in a folder inside because a person set that. For an own model it
// also counts where only that model asks.
func TestARuleThatAsksInAFolderInsideAnother(t *testing.T) {
	asks := wire.Rule{Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}
	for name, x := range map[string]struct {
		kind, what, model string
		set               map[string][]string
		want              int
	}{
		"own, one model":                 {wire.Own, wire.Who, "small-1", nil, 403},
		"own, one model, own rules":      {wire.Own, wire.Link, "small-1", nil, 403},
		"own, the account, own rules":    {wire.Own, wire.Link, "", map[string][]string{"a": {wire.Who}}, 403},
		"claude, the account, own rules": {wire.Claude, wire.Link, "", map[string][]string{"a": {wire.Who}}, 403},
		"claude, one model":              {wire.Claude, wire.Who, "small-1", nil, 204},
		"own, nothing set":               {wire.Own, wire.Link, "", nil, 204},
		"claude, nothing set":            {wire.Claude, wire.Link, "", nil, 403},
		"claude, yes inside":             {wire.Claude, wire.Link, "yes", map[string][]string{"a": {wire.Who}}, 204},
		"own, yes inside":                {wire.Own, wire.Link, "yes", map[string][]string{"a": {wire.Who}}, 204},
		"claude, yes for those of then":  {wire.Claude, wire.Link, "then", map[string][]string{"a": {wire.Who}}, 403},
		"own, yes for those of then":     {wire.Own, wire.Link, "then", map[string][]string{"a": {wire.Who}}, 403},
	} {
		n := newNet(t)
		pc := n.join("pc", "key")
		n.join("phone", "")
		zero := int64(0)
		h := withFolder(&zero)
		h.Accounts[0].Kind = x.kind
		h.Rights[0].Models, h.Rights[0].Who["a"] = nil, asks
		in := rights.Clone(h.Rights)[0]
		in.Path, in.Set = "/home/me/Shop/in", x.set
		to := wire.No
		if x.model == wire.Yes || x.model == "then" { // for every model, or for those that it had
			if in.Who["a"] = rights.Default; x.model == "then" {
				in.Known = map[string][]string{"a": {"small-1"}}
			}
			x.model = ""
		} else if x.model != "" {
			in.Models = map[string]map[string]string{"a": {x.model: wire.Asks}}
		}
		if x.what == wire.Who {
			to = ""
		}
		h.Rights, h.Folders = append(h.Rights, in), append(h.Folders, in.Path)
		n.connect("pc", "key", h)
		if got := n.do("phone", "", "POST", "/api/folders", map[string]string{"computer": pc, "folder": in.Path, "account": "a", "model": x.model, "what": x.what, "to": to}); got != x.want {
			t.Errorf("%s: %d, want %d", name, got, x.want)
		}
		if cuts := cutsOf(n.srv); (len(cuts) > 0) != (x.want == 204) {
			t.Errorf("%s: %+v", name, cuts)
		}
	}
}

// forModels is what a computer tells of a folder with others in it: one that follows, one
// with the same rules, and one where another model may. The third account is on Never.
func forModels(cut *int64, how string) wire.Hello {
	models := []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}, {ID: "odd", Real: "odd-1"}}
	who := func() map[string]wire.Rule {
		return map[string]wire.Rule{"a": {}, "b": {Use: wire.Asks}, "x": {Use: wire.No}}
	}
	own := map[string][]string{"a": {wire.Who}, "b": {wire.Who}, "x": {wire.Who}}
	h := wire.Hello{Cut: cut, Live: []string{}, Addrs: []string{"addr-of-browser-on-pc"}, Folders: []string{"/w", "/w/alike", "/w/other", "/w/follows"},
		Accounts: []wire.Account{{ID: "a", Name: "Seat", Kind: wire.Claude, Models: models}, {ID: "b", Name: "Second", Kind: wire.Claude, Models: models}, {ID: "x", Name: "Shut", Kind: wire.OpenAI, Models: models}},
		Rights: []wire.Folder{{Path: "/w", Direct: true, Who: who(), Set: own, Models: map[string]map[string]string{"a": {"odd-1": wire.No}}},
			{Path: "/w/alike", Direct: true, Who: who(), Set: own, Models: map[string]map[string]string{"a": {"odd-1": wire.No}}},
			{Path: "/w/other", Direct: true, Who: who(), Set: own, Models: map[string]map[string]string{"a": {"big-1": wire.No}}},
			{Path: "/w/follows", Direct: true, Who: who()}}}
	h.Rights = rights.Fill(h.Rights, settingOf(h.Accounts, how))
	return h
}

func settingOf(accounts []wire.Account, how string) rights.Setting {
	s := rights.Setting{Mode: how, Chosen: true, Direct: true, Accounts: map[string]bool{}}
	for _, a := range accounts {
		s.Accounts[a.ID] = false
	}
	return s
}

// chooses gives what goes to the computers for a choice in /w and the folders in it.
func chooses(t *testing.T, h wire.Hello, p picks) (cuts []wire.Cut) {
	t.Helper()
	list, err := fewerModels(h.Rights, h.Accounts, "/w", p, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		x, err := cutFor("phone", h.Rights, h.Accounts, c)
		if err != nil {
			t.Fatal(err)
		}
		cuts = append(cuts, x.Cut)
	}
	return cuts
}

// carry does with narrowings what an app does: it looks at each one again, by its own
// rights and accounts, and refuses what gives more. It fails if somebody gets more.
func carry(t *testing.T, folders []wire.Folder, accounts []wire.Account, how string, list ...wire.Cut) []wire.Folder {
	t.Helper()
	s := settingOf(accounts, how)
	for _, c := range list {
		for _, f := range folders {
			if rights.Name(folders, f.Path) != c.Folder {
				continue
			}
			x := wire.Change{Folder: f.Path, Model: c.Model, What: c.What, To: c.To}
			for _, a := range accounts {
				if a.Kind == c.Kind && a.Name == c.Account {
					x.Account = a.ID
				}
			}
			next, wider, err := rights.Apply(folders, x)
			if err != nil {
				t.Fatal(err)
			}
			if next = rights.Fill(next, s); wider || rights.Wider(folders, next) {
				continue
			}
			folders = next
		}
	}
	return folders
}

func cutsOf(s *Server) (list []wire.Cut) {
	s.cuts.mu.Lock()
	defer s.cuts.mu.Unlock()
	for _, x := range s.cuts.all {
		list = append(list, x.Cut)
	}
	return list
}

type picks = map[string][]string

// A phone takes ticks away. What gives more is refused as a whole, and nothing is sent.
func TestAPhoneOnlyTakesModelsAway(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	zero := int64(0)
	h := forModels(&zero, wire.ModeAsk)
	cmds, _ := n.connect("pc", "key", h)
	good := map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {"big-1"}, "b": {"small-1"}}, "inside": true}
	with := func(what string, to any) map[string]any {
		q := map[string]any{}
		for k, v := range good {
			q[k] = v
		}
		q[what] = to
		return q
	}
	for _, x := range []struct {
		name, peer, key string
		q               any
		want            int
	}{
		{"a model on Never", "phone", "", with("picks", picks{"a": {"odd-1"}}), 403},
		{"one beside a good one", "phone", "", with("picks", picks{"a": {"big-1", "odd-1"}}), 403},
		{"a model of a closed account", "phone", "", with("picks", picks{"a": {"big-1"}, "x": {"big-1"}}), 403},
		{"every model", "phone", "", with("every", true), 403},
		{"every model alone", "phone", "", map[string]any{"computer": pc, "folder": "/w", "every": true}, 403},
		{"beside an agent", "browser-on-pc", "", good, 403},
		{"the app of the computer itself", "pc", "key", good, 403},
		{"the app of another computer", "laptop", "key2", good, 403},
		{"a device that nobody let in", "stranger", "", good, 403},
		{"no model", "phone", "", with("picks", picks{}), 400},
		{"a model without a name", "phone", "", with("picks", picks{"a": {""}}), 400},
		{"a short name", "phone", "", with("picks", picks{"a": {"big"}}), 400},
		{"a model that nobody has", "phone", "", with("picks", picks{"a": {"big-1", "big-2"}}), 400},
		{"an unknown account", "phone", "", with("picks", picks{"a": {"big-1"}, "z": {"big-1"}}), 400},
		{"a folder that is not linked", "phone", "", with("folder", "/w/in"), 400},
		{"no words", "phone", "", []int{1}, 400},
		{"a computer that is off", "phone", "", with("computer", "gone"), 409},
	} {
		if got := n.do(x.peer, x.key, "POST", "/api/folders/models", x.q); got != x.want {
			t.Errorf("%s: %d, want %d", x.name, got, x.want)
		}
		if list := cutsOf(n.srv); len(list) > 0 {
			t.Fatalf("%s: something was sent: %+v", x.name, list)
		}
	}
	if got := n.do("phone", "", "POST", "/api/folders/models", good); got != 204 {
		t.Fatalf("a good one: %d", got)
	}
	list := cutsOf(n.srv)
	for i, want := range list { // the first that comes is the first of these
		if c := command(t, cmds); c.Type != wire.Narrow || c.Cut == nil || *c.Cut != want {
			t.Fatalf("%d: %+v %+v, want %+v", i, c, c.Cut, want)
		}
	}
	if last := list[len(list)-1]; last.What != wire.Others || last.Folder != "w" {
		t.Errorf("the folder itself is not the last: %+v", last)
	}

	// An app carries them out in every mode. Wherever it stops, nobody has more.
	for _, how := range []string{wire.ModeAuto, wire.ModeSandbox, wire.ModeAsk} {
		h := forModels(nil, how)
		now := h.Rights
		for i, c := range chooses(t, h, picks{"a": {"big-1"}, "b": {"small-1"}}) {
			next := carry(t, now, h.Accounts, how, c)
			if rights.Wider(now, next) {
				t.Fatalf("%s, %d: %+v gives more", how, i, c)
			}
			now = next
		}
		s := settingOf(h.Accounts, how)
		s.Accounts["later"] = false
		now = rights.Fill(now, s)
		for path, want := range map[string]string{"/w": "a big-1 yes, b small-1 ask", "/w/alike": "a big-1 yes, b small-1 ask", "/w/other": "b small-1 ask", "/w/follows": "a big-1 yes, b small-1 ask"} {
			f, has := rights.Find(now, path), []string{}
			for _, id := range []string{"a", "b", "x", "later"} {
				for _, m := range []string{"big-1", "small-1", "odd-1", "new-1", ""} {
					if l := rights.Level(f, id, m); l != wire.No {
						has = append(has, strings.TrimSpace(id+" "+m)+" "+l)
					}
				}
			}
			if got := strings.Join(has, ", "); got != want {
				t.Errorf("%s: in %s may %q, want %q", how, path, got, want)
			}
			if _, only := rights.Only(now, f); !only {
				t.Errorf("%s: %s is not kept for some models: %+v", how, path, f)
			}
		}
	}
}

// The picture that the server has can be old. The app looks at each one by its own rights,
// so a model that was closed there meanwhile stays closed.
func TestAChoiceByAnOldPictureGivesNothing(t *testing.T) {
	h := forModels(nil, wire.ModeAuto)
	cuts := chooses(t, h, picks{"a": {"big-1"}, "b": {"small-1"}})
	for name, since := range map[string][]wire.Change{
		"the model is on Never":   {{Folder: "/w", Account: "a", Model: "big-1", What: wire.Who, To: wire.No}},
		"the account is on Never": {{Folder: "/w", Account: "a", What: wire.Who, To: wire.No}, {Folder: "/w/alike", Account: "a", What: wire.Who, To: wire.No}},
		"it asks first now":       {{Folder: "/w", Account: "a", What: wire.Who, To: wire.Asks}},
		"another one may now":     {{Folder: "/w", Account: "x", What: wire.Who, To: wire.Yes}, {Folder: "/w", Account: "a", Model: "odd-1", What: wire.Who, To: wire.Yes}},
	} {
		was := h.Rights
		for _, c := range since {
			next, _, err := rights.Apply(was, c)
			if err != nil {
				t.Fatal(err)
			}
			was = rights.Fill(next, settingOf(h.Accounts, wire.ModeAuto))
		}
		for n := range len(cuts) + 1 { // it can also break off anywhere
			if now := carry(t, was, h.Accounts, wire.ModeAuto, cuts[:n]...); rights.Wider(was, now) {
				t.Errorf("%s, after %d: somebody got more", name, n)
			}
		}
		f := rights.Find(carry(t, was, h.Accounts, wire.ModeAuto, cuts...), "/w")
		for _, id := range []string{"a", "x"} {
			for _, m := range []string{"small-1", "odd-1", "new-1", ""} {
				if id == "x" && m == "odd-1" {
					continue // the same as the others
				}
				if got := rights.Level(f, id, m); got != wire.No {
					t.Errorf("%s: %s with %q has no tick and may: %s", name, id, m, got)
				}
			}
		}
	}
	// An account that the list does not have yet cannot be named to the computer, so it
	// would stay open. Then nothing goes.
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	h.Accounts = h.Accounts[:2]
	zero := int64(0)
	h.Cut = &zero
	n.connect("pc", "key", h)
	if got := n.do("phone", "", "POST", "/api/folders/models", map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {"big-1"}}}); got != 409 || len(cutsOf(n.srv)) > 0 {
		t.Errorf("%d, and sent: %+v", got, cutsOf(n.srv))
	}
}

// Of two choices at once one goes. The other hears that, also while the computer is still
// halfway, and then goes by what is there.
func TestTwoChoicesOfModelsAtOnce(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("tablet", "")
	zero := int64(0)
	h := forModels(&zero, wire.ModeAsk)
	n.connect("pc", "key", h)
	pick := func(peer, model string) int {
		return n.do(peer, "", "POST", "/api/folders/models", map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {model}}, "inside": true})
	}
	got := make(chan [2]any, 2)
	for peer, model := range map[string]string{"phone": "big-1", "tablet": "small-1"} {
		go func() { got <- [2]any{pick(peer, model), model} }()
	}
	one, two := <-got, <-got
	if one[0] != 204 {
		one, two = two, one
	}
	if one[0] != 204 || two[0] != 409 {
		t.Fatalf("%v %v", one, two)
	}
	won, lost, list := one[1].(string), two[1].(string), cutsOf(n.srv)
	for _, c := range list {
		if c.Model == lost && c.To != wire.No {
			t.Errorf("something of the refused one was sent: %+v", c)
		}
	}
	tell := func(list []wire.Folder) {
		t.Helper()
		if got := n.do("pc", "key", "POST", "/api/app/folders", list); got != 204 {
			t.Fatal(got)
		}
	}
	for i := range len(list) - 1 {
		tell(carry(t, h.Rights, h.Accounts, wire.ModeAsk, list[:i]...))
		if got := pick("tablet", won); got != 409 {
			t.Fatalf("after %d of %d: %d", i, len(list), got)
		}
	}
	tell(carry(t, h.Rights, h.Accounts, wire.ModeAsk, list...))
	if got := pick("tablet", lost); got != 403 {
		t.Errorf("a model that lost its tick: %d", got)
	}
	if len(cutsOf(n.srv)) != len(list) {
		t.Error("something more was sent")
	}
	if got := pick("tablet", won); got != 204 {
		t.Errorf("the next one: %d", got)
	}
	// A computer that does not tell what came of it holds nobody up for long.
	tell(h.Rights)
	if got := pick("phone", won); got != 409 {
		t.Errorf("it did not arrive: %d", got)
	}
	n.srv.picking.Lock()
	late := n.srv.picked[pc]
	late.at = late.at.Add(-underway)
	n.srv.picked[pc] = late
	n.srv.picking.Unlock()
	if got := pick("phone", won); got != 204 {
		t.Errorf("much later: %d", got)
	}
}

// If the server cannot keep it, nothing goes, and the phone hears that. If the connection
// breaks halfway, the rest comes with the next one.
func TestAChoiceOfModelsThatBreaksOff(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	h := forModels(&zero, wire.ModeAsk)
	cmds, cut := n.connect("pc", "key", h)
	pick := func() int {
		return n.do("phone", "", "POST", "/api/folders/models", map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {"big-1"}}, "inside": true})
	}
	path := n.srv.cuts.path
	n.srv.cuts.path = t.TempDir() // a folder cannot be written
	if got := pick(); got != 500 || len(cutsOf(n.srv)) > 0 {
		t.Fatalf("%d, and sent: %+v", got, cutsOf(n.srv))
	}
	n.srv.cuts.path = path
	if got := pick(); got != 204 { // nothing is under way, so it can go again
		t.Fatal(got)
	}
	list := cutsOf(n.srv)
	for i := range 2 {
		if c := command(t, cmds); c.Cut == nil || *c.Cut != list[i] {
			t.Fatalf("%d: %+v", i, c.Cut)
		}
	}
	cut()
	h.Cut, h.Rights = &list[1].N, carry(t, h.Rights, h.Accounts, wire.ModeAsk, list[:2]...)
	cmds, _ = n.connect("pc", "key", h)
	for i, want := range list[2:] {
		if c := command(t, cmds); c.Cut == nil || *c.Cut != want {
			t.Fatalf("%d after the break: %+v, want %+v", i, c.Cut, want)
		}
	}
	again, err := openCuts(path)
	if err != nil || len(again.all) != len(list) {
		t.Errorf("on disk: %d of %d, %v", len(again.all), len(list), err)
	}
}

// A computer passes over a number below the last that it had. So they arrive in order, also
// from many at once, and after one that did not fit nothing comes any more.
func TestNarrowingsArriveInOrder(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	l := &link{id: "one", hello: forModels(nil, wire.ModeAsk), out: make(chan wire.Command, 100), stop: make(chan struct{})}
	n.srv.mu.Lock()
	n.srv.computers["one"] = l
	n.srv.mu.Unlock()
	done := make(chan error)
	n.srv.mu.Lock() // nobody can send yet, so the others have to wait for their numbers
	for range 10 {
		go func() { done <- n.srv.cut(make([]cut, 5)...) }()
	}
	for until := time.Now().Add(300 * time.Millisecond); len(cutsOf(n.srv)) < 50 && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	numbered := len(cutsOf(n.srv))
	n.srv.mu.Unlock()
	if numbered > 5 {
		t.Errorf("%d have a number before the first were sent", numbered)
	}
	for range 10 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	last := int64(0)
	for range 50 {
		if c := <-l.out; c.Cut.N <= last {
			t.Fatalf("%d comes after %d", c.Cut.N, last)
		} else {
			last = c.Cut.N
		}
	}
	l.out = make(chan wire.Command, 2)
	if err := n.srv.cut(make([]cut, 3)...); err != nil {
		t.Fatal(err)
	}
	<-l.out
	if n.srv.cut(cut{}); len(l.out) != 1 {
		t.Error("one arrives in front of the one that was missed")
	}
}

// Each step of a choice says how many still follow, so that an app does them as one change.
// Of what another computer sends, that is not taken over.
func TestAChoiceOfModelsSaysHowMuchFollows(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	zero := int64(0)
	n.connect("pc", "key", forModels(&zero, wire.ModeAsk))
	if got := n.do("phone", "", "POST", "/api/folders/models", map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {"big-1"}}, "inside": true}); got != 204 {
		t.Fatal(got)
	}
	list := cutsOf(n.srv)
	for i, c := range list {
		if c.More != len(list)-1-i {
			t.Errorf("%d of %d: %d follow", i, len(list), c.More)
		}
	}
	if got := n.do("pc", "key", "POST", "/api/app/cuts", []wire.Cut{{Folder: "w", What: wire.Direct, To: wire.No, More: 3}}); got != 204 {
		t.Fatal(got)
	}
	if now := cutsOf(n.srv); len(now) != len(list)+1 || now[len(list)].More != 0 {
		t.Errorf("%+v", now[len(list):])
	}
}

// A choice for one computer does not hold up one for another, and is not forgotten by it,
// also not if its computer drops away meanwhile.
func TestAChoiceOfModelsForEachComputer(t *testing.T) {
	n := newNet(t)
	n.join("phone", "")
	zero := int64(0)
	h := forModels(&zero, wire.ModeAsk)
	one, two := n.join("one", "key1"), n.join("two", "key2")
	_, cut := n.connect("one", "key1", h)
	n.connect("two", "key2", h)
	pick := func(pc string) int {
		return n.do("phone", "", "POST", "/api/folders/models", map[string]any{"computer": pc, "folder": "/w", "picks": picks{"a": {"big-1"}}})
	}
	if got := pick(one); got != 204 {
		t.Fatal(got)
	}
	if got := pick(two); got != 204 {
		t.Errorf("a second computer: %d", got)
	}
	for name, pc := range map[string]string{"the first": one, "the second": two} {
		if got := pick(pc); got != 409 {
			t.Errorf("%s forgot what is on its way: %d", name, got)
		}
	}
	cut()
	for until := time.Now().Add(5 * time.Second); n.srv.linkOf(one) != nil && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	if got := pick(two); got != 409 {
		t.Errorf("the second, without the first: %d", got)
	}
	n.connect("one", "key1", h)
	if got := pick(one); got != 409 {
		t.Errorf("the first is back, and what was on its way is forgotten: %d", got)
	}

	// What is long over does not stay in memory.
	n.srv.picking.Lock()
	for pc, p := range n.srv.picked {
		p.at = p.at.Add(-underway)
		n.srv.picked[pc] = p
	}
	n.srv.picking.Unlock()
	if got := pick(one); got != 204 || len(n.srv.picked) != 1 {
		t.Errorf("much later: %d, %d are remembered", got, len(n.srv.picked))
	}
}
