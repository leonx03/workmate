package toolbox

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/toolbox/made"
)

// clock is a time that a test moves.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) goes(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// kit is a box with the made-up service, on a computer called pc.
type kit struct {
	*testing.T
	s   *made.Service
	b   *Box
	opt Options
	at  *clock
}

var pc = By{"pc", "Desk"}

const back = "http://127.0.0.1:34567/tools/back"

func newKit(t *testing.T) *kit {
	s, way := service(t)
	k := &kit{T: t, s: s, at: &clock{at: time.Now()}}
	dir := t.TempDir()
	k.opt = Options{Dir: filepath.Join(dir, "tools"), Keys: filepath.Join(dir, "elsewhere"), Way: way, Now: k.at.now}
	k.b = Open(k.opt)
	k.b.pause = time.Millisecond
	t.Cleanup(func() { k.b.Close() })
	return k
}

// again is a new start of the server.
func (k *kit) again() {
	k.b.Close()
	k.b = Open(k.opt)
}

func (k *kit) add(name string) View {
	k.Helper()
	v, err := k.b.Add(k.Context(), pc, k.s.Address(), name)
	if err != nil {
		k.Fatal(err)
	}
	return v
}

func (k *kit) signIn(id string) View {
	k.Helper()
	v, err := k.b.Finish(k.Context(), pc, k.agree(id, back))
	if err != nil {
		k.Fatal(err)
	}
	return v
}

func (k *kit) agree(id, back string) Answer {
	k.Helper()
	page, err := k.b.Begin(k.Context(), id, pc, back)
	if err != nil {
		k.Fatal(err)
	}
	to, err := k.s.Agree(page)
	if err != nil {
		k.Fatal(err)
	}
	q := to.Query()
	return Answer{q.Get("state"), Code{secret(q.Get("code"))}, q.Get("iss")}
}

// once are rules with which these actions ask once per session, and all others are off.
func once(v View, folder string, sums ...string) Rules {
	r := Rules{Seen: v.Seq, Knows: Version, Name: v.Name, Computers: v.Computers, Folders: []string{folder}, Who: v.Who, Actions: map[string]Choice{}}
	for _, a := range v.Actions {
		if r.Actions[a.Sum] = Off; slices.Contains(sums, a.Sum) {
			r.Actions[a.Sum] = Once
		}
	}
	if len(r.Who) == 0 {
		r.Who = []Who{{"claude", "Work", []string{"claude-opus"}}}
	}
	return r
}

// ready is a tool that reads in the folder shop, for one account and model.
func (k *kit) ready(name string) View {
	k.Helper()
	v := k.signIn(k.add(name).ID)
	v, err := k.b.Set(v.ID, pc, once(v, "shop", v.Actions[0].Sum))
	if err != nil {
		k.Fatal(err)
	}
	return v
}

func (k *kit) state(id string) string {
	k.Helper()
	v, err := k.b.View(id)
	if err != nil {
		k.Fatal(err)
	}
	return v.State
}

func (k *kit) file(name string) string { return filepath.Join(k.opt.Dir, name) }

// leaks looks for everything that the service ever gave out.
func (k *kit) leaks(where, text string) {
	k.Helper()
	for _, v := range k.s.Values() {
		if strings.Contains(text, v) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(v))) {
			k.Errorf("%s has a value of the sign-in", where)
		}
	}
}

func TestASecretIsNeverShown(t *testing.T) {
	const v = "made-up-value"
	s := secret(v)
	in := signIn{tool: "t", key: s, access: s, renewal: s}
	type inside struct {
		A Secret
		b Secret
		C *Secret
		D []Secret
		E map[string]Secret
		F any
	}
	x := inside{s, s, &s, []Secret{s}, map[string]Secret{"a": s}, s}
	for _, y := range []any{s, &s, in, &in, x, &x, []any{s, in}, Code{s}, Answer{"state", Code{s}, ""}, fmt.Errorf("wrong: %v", s), try{secret: s, in: in}, &desk{unsaved: &in}, before{in: in}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T", "%10v"} {
			if out := fmt.Sprintf(verb, y); strings.Contains(out, v) || strings.Contains(strings.ToLower(out), fmt.Sprintf("%x", v)) {
				t.Errorf("%s of %T: %s", verb, y, out)
			}
		}
		var out bytes.Buffer
		slog.New(slog.NewTextHandler(&out, nil)).Info("a", "b", y)
		slog.New(slog.NewJSONHandler(&out, nil)).Info("a", "b", y)
		b, _ := json.Marshal(y)
		out.Write(b)
		b, _ = xml.Marshal(y)
		out.Write(b)
		gob.NewEncoder(&out).Encode(y)
		if strings.Contains(out.String(), v) {
			t.Errorf("%T: %s", y, out.String())
		}
	}
	if b, _ := json.Marshal(s); string(b) != `"[hidden]"` || fmt.Sprint(s) != "[hidden]" {
		t.Error(string(b), s)
	}
	if got := hide(`a made-up-value, a "made-up-value" and k%3Dmade%22`, []Secret{s, secret(`k=made"`), secret("abc")}); got != `a [hidden], a "[hidden]" and [hidden]` {
		t.Error(got)
	}
}

