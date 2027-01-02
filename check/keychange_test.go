//go:build check

package check

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- The made-up service and vault ----

type madeKey struct {
	id, name, value string
	used            string
	dead            bool
	rights          map[string]any
}

// shop is Cloudflare, SendGrid, Anthropic and a vault in one, on this computer. It knows the few requests
// of the cards, and gives each key back in its errors, as a careless service could.
type shop struct {
	t    *testing.T
	addr string
	root []byte

	mu      sync.Mutex
	manager map[string]string // by site
	keys    map[string][]*madeKey
	token   string
	items   map[string][2]string // name and value, by where it is
	gone    []string             // archived or removed
	broken  bool                 // the vault takes nothing
	breaks  bool                 // it does that from the next real key on
	n       int
}

const (
	cloudflare, sendgrid = "api.cloudflare.com", "api.sendgrid.com"
	anthropic            = "api.anthropic.com" // only a person makes and revokes keys there
	theVault             = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	managers             = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	managerItem          = "cccccccccccccccccccccccccc"
)

// random is a part of a key that cannot be anywhere by chance.
func random() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func newShop(t *testing.T) *shop {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	form := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{cloudflare, sendgrid, anthropic, "vault.example"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	s := &shop{t: t, items: map[string][2]string{}, token: "ops_" + random()}
	if s.root, err = x509.CreateCertificate(rand.Reader, form, form, &key.PublicKey, key); err != nil {
		t.Fatal(err)
	}
	policy := map[string]any{"effect": "allow", "permission_groups": []any{map[string]any{"id": "group-1"}}, "resources": map[string]any{"com.cloudflare.api.account.zone.made-up": "*"}}
	s.manager = map[string]string{cloudflare: "cfut-" + random(), sendgrid: "SG.the-one-that-makes-keys." + random()}
	s.items[managers+"/"+managerItem] = [2]string{"The key maker", s.manager[cloudflare]}
	s.keys = map[string][]*madeKey{
		cloudflare: {
			{id: "0123456789abcdef-the-old", name: "website-2025", value: "cfut-" + random(), used: "2026-12-28T09:10:11Z", rights: map[string]any{"policies": []any{policy}}},
			{id: "0123456789abcdef-the-other", name: "website-2025", value: "cfut-" + random(), rights: map[string]any{"policies": []any{policy}}},
			{id: "0123456789abcdef-the-maker", name: "maker", value: s.manager[cloudflare], rights: map[string]any{"policies": []any{policy}}},
		},
		sendgrid: {
			{id: "the-old-one-that-sends", name: "newsletter-2025", value: "SG.the-old-one-that-sends." + random(), rights: map[string]any{"scopes": []any{"mail.send"}}},
			{id: "the-one-that-makes-keys", name: "maker", value: s.manager[sendgrid], rights: map[string]any{"scopes": []any{"api_keys.create"}}},
		},
	}
	hs := httptest.NewUnstartedServer(s)
	hs.Config.ErrorLog = log.New(io.Discard, "", 0)
	hs.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{s.root}, PrivateKey: key}}}
	hs.StartTLS()
	t.Cleanup(hs.Close)
	s.addr = hs.Listener.Addr().String()
	return s
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch r.Host {
	case "vault.example":
		s.vault(w, r, key)
	case cloudflare, sendgrid:
		s.service(w, r, key)
	case anthropic:
		s.byPersons(w, r, key)
	default:
		s.t.Errorf("the keeper asks for %s", r.Host)
	}
}

