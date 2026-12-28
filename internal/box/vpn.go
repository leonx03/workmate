package box

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Route is a way to the internet for what may go out of a sandbox. It never
// leads to this computer or its network.
type Route struct {
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	http *http.Transport
}

func route(dial func(ctx context.Context, network, address string) (net.Conn, error)) *Route {
	return &Route{dial, &http.Transport{DialContext: dial, DisableCompression: true, IdleConnTimeout: time.Minute}}
}

// Plain is the ordinary connection of this computer.
var Plain = route(outside.DialContext)

// gluetun is the program that keeps the VPN. Its firewall lets nothing out but
// the tunnel, also before that is there and after it breaks.
const gluetun = "docker.io/qmcgaw/gluetun:v3@sha256:fa19cc76b2af13d57a8d3dc3066f2ada061b1c761b8aecf989b3877c0486e027"

const (
	vpnTime = 90 * time.Second // to connect; the first time it is downloaded too
	pullFor = 10 * time.Minute
)

// VPN is one WireGuard connection, in a container of its own. All sandboxes
// that use it share it.
type VPN struct {
	engine *Engine
	conf   []byte
	dns    []string
	route  *Route

	mu   sync.Mutex // held while it starts
	addr string     // of its proxy, on this computer
	key  string     // for that proxy
	done bool
}

