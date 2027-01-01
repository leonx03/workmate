package server

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

// toolNet is a server with the made-up service, a computer pc, a laptop and a phone.
type toolNet struct {
	*net
	made       *made.Service
	dir        string
	pc, laptop string
}

func toolHello() wire.Hello {
	may := func(id string) map[string]wire.Rule {
		return map[string]wire.Rule{id: {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes}, "none": {Use: wire.No}}
	}
	models := []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}}
	return wire.Hello{Folders: []string{"/home/me/Shop", "/home/me/Other"}, Live: []string{}, Addrs: []string{"addr-of-browser-on-pc"}, Tools: wire.ToolRules,
		Accounts: []wire.Account{{ID: "a", Name: "Work", Kind: wire.Claude, SignedIn: true, Sandbox: true, Models: models}, {ID: "none", Name: "None", Kind: wire.Claude, SignedIn: true, Sandbox: true, Models: models}},
		Rights:   []wire.Folder{{Path: "/home/me/Shop", Sandbox: true, Direct: true, Who: may("a")}, {Path: "/home/me/Other", Sandbox: true, Who: may("a")}}}
}

func newToolNet(t *testing.T) *toolNet {
	t.Helper()
	m, err := made.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	toolWay = &toolbox.Way{Dial: m.Dial, Roots: m.Roots()}
	t.Cleanup(func() { toolWay = nil })
	n := &toolNet{made: m, dir: t.TempDir()}
	n.net = newNetIn(t, n.dir)
	n.pc, n.laptop = n.join("pc", "key"), n.join("laptop", "key2")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	n.connect("pc", "key", toolHello())
	return n
}

// again starts the server again, on the same data. The sessions live went on at the pc.
func (n *toolNet) again(t *testing.T, live ...string) {
	t.Helper()
	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	h := toolHello()
	h.Live = append(h.Live, live...)
	n.connect("pc", "key", h)
}

func (n *toolNet) says(peer, key, method, path string, body, into any) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), peer, key, method, path, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	n.leaks(method+" "+path, string(b))
	if into != nil && resp.StatusCode == 200 {
		if err := json.Unmarshal(b, into); err != nil {
			n.t.Fatalf("%s: %s", path, b)
		}
	}
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func (n *toolNet) leaks(where, text string) {
	n.t.Helper()
	for _, v := range n.made.Values() {
		if strings.Contains(text, v) {
			n.t.Errorf("%s has a value of the sign-in", where)
		}
	}
}

const toolBack = "http://127.0.0.1:34567/tools/back"

// signs lets a person sign in, and gives what the browser brings back.
func (n *toolNet) signs(id string) map[string]string {
	n.t.Helper()
	var begun struct{ Page string }
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+id+"/begin", map[string]string{"back": toolBack}, &begun); code != 200 {
		n.t.Fatal(code, text)
	}
	to, err := n.made.Agree(begun.Page)
	if err != nil {
		n.t.Fatal(err)
	}
	q := to.Query()
	return map[string]string{"state": q.Get("state"), "code": q.Get("code"), "iss": q.Get("iss")}
}

func (n *toolNet) rules(v toolbox.View, folder string) toolbox.Rules {
	return toolbox.Rules{Seen: v.Seq, Knows: wire.ToolRules, Name: v.Name, Computers: v.Computers, Folders: []string{folder}, Who: []toolbox.Who{{Kind: wire.Claude, Name: "Work", Models: []string{"big-1"}}}, Actions: reading(v)}
}

// reading is how a tool begins: once for what reads, and the rest off.
func reading(v toolbox.View) map[string]toolbox.Choice {
	out := map[string]toolbox.Choice{}
	for _, x := range v.Actions {
		if out[x.Sum] = toolbox.Off; x.Kind == toolbox.Reads {
			out[x.Sum] = toolbox.Once
		}
	}
	return out
}

// tool adds one that reads in the folder shop.
func (n *toolNet) tool(name string) (v toolbox.View) {
	n.t.Helper()
	if code, text := n.says("pc", "key", "POST", "/api/tools", map[string]string{"address": n.made.Address(), "name": name}, &v); code != 200 {
		n.t.Fatal(code, text)
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools/finish", n.signs(v.ID), &v); code != 200 {
		n.t.Fatal(code, text)
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID, n.rules(v, "shop"), &v); code != 200 || v.State != toolbox.Works {
		n.t.Fatal(code, text)
	}
	return v
}

func (n *toolNet) list() (out toolList) {
	n.t.Helper()
	if code, text := n.says("phone", "", "GET", "/api/tools", nil, &out); code != 200 {
		n.t.Fatal(code, text)
	}
	return out
}