func (s *shop) vault(w http.ResponseWriter, r *http.Request, token string) {
	var q struct{ Name, Item, Value string }
	json.NewDecoder(r.Body).Decode(&q)
	if token != s.token {
		http.Error(w, "no, "+token, 403)
		return
	}
	if s.breaks && r.URL.Path == "/store" && !strings.HasSuffix(q.Name, "-try") {
		s.broken = true
	}
	if s.broken && r.URL.Path != "/open" {
		http.Error(w, "out of order, "+q.Value, 503)
		return
	}
	out := map[string]any{}
	switch r.URL.Path {
	case "/open":
		if q.Name != "Example keys" || q.Item != "Key makers" {
			http.Error(w, "no", 403)
			return
		}
	case "/store":
		s.n++
		out["item"] = fmt.Sprintf("%s/%026d", theVault, s.n)
		s.items[out["item"].(string)] = [2]string{q.Name, q.Value}
	case "/find":
		found := []string{}
		for at, x := range s.items {
			if x[0] == q.Name && strings.HasPrefix(at, theVault) {
				found = append(found, at)
			}
		}
		out["items"] = found
	case "/read":
		x, ok := s.items[q.Item]
		if !ok {
			http.Error(w, "no", 403)
			return
		}
		out["value"] = x[1]
	case "/archive", "/remove":
		delete(s.items, q.Item)
		s.gone = append(s.gone, q.Item)
	}
	answer(w, 200, out)
}

func (s *shop) find(site string, ok func(*madeKey) bool) *madeKey {
	for _, k := range s.keys[site] {
		if !k.dead && ok(k) {
			return k
		}
	}
	return nil
}

func (s *shop) service(w http.ResponseWriter, r *http.Request, key string) {
	site, cf := r.Host, r.Host == cloudflare
	good := func(status int, v any) {
		if cf {
			v = map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": v, "result_info": map[string]any{"total_count": 3}}
		}
		answer(w, status, v)
	}
	bad := func(status int) {
		answer(w, status, map[string]any{"success": false, "errors": []any{map[string]any{"code": 1, "message": "no, " + key}}})
	}
	base, try := "/v3/api_keys", "/v3/scopes"
	if cf {
		base, try = "/client/v4/user/tokens", "/client/v4/user/tokens/verify"
	}
	show := func(k *madeKey) map[string]any {
		one := map[string]any{"name": k.name}
		for name, v := range k.rights {
			one[name] = v
		}
		if !cf {
			one["api_key_id"] = k.id
			return one
		}
		one["id"], one["status"], one["issued_on"] = k.id, "active", "2025-03-04T05:06:07Z"
		if k.used != "" {
			one["last_used_on"] = k.used
		}
		return one
	}
	path := r.URL.Path
	if path == try {
		switch k := s.find(site, func(k *madeKey) bool { return k.value == key }); {
		case k == nil:
			bad(401)
		case cf:
			good(200, map[string]any{"id": k.id, "status": "active"})
		default:
			good(200, k.rights)
		}
		return
	}
	if key != s.manager[site] {
		bad(403)
		return
	}
	k := s.find(site, func(k *madeKey) bool { return base+"/"+k.id == path })
	switch {
	case path == base && r.Method == "GET":
		all := []any{}
		for _, k := range s.keys[site] {
			if !k.dead {
				all = append(all, show(k))
			}
		}
		if cf {
			if r.URL.Query().Get("page") != "1" {
				all = []any{}
			}
			good(200, all)
			return
		}
		good(200, map[string]any{"result": all})
	case path == base && r.Method == "POST":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		k := &madeKey{id: fmt.Sprintf("number-of-the-new-one-%d", len(s.keys[site])), name: body["name"].(string), rights: body}
		if k.value = "SG." + k.id + "." + random(); cf {
			k.value = "cfut-" + random()
		}
		delete(k.rights, "name")
		s.keys[site] = append(s.keys[site], k)
		one := show(k)
		if cf {
			one["value"] = k.value
			good(200, one)
			return
		}
		one["api_key"] = k.value
		good(201, one)
	case k == nil:
		bad(404)
	case r.Method == "GET" && cf:
		good(200, show(k))
	case r.Method == "GET":
		good(200, map[string]any{"result": []any{show(k)}})
	case r.Method == "DELETE" && cf:
		k.dead = true
		good(200, map[string]any{"id": k.id})
	case r.Method == "DELETE":
		k.dead = true
		w.WriteHeader(204)
	default:
		bad(405)
	}
}

