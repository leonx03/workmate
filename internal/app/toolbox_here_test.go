package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// other is a second computer on the same server, that changes tools.
type other struct {
	*presses
	app *App
	id  string

	stop func() // it is off from then on
}

func (p *presses) laptop() other {
	p.t.Helper()
	self, err := os.Executable()
	ok(p.t, err)
	a, err := Open(Options{Dir: filepath.Join(p.t.TempDir(), "app"), Client: &http.Client{Transport: peer{"laptop", p.url}}, Agent: &agent.Host{Claude: self, Env: []string{actsAsAgent + "=" + filepath.Join(p.t.TempDir(), "heard")}}})
	ok(p.t, err)
	a.boxes.ready = true // no Docker
	a.keep(func(c *Config) { c.Name = "laptop" })
	stop := p.run(a)
	return other{p, a, a.ownID(), stop}
}

// does is what it asks of the server, as its window would or as a program there could.
func (o other) does(method, path string, body, out any) (int, string) {
	o.t.Helper()
	b, _ := json.Marshal(body)
	resp, code, err := o.app.fetch(o.t.Context(), method, path, bytes.NewReader(b))
	if err != nil {
		return code, err.Error()
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	if out != nil {
		if err := json.Unmarshal(text, out); err != nil {
			o.t.Fatal(path, string(text))
		}
	}
	return code, string(text)
}

// adds signs in at the service from there, and gives the tool as it is then.
func (o other) adds(name string) (v toolbox.View) {
	o.t.Helper()
	if code, text := o.does("POST", "/api/tools", map[string]string{"address": o.made.Address(), "name": name}, &v); code != 200 {
		o.t.Fatal(code, text)
	}
	return o.signs(v)
}

// signs signs in from there, also once more.
func (o other) signs(v toolbox.View) toolbox.View {
	o.t.Helper()
	var begun struct{ Page string }
	ask := func(path string, body, out any) {
		o.t.Helper()
		if code, text := o.does("POST", path, body, out); code != 200 {
			o.t.Fatal(path, code, text)
		}
	}
	ask("/api/tools/"+v.ID+"/begin", map[string]string{"back": "http://127.0.0.1:34567/tools/back"}, &begun)
	to, err := o.made.Agree(begun.Page)
	ok(o.t, err)
	q := to.Query()
	ask("/api/tools/finish", map[string]string{"state": q.Get("state"), "code": q.Get("code"), "iss": q.Get("iss")}, &v)
	return v
}

// sets changes the first tool from there, and gives it as it is then.
func (o other) sets(change func(*toolbox.Rules)) toolbox.View {
	o.t.Helper()
	v := o.page().Tools[0].View
	r := shownAs(v)
	change(&r)
	if code, text := o.does("POST", "/api/tools/"+v.ID, r, &v); code != 200 {
		o.t.Fatal(code, text)
	}
	return v
}

// shownAs is what a page sends for a tool that nobody changes.
func shownAs(v toolbox.View) toolbox.Rules {
	r := toolbox.Rules{Seen: v.Seq, Knows: wire.ToolRules, Name: v.Name, Computers: slices.Clone(v.Computers), Direct: slices.Clone(v.Direct), Folders: slices.Clone(v.Folders), Not: slices.Clone(v.Not), Who: slices.Clone(v.Who), Actions: map[string]toolbox.Choice{}}
	for _, a := range v.Actions {
		r.Actions[a.Sum] = a.Use
	}
	return r
}

func (p *presses) says200(path string, body any) {
	p.t.Helper()
	if code, text := p.does("POST", path, body, nil); code != 200 {
		p.t.Fatal(path, code, text)
	}
}

// atHand are the actions that a session of the pc has now.
func (p *presses) atHand(change func(*work)) int {
	p.t.Helper()
	w := p.app.works.get(p.id)
	change(&w)
	return len(p.app.toolsFor(p.t.Context(), p.id, w, 0))
}

func unchanged(*work)  {}
func directly(w *work) { w.Place = wire.Direct }

// A server or another computer that lists a tool for this one does not switch it on here.
func TestToolWithoutAYesHere(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	p.starts("c", "think")
	if p.atHand(unchanged) != 1 {
		t.Fatal("not even as it should be")
	}
	o := p.laptop()
	v = o.sets(func(r *toolbox.Rules) { r.Computers = []string{o.id} })
	if p.isHere().Is != toolbox.IsOff || p.atHand(unchanged) != 0 {
		t.Error("it is still on without a tick")
	}
	if err := p.app.yesHere.set(p.app.toolLink(), v.ID, nil); err != nil {
		t.Fatal(err)
	}
	v = o.sets(func(r *toolbox.Rules) { r.Computers = []string{o.id, p.app.ownID()} })
	if got := p.isHere(); got.Is != toolbox.IsWaits || p.atHand(unchanged) != 0 {
		t.Errorf("%+v", got)
	}
	// The phone hears of it too, and that the laptop did not say yes either.
	hears := func(want map[string]toolbox.Is) {
		t.Helper()
		eventually(t, "the phone hears how it is", func() bool {
			var got struct{ Tools []toolRow }
			p.do(p.phone, "GET", "/api/tools", nil, &got)
			is := map[string]toolbox.Is{}
			for id, x := range got.Tools[0].On {
				is[id] = x.Is
			}
			return maps.Equal(is, want)
		})
	}
	go p.app.tellTools(t.Context())
	hears(map[string]toolbox.Is{o.id: toolbox.IsWaits, p.app.ownID(): toolbox.IsWaits})
	p.says200("/app/tools/"+v.ID+"/here", shownAs(v))
	if got := p.isHere(); got.Is != toolbox.IsOn || p.atHand(unchanged) != 1 {
		t.Errorf("after a yes: %+v", got)
	}
	hears(map[string]toolbox.Is{o.id: toolbox.IsWaits, p.app.ownID(): toolbox.IsOn})
	// "Not here" takes the tick away, also of a tool that was only made wider.
	v = o.sets(func(r *toolbox.Rules) { r.Actions[v.Actions[0].Sum] = toolbox.Itself })
	r := shownAs(v)
	r.Computers = []string{o.id}
	p.says200("/app/tools/"+v.ID, r)
	if got := p.page().Tools[0]; got.On[p.app.ownID()].Is != toolbox.IsOff || len(p.app.yesHere.of(p.app.toolLink()).Tools) != 0 || p.atHand(unchanged) != 0 {
		t.Errorf("%+v", got)
	}
}

// What another computer makes wider after a yes here waits, and what it makes stricter counts at once.
func TestWhatAnotherComputerMakesWider(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	p.starts("c", "think")
	o := p.laptop()
	reads := v.Actions[slices.IndexFunc(v.Actions, func(r toolbox.Rule) bool { return r.Reads })].Sum
	second := func(w *work) { w.Account = "d" }
	// By itself, all other actions, another account, and work directly on this computer.
	v = o.sets(func(r *toolbox.Rules) {
		for sum := range r.Actions {
			r.Actions[sum] = toolbox.Itself
		}
		r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	})
	got := p.isHere()
	if got.Is != toolbox.IsMore || len(got.Actions) != len(v.Actions) || len(got.Who) != 1 || got.Who[0].Name != "Second" {
		t.Errorf("%+v", got)
	}
	offers := p.app.toolsOffered(t.Context(), p.id, p.app.works.get(p.id), 0).offers
	for _, x := range offers {
		want := toolbox.Off
		if x.Action.Sum == reads {
			want = toolbox.Once // as it was said here
		}
		if got := p.app.mayHere(p.app.works.get(p.id), x); got != want || x.Use != toolbox.Itself {
			t.Errorf("%s: %s, not %s", x.As, got, want)
		}
	}
	if p.atHand(unchanged) != 1 || p.atHand(second) != 0 {
		t.Error("what is wider counts here")
	}
	if code, _ := o.does("POST", "/api/tools/"+v.ID, func() toolbox.Rules { r := shownAs(v); r.Direct = []string{p.app.ownID()}; return r }(), nil); code != 403 {
		t.Errorf("another computer switches on direct work here: %d", code)
	}
	// Something else that is changed here does not take that along.
	r := shownAs(v)
	r.Name = "My notes"
	p.says200("/app/tools/"+v.ID, r)
	if got := p.isHere(); got.Is != toolbox.IsMore || p.atHand(unchanged) != 1 {
		t.Errorf("another name is a yes to all: %+v", got)
	}
	v = p.page().Tools[0].View
	r = shownAs(v)
	r.Direct = []string{p.app.ownID()}
	if code, text := p.does("POST", "/app/tools/"+v.ID, r, nil); code != 409 || text != errToolWaits.Error() {
		t.Error(code, text)
	}
	v = o.sets(func(r *toolbox.Rules) { r.Actions[reads] = toolbox.Off })
	if p.atHand(unchanged) != 0 {
		t.Error("what is stricter does not count at once")
	}
	// A yes to an older state than there is now says nothing.
	was := shownAs(v)
	was.Seen--
	if code, _ := p.does("POST", "/app/tools/"+v.ID+"/here", was, nil); code != 409 {
		t.Errorf("a yes to what was there before: %d", code)
	}
	p.says200("/app/tools/"+v.ID+"/here", shownAs(v))
	if got := p.isHere(); got.Is != toolbox.IsOn {
		t.Errorf("%+v", got)
	}
}

// The switch covers what other computers add and change, and never work directly on this one.
func TestTheSwitchForOtherComputers(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	p.starts("c", "think")
	if err := p.app.yesHere.set(p.app.toolLink(), v.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := p.page(); got.All || got.Asked {
		t.Errorf("%+v", got)
	}
	p.says200("/app/tools/all", map[string]bool{"on": false})
	if got := p.page(); got.All || !got.Asked || p.atHand(unchanged) != 0 {
		t.Errorf("%+v", got)
	}
	p.says200("/app/tools/all", map[string]bool{"on": true})
	if got := p.isHere(); got.Is != toolbox.IsOn || got.Direct || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", got)
	}
	o := p.laptop()
	o.sets(func(r *toolbox.Rules) {
		for sum := range r.Actions {
			r.Actions[sum] = toolbox.Once
		}
	})
	if n := p.atHand(unchanged); n < 2 || p.atHand(directly) != 0 {
		t.Errorf("%d actions, and directly %d", n, p.atHand(directly))
	}
	p.says200("/app/tools/all", map[string]bool{"on": false})
	if got := p.isHere(); got.Is != toolbox.IsWaits || p.atHand(unchanged) != 0 {
		t.Errorf("after it goes off: %+v", got)
	}
	// An agent that has the mouse does not press it.
	p.app.guard(1)
	defer p.app.guard(-1)
	for path, body := range map[string]any{"/app/tools/all": map[string]bool{"on": true}, "/app/tools/" + v.ID + "/here": shownAs(v)} {
		if code, _ := p.does("POST", path, body, nil); code != 403 {
			t.Errorf("%s: %d", path, code)
		}
	}
}

// Directly on this computer is a yes of its own, for one tool.
func TestAToolDirectlyOnThisComputer(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	if err := p.app.Change("me", true, false, wire.Change{Folder: p.work, What: wire.Direct, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	p.starts("c", "think")
	r := shownAs(v)
	me := p.app.ownID()
	r.Direct = []string{me}
	lets := func(change func(*work)) toolbox.Choice {
		w := p.app.works.get(p.id)
		change(&w)
		return p.app.mayHere(w, toolbox.Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: []string{"work", "elsewhere"}, Use: toolbox.Once, Action: v.Actions[slices.IndexFunc(v.Actions, func(r toolbox.Rule) bool { return r.Reads })].Action})
	}
	if lets(unchanged) != toolbox.Once || lets(directly) != toolbox.Off {
		t.Fatal("it works directly without a word")
	}
	p.says200("/app/tools/"+v.ID, r)
	if lets(directly) != toolbox.Once || !p.isHere().Direct {
		t.Error("it does not work directly")
	}
	// A yes for something wider keeps it, and does not give it.
	v = p.page().Tools[0].View
	p.says200("/app/tools/"+v.ID+"/here", shownAs(v))
	if lets(directly) != toolbox.Once {
		t.Error("a yes for all took it away")
	}
	r = shownAs(v)
	r.Direct = nil
	p.says200("/app/tools/"+v.ID, r)
	v = p.page().Tools[0].View
	r = shownAs(v)
	r.Direct = []string{me}
	p.says200("/app/tools/"+v.ID+"/here", r)
	if lets(directly) != toolbox.Off || p.isHere().Direct {
		t.Error("Use here gave more than the sandbox")
	}
}

// Linked later, unlinked and linked again: the ID can be the same, and what counted before does not.
func TestToolOnAComputerThatIsLinkedAgain(t *testing.T) {
	p := newPresses(t)
	v, r := p.adds("Notes")
	if err := p.app.yesHere.change(p.app.toolLink(), func(f *toolFile) bool { f.All = true; return true }); err != nil {
		t.Fatal(err)
	}
	o := p.laptop()
	o.sets(func(r *toolbox.Rules) { r.Computers = append(r.Computers, o.id) })
	me, link := p.app.ownID(), p.app.toolLink()
	time.Sleep(5 * time.Millisecond) // the time of linking is in milliseconds
	if code, text := p.do(p.phone, "DELETE", "/api/devices/"+me, nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	eventually(t, "the app is linked again", func() bool {
		p.approveAll()
		return p.app.LinkState() == Linked && p.app.toolLink() != link
	})
	if p.app.ownID() != me {
		t.Log("it has another ID now")
	}
	if got := p.isHere(); got.Is != toolbox.IsOff || p.page().All {
		t.Errorf("%+v", got)
	}
	o.sets(func(x *toolbox.Rules) {
		*x = r
		x.Seen = p.page().Tools[0].Seq
		x.Computers = []string{o.id, p.app.ownID()}
	})
	if got := p.isHere(); got.Is != toolbox.IsWaits {
		t.Errorf("the yes of before counts again: %+v, %s", got, v.ID)
	}
	// Removed and added again it is another tool.
	was := p.page().Tools[0].View
	p.says200("/app/tools/"+was.ID+"/here", shownAs(was))
	if code, _ := p.does("DELETE", "/app/tools/"+was.ID, nil, nil); code != 200 {
		t.Fatal(code)
	}
	again, _ := p.adds("Notes")
	if again.ID == was.ID || again.At != was.At {
		t.Errorf("%s %s", again.ID, was.ID)
	}
	if err := p.app.yesHere.change(p.app.toolLink(), func(f *toolFile) bool {
		f.Tools = map[string]toolbox.Yes{was.ID: toolbox.YesTo(was, shownAs(was), false)}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if got := p.isHere(); got.Is != toolbox.IsWaits {
		t.Errorf("a yes for the one of before: %+v", got)
	}
}

// Which file counts for which link.
func TestTheFileOfThisComputer(t *testing.T) {
	linked := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	now := toolLink{"here", linked.UnixMilli()}
	part1 := `{"link":"here","tools":{"a":{"at":"x","round":2,"folders":["work"],"who":[{"kind":"claude","name":"Seat","models":["big-1"]}],"sums":["s"]}}}`
	part2 := strings.Replace(part1, `"link":"here"`, `"link":"here","all":true,"since":`+fmt.Sprint(now.since), 1)
	for name, x := range map[string]struct {
		text    string
		written time.Time
		link    toolLink
		want    int
	}{
		"as part 1 wrote it":              {part1, linked.Add(time.Minute), now, 1},
		"of part 1, from before the link": {part1, linked.Add(-time.Minute), now, 0},
		"a server that says no time":      {part1, linked.Add(-time.Minute), toolLink{"here", 0}, 1},
		"as it is now":                    {part2, linked.Add(-time.Minute), now, 1},
		"linked again":                    {part2, linked.Add(time.Minute), toolLink{"here", now.since + 1}, 0},
		"another server":                  {part2, linked.Add(time.Minute), toolLink{"there", now.since}, 0},
		"no server yet":                   {part2, linked.Add(time.Minute), toolLink{}, 0},
		"half a file":                     {part2[:len(part2)-9], linked.Add(time.Minute), now, 0},
		"without tools":                   {`{"link":"here","all":true}`, linked.Add(time.Minute), now, 0},
	} {
		h := toolsHere{path: filepath.Join(t.TempDir(), "toolbox.json")}
		ok(t, os.WriteFile(h.path, []byte(x.text), 0o600))
		ok(t, os.Chtimes(h.path, x.written, x.written))
		got := h.of(x.link)
		if len(got.Tools) != x.want || got.All != (x.want == 1 && x.text == part2) {
			t.Errorf("%s: %+v", name, got)
		}
		if y := got.Tools["a"]; x.want == 1 && (y.Uses["s"] != toolbox.Once || y.Direct || len(y.Folders) != 1) {
			t.Errorf("%s: %+v", name, y)
		}
		if b, _ := os.ReadFile(h.path); string(b) != x.text {
			t.Errorf("%s: only reading wrote it", name)
		}
	}
}

// A tool that was added on one computer works on a second one after a yes there: without signing in
// again, while the first one is off, and also after the sign-in renewed itself three times.
func TestASecondComputerUsesATool(t *testing.T) {
	p := newPresses(t)
	o := p.laptop()
	r := rulesOf(o.adds("Notes"))
	r.Computers = []string{o.id, p.app.ownID()}
	v := p.page().Tools[0].View
	for _, a := range v.Actions {
		if a.Name == "make_note" {
			r.Actions[a.Sum] = toolbox.Each
		}
	}
	r.Seen = v.Seq
	if code, text := o.does("POST", "/api/tools/"+v.ID, r, &v); code != 200 {
		t.Fatal(code, text)
	}
	o.stop()

	// Nothing here before the yes, and then the same tool, without a page of the service.
	if got := p.isHere(); got.Is != toolbox.IsWaits {
		t.Fatalf("%+v", got)
	}
	p.starts("c", "think")
	if n := p.atHand(unchanged); n != 0 {
		t.Errorf("%d actions without a yes", n)
	}
	p.says200("/app/tools/"+v.ID+"/here", shownAs(v))
	p.listed(2)
	if len(p.pages) != 0 {
		t.Error("it opened the page of the service")
	}
	got := p.uses(seeks, `{"words":"tea"}`)
	p.says(p.asked(1), true)
	if r := p.hears(got); !r.OK {
		t.Fatalf("%+v", r)
	}
	for i := range 3 {
		p.made.Expire()
		if r := p.hears(p.uses(seeks, `{"words":"tea"}`)); r.OK || !strings.Contains(r.Text, "you can try once more") {
			t.Fatalf("with a sign-in that is over: %+v", r) // no call goes a second time by itself
		}
		if r := p.hears(p.uses(seeks, `{"words":"tea"}`)); !r.OK || p.made.Renewals() != i+1 {
			t.Fatalf("after renewal %d: %+v, %d", i+1, r, p.made.Renewals())
		}
	}
	got = p.uses("notes__make_note", `{"title":"a","text":"b"}`)
	p.says(p.asked(2), true)
	if r := p.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	p.calls(5)

	// The other one changes nothing by being linked away.
	if code, text := p.do(p.phone, "DELETE", "/api/devices/"+o.id, nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	if r := p.hears(p.uses(seeks, `{"words":"milk"}`)); !r.OK {
		t.Errorf("without the computer that added it: %+v", r)
	}
}

// A change of something else in this window is no yes to what another computer made wider: not to
// what waits only for work directly here, and not to what does not wait because this computer has no
// such folder yet, or because the switch covers it.
func TestAnotherChangeHereIsNoYesToTheRest(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: p.work, What: wire.Direct, To: wire.Yes}))
	p.starts("c", "think")
	o, me := p.laptop(), p.app.ownID()
	renames := func(name string) {
		t.Helper()
		r := shownAs(p.page().Tools[0].View)
		if p.isHere().Direct {
			r.Direct = []string{me}
		} else {
			r.Direct = nil
		}
		r.Name = name
		p.says200("/app/tools/"+v.ID, r)
	}
	wider := func() {
		o.sets(func(r *toolbox.Rules) {
			for sum := range r.Actions {
				r.Actions[sum] = toolbox.Itself
			}
		})
	}
	direct := func() (n int) {
		w := p.app.works.get(p.id)
		w.Place = wire.Direct
		for _, a := range p.page().Tools[0].Actions {
			if p.app.mayHere(w, toolbox.Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: []string{"work"}, Use: toolbox.Itself, Action: a.Action}) != toolbox.Off {
				n++
			}
		}
		return n
	}
	r := shownAs(v)
	r.Direct = []string{me}
	p.says200("/app/tools/"+v.ID, r)
	p.says200("/app/tools/all", map[string]bool{"on": true})
	wider()
	if got := p.isHere(); got.Is != toolbox.IsMore || !got.Only || direct() != 1 {
		t.Fatalf("%+v, and %d directly", got, direct())
	}
	renames("My notes")
	if got := p.isHere(); got.Is != toolbox.IsMore || !got.Only || !got.Direct || direct() != 1 {
		t.Errorf("another name lets more work directly: %+v, %d", got, direct())
	}
	p.says200("/app/tools/"+v.ID+"/here", func() toolbox.Rules { r := shownAs(p.page().Tools[0].View); r.Direct = []string{me}; return r }())
	if got := p.isHere(); got.Is != toolbox.IsOn || direct() != 2 {
		t.Errorf("after Use here: %+v, %d", got, direct())
	}

	// A folder that only the laptop has waits as soon as this computer gets it too.
	music := filepath.Join(o.t.TempDir(), "music")
	ok(t, os.MkdirAll(music, 0o700))
	ok(t, o.app.LinkFolder(music))
	eventually(t, "the server knows that folder", func() bool {
		return strings.Contains(string(p.page().Places), `"music"`)
	})
	o.sets(func(r *toolbox.Rules) { r.Folders = append(r.Folders, "music") })
	if got := p.isHere(); got.Is != toolbox.IsOn {
		t.Fatalf("%+v", got)
	}
	renames("Notes")
	own := filepath.Join(t.TempDir(), "music")
	ok(t, os.MkdirAll(own, 0o700))
	ok(t, p.app.LinkFolder(own))
	if got := p.isHere(); got.Is != toolbox.IsMore || !slices.Equal(got.Folders, []string{"music"}) {
		t.Errorf("another name is a yes for a folder that was not here: %+v", got)
	}

	// What only the switch covers waits again when that goes off.
	r = shownAs(p.page().Tools[0].View)
	r.Direct, r.Folders = nil, []string{"work"}
	for sum := range r.Actions {
		r.Actions[sum] = toolbox.Each
	}
	p.says200("/app/tools/"+v.ID, r)
	p.says200("/app/tools/"+v.ID+"/here", shownAs(p.page().Tools[0].View))
	wider()
	renames("My notes")
	if got := p.isHere(); got.Is != toolbox.IsOn {
		t.Fatalf("%+v", got)
	}
	p.says200("/app/tools/all", map[string]bool{"on": false})
	if got := p.isHere(); got.Is != toolbox.IsMore || len(got.Actions) != 2 {
		t.Errorf("another name is a yes to what the switch covered: %+v", got)
	}
}

// A yes for a tool says nothing beforehand of a folder that a phone made and in which nobody chose the
// tool yet.
func TestAYesForAToolIsNoneForAFolderOfAPhone(t *testing.T) {
	p := newPresses(t)
	v, _ := p.adds("Notes")
	own := filepath.Join(t.TempDir(), "music")
	ok(t, os.MkdirAll(own, 0o700))
	ok(t, p.app.LinkFolder(own))
	ok(t, p.app.keep(func(c *Config) { c.madeByPhone(own, true) }))
	r := shownAs(v)
	r.Name = "My notes"
	p.says200("/app/tools/"+v.ID, r)
	p.says200("/app/tools/"+v.ID+"/here", shownAs(p.page().Tools[0].View))
	p.says200("/app/tools/all", map[string]bool{"on": true})
	p.laptop().sets(func(r *toolbox.Rules) { r.Folders = append(r.Folders, "music") })
	if got := p.isHere(); got.Is != toolbox.IsMore || !slices.Equal(got.Made, []string{"music"}) {
		t.Errorf("%+v", got)
	}
	p.says200("/app/tools/"+v.ID+"/here", shownAs(p.page().Tools[0].View))
	if got := p.isHere(); got.Is != toolbox.IsOn {
		t.Errorf("after a yes: %+v", got)
	}
}

// While one computer still asks whether this is the same account, another one can say yes. After
// "Another account" none of those counts, however it was given.
func TestAYesBeforeAnotherAccount(t *testing.T) {
	for name, says := range map[string]func(p *presses, v toolbox.View){
		"another name": func(p *presses, v toolbox.View) {
			r := shownAs(v)
			r.Name = "My notes"
			p.says200("/app/tools/"+v.ID, r)
		},
		"Use here": func(p *presses, v toolbox.View) { p.says200("/app/tools/"+v.ID+"/here", shownAs(v)) },
		"the switch": func(p *presses, v toolbox.View) {
			ok(p.t, p.app.keep(func(c *Config) { c.madeByPhone(p.work, true) }))
			p.says200("/app/tools/all", map[string]bool{"on": true})
		},
		"an older app": func(p *presses, v toolbox.View) { // it writes the number of the sign-in that it sees
			y := toolbox.YesTo(v, shownAs(v), false)
			y.Sums, y.Uses = slices.Collect(maps.Keys(y.Uses)), nil
			ok(p.t, p.app.yesHere.set(p.app.toolLink(), v.ID, &y))
		},
	} {
		for _, same := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, same %v", name, same), func(t *testing.T) {
				p := newPresses(t)
				p.adds("Notes")
				p.starts("c", "think")
				o := p.laptop()
				v := o.sets(func(r *toolbox.Rules) { r.Computers = append(r.Computers, o.id) })
				v = o.signs(v)
				if v.State != toolbox.Same {
					t.Fatalf("%+v", v)
				}
				says(p, v)
				v = p.page().Tools[0].View
				if code, text := o.does("POST", "/api/tools/"+v.ID+"/same", map[string]any{"seen": v.Seq, "same": same}, &v); code != 200 {
					t.Fatal(code, text)
				}
				if same {
					if got := p.isHere(); got.Is != toolbox.IsOn || p.atHand(unchanged) != 1 {
						t.Errorf("with the same account: %+v", got)
					}
					return
				}
				o.sets(func(r *toolbox.Rules) { *r = rulesOf(v) })
				want := toolbox.IsWaits
				if name == "the switch" { // that covers the tool, and not the folder of the phone
					want = toolbox.IsMore
				}
				if got := p.isHere(); got.Is != want || p.atHand(unchanged) != 0 {
					t.Errorf("a yes from before counts for another account: %+v, %d actions", got, p.atHand(unchanged))
				}
			})
		}
	}
}

