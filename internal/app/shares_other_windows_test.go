package app

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// madeUpNetwork stands in for all that Windows says about the network, so that no
// other computer is asked anything. Each path there exists by its own name.
func madeUpNetwork(t *testing.T, known map[string]string, shared map[string]string) {
	name, at, address, own := nameOf, shareAt, knownAt, ownAddresses
	t.Cleanup(func() { nameOf, shareAt, knownAt, ownAddresses = name, at, address, own })
	nameOf = func(path string) string {
		if _, ok := shareOf(path); ok {
			return path
		}
		return name(path)
	}
	shareAt = func(name string) string { return shared[name] }
	knownAt = func(host string) []netip.Addr {
		if x := known[host]; x != "" {
			return []netip.Addr{netip.MustParseAddr(x)}
		}
		return nil
	}
	ownAddresses = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("2001:db8::7")}
	}
}

// TestSharesOfOtherComputers: those are treated as before, and so is an ordinary
// share of this computer. Where a share here leads to is known, or it is not free.
func TestSharesOfOtherComputers(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	made(t, home, ".aws", "id")
	made(t, home, "plain", "x.txt")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	w := atWork(a, dir, true)
	madeUpNetwork(t, map[string]string{"files": "192.0.2.20", "alias": "192.0.2.7"},
		map[string]string{"plain": filepath.Join(home, "plain"), "all": home, "keys": filepath.Join(home, ".aws")})
	for path, want := range map[string][2]bool{ // a file, and a search
		`\\files\team\x.txt`:                      {true, true},
		`\\files\all\.aws\id`:                     {true, true},
		`\\files.example.com\team`:                {true, true},
		`\\192.0.2.20\C$\x`:                       {true, true},
		`\\wsl.localhost\Made\home\me\x`:          {true, true},
		`\\wsl$\Made`:                             {true, false},
		`\\alias\plain\x.txt`:                     {true, true},
		`\\localhost\plain`:                       {true, true},
		`\\localhost\all\plain`:                   {true, true},
		`\\localhost\all`:                         {true, false},
		`\\alias\all\.aws\id`:                     {false, false},
		`\\192.0.2.7\keys\id`:                     {false, false},
		`\\localhost\keys`:                        {false, false},
		`\\localhost\unknown\x.txt`:               {false, false},
		`\\localhost@8080\plain\x.txt`:            {false, false},
		`\\wsl$\Made\mnt\` + linux(home, ".aws"):  {false, false},
		`\\wsl$\Made\mnt\` + linux(home, "plain"): {true, true},
	} {
		if one, all := a.freeRead(w, path, false), a.freeRead(w, path, true); one != want[0] || all != want[1] {
			t.Errorf("%s: %v and %v, not %v", path, one, all, want)
		}
	}
	for path, want := range map[string]bool{`\\files\team`: false, `\\alias\plain`: false, `\\alias\keys`: true, `\\localhost\all\.aws`: true} {
		if got := shuts(a.closed(), path); got != want {
			t.Errorf("%s is closed: %v", path, got)
		}
	}
}

func linux(parts ...string) string {
	p := filepath.Join(parts...)
	return strings.ToLower(p[:1]) + p[2:]
}

// TestAShareThatIsNotKnownAsks: also a real one, for an ordinary file. Where the
// user let the session work, nothing asks.
func TestAShareThatIsNotKnownAsks(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	made(t, dir, "x.txt")
	made(t, home, "plain", "x.txt")
	if _, err := os.Stat(asShare("localhost", home)); err != nil {
		t.Skip("this computer does not share its disk")
	}
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	at := shareAt
	shareAt = func(string) string { return "" }
	t.Cleanup(func() { shareAt = at })
	atWork(a, dir, true)
	if got, want := may3(a, asShare("localhost", filepath.Join(home, "plain", "x.txt"))), [3]string{wire.No, wire.No, wire.Asks}; got != want {
		t.Errorf("elsewhere: %q, not %q", got, want)
	}
	linked := asShare("localhost", dir)
	if err := a.LinkFolder(linked); err != nil {
		t.Fatal(err)
	}
	atWork(a, linked, true)
	if got, want := may3(a, filepath.Join(linked, "x.txt")), [3]string{wire.Yes, wire.Yes, wire.Yes}; got != want {
		t.Errorf("in the linked folder: %q, not %q", got, want)
	}
}

// TestWhichComputerAPathIsOn: only a name or an address of this computer counts.
func TestWhichComputerAPathIsOn(t *testing.T) {
	madeUpNetwork(t, map[string]string{"alias": "192.0.2.7", "files": "192.0.2.20"}, nil)
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"localhost": true, "LocalHost.": true, "127.0.0.1": true, "127.1": true, "0x7f000001": true, "2130706433": true, "--1.ipv6-literal.net": true, "::1": true,
		name: true, strings.ToUpper(name) + ".example.com": true, "192.0.2.7": true, "2001-db8--7.ipv6-literal.net": true, "2001-db8--7s4.ipv6-literal.net": true, "alias": true,
		"192.0.2.20": false, "2001-db8--8.ipv6-literal.net": false, "files": false, "files.example.com": false, "x" + name: false, "1.2.3.4.5": false, "300.1.1.1": false, "": false,
	} {
		if mine(host) != want {
			t.Errorf("%q is this computer: not %v", host, want)
		}
	}
	for path, want := range map[string]share{
		`\\Files\Team\a\b`:         {"files", "Team", []string{"a", "b"}},
		`//files/team/a`:           {"files", "team", []string{"a"}},
		`\\?\UNC\files\team`:       {"files", "team", []string{}},
		`\\.\unc\files\\team\a\`:   {"files", "team", []string{"a"}},
		`\\files`:                  {"files", "", nil},
		`C:\files`:                 {},
		`\\?\C:\files`:             {},
		`\files\team`:              {},
		`\\?\Volume{0}\files\team`: {},
	} {
		got, ok := shareOf(path)
		if ok != (want.host != "") || got.host != want.host || got.name != want.name || !slices.Equal(got.rest, want.rest) {
			t.Errorf("%s: %+v", path, got)
		}
	}
	if got := a3(t); got != wire.No {
		t.Errorf("a search in the whole network: %s", got)
	}
}

// a3 searches a computer without a share, which Windows does not open as a folder.
func a3(t *testing.T) string {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, true)
	return a.decide("s", agent.Action{What: "Grep", Paths: []string{`\\localhost`}})
}
