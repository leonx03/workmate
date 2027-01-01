package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// To all that has to do with the tools of outside, a private thread of each kind is the same as one that
// was never there, whoever asks: its own app, another computer, its window or a phone. An ordinary session
// with the same account and model has the tool, without a question.
func TestNoPrivateThreadHasAnOutsideTool(t *testing.T) {
	wire.OpenPrivates(t)
	n := newToolNet(t)
	hello := func(live ...string) wire.Hello {
		h := toolHello()
		h.Live = append(h.Live, live...)
		h.Private, h.Orders, h.Takes, h.Sites = true, true, true, true
		h.Accounts = append(h.Accounts, wire.Account{ID: "o", Name: "Home", Kind: wire.Own, SignedIn: true, Sandbox: true, Models: []wire.Model{{ID: "own", Real: "own"}}, Private: []wire.Privately{{Model: "own"}}})
		for i := range h.Rights {
			h.Rights[i].Who["o"] = wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes}
		}
		return h
	}
	links := func(live ...string) {
		old := n.srv.linkOf(n.pc)
		n.connect("pc", "key", hello(live...))
		n.until("the computer is on", func() bool { l := n.srv.linkOf(n.pc); return l != nil && l != old })
	}
	links()
	v := n.tool("Notes")
	r := n.rules(v, "shop")
	r.Folders = append(r.Folders, "other")
	r.Who = append(r.Who, toolbox.Who{Kind: wire.Own, Name: "Home", Models: []string{"own"}})
	for sum := range r.Actions {
		r.Actions[sum] = toolbox.Itself
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID, r, &v); code != 200 {
		t.Fatal(code, text)
	}
	works := n.working(n.pc, "/home/me/Shop", "o", "own", wire.Sandbox)
	given := n.offers(works).Offers
	if len(given) != 2 || given[0].Use != toolbox.Itself {
		t.Fatalf("an ordinary session gets %+v", given)
	}
	offer := given[0]
	q := n.call(works, offer)
	if code, text := n.sends(q); code != 200 || !n.ends(q.ID).OK {
		t.Fatal(code, text)
	}
	lead, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: n.pc, Folder: "/home/me/Shop", Account: "o", Model: "own", Place: wire.Sandbox, Role: wire.Lead}, "hi", "me")
	if err != nil {
		t.Fatal(err)
	}

	kinds := map[string]string{}
	for kind, about := range map[string]store.PrivateAbout{"reads": {Title: "t"}, "chooses a key": {Title: "t", Key: "a-key-change"}} {
		about.Computer, about.Account, about.Model = n.pc, "o", "own"
		x, err := n.srv.NewPrivate(about, wire.Event{Kind: wire.User, ID: "1", Text: "look it up"})
		if err != nil {
			t.Fatal(kind, err)
		}
		if code, text := n.tells("pc", "key", "steps", saidThere(x.ID.String(), 1)); code != http.StatusNoContent { // it is at work
			t.Fatal(kind, code, text)
		}
		kinds[kind] = x.ID.String()
	}

	type heard struct {
		what, text string
		code       int
	}
	tries := func(id string) (all []heard) {
		t.Helper()
		say := func(peer, key, method, path string, body any) {
			code, text := n.says(peer, key, method, path, body, nil)
			all = append(all, heard{peer + " " + method + " " + strings.ReplaceAll(path, id, "ID"), text, code})
		}
		q := n.call(id, offer)
		for _, c := range everybody {
			say(c[0], c[1], "GET", "/api/app/tools?session="+id, nil)
			say(c[0], c[1], "POST", "/api/app/tools/calls", q)
			say(c[0], c[1], "POST", "/api/app/tools/wanted", map[string]string{"session": id, "service": "Notes"})
			say(c[0], c[1], "GET", "/api/sessions/"+id+"/tools", nil)
			say(c[0], c[1], "GET", "/api/sessions/"+id+"/tools/card?id=x", nil)
			say(c[0], c[1], "POST", "/api/sessions/"+id+"/tools/card", map[string]string{"id": "x", "how": "session"})
			for _, on := range []bool{true, false} {
				say(c[0], c[1], "POST", "/api/tools/"+v.ID+"/session", map[string]any{"session": id, "on": on, "seen": v.Seq})
			}
			say(c[0], c[1], "POST", "/api/tools/"+v.ID+"/session", map[string]any{"session": id, "on": true, "for": "x"})
		}
		// It starts a session that gets the tool along, or that would have it from this thread.
		for _, do := range []string{"start", "manage", "ask private"} {
			say("pc", "key", "POST", "/api/app/lead", wire.SupervisorAsk{Session: id, Do: do, Text: "x", Title: "x", Give: []wire.ToolGive{{Name: "Notes", Tool: v.ID}}})
		}
		say("pc", "key", "POST", "/api/app/lead", wire.SupervisorAsk{Session: lead, Do: "send", To: id, Text: "x"})
		return all
	}
	refused := func(when string) {
		t.Helper()
		never := tries(store.NewID())
		for _, x := range never {
			if x.code < 400 {
				t.Errorf("%s: %s is answered for a thread that was never there: %d %s", when, x.what, x.code, x.text)
			}
		}
		for kind, id := range kinds {
			if got := tries(id); !slices.Equal(got, never) {
				for i := range got {
					if got[i] != never[i] {
						t.Errorf("%s, one that %s: %+v, and for one that was never there %+v", when, kind, got[i], never[i])
					}
				}
			}
			if n.srv.toolGiver(id, n.srv.linkOf(n.pc), 0) != nil {
				t.Errorf("%s: one that %s gives tools", when, kind)
			}
		}
		if got := len(n.made.Calls()); got != 1 {
			t.Errorf("%s: the service got %d calls", when, got)
		}
	}
	refused("at work")

	// Words of such a thread in an ordinary session take the tool away there, and bring none.
	other := n.working(n.pc, "/home/me/Shop", "o", "own", wire.Sandbox)
	n.finish(other, "done")
	if _, err := n.srv.store.Append(other, wire.Event{Kind: wire.User, Text: "look it up", By: "x", From: kinds["reads"], Account: "o", Model: "own"}); err != nil {
		t.Fatal(err)
	}
	if got := n.offers(other).Offers; len(got) != 0 {
		t.Errorf("a turn that it began has %+v", got)
	}

	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	links(works)
	if got := n.offers(works).Offers; len(got) != 2 {
		t.Fatalf("after a start an ordinary session gets %+v", got)
	}
	refused("after a start of the server")
}