func TestTheFiles(t *testing.T) {
	k := newKit(t)
	if !k.b.Empty() || len(k.b.Views()) != 0 {
		t.Error("there is something at the start")
	}
	if _, err := os.Stat(k.opt.Dir); err == nil {
		t.Error("it makes a folder for nothing")
	}
	v := k.ready("Notes")
	if v.State != Works || v.Host != made.Host || k.b.Empty() || v.Port != 34567 {
		t.Errorf("%+v", v)
	}
	dirs, _ := os.ReadDir(k.opt.Dir)
	for _, f := range dirs {
		b, _ := os.ReadFile(k.file(f.Name()))
		k.leaks(f.Name(), string(b))
		if info, _ := f.Info(); runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s can be read by others", f.Name())
		}
	}
	b, _ := os.ReadFile(k.file(changesName))
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 3 || !strings.Contains(lines[2], `"computer":"Desk"`) || !strings.Contains(lines[2], `"what":"changed folders, accounts and models, what it may do"`) {
		t.Errorf("%s", b)
	}
	b, _ = os.ReadFile(k.file(rulesName))
	if !strings.Contains(string(b), `"held":"server"`) || !strings.Contains(string(b), `"computers":["pc"]`) {
		t.Errorf("%s", b)
	}
	k.leaks("a view", fmt.Sprintf("%+v", k.b.Views()))
	k.again()
	if k.state(v.ID) != Works {
		t.Error("after a start it is " + k.state(v.ID))
	}
	// The short part of the names is never given again.
	if _, err := k.b.Remove(t.Context(), v.ID, pc); err != nil {
		t.Fatal(err)
	}
	if next := k.add("Notes"); next.ID == v.ID || k.b.tool(next.ID).Short != "notes2" {
		t.Error(k.b.tool(next.ID).Short)
	}
}

func TestLockedValues(t *testing.T) {
	k := newKit(t)
	one, two := k.ready("One"), k.ready("Two")
	good, _ := os.ReadFile(k.file(lockedName))
	rules, _ := os.ReadFile(k.file(rulesName))
	var f lockedFile
	json.Unmarshal(good, &f)
	put := func(name string, b []byte) {
		t.Helper()
		k.b.Close()
		if err := os.WriteFile(k.file(name), b, 0o600); err != nil {
			t.Fatal(err)
		}
		k.b = Open(k.opt)
	}
	calls := len(k.s.Calls())

	f.Locked[one.ID], f.Locked[two.ID] = f.Locked[two.ID], f.Locked[one.ID]
	swapped, _ := json.Marshal(f)
	put(lockedName, swapped)
	if k.state(one.ID) != SignedOut || k.state(two.ID) != SignedOut {
		t.Error("two swapped sign-ins are used")
	}
	f.Locked[one.ID] = []byte("rubbish")
	broken, _ := json.Marshal(f)
	put(lockedName, broken)
	if k.state(one.ID) != SignedOut {
		t.Error("rubbish is a sign-in")
	}
	put(lockedName, good)
	// The address or the sign-in server beside it was changed: nothing goes there.
	for _, change := range [][2]string{{"https://made.example/mcp", "https://other.example/mcp"}, {`"issuer":"https://made.example"`, `"issuer":"https://other.example"`}} {
		put(rulesName, []byte(strings.ReplaceAll(string(rules), change[0], change[1])))
		if k.state(one.ID) != SignedOut {
			t.Error("a sign-in goes to " + change[1])
		}
		if _, err := k.b.ready(t.Context(), one.ID); err == nil {
			t.Error("it connects there")
		}
	}
	if k.s.Came(made.Other) > 0 {
		t.Error("it said something there")
	}
	put(rulesName, rules)
	if k.state(one.ID) != Works || len(k.s.Calls()) != calls {
		t.Error("the right files do not work any more")
	}
}

func TestTheKeyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows the account is the key, and there is no file")
	}
	k := newKit(t)
	v := k.ready("Notes")
	file := filepath.Join(k.opt.Keys, keyName)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	os.Chmod(file, 0o644)
	if k.state(v.ID) != SignedOut {
		t.Error("a key that others can read is used")
	}
	if _, err := k.b.Finish(t.Context(), pc, k.agree(v.ID, back)); err != ErrKeyFile {
		t.Error(err)
	}
	os.Chmod(file, 0o600)
	key, _ := os.ReadFile(file)
	os.Remove(file)
	if k.state(v.ID) != SignedOut {
		t.Error("it works without the key")
	}
	// As after a backup without the key: signing in again is enough.
	k.signIn(v.ID)
	if v, err = k.b.SameAccount(v.ID, pc, v.Seq, true); err != nil || v.State != Works {
		t.Error(v.State, err)
	}
	if now, _ := os.ReadFile(file); bytes.Equal(now, key) {
		t.Error("the same key came back")
	}
}

func TestAFileThatCannotBeRead(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	for _, name := range []string{rulesName, lockedName, sentName} {
		for _, text := range []string{"{", `{"version":99}`, `{"tools":[null]}`} {
			if strings.Contains(text, "tools") && name != rulesName {
				continue
			}
			k.b.Close()
			was, _ := os.ReadFile(k.file(name))
			os.WriteFile(k.file(name), []byte(text), 0o600)
			k.b = Open(k.opt)
			if len(k.b.Views()) != 0 || k.b.Broken() == nil || k.b.Empty() {
				t.Errorf("%s with %s: it goes on", name, text)
			}
			_, e1 := k.b.Add(t.Context(), pc, k.s.Address(), "More")
			_, e2 := k.b.View(v.ID)
			_, e3 := k.b.Remove(t.Context(), v.ID, pc)
			if e1 != ErrBroken || e2 != ErrBroken || e3 != ErrBroken || k.b.Note("call", Ask{}, true) != ErrBroken {
				t.Error(name, e1, e2, e3)
			}
			if now, _ := os.ReadFile(k.file(name)); string(now) != text {
				t.Errorf("%s was written over", name)
			}
			if was == nil {
				os.Remove(k.file(name))
			} else {
				os.WriteFile(k.file(name), was, 0o600)
			}
		}
	}
	k.again()
	if k.state(v.ID) != Works {
		t.Error("the files are not as they were")
	}
}

// A stop halfway leaves the old file or the new one, and what could not be written does not count.
func TestStoppedWhileWriting(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	os.WriteFile(k.file(".new-123"), []byte(`{"tools":[{`), 0o600) // half a file of a stop
	k.again()
	if k.state(v.ID) != Works {
		t.Fatal("half a file counts")
	}
	was, _ := os.ReadFile(k.file(rulesName))
	aside := k.opt.Dir + "-aside"
	k.b.mu.Lock() // nothing else writes meanwhile
	err := os.Rename(k.opt.Dir, aside)
	os.WriteFile(k.opt.Dir, nil, 0o600) // a file where the folder was
	k.b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Set(v.ID, pc, once(v, "other", v.Actions[0].Sum)); err == nil {
		t.Error("it says that this was kept")
	}
	if now, _ := k.b.View(v.ID); now.Name != "Notes" || now.Seq != v.Seq {
		t.Errorf("%+v", now)
	}
	os.Remove(k.opt.Dir)
	os.Rename(aside, k.opt.Dir)
	if now, _ := os.ReadFile(k.file(rulesName)); !bytes.Equal(now, was) {
		t.Error("the file is another one")
	}
}