// A server of part 1 has yeses for one sign-in, and only what reads.
func TestAnOlderServerWithTools(t *testing.T) {
	got := offersOf(toolbox.Offers{Rules: 1, Offers: []toolbox.Offer{{Round: 3, Use: toolbox.Once}}})
	if len(got) != 1 || got[0].Since != 3 || got[0].Group != toolbox.Reads {
		t.Errorf("%+v", got)
	}
	p := newPresses(t)
	p.app.toolRules.Store(1)
	if code, text := p.does("GET", "/app/tools", nil, nil); code != http.StatusNotImplemented || text != errToolOld.Error() {
		t.Error(code, text)
	}
}

// A folder that a phone renames or makes gets no tools of its own by that. One that is renamed in the
// window keeps them.
func TestToolsAndANewNameForAFolder(t *testing.T) {
	quickShifts(t)
	x := newRenaming(t)
	from, to := filepath.Base(x.from), filepath.Base(x.to)
	x.app.toolRules.Store(wire.ToolRules)
	folders := func(name string) []string { return []string{"other", name} }
	keeps := func(name string) {
		t.Helper()
		ok(t, x.app.yesHere.set(x.app.toolLink(), "a", &toolbox.Yes{At: "x", Folders: folders(name), Not: []string{name + "/part"}, Uses: map[string]toolbox.Choice{"s": toolbox.Once}}))
	}
	keeps(from)
	if got := x.app.toolHalf().Names; !slices.Contains(got, from) {
		t.Fatalf("the test names it otherwise: %q", got)
	}
	if w := x.byPhone().renames(x.from, wire.Renaming{Name: to}); w.Phase != wire.WishDone {
		t.Fatalf("%+v", w)
	}
	h := x.app.toolHalf()
	y := h.Tools["a"]
	if ids, is := h.Made[to]; !is || len(ids) != 0 || !slices.Equal(y.Folders, folders(from)) || !slices.Equal(y.Not, []string{to + "/part"}) {
		t.Errorf("by a phone: %+v", h)
	}
	o := toolbox.Offer{Tool: "a", At: "x", Folder: []string{to}, Use: toolbox.Once, Action: toolbox.Action{Sum: "s"}}
	s := toolbox.Session{Folder: to, Kind: "claude", Account: "Seat", Model: "big", Sandbox: true}
	if h.All = true; h.Lets(o, s) != toolbox.Off {
		t.Error("a name from a phone gives a tool")
	}
	ok(t, x.app.keep(func(c *Config) { c.saysYesByPhone(toolbox.View{ID: "a"}, []string{to}) }))
	if h = x.app.toolHalf(); h.Lets(o, s) != toolbox.Off { // the yes itself is still for the old name
		t.Error("the switch is off, and the yes was for another name")
	}
	if h.All = true; h.Lets(o, s) != toolbox.Once {
		t.Error("it stays off after a yes")
	}
	// Back in the window, that is a word of a person here.
	x.turnsRound()
	keeps(to)
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	h = x.app.toolHalf()
	if len(h.Made) != 0 || !slices.Equal(h.Tools["a"].Folders, folders(from)) {
		t.Errorf("in the window: %+v", h)
	}
	// Linked in the window after a phone made it.
	ok(t, x.app.keep(func(c *Config) { c.madeByPhone(x.to, true) }))
	ok(t, x.app.LinkFolder(x.to))
	if by := x.app.Config().ByPhone; len(by) != 0 {
		t.Errorf("%+v", by)
	}
}
