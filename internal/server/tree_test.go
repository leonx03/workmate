package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// The names of the repositories pass through: only for a person who asks, and nothing of
// them stays.
func TestTheRepositoriesOfAComputer(t *testing.T) {
	var logged bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("other", "key2")
	n.join("phone", "")
	n.join("browser", "")
	zero := int64(0)
	h := withFolder(&zero)
	h.Addrs, h.Looks = []string{"addr-of-browser"}, true
	at := "/api/repos?computer=" + pc + "&folder=" + url.QueryEscape("/home/me/Shop/in")
	if got := n.do("phone", "", "GET", at, nil); got != 409 {
		t.Errorf("a computer that is off: %d", got)
	}
	n.connect("pc", "key", h)
	if code, why := n.text("phone", "GET", at, nil); code != 409 || strings.TrimSpace(why) != "Update Workmate on pc first." {
		t.Errorf("an older app: %d %q", code, why)
	}
	h.Gets = true
	cmds, _ := n.connect("pc", "key", h)
	if x := command(t, cmds); x.Type != wire.Arrivals || len(x.Only) > 0 {
		t.Errorf("%+v", x)
	}
	if st := n.srv.state(); !st.Computers[0].Gets && !st.Computers[1].Gets {
		t.Error("the page does not hear that it can")
	}
	for who, key := range map[string]string{"stranger": "", "browser": "", "other": "key2"} {
		if got := n.do(who, key, "GET", at, nil); got != 403 {
			t.Errorf("%s sees the list: %d", who, got)
		}
	}
	if got := n.do("phone", "", "GET", "/api/repos?computer="+pc+"&folder=/elsewhere", nil); got != 400 {
		t.Errorf("a folder that is not linked: %d", got)
	}

	list := &wire.GitHub{Signed: true, Repos: []wire.OnGitHub{{Name: "me/very-secret", About: "a-plan", Private: true}}, Here: map[string]string{"me/very-secret": "/home/me/Shop/x"}}
	for _, c := range []struct{ who, key, more, text string }{{"phone", "", "", ""}, {"pc", "key", "", ""}, {"phone", "", "&repo=me%2Ftyped", "me/typed"}} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			x := command(t, cmds)
			if x.Type != wire.Repos || x.Folder != "/home/me/Shop/in" || x.Text != c.text {
				t.Errorf("%+v", x)
			}
			n.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: x.ID, Folders: []wire.Entry{}, GitHub: list})
		}()
		resp := n.request(t.Context(), c.who, c.key, "GET", at+c.more, nil)
		var got wire.Looked
		json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		<-done
		if resp.StatusCode != 200 || !reflect.DeepEqual(got.GitHub, list) || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %s %+v", c.who, resp.Status, got.GitHub)
		}
	}
	go func() { // as many as GitHub gives, with what they are about
		x := command(t, cmds)
		big := wire.GitHub{Signed: true, Repos: slices.Repeat([]wire.OnGitHub{{Name: "me/x", About: strings.Repeat("x", 1500)}}, 1000)}
		n.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: x.ID, Folders: []wire.Entry{}, GitHub: &big})
	}()
	if got := n.do("phone", "", "GET", at, nil); got != 200 {
		t.Errorf("a long list: %d", got)
	}
	old, begin := reposTime, time.Now()
	reposTime = 20 * time.Millisecond
	if got := n.do("phone", "", "GET", at, nil); got != 504 || time.Since(begin) > 10*time.Second {
		t.Errorf("no answer: %d after %s", got, time.Since(begin))
	}
	reposTime = old

	state, _ := json.Marshal(n.srv.state())
	_, diagnosis := n.text("phone", "GET", "/api/diagnostics", nil)
	for what, text := range map[string]string{"the log": logged.String(), "the state": string(state), "the diagnosis": diagnosis} {
		if strings.Contains(text, "secret") || strings.Contains(text, "a-plan") {
			t.Errorf("%s has a name of the list", what)
		}
	}
	for name, text := range all(t, n.srv.opt.Dir) {
		if strings.Contains(text, "secret") || strings.Contains(text, "a-plan") {
			t.Errorf("%s keeps a name of the list", name)
		}
	}
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	if len(n.srv.looking) > 0 {
		t.Error("a question stays open")
	}
}