// byPersons is a service that can only try a key.
func (s *shop) byPersons(w http.ResponseWriter, r *http.Request, key string) {
	bad := func(status int, kind string) {
		answer(w, status, map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": "no, " + key}})
	}
	switch {
	case r.Method != "GET" || r.URL.RequestURI() != "/v1/models?limit=1" || r.Header.Get("anthropic-version") == "":
		s.t.Errorf("a request that is not on the card: %s %s", r.Method, r.URL)
		bad(404, "not_found_error")
	case s.find(anthropic, func(k *madeKey) bool { return k.value == key }) == nil:
		bad(401, "authentication_error")
	default:
		answer(w, 200, map[string]any{"data": []any{map[string]any{"id": "made-up", "type": "model"}}, "has_more": true})
	}
}

// secrets are all that nobody but the keeper may have.
func (s *shop) secrets() (all map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all = map[string]string{"the sign-in to the vault": s.token}
	for site, keys := range s.keys {
		for _, k := range keys {
			all["the key "+k.id+" of "+site] = k.value
		}
	}
	return all
}

// ---- The keeper ----

// realKeeper is the keeper from this source with the made-up part of check/keeper in it, and
// that packed as a release has it.
func realKeeper(t *testing.T, s *shop) (program, pack []byte) {
	t.Helper()
	dir := t.TempDir()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	where := fmt.Sprintf("//go:build madeupkeeper\n\npackage keeper\n\nconst madeUpAt = %q\n\nvar madeUpRoot = %#v\n", s.addr, s.root)
	if err := os.WriteFile(filepath.Join(dir, "where.go"), []byte(where), 0o600); err != nil {
		t.Fatal(err)
	}
	add := filepath.Join(root, "internal", "keeper", "madeup")
	b, _ := json.Marshal(map[string]any{"Replace": map[string]string{add + ".go": filepath.Join(root, "check", "keeper", "madeup.go"), add + "where.go": filepath.Join(dir, "where.go")}})
	if err := os.WriteFile(filepath.Join(dir, "overlay.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "workmate-keeper.exe")
	c := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-tags", "madeupkeeper", "-overlay", filepath.Join(dir, "overlay.json"), "-o", file, "./cmd/workmate-keeper")
	c.Dir, c.Env = root, append(os.Environ(), "CGO_ENABLED=0")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if program, err = os.ReadFile(file); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(program, []byte("vault.example")) {
		t.Fatal("check/keeper.sh looks for a name that is not in this one either")
	}
	if pack, err = packed.Pack(program); err != nil {
		t.Fatal(err)
	}
	return program, pack
}

// ---- Who hears what ----

// heard keeps all that goes by, to look for keys in it.
type heard struct {
	mu   sync.Mutex
	text map[string]*bytes.Buffer
}

func (h *heard) Write(where string, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.text == nil {
		h.text = map[string]*bytes.Buffer{}
	}
	if h.text[where] == nil {
		h.text[where] = &bytes.Buffer{}
	}
	h.text[where].Write(b)
}

type into struct {
	h     *heard
	where string
}

func (i into) Write(b []byte) (int, error) { i.h.Write(i.where, b); return len(b), nil }

type both struct {
	io.Reader
	io.Closer
}

type heardAnswer struct {
	http.ResponseWriter
	to into
}

func (a heardAnswer) Write(b []byte) (int, error) { a.to.Write(b); return a.ResponseWriter.Write(b) }
func (a heardAnswer) Flush()                      { http.NewResponseController(a.ResponseWriter).Flush() }
func (a heardAnswer) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// hears lets next answer, and keeps each answer. Of a request it keeps the address, and with
// bodies also what was sent: only the window of the computer itself may get a key.
func (h *heard) hears(where string, bodies bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("Accept-Encoding") // to be able to read it
		h.Write("the addresses that "+where+" gets", []byte(r.URL.String()+"\n"))
		if bodies {
			r.Body = both{io.TeeReader(r.Body, into{h, "what " + where + " gets"}), r.Body}
		}
		next.ServeHTTP(heardAnswer{w, into{h, "what " + where + " says"}}, r)
	})
}

// writings are the ways in which a key can stand somewhere.
func writings(key string) (all []string) {
	all = []string{key, hex.EncodeToString([]byte(key)), url.QueryEscape(key)}
	for from := range 3 {
		b := base64.StdEncoding.EncodeToString([]byte(key[from:]))
		all = append(all, b[:len(b)-4])
	}
	wide := make([]byte, 0, 2*len(key))
	for _, c := range []byte(key) {
		wide = append(wide, c, 0)
	}
	return append(all, string(wide))
}

// ---- The world ----

type keyWorld struct {
	*shop
	t       *testing.T
	home    string // all of the app, the server and the agent is in here
	folder  string
	heard   *heard
	hs, win *httptest.Server
	core    *app.App
	stop    func() // the app
	pc      string
	word    string
	client  *http.Client
	atPC    *http.Client
	model   string
	stopSrv func()
}

// thinks is how long the model takes for an answer to what a thread hears of its key change. So
// that thread is surely still at work when the next question is there.
const thinks = 3 * time.Second

func newKeyWorld(t *testing.T) *keyWorld {
	k := &keyWorld{t: t, shop: newShop(t), heard: &heard{}, word: "a made-up password " + random()}
	program, pack := realKeeper(t, k.shop)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(pack) }))
	t.Cleanup(release.Close)
	app.TakeKeeper(t, program, pack, release.URL)

	home, err := os.MkdirTemp("", "workmate-check-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	k.home, k.folder = home, filepath.Join(home, "code")
	model, err := url.Parse(fakeModel(t, k.folder))
	if err != nil {
		t.Fatal(err)
	}
	answers := httputil.NewSingleHostReverseProxy(model)
	through := httptest.NewServer(k.heard.hears("the model", true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Body = io.NopCloser(bytes.NewReader(b)); bytes.Contains(b, []byte("This is about the key change")) {
			time.Sleep(thinks)
		}
		answers.ServeHTTP(w, r)
	})))
	t.Cleanup(through.Close)
	k.model = through.URL
	temp := filepath.Join(home, "temp")
	for _, dir := range []string{k.folder, temp, filepath.Join(home, "agent"), filepath.Join(home, "app")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"TEMP", "TMP", "TMPDIR"} { // also what anybody leaves there is looked at
		t.Setenv(name, temp)
	}
	was := log.Writer()
	log.SetOutput(io.MultiWriter(was, into{k.heard, "the log"}))
	t.Cleanup(func() { log.SetOutput(was) })

	srv, err := server.New(server.Options{Dir: filepath.Join(home, "server"), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		if id == "" {
			id = "phone"
		}
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-" + id}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	k.hs = httptest.NewServer(k.heard.hears("the server", true, srv))
	t.Cleanup(k.hs.Close)
	t.Cleanup(k.hs.CloseClientConnections)
	k.client = k.as(func() string { return k.hs.URL }, "phone")
	k.atPC = k.as(func() string { return k.win.URL }, "")

	cfg, _ := json.Marshal(app.Config{Server: "workmate", Name: "pc", Key: "key"})
	if err := os.WriteFile(filepath.Join(home, "app", "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	k.boot()
	do(k.client, "GET", "/api/me", nil, nil)
	k.until("both are linked", func() bool {
		for _, d := range srv.Devices() {
			if d.Waiting {
				srv.Approve(d.ID)
			}
			if d.Computer {
				k.pc = d.ID
			}
		}
		return len(srv.Devices()) == 2 && k.core.LinkState() == app.Linked
	})
	return k
}

func (k *keyWorld) as(at func() string, peer string) *http.Client {
	return &http.Client{Timeout: time.Minute, Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		if peer != "" {
			r.Header.Set("X-Peer", peer)
		}
		r.URL.Host, r.Host = strings.TrimPrefix(at(), "http://"), ""
		return http.DefaultTransport.RoundTrip(r)
	})}
}

func (k *keyWorld) boot() {
	k.t.Helper()
	dir := filepath.Join(k.home, "agent")
	core, err := app.Open(app.Options{Dir: filepath.Join(k.home, "app"), Version: "check", Client: k.as(func() string { return k.hs.URL }, "pc"),
		Agent: &agent.Host{Env: []string{"HOME=" + dir, "USERPROFILE=" + dir, "CLAUDE_CONFIG_DIR=" + dir, "ANTHROPIC_BASE_URL=" + k.model,
			"ANTHROPIC_API_KEY=check", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_OAUTH_TOKEN=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}},
		GitHub: &github.Client{Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }},
		Memory: func() (memory.Room, error) { return memory.Room{Total: 64 << 30, Free: 48 << 30}, nil }})
	if err != nil {
		k.t.Fatal(err)
	}
	k.core = core
	// The window may get a key, and never says one.
	k.win = httptest.NewServer(k.heard.hears("the window", false, core.Window(app.Desktop{LoginURL: func() string { return "" }})))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()
	win, once := k.win, sync.Once{}
	k.stop = func() {
		once.Do(func() {
			cancel()
			<-done
			win.CloseClientConnections()
			win.Close()
			if err := core.LetGo(); err != nil {
				k.t.Error(err)
			}
		})
	}
	k.t.Cleanup(k.stop)
}

