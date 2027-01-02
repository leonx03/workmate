package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Made up. No name of a key may be anywhere but at a device that may approve.
const keyName = "shop-made-up-name"

type keyNet struct {
	*net
	pc, boss string
	commands *bufio.Reader
	cut      func()
}

// newKeyNet has a computer with a coordinator, a phone, and a browser on that computer.
func newKeyNet(t *testing.T, open bool) *keyNet {
	t.Helper()
	if open {
		wire.OpenKeyChanges(t)
	}
	n, pc := supervisorNet(t)
	n.join("browser", "")
	hello := n.srv.linkOf(pc).hello
	hello.Keys = open
	k := &keyNet{net: n, pc: pc}
	k.commands, k.cut = n.connect("pc", "key", hello)
	k.boss = n.begin(pc, "/w", "c", "big", wire.Coordinator)
	for command(t, k.commands).Type != wire.User { // its first message; the line can begin with something else
	}
	return k
}

// again starts the server again on the same folder, and the app links again.
func (k *keyNet) again() {
	k.t.Helper()
	hello := k.srv.linkOf(k.pc).hello
	k.cut()
	k.srv.Close()
	k.net = newNetIn(k.t, k.srv.opt.Dir)
	k.commands, k.cut = k.connect("pc", "key", hello)
}

// heard is how often the thread was told this.
func (k *keyNet) heard(text string) (n int) {
	k.t.Helper()
	if err := k.srv.store.Walk(k.boss, func(ev wire.Event) { n += count(ev.Kind == wire.User && strings.Contains(ev.Text, text)) }); err != nil {
		k.t.Fatal(err)
	}
	return n
}

func oldKeyOf() *talk.Key {
	return &talk.Key{Number: "k1", Name: keyName, Made: "2026-01-02", Used: "2026-12-01"}
}

func (k *keyNet) change(state string) wire.KeyChange {
	c := wire.KeyChange{ID: "one", N: 3, State: state, Session: k.boss, Since: 5, Card: "cloudflare", Vault: "Example keys"}
	switch state {
	case wire.KeyWaits:
		c.Ask, c.Why, c.Keys = laid.WhichKey, talk.WhichKey, []talk.Key{*oldKeyOf()}
	case wire.KeyRevokes:
		c.Old = oldKeyOf()
	}
	return c
}

func (k *keyNet) tellAll(list ...wire.KeyChange) {
	k.t.Helper()
	if code := k.do("pc", "key", "POST", "/api/app/keychanges", wire.KeyState{Changes: list, Vaults: []wire.KeyVault{{ID: "v", Name: "Example keys"}}}); code != 204 {
		k.t.Fatal(code)
	}
}