// NewVPN reads a WireGuard file, as VPN providers give it. It starts nothing.
func (e *Engine) NewVPN(conf []byte) (*VPN, error) {
	conf, err := onlyIPv4(conf)
	if err != nil {
		return nil, err
	}
	v := &VPN{engine: e, conf: conf}
	keys := map[string]string{}
	in := bufio.NewScanner(bytes.NewReader(conf))
	for in.Scan() {
		k, x, _ := strings.Cut(in.Text(), "=")
		keys[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(x)
	}
	for _, k := range []string{"privatekey", "publickey", "address", "endpoint"} {
		if keys[k] == "" {
			return nil, errors.New("this is not a WireGuard file with one server: " + k + " is missing")
		}
	}
	server, err := netip.ParseAddrPort(keys["endpoint"])
	if err != nil {
		return nil, errors.New("the server in this WireGuard file has a name; choose a file that has its address in numbers")
	}
	if !server.Addr().Is4() {
		return nil, errNoIPv4
	}
	for _, d := range strings.Split(keys["dns"], ",") {
		if a, err := netip.ParseAddr(strings.TrimSpace(d)); err == nil && a.Is4() {
			v.dns = append(v.dns, netip.AddrPortFrom(a, 53).String())
		}
	}
	v.dns = append(v.dns, "1.1.1.1:53")
	v.route = route(v.dial)
	return v, nil
}

var errNoIPv4 = errors.New("the VPN needs IPv4, and this WireGuard file has only IPv6 for its address, its allowed IPs or its server")

// onlyIPv4 leaves the IPv6 addresses out of a WireGuard file. Providers put
// both in, and gluetun stops at the first one, because a sandbox has no IPv6.
func onlyIPv4(conf []byte) ([]byte, error) {
	var b bytes.Buffer
	had, kept := map[string]bool{}, map[string]bool{}
	for line := range bytes.Lines(conf) {
		k, list, _ := strings.Cut(string(line), "=")
		name := strings.ToLower(strings.TrimSpace(k))
		// As gluetun reads it: a comment begins at the first of these, also
		// without a space before it.
		if i := strings.IndexAny(list, "#;"); i >= 0 {
			list = list[:i]
		}
		if name != "address" && name != "allowedips" || !strings.Contains(list, ":") {
			b.Write(line)
			kept[name] = true
			continue
		}
		had[name] = true
		var four []string
		for _, a := range strings.Split(list, ",") {
			if a = strings.TrimSpace(a); a != "" && !strings.Contains(a, ":") {
				four = append(four, a)
			}
		}
		if len(four) > 0 {
			b.WriteString(strings.TrimSpace(k) + " = " + strings.Join(four, ", ") + "\n")
			kept[name] = true
		}
	}
	for name := range had {
		if !kept[name] {
			return nil, errNoIPv4
		}
	}
	return b.Bytes(), nil
}

// Route is the way out through the VPN. It has no other way: without the VPN
// each connection fails.
func (v *VPN) Route() *Route { return v.route }

// Start connects, if that is not done yet, and returns when it works.
func (v *VPN) Start(ctx context.Context) error {
	_, _, err := v.proxy(ctx)
	return err
}

func (v *VPN) name() string { return v.engine.name() + "-vpn" }

func (v *VPN) proxy(ctx context.Context) (addr, key string, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done {
		return "", "", errors.New("the VPN was switched off")
	}
	if v.addr != "" {
		return v.addr, v.key, nil
	}
	// Not with ctx alone: others may wait for the same start.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pullFor)
	defer cancel()
	if _, err := run(v.engine.command(ctx, "image", "inspect", "--format", "{{.Id}}", gluetun)); err != nil {
		if _, err := run(v.engine.command(ctx, "pull", "--quiet", gluetun)); err != nil {
			return "", "", fmt.Errorf("the VPN could not be downloaded: %w", err)
		}
	}
	v.remove(ctx)
	key = rand.Text()
	args := []string{"create", "--name", v.name(), "--pull", "never", "--log-driver", "none",
		"--cap-add", "NET_ADMIN", "--device", "/dev/net/tun", "--security-opt", "no-new-privileges", "--memory", "128m", "--pids-limit", "200",
		"--publish", "127.0.0.1::8888"}
	for _, x := range []string{"VPN_SERVICE_PROVIDER=custom", "VPN_TYPE=wireguard", "HTTPPROXY=on", "HTTPPROXY_USER=workmate", "HTTPPROXY_LOG=off",
		"HTTPPROXY_PASSWORD_SECRETFILE=/secret/key", "WIREGUARD_CONF_SECRETFILE=/secret/wg0.conf",
		// Workmate asks for names itself, through the tunnel. No other services.
		"DNS_SERVER=off", "HEALTH_TARGET_ADDRESSES=1.1.1.1:80", "PUBLICIP_ENABLED=off", "VERSION_INFORMATION=off"} {
		args = append(args, "--env", x)
	}
	if _, err := run(v.engine.command(ctx, append(args, gluetun)...)); err != nil {
		return "", "", fmt.Errorf("the VPN did not start: %w", err)
	}
	fail := func(err error) (string, string, error) {
		v.remove(ctx)
		return "", "", fmt.Errorf("the VPN did not start: %w", err)
	}
	// Through the standard input, so that the key is not in a command or on
	// a disk that Docker shares.
	c, err := v.engine.command(ctx, "cp", "-", v.name()+":/")
	if err != nil {
		return fail(err)
	}
	c.Stdin = bytes.NewReader(secretFiles(map[string][]byte{"wg0.conf": v.conf, "key": []byte(key)}))
	if _, err := run(c, nil); err != nil {
		return fail(err)
	}
	if _, err := run(v.engine.command(ctx, "start", v.name())); err != nil {
		return fail(err)
	}
	for end := time.Now().Add(vpnTime); ; time.Sleep(500 * time.Millisecond) {
		// Published on this computer only, and Docker chooses the port.
		out, err := run(v.engine.command(ctx, "port", v.name(), "8888/tcp"))
		if err == nil {
			addr = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
			var c net.Conn
			try, stop := context.WithTimeout(ctx, 5*time.Second)
			c, err = connect(try, addr, key, "1.1.1.1:80")
			stop()
			if err == nil {
				c.Close()
				v.addr, v.key = addr, key
				return addr, key, nil
			}
		}
		if time.Now().After(end) {
			return fail(fmt.Errorf("it does not connect; look if the WireGuard file still counts (%w)", err))
		}
	}
}

func secretFiles(files map[string][]byte) []byte {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	t.WriteHeader(&tar.Header{Name: "secret/", Typeflag: tar.TypeDir, Mode: 0o700})
	for name, data := range files {
		t.WriteHeader(&tar.Header{Name: "secret/" + name, Mode: 0o600, Size: int64(len(data))})
		t.Write(data)
	}
	t.Close()
	return b.Bytes()
}

func (v *VPN) remove(ctx context.Context) error {
	v.addr = ""
	return v.engine.DropVPN(ctx)
}

// DropVPN removes the container of a VPN, also one of an app that did not end well.
func (e *Engine) DropVPN(ctx context.Context) error {
	_, err := run(e.command(ctx, "rm", "--force", "--volumes", e.name()+"-vpn"))
	return err
}

// Sweep does that if this one did not connect itself.
func (v *VPN) Sweep(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.addr != "" {
		return nil
	}
	return v.remove(ctx)
}

// Close ends the connection. What uses it then has no internet. With an error its
// container can still be there.
func (v *VPN) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.done = true
	v.route.http.CloseIdleConnections()
	if v.addr != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return v.remove(ctx)
	}
	return nil
}

