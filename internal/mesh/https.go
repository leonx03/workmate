package mesh

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// How often the certificate authority may be asked. Let's Encrypt refuses a name
// for an hour after five failures, so the first hour has at most three.
const (
	firstPause = 10 * time.Minute
	lastPause  = 12 * time.Hour
	lookAgain  = 6 * time.Hour // with a certificate; Tailscale renews it in time when asked
	tryFor     = time.Minute
)

// ListenTLS waits for visitors on port 443 of the private network, and keeps a
// certificate for them until ctx ends. While there is none, it refuses them.
//
// tsnet's own ListenTLS asks for a certificate at every visit that finds none,
// and a browser tries https by itself. So here only keepCert asks.
func (n *Node) ListenTLS(ctx context.Context) (net.Listener, error) {
	ln, err := n.ts.Listen("tcp", ":443")
	if err != nil {
		return nil, err
	}
	go n.keepCert(ctx)
	return n.overTLS(ln), nil
}

func (n *Node) overTLS(ln net.Listener) net.Listener {
	n.setOpen(true)
	return tls.NewListener(watched{ln, n}, &tls.Config{GetCertificate: n.certificate})
}

// watched tells when nobody listens on 443 any more. A server that stops also
// closes its listener.
type watched struct {
	net.Listener
	n *Node
}

func (w watched) Close() error {
	w.n.setOpen(false)
	return w.Listener.Close()
}

func (n *Node) setOpen(open bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.open = open
}

// keepCert gets the certificate for the name of this program, and a new one in time.
func (n *Node) keepCert(ctx context.Context) {
	said, last := "", ""
	say := func(what, format string, a ...any) {
		if said != what {
			said = what
			log.Printf(format, a...)
		}
	}
	var next try
	for {
		select {
		case <-time.After(n.tick):
		case <-ctx.Done():
			return
		}
		name, on := n.certName()
		switch {
		case name == "":
			continue // not on the network yet
		case !on:
			if said != "off" {
				os.Remove(n.tryFile())
			}
			n.setCert(nil)
			last = ""
			say("off", "only http for now. For https, which a phone needs to install the page as an app, switch on MagicDNS and HTTPS Certificates under DNS in Tailscale's admin console. No restart is needed")
			continue
		case name != last:
			n.setCert(nil)
			last, next = name, n.failedBefore(name)
			if wait := time.Until(next.Due); wait > 0 {
				say("waits", "no certificate for https: that failed before this start. http works as before. The next try is in %v", wait.Round(time.Second))
			}
		}
		if time.Now().Before(next.Due) {
			continue
		}
		cert, err := n.fetch(ctx, name)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			wait := next.Pause
			next = try{name, time.Now().Add(wait), min(2*wait, lastPause)}
			b, _ := json.Marshal(next)
			if err := os.WriteFile(n.tryFile(), b, 0o600); err != nil {
				log.Print("after a restart, the next try for a certificate does not wait: ", err)
			}
			say("failed", "no certificate for https: %v. http works as before. The next try is in %v, and later ones wait longer. If this stays, look whether HTTPS Certificates is on under DNS in Tailscale's admin console", err, wait)
			continue
		}
		n.setCert(cert)
		os.Remove(n.tryFile())
		next = try{name, time.Now().Add(lookAgain), firstPause}
		say("on", "https works on https://%s/. Once a linked device has opened that, pages on http go there too", name)
	}
}

// try is when to ask for a certificate again, and how long to wait if that fails
// too. After a failure it is kept on disk: restarts may not flood the authority.
type try struct {
	Name  string
	Due   time.Time
	Pause time.Duration
}

func (n *Node) tryFile() string { return filepath.Join(n.dir, "https-next-try") }

func (n *Node) failedBefore(name string) try {
	var t try
	b, err := os.ReadFile(n.tryFile())
	if err != nil || json.Unmarshal(b, &t) != nil || t.Name != name || t.Pause < firstPause || t.Pause > lastPause || time.Until(t.Due) > lastPause {
		return try{Name: name, Pause: firstPause}
	}
	return t
}

func (n *Node) fetch(ctx context.Context, name string) (*tls.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, tryFor)
	defer cancel()
	certPEM, keyPEM, err := n.pair(ctx, name)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	return &cert, err
}

// fromLibrary lets one line of Tailscale's library through: that renewing failed.
// It does so in the background, and the old certificate hides it until it ends.
func (n *Node) fromLibrary(format string, a ...any) {
	if !strings.Contains(format, "async renewal failed") {
		return
	}
	why := fmt.Sprint(a...)
	n.mu.Lock()
	if len(n.names) > 0 {
		_, network, _ := strings.Cut(n.names[0], ".")
		why = strings.ReplaceAll(why, n.names[0], "this server")
		if network != "" {
			why = strings.ReplaceAll(why, network, "this network")
		}
	}
	n.mu.Unlock()
	log.Print("the certificate for https could not be renewed; the old one works until it ends: ", why)
}

// certName returns the full name of this program, and whether Tailscale gives
// certificates for it. The name is empty while that is not known.
func (n *Node) certName() (name string, on bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state != "Running" || len(n.names) == 0 {
		return "", false
	}
	return n.names[0], slices.Contains(n.certNames, n.names[0])
}

func (n *Node) setCert(c *tls.Certificate) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cert = c
}

func (n *Node) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cert == nil || time.Now().After(n.cert.Leaf.NotAfter) {
		return nil, errors.New("no certificate now")
	}
	return n.cert, nil
}

// Front goes before the handler of both ports. It sends a browser that opens the
// page by name on http to https, but only after a linked device really got an
// answer there: a certificate alone does not tell that port 443 can be reached.
// Who comes by address stays: perhaps that device cannot look up the name, and it
// is the way back when https fails. The API stays on http for the apps.
func (n *Node) Front(next http.Handler, linked func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			// The page asks the API at once, and only there devices are told apart.
			if strings.HasPrefix(r.URL.Path, "/api/") && n.unproven(r.Host) && linked(r) {
				n.prove(bareHost(r.Host))
			}
		} else if name := n.secureName(); name != "" && opensPage(r) && n.HostOK(r.Host) && !isAddr(r.Host) {
			// For now only, and not kept: https can be switched off again.
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isAddr(host string) bool {
	_, err := netip.ParseAddr(bareHost(host))
	return err == nil
}

// opensPage reports whether a browser opens the page itself. On http it does not
// say so in Sec-Fetch-Mode, but only then it asks for HTML.
func opensPage(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/" &&
		strings.Contains(r.Header.Get("Accept"), "text/html") &&
		r.Header.Get("Authorization") == "" && r.Header.Get("X-Workmate") == ""
}

// secureName returns the name to send browsers to, or nothing if https does not
// work now or was never reached.
func (n *Node) secureName() string {
	if _, err := n.certificate(nil); err != nil {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.open || len(n.names) == 0 || n.proven != n.names[0] {
		return ""
	}
	return n.proven
}

func (n *Node) provenFile() string { return filepath.Join(n.dir, "https-reached") }

// unproven reports whether a visit on 443 to host, the name in the certificate,
// would be the first.
func (n *Node) unproven(host string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.names) > 0 && n.proven != n.names[0] && bareHost(host) == strings.ToLower(n.names[0])
}

// prove remembers, also after a restart, that a device got through on 443.
func (n *Node) prove(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.proven = name
	if err := os.WriteFile(n.provenFile(), []byte(n.proven), 0o600); err != nil {
		log.Print("after a restart, pages on http stay there until a device opens https: ", err)
	}
}