func (k *keyNet) said(peer, key, method, path string, body any) (int, string) {
	k.t.Helper()
	resp := k.request(k.t.Context(), peer, key, method, path, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The door is open, and a page gets nothing of a computer that has no vault, or whose app is
// older and so never tells anything.
func TestNoVaultNoKeyChange(t *testing.T) {
	k := newKeyNet(t, false) // an older app
	computers := func() int {
		var got struct{ Computers map[string]wire.KeyState }
		if code, text := k.said("phone", "", "GET", "/api/keychanges", nil); code != 200 || json.Unmarshal([]byte(text), &got) != nil {
			t.Fatal(code, text)
		}
		return len(got.Computers)
	}
	if n := computers(); n != 0 {
		t.Errorf("an older app: the phone gets %d computers", n)
	}
	services := []wire.KeyService{{Card: "cloudflare", Name: "Cloudflare"}}
	for _, x := range []struct {
		vaults []wire.KeyVault
		want   int
	}{{nil, 0}, {[]wire.KeyVault{{ID: "v", Name: "Example keys"}}, 1}, {nil, 0}} {
		if code := k.do("pc", "key", "POST", "/api/app/keychanges", wire.KeyState{Vaults: x.vaults, Services: services}); code != 204 {
			t.Fatal(code)
		}
		if n := computers(); n != x.want {
			t.Errorf("with %d vaults: the phone gets %d computers", len(x.vaults), n)
		}
	}
}

// What opens the door for a test is in no program.
func TestOnlyTestsOpenTheDoor(t *testing.T) {
	opens, looked := regexp.MustCompile(`OpenKeyChanges|keyChangesInTest|OpenPrivates|privatesInTest`), 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := d.Name(); d.IsDir() && path != "../.." && (strings.HasPrefix(name, ".") || name == "node_modules") {
			return filepath.SkipDir
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		looked++
		b, err := os.ReadFile(path)
		if opens.Match(b) && filepath.ToSlash(path) != "../../internal/wire/wire.go" {
			t.Errorf("%s opens it", path)
		}
		return err
	})
	if err != nil || looked < 50 {
		t.Errorf("%d files, %v", looked, err)
	}
}

func TestWhoSeesAKeyChange(t *testing.T) {
	k := newKeyNet(t, true)
	streams := map[string]*strings.Builder{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{}, 2)
	for _, peer := range []string{"phone", "browser"} {
		resp := k.request(ctx, peer, "", "GET", "/api/live", nil)
		b := &strings.Builder{}
		streams[peer] = b
		go func() { io.Copy(b, resp.Body); resp.Body.Close(); done <- struct{}{} }()
	}
	k.until("both look", func() bool { k.srv.mu.Lock(); defer k.srv.mu.Unlock(); return len(k.srv.watchers) == 2 })
	k.tellAll(k.change(wire.KeyRevokes))
	if code, text := k.said("phone", "", "GET", "/api/keychanges", nil); code != 200 || !strings.Contains(text, keyName) || !strings.Contains(text, k.pc) {
		t.Errorf("a phone: %d %s", code, text)
	}
	for _, x := range [][2]string{{"browser", ""}, {"pc", "key"}} { // a browser beside agents, and that computer itself
		if code, text := k.said(x[0], x[1], "GET", "/api/keychanges", nil); code != 403 || strings.Contains(text, keyName) {
			t.Errorf("%s: %d %s", x[0], code, text)
		}
	}
	if n := k.srv.allWithNeeds()[0].Need; n == nil || n.Kind != wire.NeedKey {
		t.Errorf("the thread that asked needs %+v", n)
	}
	resp := k.request(t.Context(), "browser", "", "GET", "/api/diagnostics", nil)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if n := resp.Header.Get("X-Workmate-Key-Changes"); n != "1" || strings.Contains(string(b), keyName) || strings.Contains(string(b), "cloudflare") {
		t.Errorf("the diagnostics have %q and %s", n, b)
	}
	look, _ := k.ask(wire.SupervisorAsk{Session: k.boss, Do: "look"})
	k.tellAll()
	if n := k.srv.allWithNeeds()[0].Need; n != nil && n.Kind == wire.NeedKey {
		t.Error("after its end the thread still needs somebody")
	}

	// The names go with the computer, and the server never wrote them down.
	k.tellAll(k.change(wire.KeyRevokes))
	k.cut()
	k.until("the names are gone", func() bool {
		_, text := k.said("phone", "", "GET", "/api/keychanges", nil)
		return !strings.Contains(text, keyName)
	})
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	<-done
	if !strings.Contains(streams["phone"].String(), "event: keys\n") || strings.Contains(streams["browser"].String(), "event: keys\n") {
		t.Error("the news is for the devices that may approve, and only for those")
	}
	for what, text := range map[string]string{"the stream of a phone": streams["phone"].String(), "the stream of a browser": streams["browser"].String(), "what the thread sees": look.Text} {
		if strings.Contains(text, keyName) {
			t.Errorf("the name of a key is in %s", what)
		}
	}
	for path, text := range all(t, k.srv.opt.Dir) {
		if strings.Contains(text, keyName) || strings.Contains(text, "Example keys") {
			t.Errorf("%s has a name", path)
		}
	}
}

func TestTheWordOfAPerson(t *testing.T) {
	k := newKeyNet(t, true)
	k.tellAll(k.change(wire.KeyRevokes))
	yes := func(change ...func(map[string]any)) map[string]any {
		b, _ := json.Marshal(wire.KeyWord{ID: "one", N: 3, Computer: k.pc, Do: wire.KeyRevoke, Yes: oldKeyOf()})
		q := map[string]any{}
		json.Unmarshal(b, &q)
		for _, f := range change {
			f(q)
		}
		return q
	}
	set := func(name string, to any) func(map[string]any) { return func(q map[string]any) { q[name] = to } }
	other := oldKeyOf()
	other.Number = "k2"
	renamed := oldKeyOf()
	renamed.Name = "another"
	for _, x := range []struct {
		what, peer, key string
		body            map[string]any
		code            int
	}{
		{"a browser beside agents", "browser", "", yes(), 403},
		{"a computer with agents", "pc", "key", yes(), 403},
		{"without the key", "phone", "", yes(set("yes", nil)), 409},
		{"another key", "phone", "", yes(set("yes", other)), 409},
		{"a key with another name", "phone", "", yes(set("yes", renamed)), 409},
		{"an older view", "phone", "", yes(set("n", 2)), 409},
		{"another key change", "phone", "", yes(set("id", "two")), 409},
		{"another computer", "phone", "", yes(set("computer", "x")), 409},
		{"something else", "phone", "", yes(set("do", "show")), 400},
		{"a password", "phone", "", yes(set("password", "made-up-word")), 400},
		{"a key", "phone", "", yes(set("manager", "made-up-key")), 400},
	} {
		if code, text := k.said(x.peer, x.key, "POST", "/api/keychanges", x.body); code != x.code || strings.Contains(text, "made-up-") {
			t.Errorf("%s: %d %s, want %d", x.what, code, text, x.code)
		}
	}
	if code, text := k.said("phone", "", "POST", "/api/keychanges", yes()); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, text)
	}
	// It is the first command that came: none of the others got through.
	if c := command(t, k.commands); c.Type != wire.ChangeKey || c.Key == nil || c.Key.Do != wire.KeyRevoke || *c.Key.Yes != *oldKeyOf() {
		t.Errorf("%+v", c)
	}
	k.tellAll(k.change(wire.KeyWaits))
	if code, _ := k.said("phone", "", "POST", "/api/keychanges", yes()); code != 409 {
		t.Errorf("revoking while something else is asked: %d", code)
	}
}