func (k *keyWorld) until(what string, ok func() bool) {
	k.t.Helper()
	for end := time.Now().Add(100 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	k.t.Fatalf("waited in vain: %s; it is now %+v", what, k.changes())
}

// changes are the key changes as the phone gets them.
func (k *keyWorld) changes() []wire.KeyChange {
	var all struct{ Computers map[string]wire.KeyState }
	do(k.client, "GET", "/api/keychanges", nil, &all)
	return all.Computers[k.pc].Changes
}

// comes waits until the last one is in a state, as the phone sees it.
func (k *keyWorld) comes(state string) (c wire.KeyChange) {
	k.t.Helper()
	k.until("a key change that "+state, func() bool {
		if all := k.changes(); len(all) > 0 {
			c = all[len(all)-1]
		}
		return c.State == state
	})
	return c
}

// window says something in the window of the computer, once no agent works there any more: until
// then no keeper starts, and that is a rule.
func (k *keyWorld) window(path string, body any) {
	k.t.Helper()
	k.until("no session is at work", func() bool {
		st := k.state()
		return len(st.Computers) > 0 && !slices.ContainsFunc(st.Sessions, func(s wire.Session) bool { return s.State == wire.Running || s.State == wire.Asking })
	})
	if code, why := do(k.atPC, "POST", path, body, nil); code/100 != 2 {
		k.t.Fatalf("%s: %d %s", path, code, why)
	}
}

// events are the steps of a session.
func (k *keyWorld) events(id string) []wire.Event {
	var r struct{ Events []wire.Event }
	do(k.client, "GET", "/api/sessions/"+id+"/events", nil, &r)
	return r.Events
}

// nowhere looks for each key in all that anybody said, and in each file. The names and numbers
// of the keys are only for a person, so they are not in a file or with the model either.
func (k *keyWorld) nowhere(names ...string) {
	k.t.Helper()
	look := k.secrets()
	look["the password"] = k.word
	forms := map[string][]string{}
	for what, key := range look {
		forms[what] = writings(key)
	}
	total := 0
	in := func(where string, b []byte, also bool) {
		total += len(b)
		for what, all := range forms {
			for i, form := range all {
				if bytes.Contains(b, []byte(form)) {
					k.t.Errorf("%s is in %s, written in way %d", what, where, i)
				}
			}
		}
		for _, name := range names {
			if also && bytes.Contains(b, []byte(name)) {
				k.t.Errorf("the name or number %q is in %s", name, where)
			}
		}
	}
	k.heard.mu.Lock()
	for where, text := range map[string]string{"what the server says": "website-2025", "what the window says": "website-2025", "what the server gets": "website-2025", "what the model gets": "change_key"} {
		if b := k.heard.text[where]; b == nil || !strings.Contains(b.String(), text) {
			k.t.Errorf("%s has no %s, so it was not kept and this says nothing", where, text)
		}
	}
	for where, b := range k.heard.text {
		in(where, b.Bytes(), where == "the log" || strings.HasSuffix(where, "the model gets"))
	}
	heard := total
	k.heard.mu.Unlock()
	files, held := 0, []string{}
	err := filepath.WalkDir(k.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil // it went meanwhile
		}
		b, err := os.ReadFile(path)
		if err != nil {
			held = append(held, path)
			return nil
		}
		files++
		rel, _ := filepath.Rel(k.home, path)
		in(rel, b, true)
		return nil
	})
	if err != nil || files < 10 || heard < 100_000 {
		k.t.Errorf("it looked at %d files and %d bytes that were said: %v", files, heard, err)
	}
	for _, path := range held { // only a lock, which has nothing in it
		if x, err := os.Stat(path); err == nil && x.Size() > 0 {
			k.t.Errorf("%s could not be looked at", filepath.Base(path))
		}
	}
	k.t.Logf("✓ no key, password or sign-in in %d files and %d bytes that were said", files, heard)
}