func TestToolsOnThePage(t *testing.T) {
	n := newToolNet(t)
	if n.srv.Empty() != true {
		t.Fatal("not empty at the start")
	}
	v := n.tool("Notes")
	if n.srv.Empty() {
		t.Error("a server with a tool counts as empty")
	}
	got := n.list()
	if len(got.Tools) != 1 || got.Tools[0].Host != made.Host || got.Rules != wire.ToolRules || got.May || got.Tools[0].Computers[0] != n.pc {
		t.Errorf("%+v", got)
	}
	var me struct{ Tools int }
	n.says("phone", "", "GET", "/api/me", nil, &me)
	if me.Tools != wire.ToolRules {
		t.Error("the server does not say which rules it knows")
	}
	if n.srv.state().Tools == 0 {
		t.Error("the page does not hear that something changed")
	}
	if code, _ := n.says("laptop", "key2", "POST", "/api/tools/"+v.ID, toolbox.Rules{Seen: 0, Knows: wire.ToolRules, Name: "Old", Folders: []string{"shop"}, Who: got.Tools[0].Who}, nil); code != 409 {
		t.Errorf("a change on an old state: %d", code)
	}
	n.again(t)
	if got := n.list(); len(got.Tools) != 1 || got.Tools[0].State != toolbox.Works {
		t.Errorf("after a start: %+v", got)
	}
	var gone struct{ Gone string }
	if code, _ := n.says("laptop", "key2", "DELETE", "/api/tools/"+v.ID, nil, &gone); code != 200 || gone.Gone != string(toolbox.GoneThere) || n.made.Good() != 0 || !n.srv.Empty() {
		t.Error(code, gone, n.made.Good())
	}
	for path, want := range map[string]int{"/api/tools/none": 409, "/api/tools/none/begin": 400, "/api/tools/none/same": 404, "/api/tools/none/ended": 404, "/api/tools/none/try": 404} {
		if code, _ := n.says("pc", "key", "POST", path, map[string]any{}, nil); code < 400 || code >= 500 {
			t.Errorf("%s: %d, and not some %d", path, code, want)
		}
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools", map[string]string{"address": "https://192.168.1.1/mcp", "name": "Home"}, nil); code != 400 || strings.Contains(text, "192.168") {
		t.Error(code, text)
	}
}