func TestAnOlderAppGetsNoKeyChange(t *testing.T) {
	k := newKeyNet(t, true)
	hello := k.srv.linkOf(k.pc).hello
	hello.Keys = false
	k.connect("pc", "key", hello)
	k.until("the older app is linked", func() bool { l := k.srv.linkOf(k.pc); return l != nil && !l.hello.Keys })
	if code, text := k.said("phone", "", "POST", "/api/keychanges", wire.KeyWord{Computer: k.pc, Do: wire.KeyStart}); code != 409 || !strings.Contains(text, "older") {
		t.Errorf("%d %s", code, text)
	}
}

func TestWhatAThreadHearsOfAKeyChange(t *testing.T) {
	k := newKeyNet(t, true)
	k.finish(k.boss, "I wait")
	tell := func(want int, q wire.KeyTell) {
		t.Helper()
		q.ID = "one"
		if q.Session == "" {
			q.Session = k.boss
		}
		was := k.session(k.boss).Last
		code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", q)
		if code != want {
			t.Errorf("%+v: %d %s, want %d", q, code, text, want)
		}
		if came := k.session(k.boss).Last > was; came && code != 204 {
			t.Errorf("%+v: it was refused, and the thread has it", q)
		}
	}
	heard := func() string {
		t.Helper()
		ev := k.last(k.boss)
		if ev.Kind != wire.User || ev.By != "Workmate" {
			t.Errorf("%+v", ev)
		}
		return ev.Text
	}
	tell(204, wire.KeyTell{End: laid.AtWork})
	if s := heard(); !strings.HasSuffix(s, "\n"+laid.AtWork.String()) {
		t.Errorf("%q", s)
	}
	last := k.session(k.boss).Last
	tell(204, wire.KeyTell{End: laid.AtWork}) // the answer got lost
	if k.session(k.boss).Last != last {
		t.Error("it heard the same twice")
	}
	tell(400, wire.KeyTell{N: 1, Ask: laid.NoVault}) // only for a person
	tell(400, wire.KeyTell{N: 1, Ask: 99})
	tell(400, wire.KeyTell{End: 99})
	tell(410, wire.KeyTell{N: 0, Ask: laid.WhichKey})
	tell(410, wire.KeyTell{N: 1 << 40, Ask: laid.WhichKey})
	tell(204, wire.KeyTell{N: 1, Ask: laid.WhichKey})
	if s := heard(); !strings.Contains(s, laid.WhichKey.String()) {
		t.Errorf("%q", s)
	}
	tell(204, wire.KeyTell{N: 2, Ask: laid.NewKeyFails})
	tell(410, wire.KeyTell{N: 3, Ask: laid.WhichKey})
	tell(410, wire.KeyTell{Session: "nobody", End: laid.Revoked})
	tell(204, wire.KeyTell{End: laid.Revoked})
	if s := heard(); !strings.HasSuffix(s, "\n"+laid.Revoked.String()) {
		t.Errorf("%q", s)
	}
	last = k.session(k.boss).Last
	tell(204, wire.KeyTell{End: laid.StillWorks}) // counts as told, and is not
	tell(410, wire.KeyTell{End: laid.AtWork, Session: k.begin(k.pc, "/w", "c", "big", "")})
	if k.session(k.boss).Last != last {
		t.Error("it heard more than one end")
	}
}

