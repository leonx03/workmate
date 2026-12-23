package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

func TestWhatGoesThroughTheVPN(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.works.change("s", func(w *work) { w.Folder, w.Place = dir, wire.Sandbox })
	plain := func(what string, agent, want bool) {
		t.Helper()
		way, err := a.routeFor("s", agent)
		if got := way == box.Plain; got != want || (err != nil) != (way == nil) {
			t.Errorf("%s, agent %v: plain is %v (%v)", what, agent, got, err)
		}
	}
	plain("without a VPN", false, true)

	file := filepath.Join(home, "vpn.conf")
	os.WriteFile(file, []byte("not a VPN"), 0o600)
	if a.SetVPN(file) == nil || a.Config().VPN != nil {
		t.Error("any file will do")
	}
	key := strings.Repeat("A", 43) + "="
	a.keep(func(c *Config) { c.VPN = &VPN{Name: "vpn.conf"} })
	plain("with a file that is gone, a command", false, false)
	os.WriteFile(a.vpnFile(), []byte("[Interface]\nPrivateKey = "+key+"\nAddress = 10.0.0.2/32\n[Peer]\nPublicKey = "+key+"\nEndpoint = 203.0.113.1:51820\n"), 0o600)
	plain("a command", false, false)
	plain("the agent itself", true, true)
	a.AllVPN(true)
	plain("with all of it", true, false)

	off := wire.Change{Folder: dir, What: wire.VPN, To: wire.No}
	if a.Change("phone", false, false, off) != errWider {
		t.Error("a phone or an agent can go around the VPN")
	}
	if err := a.Change("me", true, false, off); err != nil {
		t.Fatal(err)
	}
	plain("switched off for the folder", false, true)
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, What: wire.VPN, To: wire.Yes}); err != nil {
		t.Errorf("back on: %v", err)
	}
	plain("on again", false, false)
	if err := a.RemoveVPN(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.vpnFile()); err == nil {
		t.Error("the key stays behind")
	}
	plain("removed", false, true)
}
