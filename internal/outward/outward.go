// Package outward keeps what the server fetches for somebody on the internet. An address that
// a person or a service gave is no way into the network where the server stands.
package outward

import (
	"errors"
	"net/netip"
	"slices"
	"syscall"
)

// ErrInward says that an address is not on the internet.
var ErrInward = errors.New("this address is not on the internet")

// Only is for the Control of a net.Dialer. It looks at the address that is really used, so a
// name that points to this computer, the network at home or the private network does not help.
// As in internal/box.
func Only(_, address string, _ syscall.RawConn) error {
	at, err := netip.ParseAddrPort(address)
	a := at.Addr().Unmap()
	if err != nil || !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !internet6.Contains(a) || slices.ContainsFunc(inward, func(p netip.Prefix) bool { return p.Contains(a) }) {
		return ErrInward
	}
	return nil
}

var internet6 = netip.MustParsePrefix("2000::/3")

var inward = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	// These hide an IPv4 address, which could be one of the above.
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}