func TestWhatAThreadCanAsk(t *testing.T) {
	k := newKeyNet(t, true)
	for _, do := range []string{wire.AskKey, wire.HintKey} {
		for text, good := range map[string]bool{"the key of the shop": true, strings.Repeat("é", wire.MostHint): true, strings.Repeat("e", wire.MostHint+1): false, " \n": false} {
			if _, err := k.ask(wire.SupervisorAsk{Session: k.boss, Do: do, Text: text}); (err == "") != good {
				t.Errorf("%s with %d bytes: %q", do, len(text), err)
			}
		}
	}
	plain := k.begin(k.pc, "/w", "c", "big", "")
	if _, err := k.ask(wire.SupervisorAsk{Session: plain, Do: wire.AskKey, Text: "a key"}); err == "" {
		t.Error("a session that leads no others asked for one")
	}
}

// A server that started again after the first question takes the second one, and still no third.
func TestTheSecondQuestionAfterAStart(t *testing.T) {
	k := newKeyNet(t, true)
	k.finish(k.boss, "I wait")
	for _, x := range []struct {
		n    int
		code int
	}{{2, 204}, {2, 204}, {1, 410}, {3, 410}} {
		was := k.session(k.boss).Last
		if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", wire.KeyTell{ID: "one", Session: k.boss, N: x.n, Ask: laid.NewKeyFails}); code != x.code {
			t.Errorf("number %d: %d %s", x.n, code, text)
		}
		if x.code != 204 && k.session(k.boss).Last != was {
			t.Errorf("number %d was refused, and the thread has it", x.n)
		}
	}
	heard := 0
	evs, _ := k.srv.store.Events(k.boss, 0, 0, 2000)
	for _, ev := range evs {
		heard += strings.Count(ev.Text, laid.NewKeyFails.String())
	}
	if heard != 1 {
		t.Errorf("it heard the question %d times", heard)
	}
}

