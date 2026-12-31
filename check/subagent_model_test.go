//go:build check

package check

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestSubagentModel asks the real agents for a subagent with another model than
// that of the session. The rights are per model, so none may be used.
func TestSubagentModel(t *testing.T) {
	folder := t.TempDir()
	model, _ := url.Parse(fakeModel(t, folder))
	var mu sync.Mutex
	used, part := map[string]int{}, false
	to := httputil.NewSingleHostReverseProxy(model)
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var q struct{ Model string }
		if json.Unmarshal(body, &q) == nil && q.Model != "" {
			mu.Lock()
			used[q.Model]++
			part = part || bytes.Contains(body, []byte("plum")) && !bytes.Contains(body, []byte("agent with: "))
			mu.Unlock()
		}
		to.ServeHTTP(w, r)
	}))
	defer between.Close()
	claude := agent.Account{ID: "claude", Kind: wire.Claude, Dir: t.TempDir()}
	for _, k := range []struct {
		account     agent.Account
		model, next string
		other       string
		subagent    bool
	}{
		{claude, "claude-opus-5-6", "claude-sonnet-5-6", "haiku", true},
		{openAI(t, between.URL), "gpt-6-sol", "gpt-5.6", "gpt-6-luna", false},
	} {
		t.Run(k.account.ID, func(t *testing.T) {
			done, seen := make(chan wire.Event, 1000), []string{}
			h := &agent.Host{Env: []string{"ANTHROPIC_BASE_URL=" + between.URL, "ANTHROPIC_API_KEY=check", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"},
				Emit: func(_ string, ev wire.Event) {
					mu.Lock()
					seen = append(seen, ev.Kind+" "+ev.Tool+" "+ev.Text)
					mu.Unlock()
					if ev.Kind == wire.Done {
						done <- ev
					}
				}}
			defer h.Close()
			for _, m := range []string{k.model, k.next} { // also after a change of model halfway
				mu.Lock()
				clear(used)
				part = false
				mu.Unlock()
				if err := h.Send(agent.Job{Session: "s", Folder: folder, Account: k.account, Model: m}, "agent with: "+k.other+" the word is plum"); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-time.After(40 * time.Second):
					mu.Lock()
					defer mu.Unlock()
					t.Fatalf("waited in vain with %s, requests %v, events %q", m, used, seen)
				}
				time.Sleep(time.Second) // for one that goes on by itself
				mu.Lock()
				if used[m] == 0 || len(used) != 1 {
					t.Errorf("a session with %s used %v", m, used)
				}
				if part != k.subagent {
					t.Errorf("with %s a subagent was there: %v", m, part)
				}
				mu.Unlock()
			}
		})
	}
	if !t.Failed() {
		t.Log("✓ a subagent never gets another model than the session")
	}
}

// asksDomains is where Claude Code asks whether it may read a page of a domain, also when its model
// has another address. Without an answer it does not read the page, so here that comes from the test.
const asksDomains = "api.anthropic.com"

