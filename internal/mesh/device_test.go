package mesh

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/madeup"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestWhichDevice(t *testing.T) {
	ip := netip.MustParseAddr
	peer := func(id, name string, addrs ...string) (key.NodePublic, *ipnstate.PeerStatus) {
		p := &ipnstate.PeerStatus{ID: tailcfg.StableNodeID(id), DNSName: name}
		for _, a := range addrs {
			p.TailscaleIPs = append(p.TailscaleIPs, ip(a))
		}
		return key.NewNode().Public(), p
	}
	st := &ipnstate.Status{BackendState: "Running", CurrentTailnet: &ipnstate.TailnetStatus{StableID: "net1", MagicDNSSuffix: "made-up.example"},
		Self: &ipnstate.PeerStatus{ID: "self", DNSName: "self.made-up.example.", TailscaleIPs: []netip.Addr{ip("100.64.0.1")}}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	add := func(id, name string, addrs ...string) { k, p := peer(id, name, addrs...); st.Peer[k] = p }
	add("n9", "Tower.made-up.example.", "100.64.0.9", "fd7a:115c:a1e0::9")
	add("n8", "shared.other.example.", "100.64.0.8") // shared from another network
	add("n7", "", "100.64.0.7")
	add("n6", "empty.made-up.example.")
	add("", "unknown.made-up.example.", "100.64.0.5")
	add("n3", "twin.made-up.example.", "100.64.0.3")
	add("n4", "twin.made-up.example.", "100.64.0.4", "100.64.0.6")
	add("n2", "other.made-up.example.", "100.64.0.6")
	type is struct{ id, at string }
	for host, want := range map[string]is{
		"tower": {"n9", "100.64.0.9"}, "TOWER.made-up.example.": {"n9", "100.64.0.9"}, "100.64.0.9": {"n9", "100.64.0.9"}, "::ffff:100.64.0.9": {"n9", "100.64.0.9"}, "fd7a:115c:a1e0::9": {"n9", "fd7a:115c:a1e0::9"},
		"shared.other.example": {"n8", "100.64.0.8"}, "unknown": {"", "100.64.0.5"},
		"shared": {}, "self": {}, "100.64.0.1": {}, "100.64.0.2": {}, "192.0.2.7": {}, "": {}, ".": {}, "empty": {}, "tower.other.example": {}, "localhost": {},
		"twin": {}, "100.64.0.6": {}, // which of the two?
	} {
		d, err := deviceIn(st, "", host)
		if (err == nil) != (want.at != "") || err == nil && d.at.String() != want.at || d.id != want.id || d.network != "id:net1" {
			t.Errorf("%q: %+v %v, not %v", host, d, err, want)
		}
	}
	st.BackendState = "Stopped"
	if d, err := deviceIn(st, "", "tower"); err == nil || d != (device{}) {
		t.Errorf("off the network it finds %+v", d)
	}
}

// Two control servers can give the same ID to a network and to a device.
func TestWhichNetwork(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range []struct {
		control string
		net     ipnstate.TailnetStatus
	}{
		{"", ipnstate.TailnetStatus{StableID: "a", Name: "one"}},
		{"", ipnstate.TailnetStatus{StableID: "b", Name: "one"}},
		{"", ipnstate.TailnetStatus{Name: "a"}},
		{"", ipnstate.TailnetStatus{Name: "one"}},
		{"https://control.example", ipnstate.TailnetStatus{StableID: "a", Name: "one"}},
		{"https://control.example", ipnstate.TailnetStatus{Name: "one"}},
	} {
		got := networkIn(&ipnstate.Status{CurrentTailnet: &x.net}, x.control)
		if got == "" || seen[got] {
			t.Errorf("%+v is %q, as another one", x, got)
		}
		seen[got] = true
	}
	renamed := &ipnstate.Status{CurrentTailnet: &ipnstate.TailnetStatus{StableID: "a", Name: "another name", MagicDNSSuffix: "new.example"}}
	if got := networkIn(renamed, ""); !seen[got] {
		t.Errorf("after another name it is %q", got)
	}
	for _, st := range []*ipnstate.Status{{}, {CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSSuffix: "made-up.example"}}} {
		if got := networkIn(st, "https://control.example"); got != "" {
			t.Errorf("nobody knows which network this is, and it is %q", got)
		}
	}
}