// The server can stop after it wrote something in the conversation and before the app has the answer.
// Then the app sends it again, and the thread has it already. This is so for all that it hears.
func TestAThreadHearsItOnceAlsoAfterAStart(t *testing.T) {
	k := newKeyNet(t, true)
	k.finish(k.boss, "I wait")
	tell := func(want int, q wire.KeyTell) {
		t.Helper()
		q.Session = k.boss
		if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", q); code != want {
			t.Errorf("%+v: %d %s, want %d", q, code, text, want)
		}
	}
	changes := []string{"made-up-number-of-one", "made-up-number-of-two"}
	for i, id := range changes { // the second one says the same, and is another key change
		for _, x := range []struct {
			q    wire.KeyTell
			text string
		}{
			{wire.KeyTell{End: laid.AtWork}, laid.AtWork.String()},
			{wire.KeyTell{N: 1, Ask: laid.WhichKey}, laid.WhichKey.String()},
			{wire.KeyTell{N: 2, Ask: laid.NewKeyFails}, laid.NewKeyFails.String()},
			{wire.KeyTell{End: laid.Revoked}, laid.Revoked.String()},
		} {
			x.q.ID = id
			k.again() // just before it was written: then it still comes
			if n := k.heard(x.text); n != i {
				t.Fatalf("%s, %q: %d times before it is told", id, x.text, n)
			}
			tell(204, x.q)
			k.again() // just after that
			waits := k.srv.store.Pending(k.boss)
			if len(waits) == 0 || !strings.Contains(waits[len(waits)-1].Text, x.text) {
				t.Errorf("%s, %q: the agent does not get it after the start", id, x.text)
			}
			tell(204, x.q)
			tell(204, x.q)
			if n := k.heard(x.text); n != i+1 {
				t.Errorf("%s, %q: it heard it %d times, want %d", id, x.text, n, i+1)
			}
		}
		k.again()
		last := k.session(k.boss).Last
		tell(204, wire.KeyTell{ID: id, End: laid.StillWorks}) // there is one end
		tell(410, wire.KeyTell{ID: id, N: 3, Ask: laid.WhichKey})
		if k.session(k.boss).Last != last {
			t.Errorf("%s: it heard more than was laid down", id)
		}
	}
	for path, text := range all(t, k.srv.opt.Dir) {
		for _, id := range changes {
			if strings.Contains(text, id) {
				t.Errorf("%s has the number of a key change", path)
			}
		}
	}
}

// Much can be said in between, and a question that a person answered before it was sent has no place
// in the conversation.
func TestAThreadHearsAQuestionOnceAlsoMuchLater(t *testing.T) {
	k := newKeyNet(t, true)
	k.finish(k.boss, "I wait")
	tell := func(want int, n int, ask laid.Ask) {
		t.Helper()
		if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", wire.KeyTell{ID: "one", Session: k.boss, N: n, Ask: ask}); code != want {
			t.Errorf("number %d: %d %s, want %d", n, code, text, want)
		}
	}
	tell(204, 2, laid.NewKeyFails)
	for range 60 {
		if _, err := k.srv.store.Append(k.boss, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "x", Account: "c", Model: "big"}, wire.Event{Kind: wire.Done}); err != nil {
			t.Fatal(err)
		}
	}
	k.again()
	last := k.session(k.boss).Last
	tell(204, 2, laid.NewKeyFails)
	tell(410, 2, laid.WhichKey) // that number was another question
	tell(410, 1, laid.WhichKey)
	tell(410, 3, laid.WhichKey)
	if k.session(k.boss).Last != last {
		t.Error("it heard more than one question")
	}
}

// Without a person sessions do not keep each other going, but the end of a key change is not lost
// by that: the app tries it again, and it comes once a person wrote something.
func TestAThreadThatIsLongAloneHearsItLater(t *testing.T) {
	k := newKeyNet(t, true)
	k.finish(k.boss, "I wait")
	for range maxAlone {
		k.srv.store.Append(k.boss, wire.Event{Kind: wire.User, Text: "x", From: "someone", Account: "c", Model: "big"}, wire.Event{Kind: wire.Done})
	}
	end := wire.KeyTell{ID: "one", Session: k.boss, End: laid.StillWorks}
	was := k.session(k.boss).Last
	if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", end); code != http.StatusConflict || k.session(k.boss).Last != was {
		t.Errorf("%d %s", code, text)
	}
	if code := k.do("phone", "", "POST", "/api/sessions/"+k.boss+"/messages", map[string]string{"id": "by-a-person", "text": "go on"}); code != 204 {
		t.Fatal(code)
	}
	if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", end); code != 204 {
		t.Errorf("after a person wrote: %d %s", code, text)
	}
}