var errProxy = errors.New("the VPN does not answer")

// connect asks the proxy in the container of the VPN for a connection.
func connect(ctx context.Context, proxy, key, address string) (net.Conn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxy)
	if err != nil {
		return nil, errProxy
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", address, address,
		base64.StdEncoding.EncodeToString([]byte("workmate:"+key)))
	// One byte at a time, because what follows is not ours to read.
	var head []byte
	for b := make([]byte, 1); !bytes.HasSuffix(head, []byte("\r\n\r\n")); {
		if _, err := c.Read(b); err != nil || len(head) > 8<<10 {
			c.Close()
			return nil, errProxy
		}
		head = append(head, b[0])
	}
	if f := strings.Fields(string(head)); len(f) < 2 || f[1] != "200" {
		c.Close()
		return nil, errors.New("this cannot be reached through the VPN")
	}
	if !stop() {
		c.Close()
		return nil, ctx.Err()
	}
	return c, nil
}

// through makes one connection in the tunnel. If the container is gone, it is
// started anew, once.
func (v *VPN) through(ctx context.Context, address string) (net.Conn, error) {
	for again := false; ; again = true {
		proxy, key, err := v.proxy(ctx)
		if err != nil {
			return nil, err
		}
		c, err := connect(ctx, proxy, key, address)
		if err != errProxy || again || ctx.Err() != nil {
			return c, err
		}
		v.mu.Lock()
		if out, _ := run(v.engine.command(ctx, "inspect", "--format", "{{.State.Running}}", v.name())); v.addr == proxy && strings.TrimSpace(string(out)) != "true" {
			v.addr = ""
		}
		v.mu.Unlock()
	}
}

// dial finds the address of a name in the tunnel too, so that the network of
// this computer does not see which hosts are used. Like the plain route, it
// looks at the address that is really used.
func (v *VPN) dial(ctx context.Context, _, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, vpnTime+30*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs := []netip.Addr{}
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, a)
	} else if addrs, err = v.lookup(ctx, host); err != nil {
		return nil, err
	}
	err = errInside
	for _, a := range addrs {
		if !public(a) || !a.Unmap().Is4() {
			continue
		}
		var c net.Conn
		if c, err = v.through(ctx, net.JoinHostPort(a.Unmap().String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}

func (v *VPN) lookup(ctx context.Context, host string) (addrs []netip.Addr, err error) {
	for _, server := range v.dns {
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		addrs, err = ask(one, host, func() (net.Conn, error) { return v.through(ctx, server) })
		cancel()
		if err == nil || errors.Is(err, errNoName) {
			return addrs, err
		}
	}
	return nil, err
}