func (k *keyWorld) step(s string) { k.t.Logf("✓ %s", s) }

// TestKeyChange is a key change from asking to revoked: a real browser for the person on a
// phone and in the window, the real server, app, agent and keeper, and only the model, the
// service and the vault are made up. After that the keys are looked for everywhere.
func TestKeyChange(t *testing.T) {
	if !seal.Can {
		t.Skip("there are no vaults on this system yet")
	}
	k := newKeyWorld(t)
	k.step("the app has a real keeper to fetch")

	var st wire.State
	k.until("the agent is there", func() bool {
		st = k.state()
		return len(st.Computers) == 1 && len(st.Computers[0].Accounts) == 1 && len(st.Computers[0].Accounts[0].Models) > 0
	})
	account := st.Computers[0].Accounts[0]
	if err := k.core.LinkFolder(k.folder); err != nil {
		t.Fatal(err)
	}
	list := []wire.Change{{What: wire.Direct, To: wire.Yes}, {What: wire.Sandbox, To: wire.No}, {Account: account.ID, What: wire.Who, To: wire.Yes}, {Account: account.ID, What: wire.Write, To: wire.Yes}}
	for i := range list {
		list[i].Folder = k.folder
	}
	if err := k.core.Change("check", true, true, list...); err != nil {
		t.Fatal(err)
	}
	k.until("the server knows what may happen in the folder", func() bool { // linking it comes first, and that is known sooner
		c := k.state().Computers
		return len(c) == 1 && slices.ContainsFunc(c[0].Rights, func(f wire.Folder) bool {
			return f.Direct && !f.Sandbox && f.Who[account.ID].Write == wire.Yes
		})
	})
	begin := func(text string) string {
		t.Helper()
		var made struct{ ID string }
		if code, why := do(k.client, "POST", "/api/sessions", map[string]string{"computer": k.pc, "folder": k.folder, "account": account.ID, "place": wire.Direct, "role": wire.Coordinator, "text": text}, &made); code != 200 {
			t.Fatalf("a session: %d %s", code, why)
		}
		return made.ID
	}
	has := func(id, text string) bool {
		return slices.ContainsFunc(k.events(id), func(ev wire.Event) bool { return strings.Contains(ev.Text+ev.Detail, text) })
	}

	// Without a vault a thread does not have the tool.
	const wish = `call: change_key {"do":"ask","text":"The key of the website is a year old. <b>Please</b> give it a new one."}`
	before := begin(wish)
	k.until("the first thread is done", func() bool {
		return slices.ContainsFunc(k.events(before), func(ev wire.Event) bool { return ev.Kind == wire.Done })
	})
	if n := len(k.changes()); n > 0 {
		t.Errorf("without a vault there are %d key changes", n)
	}
	k.step("without a vault a thread cannot ask")

	k.window("/app/vaults", map[string]string{"name": "Example keys", "reads": "Key makers", "token": k.token, "password": k.word})
	if left := len(k.items); left != 1 {
		t.Errorf("trying the vault left %d items", left)
	}
	k.step("the keeper is fetched, and tried the vault")

	boss := begin(wish)
	asked := k.comes(wire.KeyAsked)
	if asked.Session != boss || !strings.Contains(asked.About, "<b>Please</b>") {
		t.Errorf("%+v", asked)
	}
	k.step("a thread asks")
	k.person(asked.ID)
	k.until("the thread hears the end", func() bool { return has(boss, laid.Revoked.String()) })
	k.looksRight(cloudflare, true)
	k.step("the thread has the end, and no more than that")

	names := []string{"website-2025", "newsletter-2025"}
	for _, keys := range k.keys {
		for _, key := range keys {
			names = append(names, key.id)
		}
	}
	for _, path := range []string{"/api/diagnostics", "/api/sessions/" + boss + "/diagnostics"} {
		if code, why := do(k.client, "GET", path, nil, nil); code != 200 {
			t.Errorf("%s: %d %s", path, code, why)
		}
	}
	do(k.atPC, "GET", "/app/status", nil, nil)
	k.nowhere(names...)

	k.handmade()
	k.holds()
	k.stop()
	k.nowhere(names...)
}

