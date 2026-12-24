package mesh

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tailscale.com/client/local"
)

// How often the certificate authority may be asked. Let's Encrypt refuses a name
// for an hour after five failures, so the first hour has at most three.
const (
	firstPause = 10 * time.Minute
	lastPause  = 12 * time.Hour
	lookAgain  = 6 * time.Hour // with a certificate; Tailscale renews it in time when asked
	tryFor     = 5 * time.Minute
)

// HTTPS lets visitors in on port 443 too, with a certificate that Tailscale
// gets for the name of this program. serve is called once, when the first
// certificate is there. Nothing waits for it: without a certificate there is
// only http. It returns when ctx ends.
//
// tsnet's own ListenTLS asks for a certificate at every visit that finds none,
// and a browser tries https by itself. So here only this loop asks.
func (n *Node) HTTPS(ctx context.Context, serve func(net.Listener)) {
	said, last, open := "", "", false
	say := func(what, format string, a ...any) {
		if said != what {
			said = what
			log.Printf(format, a...)
		}
	}
	var due time.Time
	pause := firstPause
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
			n.setCert(nil)
			say("off", "only http for now. For https, which a phone needs to install the page as an app, switch on MagicDNS and HTTPS Certificates under DNS in Tailscale's admin console. No restart is needed")
			continue
		case name == last && time.Now().Before(due):
			continue
		case name != last:
			n.setCert(nil)
			last, pause = name, firstPause
		}
		cert, err := n.fetch(ctx, name)
		if err == nil && !open {
			var ln net.Listener
			if ln, err = n.listen(":443"); err == nil {
				open = true
				go serve(tls.NewListener(ln, &tls.Config{GetCertificate: n.certificate}))
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			wait := pause
			if after, ok := local.RateLimitRetryAfter(err); ok {
				wait = max(wait, after)
			}
			due, pause = time.Now().Add(wait), min(2*pause, lastPause)
			say("failed", "no certificate for https: %v. http works as before. The next try is in %v, and later ones wait longer. If this stays, look whether HTTPS Certificates is on under DNS in Tailscale's admin console", err, wait)
			continue
		}
		n.setCert(cert)
		due, pause = time.Now().Add(lookAgain), firstPause
		say("on", "https works on https://%s/. Once a device has opened that, pages on http go there too", name)
	}
}

func (n *Node) fetch(ctx context.Context, name string) (*tls.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, tryFor)
	defer cancel()
	certPEM, keyPEM, err := n.pair(ctx, name)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &cert, cert.Leaf.VerifyHostname(name)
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
// page on http to https, but only after a device really got an answer there: a
// certificate alone does not tell that port 443 can be reached. The API stays on
// http, because the apps use it.
func (n *Node) Front(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			n.reached(r.Host)
		} else if name := n.secureName(); name != "" && opensPage(r) && n.HostOK(r.Host) {
			// For now only, and not kept: https can be switched off again.
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	})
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
	if len(n.names) == 0 || n.proven != n.names[0] {
		return ""
	}
	return n.proven
}

func (n *Node) provenFile() string { return filepath.Join(n.dir, "https-reached") }

// reached remembers, also after a restart, that a device got through on 443 by
// the name in the certificate.
func (n *Node) reached(host string) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.names) == 0 || n.proven == n.names[0] || !strings.EqualFold(strings.TrimSuffix(host, "."), n.names[0]) {
		return
	}
	n.proven = n.names[0]
	if err := os.WriteFile(n.provenFile(), []byte(n.proven), 0o600); err != nil {
		log.Print("after a restart, pages on http stay there until a device opens https: ", err)
	}
}
