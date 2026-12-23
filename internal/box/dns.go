package box

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var errNoName = errors.New("there is no host with this name")

// ask looks up the IPv4 addresses of a name over one connection. The resolver
// of Go would also use the servers and the names that this computer knows.
func ask(ctx context.Context, host string, dial func() (net.Conn, error)) ([]netip.Addr, error) {
	name, err := dnsmessage.NewName(host + ".")
	if err != nil {
		return nil, errNoName
	}
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, err := q.Pack()
	if err != nil {
		return nil, errNoName
	}
	c, err := dial()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	defer context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })()
	if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)); err != nil {
		return nil, err
	}
	size := make([]byte, 2)
	if _, err := io.ReadFull(c, size); err != nil {
		return nil, err
	}
	b = make([]byte, binary.BigEndian.Uint16(size))
	if _, err := io.ReadFull(c, b); err != nil {
		return nil, err
	}
	var a dnsmessage.Message
	if err := a.Unpack(b); err != nil || a.ID != q.ID || !a.Response {
		return nil, errors.New("the DNS server gave an unreadable answer")
	}
	if a.RCode != dnsmessage.RCodeSuccess && a.RCode != dnsmessage.RCodeNameError {
		return nil, errors.New("the DNS server refused to answer")
	}
	out := []netip.Addr{}
	for _, r := range a.Answers {
		if x, ok := r.Body.(*dnsmessage.AResource); ok {
			out = append(out, netip.AddrFrom4(x.A))
		}
	}
	if len(out) == 0 {
		return nil, errNoName
	}
	return out, nil
}