func (k *keyWorld) state() (st wire.State) {
	ctx, cancel := context.WithTimeout(k.t.Context(), 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://workmate/api/live", nil)
	resp, err := k.client.Do(r)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	for lines := bufio.NewReader(resp.Body); ; {
		line, err := lines.ReadString('\n')
		if v, ok := strings.CutPrefix(line, "data: "); ok || err != nil {
			json.Unmarshal([]byte(v), &st)
			return
		}
	}
}

// looksRight looks at the service and the vault: one new key, which is in the vault, with the
// rights of the old one, and nothing else is left.
func (k *keyWorld) looksRight(site string, revoked bool) {
	k.t.Helper()
	k.mu.Lock()
	defer k.mu.Unlock()
	keys := k.keys[site]
	old, made := keys[0], keys[len(keys)-1]
	in := 0
	for at, x := range k.items {
		if x[1] == made.value && strings.HasPrefix(at, theVault) {
			in++
		}
		if strings.HasSuffix(x[0], "-try") {
			k.t.Errorf("a made-up value is left: %s", x[0])
		}
	}
	if made.dead || in != 1 || old.dead != revoked || fmt.Sprint(made.rights) != fmt.Sprint(old.rights) {
		k.t.Errorf("at %s: the new key is dead %v and %d times in the vault, the old one is dead %v, rights %v and %v", site, made.dead, in, old.dead, made.rights, old.rights)
	}
}

// person does the first one, in a browser.
func (k *keyWorld) person(id string) {
	k.t.Helper()
	if !k.page("asked", "", k.word) {
		k.byHand(id)
	}
}

// page does one of the parts of keychange.js, with what a person types there. It says whether
// there is a browser for that.
func (k *keyWorld) page(part, console string, types ...string) bool {
	k.t.Helper()
	if exec.Command("node", "-e", "require('playwright')").Run() != nil {
		cannot(k.t, "Playwright is not installed, so nobody looked at the page")
		return false
	}
	c := exec.Command("node", ours("keychange.js"), part, k.hs.URL, k.win.URL, console)
	c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
	c.Stdin = strings.NewReader(strings.Join(types, "\n") + "\n") // others can see arguments
	out, err := c.Output()
	pages, said, _ := bytes.Cut(out, []byte("\n--\n"))
	k.heard.Write("the pages", pages)
	k.t.Logf("%s", said)
	if err != nil {
		if x, ok := err.(*exec.ExitError); ok {
			k.t.Logf("%s", x.Stderr)
		}
		k.t.Fatal("the page: ", err)
	}
	return true
}

// handmade is one at a service where only a person can make and revoke a key. The keeper has to
// see the old key work, then the person revokes it, and then the keeper sees that it is gone.
func (k *keyWorld) handmade() {
	k.t.Helper()
	old, made := &madeKey{id: "old", value: "made-up-old-" + random()}, &madeKey{id: "new", value: "made-up-new-" + random()}
	k.mu.Lock()
	k.keys[anthropic] = []*madeKey{old, made}
	k.mu.Unlock()
	// The console of that service, where the person revokes the old one.
	console := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		old.dead = true
	}))
	defer console.Close()
	if !k.page("hand", console.URL, k.word, made.value, old.value) {
		k.window("/app/keychanges", map[string]any{"do": wire.KeyStart, "card": "anthropic", "vault": k.vaultID(), "made": made.value, "password": k.word})
		c := k.comes(wire.KeyRevokes)
		k.window("/app/keychanges", map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyRevoke, "old": old.value, "password": k.word})
		if c = k.comes(wire.KeyWaits); c.Step != 8 {
			k.t.Errorf("%+v", c)
		}
		http.Post(console.URL, "", nil)
		if code, why := do(k.client, "POST", "/api/keychanges", map[string]any{"computer": k.pc, "id": c.ID, "n": c.N, "do": wire.KeyAgain}, nil); code != 202 {
			k.t.Fatalf("looking again, from the phone: %d %s", code, why)
		}
	}
	if c := k.comes(wire.KeyOver); c.Card != "anthropic" || c.End != laid.Revoked || c.Left {
		k.t.Errorf("%+v", c)
	}
	k.looksRight(anthropic, true)
	k.step("a key that a person made is in the vault, and the old one was seen to work and then to be gone")
}