// Two windows that change a tool at once: one of them has to look again.
func TestTwoWindowsChangeATool(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	codes := make(chan int, 2)
	for i, who := range [][2]string{{"pc", "key"}, {"laptop", "key2"}} {
		r := n.rules(v, "shop")
		r.Name = []string{"One", "Two"}[i]
		go func() {
			resp := n.request(t.Context(), who[0], who[1], "POST", "/api/tools/"+v.ID, r)
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	if a, b := <-codes, <-codes; a+b != 200+409 {
		t.Error(a, b)
	}
	got := n.list().Tools[0]
	if got.Seq != v.Seq+1 || len(got.Last) == 0 || !strings.Contains(got.Last[0].What, "the name") || got.Last[0].Name == "" || got.Last[0].At == 0 {
		t.Errorf("%+v", got)
	}
}

// What a change of a tool may name, and what an app from before these rules gets.
func TestWhatAChangeOfAToolMayName(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	places := n.list().Places
	if len(places) != 2 || places[0].Name != "other" || places[1].Name != "shop" || len(places[1].Computers) != 1 || places[1].Computers[0] != n.pc {
		t.Errorf("%+v", places)
	}
	for name, x := range map[string]struct {
		code int
		f    func(*toolbox.Rules)
	}{
		"a phone":                      {409, func(r *toolbox.Rules) { r.Computers = append(r.Computers, n.list().Tools[0].Computers[0]+"x") }},
		"an app from before":           {409, func(r *toolbox.Rules) { r.Knows = 1 }},
		"directly on another computer": {403, func(r *toolbox.Rules) { r.Computers, r.Direct = []string{n.pc, n.laptop}, []string{n.laptop} }},
		"a choice that is none":        {400, func(r *toolbox.Rules) { r.Actions[v.Actions[0].Sum] = "always" }},
		"on and not on":                {400, func(r *toolbox.Rules) { r.Not = r.Folders }},
	} {
		r := n.rules(v, "shop")
		x.f(&r)
		if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID, r, nil); code != x.code || text == "" {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	// One that knows only the first rules goes on with what those can say, and not with more.
	h := toolHello()
	h.Tools = 1
	n.connect("pc", "key", h)
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offers := func() int {
		var out toolbox.Offers
		if code, text := n.says("pc", "key", "GET", "/api/app/tools?session="+id, nil, &out); code != 200 {
			t.Fatal(code, text)
		}
		return len(out.Offers)
	}
	if offers() != 1 {
		t.Error("an older app lost its tool")
	}
	r := n.rules(v, "shop")
	r.Actions[v.Actions[0].Sum] = toolbox.Each
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID, r, &v); code != 200 {
		t.Fatal(code, text)
	}
	if offers() != 0 {
		t.Error("an older app has a tool with a rule that it does not know")
	}
}

// Only the window of a computer adds or changes a tool. A phone, a browser and one beside an agent
// may only look, and a stranger not even that.
func TestToolsAreNotForAPhone(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	answer := n.signs(v.ID)
	seq := n.srv.tools.Seq()
	for _, peer := range []string{"phone", "browser-on-pc", "stranger"} {
		for _, x := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/api/tools", map[string]string{"address": n.made.Address(), "name": "More"}},
			{"POST", "/api/tools/finish", answer},
			{"POST", "/api/tools/" + v.ID, n.rules(v, "other")},
			{"DELETE", "/api/tools/" + v.ID, nil},
			{"POST", "/api/tools/" + v.ID + "/begin", map[string]string{"back": toolBack}},
			{"POST", "/api/tools/" + v.ID + "/same", map[string]any{"same": true}},
			{"POST", "/api/tools/" + v.ID + "/ended", map[string]any{"round": v.Round}},
			{"POST", "/api/tools/" + v.ID + "/try", nil},
			{"GET", "/api/app/tools?session=x", nil},
			{"POST", "/api/app/tools/calls", wire.ToolCall{}},
			{"GET", "/api/app/tools/calls/x", nil},
			{"DELETE", "/api/app/tools/calls/x", nil},
		} {
			if code, text := n.says(peer, "", x.method, x.path, x.body, nil); code != 403 {
				t.Errorf("%s: %s %s: %d %s", peer, x.method, x.path, code, text)
			}
		}
		if code, _ := n.says(peer, "", "GET", "/api/tools", nil, nil); (code == 200) == (peer == "stranger") {
			t.Errorf("%s looks: %d", peer, code)
		}
	}
	if n.srv.tools.Seq() != seq {
		t.Error("something changed")
	}
	// The answer of a sign-in is only for the computer that began it.
	if code, _ := n.says("laptop", "key2", "POST", "/api/tools/finish", answer, nil); code != 400 {
		t.Errorf("another computer finishes it: %d", code)
	}
}

func TestToolsOfAnUnlinkedComputer(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	if code := n.do("phone", "", "DELETE", "/api/devices/"+n.pc, nil); code != 204 {
		t.Fatal(code)
	}
	got := n.list()
	if len(got.Tools) != 1 || len(got.Tools[0].Computers) != 0 || got.Tools[0].State != toolbox.Works {
		t.Errorf("%+v", got)
	}
	if code, _ := n.says("pc", "key", "GET", "/api/tools", nil, nil); code != 403 {
		t.Errorf("it still looks: %d", code)
	}
	// Linked once more it begins without tools, and signs nobody in.
	pc := n.join("pc", "key")
	n.connect("pc", "key", toolHello())
	id := n.working(pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	var out toolbox.Offers
	n.says("pc", "key", "GET", "/api/app/tools?session="+id, nil, &out)
	if len(out.Offers) != 0 {
		t.Errorf("%+v", out)
	}
	// A stop between the two steps of unlinking: the next start does the rest.
	w := n.tool("More")
	if err := n.srv.devices.remove(pc); err != nil {
		t.Fatal(err)
	}
	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	for _, x := range n.list().Tools {
		if len(x.Computers) != 0 {
			t.Errorf("%s of %s is still on for %v", x.Name, v.ID+w.ID, x.Computers)
		}
	}
}

// Every device sees that an old access may still be open, and only a window says that it is not.
func TestTheMarkOfAnOldAccess(t *testing.T) {
	n := newToolNet(t)
	n.made.Set(func(s *made.Service) { s.NoRevoke = true })
	v := n.tool("Notes")
	if code, text := n.says("pc", "key", "POST", "/api/tools/finish", n.signs(v.ID), &v); code != 200 || !v.Old {
		t.Fatal(code, text)
	}
	path := "/api/tools/" + v.ID + "/ended"
	for _, peer := range []string{"phone", "browser-on-pc", "stranger"} {
		if code, _ := n.says(peer, "", "POST", path, map[string]any{"round": v.Round}, nil); code != 403 {
			t.Errorf("%s: %d", peer, code)
		}
	}
	if code, _ := n.says("pc", "key", "POST", path, map[string]any{"round": v.Round - 1}, nil); code != 409 {
		t.Errorf("about the sign-in before: %d", code)
	}
	if got := n.list().Tools[0]; !got.Old || got.Host != made.Host {
		t.Errorf("%+v", got)
	}
	if code, text := n.says("laptop", "key2", "POST", path, map[string]any{"round": v.Round}, nil); code != 200 || strings.Contains(text, `"old":`) || n.list().Tools[0].Old {
		t.Error(code, text)
	}
}

// No route gives a sign-in to anybody, whatever is asked. Each answer in these tests is looked
// at; this goes over all routes that there are.
func TestNoRouteGivesASignIn(t *testing.T) {
	n := newToolNet(t)
	n.made.Set(func(s *made.Service) { s.NoRevoke = true })
	v := n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	if code, text := n.says("pc", "key", "POST", "/api/tools/finish", n.signs(v.ID), &v); code != 200 || !v.Old { // with the mark of an old one
		t.Fatal(code, text)
	}
	n.signs(v.ID) // one that goes on
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range regexp.MustCompile(`HandleFunc\("GET (/api/[^"]*)"`).FindAllStringSubmatch(string(source), -1) {
		for _, x := range []string{v.ID, id} {
			path := strings.NewReplacer("{id}", x, "{account}", "a", "{file}", "x").Replace(r[1])
			for _, who := range [][2]string{{"pc", "key"}, {"laptop", "key2"}, {"phone", ""}} {
				if path == "/api/app/link" {
					continue // it ends the line of this computer
				}
				resp := n.request(t.Context(), who[0], who[1], "GET", path+"?session="+id, nil)
				stop := time.AfterFunc(100*time.Millisecond, func() { resp.Body.Close() }) // a line stays open
				b, _ := io.ReadAll(resp.Body)
				stop.Stop()
				resp.Body.Close()
				n.leaks("GET "+path, string(b))
			}
		}
	}
	b, _ := json.Marshal(n.srv.state())
	n.leaks("the state", string(b))
	filepath.WalkDir(n.dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(path)
			n.leaks(path, string(b))
		}
		return nil
	})
}