func TestLookingOnTheDiskOfAComputer(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("other", "key2")
	n.join("phone", "")
	zero := int64(0)
	h := withFolder(&zero)
	h.Rights = []wire.Folder{{Path: `D:\Work`, Root: true, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": rights.Default, "b": {Use: wire.No}}}, {Path: `D:\Work\Client`, Sandbox: true, Direct: true, Who: map[string]wire.Rule{"a": {Use: wire.No}, "b": rights.Default}}}
	at := func(folder string) string {
		return "/api/folders?computer=" + pc + "&folder=" + url.QueryEscape(folder)
	}
	if got := n.do("phone", "", "GET", at(`D:\Work`), nil); got != 409 {
		t.Errorf("a computer that is off: %d", got)
	}
	n.connect("pc", "key", h)
	if got := n.do("phone", "", "GET", at(`D:\Work`), nil); got != 400 {
		t.Errorf("an app that does not know the question: %d", got)
	}
	h.Looks = true
	cmds, _ := n.connect("pc", "key", h)
	for _, f := range []string{`D:\`, `D:\Work\..\Other`, `D:\Workshop`, `C:\Work`, ""} {
		if got := n.do("phone", "", "GET", at(f), nil); got != 400 {
			t.Errorf("%q: %d", f, got)
		}
	}
	if got := n.do("stranger", "", "GET", at(`D:\Work`), nil); got != 403 {
		t.Errorf("a device that is not linked: %d", got)
	}

	// Only the computer that was asked can answer.
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		c := command(t, cmds)
		if c.Type != wire.Make || c.Folder != `D:\Work\private` || c.Text != "site" {
			t.Errorf("%+v", c)
		}
		n.do("other", "key2", "POST", "/api/app/looked", wire.Looked{ID: c.ID, Path: "wrong"})
		n.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: c.ID, Path: `D:\Work\private\site`, Folders: []wire.Entry{{Name: "site"}}})
		c = command(t, cmds)
		n.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: c.ID, Problem: "access is denied"})
	}()
	resp := n.request(t.Context(), "phone", "", "POST", "/api/folders/new", map[string]string{"computer": pc, "folder": `D:\Work\private`, "name": "site"})
	var got wire.Looked
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if resp.StatusCode != 200 || got.Path != `D:\Work\private\site` || len(got.Folders) != 1 {
		t.Errorf("%s %+v", resp.Status, got)
	}
	if got := n.do("phone", "", "GET", at(`D:\Work`), nil); got != 400 {
		t.Errorf("a problem on the disk: %d", got)
	}
	<-answered

	// What a folder has to do with GitHub goes along if the page asks for it, and
	// nothing else that somebody puts there. An older app does not tell it.
	for _, c := range []struct {
		ask, text string
		about     *wire.About
	}{{"", "", nil}, {"&about=github", wire.AskGitHub, &wire.About{Git: true, Repos: []string{"example/site"}}}, {"&about=unsent", wire.AskUnsent, &wire.About{Git: true, Only: &wire.Only{Files: 2}}}, {"&about=else", "", nil}, {"&about=github", wire.AskGitHub, nil}} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			x := command(t, cmds)
			if x.Type != wire.Look || x.Text != c.text {
				t.Errorf("%q: %+v", c.ask, x)
			}
			n.do("pc", "key", "POST", "/api/app/looked", wire.Looked{ID: x.ID, Folders: []wire.Entry{}, About: c.about})
		}()
		resp := n.request(t.Context(), "phone", "", "GET", at(`D:\Work`)+c.ask, nil)
		var got wire.Looked
		json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		<-done
		if resp.StatusCode != 200 || !reflect.DeepEqual(got.About, c.about) {
			t.Errorf("%q: %s %+v", c.ask, resp.Status, got.About)
		}
	}

	// A session starts with the rules of the nearest folder around it.
	start := func(folder, account string) int {
		return n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": folder, "account": account, "text": "go"})
	}
	for _, c := range []struct {
		folder, account string
		want            int
	}{{`D:\Work\private\site`, "a", 200}, {`D:\Work\private`, "b", 400}, {`D:\Work\Client\x`, "b", 200}, {`D:\Work\Client\x`, "a", 400}, {`D:\Work\Client\..`, "a", 400}, {`D:\Other`, "a", 400}} {
		if got := start(c.folder, c.account); got != c.want {
			t.Errorf("%s in %s: %d, want %d", c.account, c.folder, got, c.want)
		}
	}
}