// byHand does the same without a page.
func (k *keyWorld) byHand(id string) {
	k.t.Helper()
	c := k.comes(wire.KeyAsked)
	k.window("/app/keychanges", map[string]any{"id": id, "n": c.N, "do": wire.KeyStart, "card": "cloudflare", "vault": k.vaultID(), "item": managers + "/" + managerItem, "which": "website-2025", "password": k.word})
	c = k.comes(wire.KeyWaits)
	if len(c.Keys) != 2 || c.Ask != laid.WhichKey {
		k.t.Fatalf("%+v", c)
	}
	if code, why := do(k.client, "POST", "/api/keychanges", map[string]any{"computer": k.pc, "id": id, "n": c.N, "do": wire.KeyPick, "number": c.Keys[0].Number}, nil); code != 202 {
		k.t.Fatalf("picking on the phone: %d %s", code, why)
	}
	c = k.comes(wire.KeyRevokes)
	k.window("/app/keychanges", map[string]any{"id": id, "n": c.N, "do": wire.KeyRevoke, "yes": c.Old, "password": k.word})
	if c = k.comes(wire.KeyOver); c.End != laid.Revoked {
		k.t.Fatalf("%+v", c)
	}
}

func (k *keyWorld) vaultID() string {
	var x wire.KeyState
	do(k.atPC, "GET", "/app/keychanges", nil, &x)
	if len(x.Vaults) != 1 {
		k.t.Fatalf("%d vaults", len(x.Vaults))
	}
	return x.Vaults[0].ID
}