// A file with the tools that cannot be read gives no tools and says so. The server still starts,
// and leaves the file as it is.
func TestADamagedToolFile(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	n.srv.Close()
	path := filepath.Join(n.dir, "tools", "rules.json")
	os.WriteFile(path, []byte("{ no"), 0o600)
	n.net = newNetIn(t, n.dir)
	if got := n.list(); len(got.Tools) != 0 || got.Broken == "" || n.srv.Empty() {
		t.Errorf("%+v", got)
	}
	if code, _ := n.says("pc", "key", "POST", "/api/tools", map[string]string{"address": n.made.Address(), "name": "More"}, nil); code != http.StatusConflict {
		t.Error(code)
	}
	if b, _ := os.ReadFile(path); string(b) != "{ no" {
		t.Error("it was written over")
	}
}

// What a computer says of its own half is for the pages only: it gives nothing, and it goes when
// that computer is unlinked.
func TestWhatAComputerSaysOfItsHalf(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	on := func() toolbox.On { return n.list().Tools[0].On[n.pc] }
	if got := on(); got.Is != toolbox.IsUnknown {
		t.Errorf("%+v", got)
	}
	half := toolbox.Half{Names: []string{"shop"}, Accounts: []toolbox.Who{{Kind: wire.Claude, Name: "Work"}}}
	says := func(peer, key string, want int) {
		t.Helper()
		if code, text := n.says(peer, key, "POST", "/api/app/tools/here", half, nil); code != want {
			t.Fatal(peer, code, text)
		}
	}
	seq := n.srv.state().Tools
	says("phone", "", 403)
	says("pc", "key", 204)
	if got := on(); got.Is != toolbox.IsWaits || n.srv.state().Tools == seq {
		t.Errorf("%+v", got)
	}
	r := n.rules(v, "shop")
	r.Direct = []string{n.pc}
	half = half.Next(toolbox.Act{Computer: n.pc, Tool: toolbox.View{ID: v.ID, At: v.At, Round: v.Round, Actions: v.Actions}, Chose: r})
	says("pc", "key", 204)
	if got := on(); got.Is != toolbox.IsOn || got.Direct {
		t.Errorf("%+v", got)
	}
	// The laptop is not on the list, whatever it says.
	half.All = true
	says("laptop", "key2", 204)
	id := n.working(n.laptop, "/home/me/Shop", "a", "big", wire.Sandbox)
	var out toolbox.Offers
	n.says("laptop", "key2", "GET", "/api/app/tools?session="+id, nil, &out)
	if len(out.Offers) != 0 || len(n.list().Tools[0].On) != 1 {
		t.Errorf("%+v", out)
	}
	if code := n.do("phone", "", "DELETE", "/api/devices/"+n.pc, nil); code != 204 {
		t.Fatal(code)
	}
	if _, ok := n.srv.toolHalves.get(n.pc); ok {
		t.Error("it stays after unlinking")
	}
}
