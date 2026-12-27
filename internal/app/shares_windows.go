package app

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A path on the network can lead to a disk of this computer. What is closed on
// that disk stays closed then too. Nothing here asks another computer anything:
// not to know whose name it is, and not to know what it shares.

// share is a path on the network in its parts.
type share struct {
	host, name string
	rest       []string
}

// shareOf takes a path on the network apart, however it is written.
func shareOf(path string) (s share, ok bool) {
	p := strings.ReplaceAll(path, "/", `\`)
	for _, long := range []string{`\\?\UNC\`, `\\.\UNC\`, `\??\UNC\`} {
		if len(p) > len(long) && strings.EqualFold(p[:len(long)], long) {
			p = `\\` + p[len(long):]
		}
	}
	if !strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		return s, false
	}
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '\\' })
	if len(parts) == 0 {
		return s, false
	}
	s.host = strings.ToLower(parts[0])
	if len(parts) > 1 {
		s.name, s.rest = parts[1], parts[2:]
	}
	return s, true
}

// here gives the places on the disks of this computer that a path on the network
// leads to. It is unsure if the path does lead here, but not known where to.
func (s share) here() (places []string, unsure bool) {
	if s.host == "wsl$" || s.host == "wsl.localhost" {
		// Linux shows the disks in a folder with the letter of each. Which one is
		// a choice of its user, so each such name counts. All else there is Linux.
		for i, part := range s.rest {
			if root := part + `:\`; letter(part) && onThisComputer(root) {
				places = append(places, filepath.Join(root, filepath.Join(s.rest[i+1:]...)))
			}
		}
		return places, false
	}
	if !mine(s.host) {
		return nil, false
	}
	at := ""
	if !strings.Contains(s.host, "@") { // that is not the sharing of Windows, but a server of its own
		at = shareAt(s.name)
	}
	if at == "" {
		return nil, true
	}
	return []string{filepath.Join(at, filepath.Join(s.rest...))}, false
}

// holdsDisks reports whether a folder of Linux is around those with the disks.
func (s share) holdsDisks() bool {
	return (s.host == "wsl$" || s.host == "wsl.localhost") && (len(s.rest) == 0 || len(s.rest) == 1 && strings.EqualFold(s.rest[0], "mnt"))
}

// unsure reports whether a path leads to this computer over the network, while it
// is not known to which place. With below it is about all that is in it.
func unsure(path string, below bool) bool {
	return slices.ContainsFunc(allNames(path), func(name string) bool {
		s, ok := shareOf(name)
		if !ok {
			return false
		}
		_, not := s.here()
		return not || below && s.holdsDisks()
	})
}

func letter(s string) bool {
	return len(s) == 1 && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z')
}

// onThisComputer reports whether a letter is that of a disk here, and not one for
// a share of another computer.
func onThisComputer(root string) bool {
	kind := driveOf(root)
	return kind == windows.DRIVE_FIXED || kind == windows.DRIVE_REMOVABLE
}

func driveOf(root string) uint32 {
	in, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(in)
}

// shareAt gives the folder that this computer shares by a name, or nothing if that
// is not known. A test puts another one in its place, as for the two below.
var shareAt = func(name string) string {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\LanmanServer\Shares`, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		list, _, _ := k.GetStringsValue(name)
		for _, x := range list {
			if at, ok := strings.CutPrefix(x, "Path="); ok && filepath.IsAbs(at) {
				return at
			}
		}
	}
	// Windows shares these itself, and they are not on that list.
	if disk, ok := strings.CutSuffix(name, "$"); ok && letter(disk) {
		return disk + `:\`
	}
	if strings.EqualFold(name, "ADMIN$") {
		if at, err := windows.GetSystemWindowsDirectory(); err == nil {
			return at
		}
	}
	return ""
}

// mine reports whether a name or an address on the network is that of this
// computer.
func mine(host string) bool {
	host, _, _ = strings.Cut(strings.ToLower(host), "@")
	host = strings.TrimSuffix(host, ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if at, ok := address(host); ok {
		return isMine(at)
	}
	first, _, _ := strings.Cut(host, ".")
	name, _ := os.Hostname()
	short, _ := windows.ComputerName()
	if first != "" && (strings.EqualFold(first, name) || strings.EqualFold(first, short)) {
		return true
	}
	return slices.ContainsFunc(knownAt(host), isMine)
}

func isMine(at netip.Addr) bool {
	at = at.Unmap().WithZone("")
	return at.IsLoopback() || at.IsUnspecified() || slices.Contains(ownAddresses(), at)
}

var ownAddresses = func() (out []netip.Addr) {
	list, _ := net.InterfaceAddrs()
	for _, x := range list {
		if n, ok := x.(*net.IPNet); ok {
			if at, ok := netip.AddrFromSlice(n.IP); ok {
				out = append(out, at.Unmap())
			}
		}
	}
	return out
}

// address reads an address in the ways that Windows does: also with less than
// four numbers, and one of six written as a name.
func address(host string) (netip.Addr, bool) {
	if six, ok := strings.CutSuffix(host, ".ipv6-literal.net"); ok {
		host = strings.Replace(strings.ReplaceAll(six, "-", ":"), "s", "%", 1)
	}
	if at, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return at, true
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	all := uint64(0)
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 0, 32)
		size := 8 // the last one fills what is left
		if i == len(parts)-1 {
			size = 32 - 8*i
		}
		if err != nil || n >= 1<<size {
			return netip.Addr{}, false
		}
		all = all<<size | n
	}
	return netip.AddrFrom4([4]byte{byte(all >> 24), byte(all >> 16), byte(all >> 8), byte(all)}), true
}

// knownAt gives the addresses that Windows knows already for a name: from its file
// with hosts, and from what it looked up before. It never asks the network.
var knownAt = func(host string) (out []netip.Addr) {
	const (
		noWire      = 0x10
		noNetBIOS   = 0x80
		noMulticast = 0x800
	)
	for _, kind := range []uint16{windows.DNS_TYPE_A, windows.DNS_TYPE_AAAA} {
		var list *windows.DNSRecord
		if windows.DnsQuery(host, kind, noWire|noNetBIOS|noMulticast, nil, &list, nil) != nil {
			continue
		}
		for r := list; r != nil; r = r.Next {
			switch r.Type {
			case windows.DNS_TYPE_A:
				out = append(out, netip.AddrFrom4([4]byte(r.Data[:4])))
			case windows.DNS_TYPE_AAAA:
				out = append(out, netip.AddrFrom16([16]byte(r.Data[:16])))
			}
		}
		windows.DnsRecordListFree(list, 1)
	}
	return out
}
