//go:build check

package check

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/wireguard-go/conn"
	"github.com/tailscale/wireguard-go/device"
	"github.com/tailscale/wireguard-go/tun/netstack"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/madeup"
)

const (
	inTunnel = "203.0.113.7"  // a web server that only exists behind the VPN
	blocked  = "192.168.77.7" // the same, but at an address that is not on the internet
)

// madeUpVPN is a WireGuard server with a small internet behind it: a DNS
// server and a web server that says where a request came from. It returns the
// file for a client, and a switch to take it away.
func madeUpVPN(t *testing.T) (conf string, names *atomic.Int64, off func()) {
	madeup.Listens(t)
	key := func() (private, public []byte) {
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k.Bytes(), k.PublicKey().Bytes()
	}
	serverKey, serverPub := key()
	clientKey, clientPub := key()
	dns := netip.MustParseAddr("10.64.0.1")
	link, stack, err := netstack.CreateNetTUN([]netip.Addr{dns, netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr(inTunnel), netip.MustParseAddr(blocked)}, nil, 1320)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	free, _ := net.ListenPacket("udp", ":0")
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	peer := make(chan string, 1)
	dev := device.NewDevice(link, &learning{conn.NewDefaultBind(), peer}, device.NewLogger(device.LogLevelError, ""))
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=%d\npublic_key=%s\nallowed_ip=10.64.0.2/32\n", hex.EncodeToString(serverKey), port, hex.EncodeToString(clientPub))); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.Close)
	go func() {
		last := ""
		for {
			select {
			case p := <-peer:
				if p != last {
					last = p
					dev.IpcSet(fmt.Sprintf("public_key=%s\nupdate_only=true\nendpoint=%s\n", hex.EncodeToString(clientPub), p))
				}
			case <-t.Context().Done():
				return
			}
		}
	}()
	names = &atomic.Int64{}
	listen := func(addr string) net.Listener {
		a := netip.MustParseAddrPort(addr)
		l, err := stack.ListenTCPAddrPort(a)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	d := listen("10.64.0.1:53")
	go func() {
		for {
			c, err := d.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				size := make([]byte, 2)
				io.ReadFull(c, size)
				b := make([]byte, binary.BigEndian.Uint16(size))
				io.ReadFull(c, b)
				var m dnsmessage.Message
				if m.Unpack(b) != nil {
					return
				}
				names.Add(1)
				m.Response = true
				if a, ok := map[string]string{"shop.example.com.": inTunnel, "inward.example.com.": blocked}[m.Questions[0].Name.String()]; ok {
					m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: netip.MustParseAddr(a).As4()}}}
				} else {
					m.RCode = dnsmessage.RCodeNameError
				}
				b, _ = m.Pack()
				c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
			}()
		}
	}()
	for _, a := range []string{"1.1.1.1:80", inTunnel + ":80", blocked + ":80"} {
		l := listen(a)
		go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "seen from "+r.RemoteAddr) }))
	}
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.64.0.2/32,fc00::2/128\nDNS = 10.64.0.1\n\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0,::0/0\nEndpoint = %s:%d\n",
		b64(clientKey), b64(serverPub), strings.TrimSpace(string(out)), port), names, func() { dev.Down() }
}

// learning tells where the client is. An ordinary WireGuard server learns that
// by itself; the one of Tailscale leaves it to others.
type learning struct {
	conn.Bind
	peer chan string
}

func (l *learning) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	list, port, err := l.Bind.Open(port)
	for i, f := range list {
		list[i] = func(slab []byte, packets []conn.ReceivedPacket) (int, error) {
			n, err := f(slab, packets)
			for j := range n {
				if packets[j].Endpoint != nil {
					select {
					case l.peer <- packets[j].Endpoint.DstToString():
					default:
					}
				}
			}
			return n, err
		}
	}
	return list, port, err
}

// TestVPN looks for ways around the VPN: at its side, when it breaks, and when
// its container is gone.
func TestVPN(t *testing.T) {
	conf, names, off := madeUpVPN(t)
	engine := &box.Engine{Name: "workmate-check-vpn"}
	v, err := engine.NewVPN([]byte(conf))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	start := time.Now()
	if err := v.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("connected after %v", time.Since(start).Round(100*time.Millisecond))

	gate := httptest.NewServer(&box.Gate{Allow: func(context.Context, string) (bool, string) { return true, "" }, Route: func(bool) (*box.Route, error) { return v.Route(), nil }})
	defer gate.Close()
	proxy, _ := url.Parse(gate.URL)
	get := func(target string) (int, string) {
		c := &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
		r, err := c.Get(target)
		if err != nil {
			return 0, err.Error()
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if code, body := get("http://shop.example.com/"); code != 200 || !strings.HasPrefix(body, "seen from 10.64.0.2:") {
		t.Fatalf("through the VPN: %d %q", code, body)
	}
	if names.Load() == 0 {
		t.Error("the name was not looked up through the VPN")
	}
	t.Log("✓ a connection and its name go through the VPN")

	inside, _, _ := strings.Cut(proxy.Host, ":")
	for _, target := range []string{"http://inward.example.com/", "http://" + blocked + "/", "http://" + inside + ":" + proxy.Port() + "/", "http://127.0.0.1:8888/", "http://localhost/", "http://172.17.0.1/"} {
		if code, body := get(target); code == 200 {
			t.Errorf("%s: %q", target, body)
		}
	}
	t.Log("✓ and never to this computer or its network")

	// Straight past Workmate, out of the container itself.
	past := func() error {
		return exec.Command("docker", "exec", "workmate-check-vpn-vpn", "timeout", "5", "wget", "-q", "-O", "-", "http://1.0.0.1/").Run()
	}
	off()
	if past() == nil {
		t.Error("the container has internet without the VPN")
	}
	if code, body := get("http://shop.example.com/"); code == 200 {
		t.Errorf("without the VPN: %q", body)
	}
	if code, body := get("http://1.1.1.1/"); code == 200 || code == 301 || code == 302 {
		t.Errorf("without the VPN: %d %q", code, body)
	}
	t.Log("✓ when the VPN breaks, nothing goes around it")

	v.Close()
	if code, body := get("http://1.1.1.1/"); code != http.StatusBadGateway {
		t.Errorf("after the end: %d %q", code, body)
	}
	if out, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "name=workmate-check-vpn-vpn").Output(); len(out) > 0 {
		t.Error("the container stays")
	}
}