// It connects to the address of the device that was meant, and only gives a connection if that
// device still has the address then.
func TestDialsOneDevice(t *testing.T) {
	addr := netip.MustParseAddr("100.64.0.9")
	good := device{"net1", "n9", addr}
	gone := errors.New("not now")
	for _, x := range []struct {
		name          string
		before, after device
		no, later     error // of looking, before and after
		connects, ok  bool
	}{
		{name: "it is there", before: good, after: good, connects: true, ok: true},
		{name: "another device", before: device{"net1", "n2", addr}},
		{name: "another network", before: device{"net2", "n9", addr}},
		{name: "a device without an ID", before: device{"net1", "", addr}},
		{name: "it is not there", no: gone},
		{name: "its address went to another device meanwhile", before: good, after: device{"net1", "n2", addr}, connects: true},
		{name: "it got another address meanwhile", before: good, after: device{"net1", "n9", netip.MustParseAddr("100.64.0.2")}, connects: true},
		{name: "another network meanwhile", before: good, after: device{"net2", "n9", addr}, connects: true},
		{name: "it left meanwhile", before: good, later: gone, connects: true},
	} {
		looks, here, there := 0, net.Conn(nil), net.Conn(nil)
		find := func() (device, error) {
			if looks++; looks == 1 {
				return x.before, x.no
			}
			return x.after, x.later
		}
		c, err := dialDevice(t.Context(), "net1", "n9", 80, find, func(_ context.Context, to netip.AddrPort) (net.Conn, error) {
			if to != netip.AddrPortFrom(addr, 80) || looks != 1 {
				t.Errorf("%s: it connects to %v after %d looks", x.name, to, looks)
			}
			here, there = net.Pipe()
			return here, nil
		})
		if (err == nil) != x.ok || (here != nil) != x.connects {
			t.Errorf("%s: %v, connects %v", x.name, err, here != nil)
		}
		if there != nil && err != nil {
			there.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := there.Read(make([]byte, 1)); err != io.EOF {
				t.Errorf("%s: the connection stays open: %v", x.name, err)
			}
		}
		if c != nil {
			c.Close()
		}
	}
}

// Two of them on a made-up network: one is reached, and nothing beside that network.
func TestReachingADevice(t *testing.T) {
	control := madeup.Network(t, "127.0.0.1", false)
	control.TailnetID = "made-up-1"
	t.Setenv("WORKMATE_CONTROL_URL", control.HTTPTestServer.URL)
	begin := func(name string) *Node {
		n, err := Start(t.Context(), t.TempDir(), name, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		return n
	}
	is := func(n *Node, host string) (d device) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			d, err := n.find(t.Context(), host)
			if err == nil {
				return d
			}
			if time.Now().After(end) {
				t.Fatal(err)
			}
		}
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
	tower := is(a, "tower")
	st, err := b.lc.StatusWithoutPeers(t.Context())
	if err != nil || string(st.Self.ID) != tower.id || tower.id == "" {
		t.Errorf("it knows it as %+v, %v", tower, err)
	}
	c, err := a.Dial(t.Context(), "tower", tower.network, tower.id, 80)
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
	if c, err := a.connect(t.Context(), netip.MustParseAddrPort(beside.Addr().String())); err == nil {
		c.Close()
		t.Error("it connects beside the network")
	}

	// Another device takes the name, and the first one keeps its ID.
	next := begin("newer")
	newer := is(a, "newer")
	for _, n := range control.AllNodes() {
		switch string(n.StableID) {
		case tower.id:
			n.Name = "older.example.ts.net."
		case newer.id:
			n.Name = "tower.example.ts.net."
		default:
			continue
		}
		control.UpdateNode(n)
	}
	for end := time.Now().Add(20 * time.Second); is(a, "tower").id != newer.id || is(a, "older").id != tower.id; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the names do not change")
		}
	}
	if c, err := a.Dial(t.Context(), "tower", tower.network, tower.id, 80); !errors.Is(err, errMoved) {
		if err == nil {
			c.Close()
		}
		t.Errorf("another device has its name: %v", err)
	}
	next.Close()

	// This control server counts its devices in the same way, so an ID comes back in another network.
	second := madeup.Network(t, "127.0.0.1", false)
	second.TailnetID = "made-up-2"
	t.Setenv("WORKMATE_CONTROL_URL", second.HTTPTestServer.URL)
	x := begin("one")
	begin("tower")
	if d := is(x, "tower"); d.network == tower.network || d.network == "" {
		t.Errorf("in another network it is %+v, and it was %+v", d, tower)
	}
}
