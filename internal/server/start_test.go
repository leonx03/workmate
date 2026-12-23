package server

import (
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A person chooses what new sessions in a folder begin with, and an agent
// cannot. The choice gives no rights.
func TestStart(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	set := func(want int, who, key, folder string, start any) {
		t.Helper()
		if got := n.do(who, key, "POST", "/api/starts", map[string]any{"folder": folder, "start": start}); got != want {
			t.Errorf("%s, %s, %v: %d, want %d", who, folder, start, got, want)
		}
	}
	_, cut := n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a", Kind: wire.Claude, Name: "one"}}, Folders: []string{"/work"}, Addrs: []string{"addr-of-browser-on-pc"},
		Rights: []wire.Folder{{Path: "/work", Sandbox: true, Who: map[string]wire.Rule{"a": {Use: wire.No}}}}})
	defer cut()

	full := wire.Start{Place: wire.Direct, Role: wire.Manager, Kind: wire.Claude, Account: "one", Model: "opus", Effort: "high"}
	set(204, "phone", "", "work", full)
	set(204, "pc", "key", "work/shop", wire.Start{}) // as usual, whatever is around it
	set(403, "browser-on-pc", "", "work", wire.Start{Place: wire.Sandbox})
	for _, bad := range []wire.Start{{Place: "moon"}, {Role: "boss"}, {Kind: "x", Model: "m"}, {Model: "m"}, {Kind: wire.Own}, {Account: "one"}} {
		set(400, "phone", "", "work", bad)
	}

	// It is still there after a restart.
	again, err := openStarts(filepath.Join(n.srv.opt.Dir, "starts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if all := again.list(); len(all) != 2 || all["work"] != full || all["work/shop"] != (wire.Start{}) {
		t.Errorf("%+v", all)
	}
	// Nobody may work directly in this folder, and this account not at all.
	for _, place := range []string{wire.Direct, wire.Sandbox} {
		if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/work", "account": "a", "model": "opus", "place": place, "text": "x"}); got != 400 {
			t.Errorf("a session, %s: %d", place, got)
		}
	}
	set(204, "phone", "", "work", nil)
	if all := n.srv.starts.list(); len(all) != 1 {
		t.Errorf("%+v", all)
	}
}
