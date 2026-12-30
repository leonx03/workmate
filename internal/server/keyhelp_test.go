package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// helpNet has a computer on which a local model is on for private work. The door is as it is.
type helpNet struct {
	*keyNet
	state wire.KeyState
}

func newHelpNet(t *testing.T) *helpNet {
	k := newKeyNet(t, true)
	k.srv.opt.Own = "pc"
	hello := k.srv.linkOf(k.pc).hello
	hello.Private = true
	hello.Accounts[2].Private = []wire.Privately{{Model: "zebramodel"}}
	old := k.srv.linkOf(k.pc)
	k.commands, k.cut = k.connect("pc", "key", hello)
	k.until("the computer is on again", func() bool { l := k.srv.linkOf(k.pc); return l != nil && l != old })
	h := &helpNet{keyNet: k, state: wire.KeyState{Vaults: []wire.KeyVault{{ID: "v", Name: "Example keys"}}, Closed: true, Helpers: []wire.KeyHelp{{Account: "o", Model: "zebramodel"}}}}
	h.is(wire.KeyAtWork, wire.HelpChooses)
	return h
}

// is tells the server how the one key change is, and gives the word that the app hears.
func (h *helpNet) is(state, help string) string {
	h.t.Helper()
	c := h.change(state)
	c.Help = &wire.KeyHelp{Account: "o", Model: "zebramodel", Word: wire.WordPrivate, Is: help}
	h.state.Changes = []wire.KeyChange{c}
	return h.tellsState()
}

func (h *helpNet) tellsState() string {
	h.t.Helper()
	var got wire.KeyState
	code, text := h.said("pc", "key", "POST", "/api/app/keychanges", h.state)
	if code != 200 || json.Unmarshal([]byte(text), &got) != nil {
		h.t.Fatal(code, text)
	}
	return got.Word
}

func (h *helpNet) list() (list []store.PrivateThread) {
	if st, _ := h.srv.privates.open(false); st != nil {
		all, _ := st.List()
		for _, x := range all {
			if word, _ := h.srv.privates.ended(x.ID); word == "" {
				list = append(list, x)
			}
		}
	}
	return list
}

// Only the app of that computer gets a thread, for a key change in which that model chooses now, and
// never two of one.
func TestWhoGetsAPrivateThreadForAKey(t *testing.T) {
	h := newHelpNet(t)
	h.join("other", "key2")
	good := map[string]any{"change": "one", "account": "o", "model": "zebramodel", "word": wire.WordPrivate}
	with := func(name string, v any) map[string]any {
		x := map[string]any{}
		for k, v := range good {
			x[k] = v
		}
		x[name] = v
		return x
	}
	for what, x := range map[string]struct {
		peer, key string
		body      any
		code      int
	}{
		"a phone": {"phone", "", good, 403}, "a page on that computer": {"browser", "", good, 403}, "another computer": {"other", "key2", good, 409},
		"another change": {"pc", "key", with("change", "two"), 409}, "another model": {"pc", "key", with("model", "big"), 409}, "another account": {"pc", "key", with("account", "c"), 409},
		"another word": {"pc", "key", with("word", wire.WordShielded), 409}, "a file": {"pc", "key", with("files", []string{"x"}), 400}, "a session": {"pc", "key", with("session", h.boss), 400}, "a text": {"pc", "key", with("text", "x"), 400},
	} {
		if code, text := h.tells(x.peer, x.key, "key", x.body); code != x.code {
			t.Errorf("%s: %d %s", what, code, text)
		}
	}
	for _, x := range [][2]string{{wire.KeyAtWork, wire.HelpWaits}, {wire.KeyWaits, wire.HelpAsks}, {wire.KeyWaits, wire.HelpLeft}, {wire.KeyRevokes, wire.HelpChose}, {wire.KeyAlone, wire.HelpChooses}, {wire.KeyOver, wire.HelpChooses}} {
		if h.is(x[0], x[1]); true {
			if code, text := h.tells("pc", "key", "key", good); code != 409 {
				t.Errorf("%s: %d %s", x, code, text)
			}
		}
	}
	if len(h.list()) != 0 {
		t.Fatal("a thread was made")
	}
	if word := h.is(wire.KeyAtWork, wire.HelpChooses); word != wire.WordPrivate {
		t.Errorf("the app hears %q", word)
	}
	var first, second wire.PrivateOver
	code, text := h.tells("pc", "key", "key", good)
	if json.Unmarshal([]byte(text), &first); code != 200 || first.Thread == "" {
		t.Fatal(code, text)
	}
	code, text = h.tells("pc", "key", "key", good) // the answer got lost
	if json.Unmarshal([]byte(text), &second); code != 200 || second.Thread == first.Thread || len(h.list()) != 1 || h.list()[0].ID.String() != second.Thread {
		t.Fatalf("%d %s, and there are %d", code, text, len(h.list()))
	}
	if x := h.list()[0]; x.Title != keyTitle || x.Key != "one" || x.Waits || x.Ask != nil || len(x.Files) != 0 {
		t.Error("it is not a thread for a key alone")
	}
	// Nobody reads, starts or writes to one, also not once private threads are there for reading files.
	for _, open := range []bool{false, true} {
		if open {
			wire.OpenPrivates(t)
		}
		for _, x := range [][2]string{{"phone", "/api/privates"}, {"phone", "/api/privates?thread=" + second.Thread}} {
			if code, text := h.said(x[0], "", "GET", x[1], nil); !open && code != 403 || strings.Contains(text, keyTitle) || strings.Contains(text, second.Thread) {
				t.Errorf("open %v: %s %s: %d %s", open, x[0], x[1], code, text)
			}
		}
		for _, do := range []string{"say", "stop", "delete"} {
			if code, _ := h.said("phone", "", "POST", "/api/privates", map[string]any{"do": do, "thread": second.Thread, "text": "x"}); code < 400 {
				t.Errorf("open %v: a phone can %s: %d", open, do, code)
			}
		}
	}
	// It goes with the choice, whether the app says so or not.
	if h.is(wire.KeyWaits, wire.HelpAsks); len(h.list()) != 1 {
		t.Error("it goes while its question waits")
	}
	if h.is(wire.KeyAtWork, wire.HelpChose); len(h.list()) != 0 {
		t.Error("it stays after the choice")
	}
	h.is(wire.KeyAtWork, wire.HelpChooses)
	h.tells("pc", "key", "key", good)
	if h.state.Changes = nil; len(h.list()) != 1 {
		t.Fatal("there is none")
	}
	if h.tellsState(); len(h.list()) != 0 {
		t.Error("it stays after its key change went")
	}
}