// servesPage serves a page on this computer, and says yes to that question.
func servesPage(t *testing.T, page http.Handler) *httptest.Server {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	form := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{asksDomains}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	root, err := x509.CreateCertificate(rand.Reader, form, form, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != asksDomains {
			page.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/api/web/domain_info" {
			t.Errorf("Claude Code asks %s for %s", r.Host, r.URL.Path)
		}
		answer(w, 200, map[string]any{"domain": r.URL.Query().Get("domain"), "can_fetch": true})
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{root}, PrivateKey: key}}}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// domainsHere is a proxy that brings that question to the page, and nothing to the internet.
func domainsHere(t *testing.T, page *httptest.Server) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != asksDomains+":443" {
			t.Logf("not let through: %s %s", r.Method, r.Host)
			http.Error(w, "not here", http.StatusForbidden)
			return
		}
		to, err := net.Dial("tcp", page.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		from, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			to.Close()
			return
		}
		go func() { io.Copy(to, from); to.Close() }()
		io.Copy(from, to)
		from.Close()
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// TestSubagentModelOfAKeptFolder does that for a folder that is kept for some models.
// There also the helper that explores and the reading of a web page keep to the one model
// of the session. Without that they took others, which it shows first.
func TestSubagentModelOfAKeptFolder(t *testing.T) {
	folder := t.TempDir()
	model, _ := url.Parse(fakeModel(t, folder))
	page := servesPage(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html><body><h1>About plums</h1><p>"+strings.Repeat("A plum is a fruit. ", 50)+"</p></body></html>")
	}))
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: page.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	domains := domainsHere(t, page)
	var mu sync.Mutex
	used, beside := map[string]int{}, 0
	to := httputil.NewSingleHostReverseProxy(model)
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var q struct{ Model string }
		if json.Unmarshal(body, &q) == nil && q.Model != "" {
			mu.Lock()
			used[q.Model]++
			// Work beside the conversation, and not a count of its tokens.
			if r.URL.Path == "/v1/messages" && bytes.Contains(body, []byte("plum")) && !bytes.Contains(body, []byte("the session says")) {
				beside++
			}
			mu.Unlock()
		}
		to.ServeHTTP(w, r)
	}))
	defer between.Close()
	others := map[string]bool{}
	for _, only := range []bool{false, true} {
		for _, m := range []string{"claude-fable-5-2", "claude-opus-5-6"} {
			if !only && m == "claude-opus-5-6" {
				continue // the other one shows it all
			}
			done, seen := make(chan wire.Event, 1000), []string{}
			turn := &wire.Turn{}
			h := &agent.Host{Env: []string{"ANTHROPIC_BASE_URL=" + between.URL, "ANTHROPIC_API_KEY=check", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "NODE_EXTRA_CA_CERTS=" + ca, "HTTPS_PROXY=" + domains, "NO_PROXY=127.0.0.1",
				"ANTHROPIC_DEFAULT_HAIKU_MODEL=claude-haiku-4-5"}, // as it is for an account; behind another address Claude Code takes that of the session
				Decide: func(string, agent.Action) string { return wire.Yes },
				Emit: func(_ string, ev wire.Event) {
					mu.Lock()
					defer mu.Unlock()
					seen = append(seen, ev.Kind+" "+ev.Tool+" "+ev.Text)
					if ev.Kind == wire.Turned {
						turn = ev.Turn
					}
					if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
						done <- ev
					}
				}}
			account := agent.Account{ID: "claude", Kind: wire.Claude, Dir: t.TempDir()}
			for _, ask := range []string{"agent with: haiku the word is plum", "agent: Explore the word is plum", "page: " + page.URL + "/"} {
				mu.Lock()
				clear(used)
				beside, seen = 0, nil
				mu.Unlock()
				// The first words mark the conversation itself.
				if err := h.Send(agent.Job{Session: "s", Folder: folder, Account: account, Model: m, Only: only, Notes: "the session says"}, ask); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-time.After(40 * time.Second):
					h.Close()
					t.Fatalf("%s: waited in vain with %s, requests %v, events %q", ask, m, used, seen)
				}
				time.Sleep(time.Second) // for one that goes on by itself
				mu.Lock()
				t.Logf("only %v, %s, %s: %v, beside it %d, others %q", only, m, strings.Fields(ask)[0:2], used, beside, turn.Others)
				if only && (used[m] == 0 || len(used) != 1 || len(turn.Others) > 0) {
					t.Errorf("a session with only %s used %v, and tells of %q", m, used, turn.Others)
				}
				if beside == 0 {
					t.Errorf("with %s nothing worked beside the session for %q, so this shows nothing: %.1500q", m, ask, seen)
				}
				others[ask] = others[ask] || !only && len(used) > 1
				mu.Unlock()
			}
			h.Close()
		}
	}
	t.Logf("without that, another model worked for: %v", others)
}
