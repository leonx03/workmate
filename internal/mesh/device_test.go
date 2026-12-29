package mesh

import (
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/madeup"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestWhichDevice(t *testing.T) {
	ip := netip.MustParseAddr
	st := &ipnstate.Status{BackendState: "Running", CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSSuffix: "made-up.example"},
		Self: &ipnstate.PeerStatus{DNSName: "self.made-up.example.", TailscaleIPs: []netip.Addr{ip("100.64.0.1")}},
		Peer: map[key.NodePublic]*ipnstate.PeerStatus{
			key.NewNode().Public(): {DNSName: "Tower.made-up.example.", TailscaleIPs: []netip.Addr{ip("100.64.0.9"), ip("fd7a:115c:a1e0::9")}},
			key.NewNode().Public(): {DNSName: "shared.other.example.", TailscaleIPs: []netip.Addr{ip("100.64.0.8")}},
			key.NewNode().Public(): {DNSName: "", TailscaleIPs: []netip.Addr{ip("100.64.0.7")}},
			key.NewNode().Public(): {DNSName: "empty.made-up.example."},
		}}
	for host, want := range map[string]string{
		"tower": "100.64.0.9", "TOWER.made-up.example.": "100.64.0.9", "100.64.0.9": "100.64.0.9", "::ffff:100.64.0.9": "100.64.0.9", "fd7a:115c:a1e0::9": "fd7a:115c:a1e0::9",
		"shared.other.example": "100.64.0.8",
		"shared":               "", "self": "", "100.64.0.1": "", "100.64.0.2": "", "192.0.2.7": "", "": "", ".": "", "empty": "", "tower.other.example": "", "localhost": "",
	} {
		a, err := deviceIn(st, host)
		if got := a.String(); (err == nil) != (want != "") || err == nil && got != want {
			t.Errorf("%q: %s %v, not %q", host, got, err, want)
		}
	}
	st.BackendState = "Stopped"
	if a, err := deviceIn(st, "tower"); err == nil {
		t.Errorf("off the network it finds %s", a)
	}
}

// Two of them on a made-up network: one is reached, and nothing beside that network.
func TestReachingADevice(t *testing.T) {
	control := madeup.Network(t, "127.0.0.1", false)
	t.Setenv("WORKMATE_CONTROL_URL", control.HTTPTestServer.URL)
	begin := func(name string) *Node {
		n, err := Start(t.Context(), t.TempDir(), name, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		return n
	}
	a, b := begin("one"), begin("tower")
	ln, err := b.ts.Listen("tcp", ":80")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "hi")
			c.Close()
		}
	}()
	var at netip.Addr
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if at, err = a.Device(t.Context(), "tower"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	c, err := a.Dial(t.Context(), netip.AddrPortFrom(at, 80))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(c); string(got) != "hi" {
		t.Errorf("it says %q", got)
	}
	c.Close()
	// The library connects to this too, but not over that network.
	beside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer beside.Close()
	if c, err := a.Dial(t.Context(), netip.MustParseAddrPort(beside.Addr().String())); err == nil {
		c.Close()
		t.Error("it connects beside the network")
	}
}
