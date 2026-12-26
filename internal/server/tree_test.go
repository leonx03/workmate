package server

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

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