// holds is a second one, that a person begins with a key that they type: the vault breaks when
// there is a new key, so the keeper has the only copy. The app ends and starts again beside it,
// and then the vault works again.
func (k *keyWorld) holds() {
	k.t.Helper()
	k.mu.Lock()
	k.breaks = true
	k.mu.Unlock()
	k.window("/app/keychanges", map[string]any{"do": wire.KeyStart, "card": "sendgrid", "vault": k.vaultID(), "which": "newsletter-2025", "manager": k.manager[sendgrid], "password": k.word})
	c := k.comes(wire.KeyHolds)
	if c.Loses == "" || c.Shuts == "" {
		k.t.Errorf("it does not say what is lost, or why agents wait: %+v", c)
	}
	k.step("the vault broke, and the keeper has the only copy")
	k.stop()
	k.boot()
	k.comes(wire.KeyAlone)
	k.step("the app started again, and that keeper still lives")
	k.mu.Lock()
	k.broken, k.breaks = false, false
	k.mu.Unlock()
	k.until("the keeper brought the key to safety and ended", func() bool { all := k.changes(); return len(all) > 0 && all[len(all)-1].State != wire.KeyAlone })
	k.looksRight(sendgrid, false)
	c = k.comes(wire.KeyClears)
	if !slices.Contains(c.May, wire.NeedsManager) || !slices.Contains(c.Needs, wire.NeedsPassword) {
		k.t.Errorf("it does not ask for the password, and for the key that was typed: %+v", c)
	}
	k.window("/app/keychanges", map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyClear, "manager": k.manager[sendgrid], "password": k.word})
	c = k.comes(wire.KeyRevokes)
	k.window("/app/keychanges", map[string]any{"id": c.ID, "n": c.N, "do": wire.KeyKeep})
	if c = k.comes(wire.KeyOver); c.End != laid.StillWorks || c.Left {
		k.t.Errorf("%+v", c)
	}
	k.looksRight(sendgrid, false)
	var now struct{ Vaults struct{ Runs []any } }
	if do(k.atPC, "GET", "/app/status", nil, &now); len(now.Vaults.Runs) > 0 {
		k.t.Errorf("%d keepers still run", len(now.Vaults.Runs))
	}
	k.step("it was looked after, the old key stays, and nothing is left behind")
}