func TestTwoWindows(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	r := once(v, "shop", v.Actions[0].Sum)
	r.Name = "Papers"
	v, err := k.b.Set(v.ID, pc, r)
	if err != nil || v.Name != "Papers" {
		t.Fatal(err)
	}
	if _, err := k.b.Set(v.ID, By{"laptop", "Laptop"}, r); !errors.Is(err, ErrOld) {
		t.Error(err)
	}
	for name, x := range map[string]struct {
		change func(*Rules)
		want   error
	}{
		"no name":               {func(r *Rules) { r.Name = " " }, ErrName},
		"an older page":         {func(r *Rules) { r.Knows = 0 }, ErrOldApp},
		"a folder without name": {func(r *Rules) { r.Folders = []string{" "} }, ErrRules},
		"on and off":            {func(r *Rules) { r.Not = []string{"shop"} }, ErrRules},
		"no computer":           {func(r *Rules) { r.Computers = []string{""} }, ErrRules},
		"nobody":                {func(r *Rules) { r.Who = []Who{{"claude", "", []string{"x"}}} }, ErrRules},
		"an unknown choice":     {func(r *Rules) { r.Actions[v.Actions[0].Sum] = "always" }, ErrRules},
		"another list":          {func(r *Rules) { r.Actions["another"] = Off }, ErrOld},
		"direct elsewhere":      {func(r *Rules) { r.Computers, r.Direct = []string{"pc", "laptop"}, []string{"laptop"} }, ErrDirect},
	} {
		r := once(v, "shop", v.Actions[0].Sum)
		x.change(&r)
		if _, err := k.b.Set(v.ID, pc, r); err != x.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if now, _ := k.b.View(v.ID); now.Seq != v.Seq {
		t.Error("something that was refused changed it")
	}
	// Two at the same moment: one of them counts, and the other hears it.
	got := make(chan error, 2)
	for _, who := range []By{pc, {"laptop", "Laptop"}} {
		go func() { r := once(v, "shop"); r.Name = who.Name; _, err := k.b.Set(v.ID, who, r); got <- err }()
	}
	if a, b := <-got, <-got; (a == nil) == (b == nil) || cmp.Or(a, b) != ErrOld {
		t.Error(a, b)
	}
}

func TestNotes(t *testing.T) {
	k := newKit(t)
	a := Ask{Tool: "t", Action: "x", Sum: "s", Session: "one", Input: []byte(`{"a":1,"b":2}`)}
	if err := k.b.Note("1", a, false); err != nil {
		t.Fatal(err)
	}
	k.again()
	if k.b.Note("1", a, true) != ErrTwice || !k.b.Noted("1") {
		t.Error("the same call goes twice after a start")
	}
	same := a
	same.Input = []byte(` {"b": 2, "a": 1}`)
	if err := k.b.Note("2", same, false); err != ErrDoubt {
		t.Error("nobody asks about a call without an outcome:", err)
	}
	for name, change := range map[string]func(*Ask){"input": func(a *Ask) { a.Input = []byte(`{"a":2}`) }, "session": func(a *Ask) { a.Session = "two" }, "tool": func(a *Ask) { a.Tool = "u" }, "sum": func(a *Ask) { a.Sum = "z" }} {
		other := a
		change(&other)
		if err := k.b.Note("other "+name, other, false); err != nil {
			t.Error(name, err)
		}
	}
	if err := k.b.Note("3", same, true); err != nil {
		t.Error(err)
	}
	if k.b.Note("4", a, false) != ErrDoubt { // the second one has no outcome either
		t.Error("the doubt went away")
	}
	k.b.Ended("3", Done)
	if k.b.Note("4", a, false) != ErrDoubt { // that the service answered is not yet that the app has it
		t.Error("the doubt went away before the app has the outcome")
	}
	k.b.Told("3")
	k.again()
	if err := k.b.Note("5", a, false); err != nil {
		t.Error("it asks though all is known:", err)
	}
	if k.b.Noted("never") || k.b.Note("never", a, true) != ErrVoided {
		t.Error("a call that counts as never sent still goes")
	}
	k.at.goes(25 * time.Hour)
	k.b.Told("5")
	if err := k.b.Note("6", a, false); err != nil || len(k.b.sent.Calls) != 1 {
		t.Error("notes stay for ever", err, len(k.b.sent.Calls))
	}
}

// A yes for "once more" counts for one call that goes. If that one never went, the doubt about the
// first stays, so a third one asks too.
func TestADoubtStaysUntilTheNextOneWent(t *testing.T) {
	a := Ask{Tool: "t", Action: "x", Sum: "s", Session: "one", Input: []byte(`{"a":1}`)}
	for _, x := range []struct {
		end  string
		told bool
		want error
	}{{NotSent, false, ErrDoubt}, {NotDone, false, ErrDoubt}, {Unsure, false, ErrDoubt}, {Done, false, ErrDoubt}, {Done, true, nil}} {
		k := newKit(t)
		k.b.Note("1", a, false)
		k.b.Ended("1", Unsure)
		if err := k.b.Note("2", a, true); err != nil {
			t.Fatal(err)
		}
		k.b.Ended("2", x.end)
		if x.told {
			k.b.Told("2")
		}
		k.again()
		if err := k.b.Note("3", a, false); err != x.want {
			t.Errorf("after one that ended as %s, told %v: %v", x.end, x.told, err)
		}
	}
	// Two at once. The one that ends first says nothing of the one that still goes on.
	k := newKit(t)
	k.b.Note("1", a, false)
	k.b.Note("2", a, true)
	k.b.Ended("2", Done)
	k.b.Told("2")
	k.b.Ended("1", Unsure)
	if err := k.b.Note("3", a, false); err != ErrDoubt {
		t.Error("a call that went on lost its doubt:", err)
	}
	// Stopped before anybody knew how the second one ended: both stay in doubt.
	k = newKit(t)
	k.b.Note("1", a, false)
	k.b.Note("2", a, true)
	k.again()
	if err := k.b.Note("3", a, false); err != ErrDoubt {
		t.Error(err)
	}
}