// The word is worked out by the server each time: Private only if it is in the app of that computer
// and no agent may work directly there.
func TestTheWordOfAModelThatChooses(t *testing.T) {
	h := newHelpNet(t)
	key := map[string]any{"change": "one", "account": "o", "model": "zebramodel", "word": wire.WordPrivate}
	start := func(word string) map[string]any {
		return map[string]any{"computer": h.pc, "do": wire.KeyStart, "card": "cloudflare", "vault": "v", "item": "x", "help": map[string]any{"account": "o", "model": "zebramodel", "word": word}}
	}
	shown := func() string {
		var got struct{ Computers map[string]wire.KeyState }
		_, text := h.said("phone", "", "GET", "/api/keychanges", nil)
		json.Unmarshal([]byte(text), &got)
		return got.Computers[h.pc].Word
	}
	for _, x := range []struct {
		own    string
		closed bool
		want   string
	}{{"pc", true, wire.WordPrivate}, {"pc", false, wire.WordShielded}, {"", true, wire.WordShielded}, {"other", true, wire.WordShielded}} {
		h.srv.opt.Own, h.state.Closed = x.own, x.closed
		if got := h.tellsState(); got != x.want || shown() != x.want {
			t.Errorf("%+v: the app hears %q and a phone %q", x, got, shown())
		}
		for _, word := range []string{wire.WordPrivate, wire.WordShielded, ""} {
			want := 409
			if word == x.want {
				want = 202
			}
			if code, text := h.said("phone", "", "POST", "/api/keychanges", start(word)); code != want {
				t.Errorf("%+v with %q: %d %s", x, word, code, text)
			}
		}
		if code, _ := h.tells("pc", "key", "key", key); (code == 200) != (x.want == wire.WordPrivate) {
			t.Errorf("%+v: a thread: %d", x, code)
		}
	}
	body := start(wire.WordShielded)
	body["do"], body["id"], body["n"] = wire.KeyStop, "one", 3
	if code, _ := h.said("phone", "", "POST", "/api/keychanges", body); code != 400 {
		t.Errorf("another word with a model: %d", code)
	}
	h.state.Helpers, h.state.Closed = nil, false // as an older app, or without a keeper
	if code, text := h.said("pc", "key", "POST", "/api/app/keychanges", h.state); code != 204 || text != "" || shown() != "" {
		t.Errorf("without a model: %d %s", code, text)
	}
}
