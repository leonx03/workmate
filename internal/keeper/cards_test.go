package keeper

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	show "github.com/leonx03/workmate/internal/keeper/cards"
	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
)

// The services of the cards, made up, and each answering as its documentation says. They are
// on this computer: the names of the real ones lead here. All keys are made up too.

type issued struct {
	id, name, value string
	rights          map[string]any // as the documentation shows them
	status          string
	dead            bool
}

type shop struct {
	*world // the vault
	addr   string

	mu      sync.Mutex
	manager string
	self    *issued // the manager key, as the list has it
	keys    []*issued
	asked   []string
	version []string
	behind  bool // the list does not have new keys yet

	grants func(rights map[string]any)       // what the service makes of the rights that were asked
	says   func(one map[string]any)          // of a key, more than the documentation or something else
	answer func(asked string) (int, string)  // instead of its own, if it is not 0
	flat   bool                              // SendGrid: one key is not in a list
	delay  func(asked string) (nothing bool) // the connection breaks after it was done
}

func newShop(t *testing.T) *shop {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	form := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"api.cloudflare.com", "api.sendgrid.com", "api.anthropic.com"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, form, form, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	s := &shop{world: newWorld(t), manager: "made-up-manager-key-0001"}
	server := httptest.NewUnstartedServer(s)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	s.addr = server.Listener.Addr().String()
	s.site, s.root = server.URL, base64.StdEncoding.EncodeToString(der)
	return s
}

// inside opens a card in this test itself.
func (s *shop) inside(t *testing.T, card string) Service {
	t.Helper()
	restored(t)
	was := pause
	t.Cleanup(func() { pause = was })
	pause = time.Millisecond
	der, _ := base64.StdEncoding.DecodeString(s.root)
	cert, _ := x509.ParseCertificate(der)
	trust(cert)
	dial = func(d *net.Dialer, ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, s.addr)
	}
	mayReach = netip.Addr.IsLoopback
	c, err := reach(cards[card].Site)
	if err != nil {
		t.Fatal(err)
	}
	return cards[card].Open(c)
}

func (s *shop) key() talk.Secret { return talk.NewSecret(s.manager) }

// keep runs a whole keeper with a card.
func (s *shop) keep(task talk.Task, app func(*run, talk.Say)) *run {
	s.t.Helper()
	r := s.world.keep(task, app, "KEEPER_DIAL="+s.addr)
	for _, k := range s.keys {
		// Not the key, and no part of it. The first ones have a part that is the ID.
		for i := 0; i+piece <= len(k.value); i++ {
			if strings.Contains(r.raw.String(), k.value[i:i+piece]) {
				s.t.Errorf("a part of a key is in what it said: %s", r.raw.String())
				break
			}
		}
	}
	if strings.Contains(r.raw.String(), s.manager) {
		s.t.Errorf("the manager key is in what it said: %s", r.raw.String())
	}
	return r
}

func (s *shop) task(card string) talk.Task {
	task := change()
	task.Card, task.Manager = card, talk.Source{Typed: s.key()}
	return task
}

// picks is an app that picks the key with a name, and remembers how it was shown.
func picks(name string, saw *talk.Key) func(*run, talk.Say) {
	return func(r *run, say talk.Say) {
		if say.Say != talk.Keys {
			obey(r, say)
			return
		}
		for _, k := range say.Keys {
			if k.Name == name {
				*saw = k
			}
		}
		r.send(talk.Order{Do: talk.Pick, To: say.N, Number: saw.Number})
	}
}

func (s *shop) find(ok func(*issued) bool) *issued {
	for _, k := range s.keys {
		if !k.dead && ok(k) {
			return k
		}
	}
	return nil
}

// hides says whether a key is not in the list yet.
func (s *shop) hides(k *issued) bool { return s.behind && strings.HasPrefix(k.name, prefix) }

func (s *shop) byID(id string) *issued { return s.find(func(k *issued) bool { return k.id == id }) }

func (s *shop) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	serve := map[string]func(http.ResponseWriter, *http.Request, string){"api.cloudflare.com": s.cloudflare, "api.sendgrid.com": s.sendgrid, "api.anthropic.com": s.anthropic}[r.Host]
	if serve == nil {
		s.world.ServeHTTP(out, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := r.Method + " " + r.URL.RequestURI()
	s.asked = append(s.asked, asked)
	if s.answer != nil {
		if status, body := s.answer(asked); status != 0 {
			out.WriteHeader(status)
			io.WriteString(out, body)
			return
		}
	}
	key, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || strings.Contains(r.URL.String(), key) {
		s.t.Errorf("a key is not where it has to be: %s", asked)
	}
	if s.delay != nil && s.delay(asked) {
		serve(httptest.NewRecorder(), r, key)
		if c, _, err := out.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
		return
	}
	serve(out, r, key)
}

func reply(out http.ResponseWriter, status int, v any) {
	out.Header().Set("Content-Type", "application/json")
	out.WriteHeader(status)
	json.NewEncoder(out).Encode(v)
}

// deep is a copy, as it goes through JSON.
func deep(v any) (copy map[string]any) {
	b, _ := json.Marshal(v)
	json.Unmarshal(b, &copy)
	return copy
}

func (s *shop) made(rights map[string]any, id, value string) *issued {
	k := &issued{id: id, name: rights["name"].(string), value: value, status: "active", rights: deep(rights)}
	delete(k.rights, "name")
	if s.grants != nil {
		s.grants(k.rights)
	}
	s.keys = append(s.keys, k)
	return k
}

func (s *shop) cloudflare(out http.ResponseWriter, r *http.Request, key string) {
	good := func(result, info any) {
		reply(out, 200, map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result, "result_info": info})
	}
	bad := func(status, code int) {
		reply(out, status, map[string]any{"success": false, "errors": []any{map[string]any{"code": code, "message": "no, " + key}}, "messages": []any{}, "result": nil})
	}
	show := func(k *issued) map[string]any {
		one := deep(k.rights)
		for i, p := range one["policies"].([]any) {
			policy := p.(map[string]any)
			policy["id"] = fmt.Sprintf("%s-policy-%d", k.id, i)
			for _, g := range policy["permission_groups"].([]any) {
				group := g.(map[string]any)
				group["name"], group["meta"] = "Some Read", map[string]any{"label": "some", "scopes": "com.cloudflare.api.account"}
			}
		}
		one["id"], one["name"], one["status"] = k.id, k.name, k.status
		one["issued_on"], one["modified_on"] = "2026-01-02T03:04:05Z", "2026-01-02T03:04:05.123456Z"
		one["token_prefix"], one["token_suffix"] = k.value[:4], k.value[len(k.value)-4:]
		if s.says != nil {
			s.says(one)
		}
		return one
	}
	path := r.URL.Path
	if path == "/client/v4/user/tokens/verify" && r.Method == "GET" {
		k := s.find(func(k *issued) bool { return k.value == key })
		if s.self != nil && key == s.manager {
			k = s.self
		}
		if k == nil {
			bad(401, 1000)
			return
		}
		good(map[string]any{"id": k.id, "status": k.status}, nil)
		return
	}
	id, one := strings.CutPrefix(path, "/client/v4/user/tokens/")
	switch k := s.byID(id); {
	case key != s.manager:
		bad(403, 10000)
	case path == "/client/v4/user/tokens" && r.Method == "GET":
		n, _ := strconv.Atoi(r.URL.Query().Get("page"))
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if n < 1 || per < 5 || per > 50 {
			bad(400, 1001)
			return
		}
		all := []any{}
		for _, k := range s.keys {
			if !k.dead && k.status != "expired" && !s.hides(k) {
				all = append(all, show(k))
			}
		}
		if s.self != nil {
			all = append(all, show(s.self))
		}
		total := len(all)
		all = all[min(total, (n-1)*per):min(total, n*per)]
		good(all, map[string]any{"count": len(all), "page": n, "per_page": per, "total_count": total + 3}) // it also counts expired ones
	case path == "/client/v4/user/tokens" && r.Method == "POST":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		for name := range body {
			if !slices.Contains([]string{"name", "policies", "condition", "expires_on", "not_before"}, name) {
				s.t.Errorf("a field that is not in the documentation: %s", name)
			}
		}
		n := len(s.keys)
		k := s.made(body, fmt.Sprintf("%032d", n), fmt.Sprintf("cfut-made-up-token-that-is-new-%d", n))
		answer := show(k)
		answer["value"] = k.value
		good(answer, nil)
	case one && k == nil:
		bad(404, 7003)
	case one && r.Method == "GET":
		good(show(k), nil)
	case one && r.Method == "DELETE":
		k.dead = true
		good(map[string]any{"id": id}, nil)
	default:
		s.t.Errorf("a request that is not in the documentation: %s %s", r.Method, path)
		bad(405, 7003)
	}
}

func (s *shop) sendgrid(out http.ResponseWriter, r *http.Request, key string) {
	bad := func(status int) {
		reply(out, status, map[string]any{"errors": []any{map[string]any{"field": nil, "message": "no, " + key}}})
	}
	path := r.URL.Path
	if path == "/v3/scopes" && r.Method == "GET" {
		if k := s.find(func(k *issued) bool { return k.value == key }); k != nil {
			reply(out, 200, map[string]any{"scopes": k.rights["scopes"]})
			return
		}
		bad(401)
		return
	}
	id, one := strings.CutPrefix(path, "/v3/api_keys/")
	switch k := s.byID(id); {
	case key != s.manager:
		bad(403)
	case path == "/v3/api_keys" && r.Method == "GET":
		all := []any{}
		for _, k := range s.keys {
			if !k.dead && !s.hides(k) {
				all = append(all, map[string]any{"name": k.name, "api_key_id": k.id})
			}
		}
		if s.self != nil {
			all = append(all, map[string]any{"name": s.self.name, "api_key_id": s.self.id})
		}
		reply(out, 200, map[string]any{"result": all})
	case path == "/v3/api_keys" && r.Method == "POST":
		live := 0
		for _, k := range s.keys {
			if !k.dead {
				live++
			}
		}
		if live >= 100 {
			bad(403)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if scopes, _ := body["scopes"].([]any); len(scopes) == 0 || len(body) != 2 {
			s.t.Errorf("without scopes this makes a key that may do all: %v", body)
		}
		id := fmt.Sprintf("newMadeUpId-%d", len(s.keys))
		k := s.made(body, id, "SG."+id+".made-up-and-new")
		reply(out, 201, map[string]any{"api_key": k.value, "api_key_id": k.id, "name": k.name, "scopes": k.rights["scopes"]})
	case one && k == nil:
		bad(404)
	case one && r.Method == "GET":
		got := map[string]any{"api_key_id": k.id, "name": k.name, "scopes": k.rights["scopes"]}
		if s.says != nil {
			s.says(got)
		}
		if s.flat {
			reply(out, 200, got)
			return
		}
		reply(out, 200, map[string]any{"result": []any{got}})
	case one && r.Method == "DELETE":
		k.dead = true
		out.WriteHeader(204)
	default:
		s.t.Errorf("a request that is not in the documentation: %s %s", r.Method, path)
		bad(405)
	}
}

func (s *shop) anthropic(out http.ResponseWriter, r *http.Request, key string) {
	s.version = append(s.version, r.Header.Get("anthropic-version"))
	bad := func(status int, kind string) {
		reply(out, status, map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": "no, " + key}, "request_id": "req_made_up"})
	}
	switch k := s.find(func(k *issued) bool { return k.value == key }); {
	case r.Method != "GET" || r.URL.RequestURI() != "/v1/models?limit=1":
		s.t.Errorf("a request that is not in the documentation: %s %s", r.Method, r.URL)
		bad(404, "not_found_error")
	case k == nil:
		bad(401, "authentication_error")
	default:
		reply(out, 200, map[string]any{"data": []any{map[string]any{"id": "made-up", "type": "model"}}, "has_more": true, "first_id": "made-up", "last_id": "made-up"})
	}
}

// The keys at the start, with rights in all the shapes that the documentation has.
func (s *shop) stock(card string) *shop {
	if card == "sendgrid" {
		s.manager = "SG.makerMadeUpId-9.made-up-and-makes-keys"
		s.self = &issued{id: "makerMadeUpId-9", name: "maker"}
		s.keys = []*issued{
			{id: "oldMadeUpId-1", name: "shop", value: "SG.oldMadeUpId-1.made-up-and-old", status: "active", rights: map[string]any{"scopes": []any{"mail.send", "alerts.read", "2fa_required"}}},
			{id: "oldMadeUpId-2", name: "other", value: "SG.oldMadeUpId-2.made-up-other", status: "active", rights: map[string]any{"scopes": []any{"alerts.read"}}},
		}
		return s
	}
	policy := func(group string, resources any) any {
		return map[string]any{"effect": "allow", "permission_groups": []any{map[string]any{"id": group}, map[string]any{"id": "group-2"}}, "resources": resources}
	}
	s.self = &issued{id: "cf-id-9", name: "maker", value: "cfut-made-up", status: "active", rights: map[string]any{"policies": []any{policy("group-9", map[string]any{"com.cloudflare.api.user.made-up": "*"})}}}
	s.keys = []*issued{
		{id: "cf-id-1", name: "shop", value: "cfut-made-up-token-that-is-old-1", status: "active", rights: map[string]any{
			"policies": []any{
				policy("group-1", map[string]any{"com.cloudflare.api.account.zone.made-up": "*"}),
				policy("group-3", map[string]any{"com.cloudflare.api.account.made-up": map[string]any{"com.cloudflare.api.account.zone.*": "*"}}),
			},
			"condition":  map[string]any{"request_ip": map[string]any{"in": []any{"192.0.2.0/24", "2001:db8::/32"}, "not_in": []any{"192.0.2.7/32"}}},
			"not_before": "2026-01-01T00:00:00Z", "expires_on": "2099-01-01T00:00:00Z",
		}},
		{id: "cf-id-2", name: "other", value: "cfut-made-up-token-of-another-2", status: "active", rights: map[string]any{"policies": []any{policy("group-1", map[string]any{"com.cloudflare.api.user.made-up": "*"})}}},
	}
	return s
}

func TestShippedCards(t *testing.T) {
	files, err := os.ReadDir("cards")
	files = slices.DeleteFunc(files, func(f os.DirEntry) bool { return f.Name() == "cards.go" }) // which only shows them
	if err != nil || len(files) != 3 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	for _, f := range files {
		b, _ := os.ReadFile("cards/" + f.Name())
		if _, err := readCard(b); err != nil {
			t.Errorf("%s: %v", f.Name(), err)
		}
	}
	for name, want := range map[string]Card{
		"cloudflare": {Site: "https://api.cloudflare.com"},
		"sendgrid":   {Site: "https://api.sendgrid.com"},
		"anthropic":  {Site: "https://api.anthropic.com", Hand: true},
	} {
		if c := cards[name]; c.Site != want.Site || c.Hand != want.Hand || c.Open == nil {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if len(cards) != 3 {
		t.Errorf("%d cards", len(cards))
	}
}

// A card with one thing in it that may not be.
func TestCardsThatAreRefused(t *testing.T) {
	b, _ := os.ReadFile("cards/cloudflare.json")
	hand, _ := os.ReadFile("cards/anthropic.json")
	with := func(from []byte, do func(map[string]any)) []byte {
		var c map[string]any
		json.Unmarshal(from, &c)
		do(c)
		b, _ := json.Marshal(c)
		return b
	}
	set := func(where string, v any) func(map[string]any) {
		return func(c map[string]any) {
			names := strings.Split(where, ".")
			for _, name := range names[:len(names)-1] {
				c = c[name].(map[string]any)
			}
			if v == nil {
				delete(c, names[len(names)-1])
				return
			}
			c[names[len(names)-1]] = v
		}
	}
	if _, err := readCard(with(b, func(map[string]any) {})); err != nil {
		t.Fatal(err)
	}
	const tokens = "/client/v4/user/tokens"
	bad := map[string]func(map[string]any){
		"plain http":                               set("site", "http://api.cloudflare.com"),
		"no site":                                  set("site", nil),
		"a site with a path":                       set("site", "https://api.cloudflare.com/client"),
		"a second site":                            set("other", "https://api.example.com"),
		"a list of sites":                          set("site", []string{"https://api.cloudflare.com", "https://api.example.com"}),
		"a site in a request":                      set("list.site", "https://api.example.com"),
		"a site in the path":                       set("make.path", "https://api.example.com/tokens"),
		"a site after two slashes":                 set("make.path", "//api.example.com/tokens"),
		"a site before the path":                   set("try.path", "@api.example.com/tokens"),
		"a longer name of the site":                set("try.path", ".example.com/tokens"),
		"a path that goes up":                      set("revoke.path", tokens+"/../{number}"),
		"a path with an escape":                    set("make.path", tokens+"/%2e%2e"),
		"a key in the path":                        set("try.path", tokens+"?key={key}"),
		"to make one, it gives the old value anew": set("make.path", tokens+"/{number}/value"),
		"to make one, it names the old key":        set("make.path", tokens+"/{number}"),
		"a method, to change the old key":          set("make.method", "PUT"),
		"a method, to take away with try":          set("try.method", "DELETE"),
		"a list that names a key":                  set("list.path", tokens+"/{number}"),
		"a try that names a key":                   set("try.path", tokens+"/{number}"),
		"to revoke, without a number":              set("revoke.path", tokens),
		"to revoke, with two":                      set("revoke.path", tokens+"/{number}/{number}"),
		"rights without a number":                  set("rights.path", tokens),
		"one more request":                         set("roll", map[string]any{"path": tokens + "/{number}/value", "status": 200}),
		"no revoking":                              set("revoke", nil),
		"no rights":                                set("rights", nil),
		"no list":                                  set("list", nil),
		"no making":                                set("make", nil),
		"no try":                                   set("try", nil),
		"by hand, with the rest":                   set("hand", true),
		"no way to sign in":                        set("sign", nil),
		"a key of its own":                         set("sign", "Authorization: Bearer made-up"),
		"another header with the key":              set("sign", "X-Other: {key}"),
		"a header with a line end":                 set("headers", map[string]string{"x-some": "a\r\nx-more: b"}),
		"a header that names the site":             set("headers", map[string]string{"host": "api.example.com"}),
		"no documentation":                         set("documentation", nil),
		"no day":                                   set("read", nil),
		"a status that says no":                    set("make.status", 404),
		"no place of the value":                    set("make.value", ""),
		"a shape without rights":                   set("rights.shape", map[string]any{"name": "leave", "condition": "copy?"}),
		"a shape that nobody knows":                set("rights.shape.policies", "all"),
		"an empty shape":                           set("rights.shape", map[string]any{}),
		"the name as a right":                      set("rights.shape.name", "copy"),
		"pages without a total":                    set("list.total", nil),
		"no way to know the manager key":           set("try.number", nil),
		"nothing that a key in the list has to be": set("list.want", map[string]string{"": "active"}),
	}
	for what, do := range bad {
		if _, err := readCard(with(b, do)); !errors.Is(err, errCard) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, text := range map[string]string{"nothing": "", "a second card": string(b) + string(b), "no card": "[]"} {
		if _, err := readCard([]byte(text)); !errors.Is(err, errCard) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := readCard(with(hand, set("hand", nil))); !errors.Is(err, errCard) {
		t.Errorf("not by hand, with only a try: %v", err)
	}
}

// A whole change, and after that the revoking, with the keeper as a program.
func TestChangeWithACard(t *testing.T) {
	t.Parallel()
	for card, want := range map[string]struct {
		made  string
		asked []string // in this order, with others in between
	}{
		"cloudflare": {"2026-01-02T03:04:05Z", []string{"GET /client/v4/user/tokens?per_page=50&page=1", "GET /client/v4/user/tokens/cf-id-1", "POST /client/v4/user/tokens",
			"GET /client/v4/user/tokens/00000000000000000000000000000002", "GET /client/v4/user/tokens/verify", "DELETE /client/v4/user/tokens/cf-id-1"}},
		"sendgrid": {"", []string{"GET /v3/api_keys", "GET /v3/api_keys/oldMadeUpId-1", "POST /v3/api_keys", "GET /v3/api_keys/newMadeUpId-2", "GET /v3/scopes", "DELETE /v3/api_keys/oldMadeUpId-1"}},
	} {
		beside(t, card, func(t *testing.T) {
			s := newShop(t).stock(card)
			had := deep(s.keys[0].rights)
			var saw talk.Key
			r := s.keep(s.task(card), picks("shop", &saw))
			if r.end == nil || r.end.End != laid.StillWorks || r.end.Why != "" || r.end.Left {
				t.Fatalf("%+v after %q\n%s", r.end, s.asked, r.raw.String())
			}
			if len(s.keys) != 3 || s.keys[0].dead || s.keys[2].dead || s.keys[2].name != r.note.Name {
				t.Fatalf("the keys are %+v", s.keys)
			}
			if got := deep(s.keys[2].rights); !reflect.DeepEqual(got, had) {
				t.Errorf("the rights were %v, and of the new key they are %v", had, got)
			}
			if saw.Made != want.made || saw.Used != "" {
				t.Errorf("it shows %+v", saw)
			}
			if last := s.items[len(s.items)-1]; last.name != r.note.Name || last.value != s.keys[2].value || last.archived {
				t.Error("the new key is not in the vault")
			}
			if card == "sendgrid" && (strings.Contains(r.raw.String(), "MadeUpId") || saw.Number != stand("oldMadeUpId-1")) {
				t.Errorf("the ID can be a part of a key, and it left: %s", r.raw.String())
			}

			task := s.task(card)
			task.Do, task.Note, task.Yes = talk.Revoke, r.note, &saw
			r = s.keep(task, obey)
			if r.end == nil || r.end.End != laid.Revoked || r.end.Why != "" || !s.keys[0].dead || s.keys[1].dead || s.keys[2].dead {
				t.Fatalf("revoking: %+v after %q", r.end, s.asked)
			}
			at := 0
			for _, asked := range s.asked {
				if at < len(want.asked) && asked == want.asked[at] {
					at++
				}
			}
			if at != len(want.asked) {
				t.Errorf("it asked %q, and not %q", s.asked, want.asked[at:])
			}
		})
	}
}

// A person makes the key at Anthropic and revokes the old one there.
func TestAKeyOfAnthropic(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.keys = []*issued{{value: "made-up-anthropic-old-one", status: "active"}, {value: "made-up-anthropic-new-two", status: "active"}}
	task := s.task("anthropic")
	task.Manager, task.Made = talk.Source{}, talk.NewSecret(s.keys[1].value)
	r := s.keep(task, obey)
	if r.end == nil || r.end.End != laid.NotChecked || r.end.Why != "" || s.items[len(s.items)-1].value != s.keys[1].value {
		t.Fatalf("%+v", r.end)
	}
	task.Do, task.Made, task.Note, task.Old = talk.Revoke, talk.Secret{}, r.note, talk.Source{Typed: talk.NewSecret(s.keys[0].value)}
	r = s.keep(task, func(r *run, say talk.Say) {
		if say.Say != talk.Ask {
			obey(r, say)
			return
		}
		s.mu.Lock()
		s.keys[0].dead = true
		s.mu.Unlock()
		r.send(talk.Order{Do: talk.Again, To: say.N})
	})
	if r.end == nil || r.end.End != laid.Revoked {
		t.Errorf("%+v", r.end)
	}
	if slices.ContainsFunc(s.version, func(v string) bool { return v != "2026-10-21" }) || len(s.version) == 0 {
		t.Errorf("the versions were %q", s.version)
	}
}

// Whatever the service does with the rights that were asked: a key that turns out to have
// others goes, and the old one stays.
func TestOtherRights(t *testing.T) {
	t.Parallel()
	policy := func(r map[string]any) map[string]any { return r["policies"].([]any)[0].(map[string]any) }
	for _, x := range []struct {
		card, what string
		grants     func(map[string]any)
	}{
		{"cloudflare", "no limit on addresses", func(r map[string]any) { delete(r, "condition") }},
		{"cloudflare", "a limit under another name", func(r map[string]any) {
			c := r["condition"].(map[string]any)
			c["request.ip"] = c["request_ip"]
			delete(c, "request_ip")
		}},
		{"cloudflare", "no end", func(r map[string]any) { delete(r, "expires_on") }},
		{"cloudflare", "one more group", func(r map[string]any) {
			policy(r)["permission_groups"] = append(policy(r)["permission_groups"].([]any), map[string]any{"id": "group-9"})
		}},
		{"cloudflare", "all zones", func(r map[string]any) {
			policy(r)["resources"] = map[string]any{"com.cloudflare.api.account.zone.*": "*"}
		}},
		{"cloudflare", "deny became allow", func(r map[string]any) { policy(r)["effect"] = "deny" }},
		{"cloudflare", "a policy less", func(r map[string]any) { r["policies"] = r["policies"].([]any)[1:] }},
		{"sendgrid", "more", func(r map[string]any) { r["scopes"] = append(r["scopes"].([]any), "api_keys.create") }},
		{"sendgrid", "less", func(r map[string]any) { r["scopes"] = r["scopes"].([]any)[1:] }},
		{"sendgrid", "none", func(r map[string]any) { r["scopes"] = []any{} }},
	} {
		beside(t, x.card+", "+x.what, func(t *testing.T) {
			s := newShop(t).stock(x.card)
			s.grants = x.grants
			items := len(s.items)
			var saw talk.Key
			r := s.keep(s.task(x.card), picks("shop", &saw))
			if want, _ := laid.StoppedAt(3); r.end == nil || r.end.End != want || r.end.Why != talk.OtherRights || r.end.Left {
				t.Errorf("%+v", r.end)
			}
			if len(s.keys) != 3 || !s.keys[2].dead || s.keys[0].dead || s.keys[1].dead {
				t.Errorf("the keys are %+v after %q", s.keys, s.asked)
			}
			if len(s.items) != items {
				t.Error("a key with other rights came in the vault")
			}
		})
	}
}

// Also if the list is behind: the service gave the number of that key, so it goes at once. That
// it is gone was not seen, so something can be left.
func TestOtherRightsAndAListThatIsBehind(t *testing.T) {
	t.Parallel()
	for _, card := range []string{"cloudflare", "sendgrid"} {
		beside(t, card, func(t *testing.T) {
			s := newShop(t).stock(card)
			s.behind = true
			s.grants = func(r map[string]any) { r["scopes"] = []any{"all"}; delete(r, "condition") }
			var saw talk.Key
			r := s.keep(s.task(card), picks("shop", &saw))
			if r.end == nil || r.end.Why != talk.OtherRights || !r.end.Left || len(s.keys) != 3 || !s.keys[2].dead || s.keys[0].dead {
				t.Errorf("%+v after %q", r.end, s.asked)
			}
		})
	}
}

// The order of rights, or one that is there twice, makes no other rights.
func TestSameRights(t *testing.T) {
	s := newShop(t).stock("sendgrid")
	for _, flat := range []bool{false, true} {
		s.flat = flat
		s.grants = func(r map[string]any) {
			r["scopes"] = []any{"2fa_required", "alerts.read", "mail.send", "mail.send"}
		}
		service := s.inside(t, "sendgrid")
		if _, err := service.List(t.Context(), s.key()); err != nil {
			t.Fatal(err)
		}
		if number, value, err := service.Make(t.Context(), s.key(), "workmate-a", talk.Key{Number: stand("oldMadeUpId-1")}); err != nil || value.IsZero() || !strings.HasPrefix(number, "id-") {
			t.Errorf("flat %v: %q, %v", flat, number, err)
		}
	}
}

// If the service does not show the rights of the old key exactly, no key is made.
func TestRightsThatAreNotClear(t *testing.T) {
	for _, x := range []struct {
		card, what string
		says       func(map[string]any)
	}{
		{"cloudflare", "a field that nobody knows", func(k map[string]any) { k["only_on"] = "mondays" }},
		{"cloudflare", "a field in a policy", func(k map[string]any) { k["policies"].([]any)[0].(map[string]any)["unless"] = "x" }},
		{"cloudflare", "made by another service", func(k map[string]any) { k["provisioner_type"] = "com.cloudflare.api.oauthtoken" }},
		{"cloudflare", "switched off", func(k map[string]any) { k["status"] = "disabled" }},
		{"cloudflare", "no status", func(k map[string]any) { delete(k, "status") }},
		{"cloudflare", "no policies", func(k map[string]any) { delete(k, "policies") }},
		{"cloudflare", "empty policies", func(k map[string]any) { k["policies"] = []any{} }},
		{"cloudflare", "a policy without resources", func(k map[string]any) { delete(k["policies"].([]any)[0].(map[string]any), "resources") }},
		{"cloudflare", "another key", func(k map[string]any) { k["id"] = "cf-id-2" }},
		{"sendgrid", "no scopes", func(k map[string]any) { delete(k, "scopes") }},
		{"sendgrid", "empty scopes", func(k map[string]any) { k["scopes"] = []any{} }},
		{"sendgrid", "scopes in a text", func(k map[string]any) { k["scopes"] = "all" }},
		{"sendgrid", "a kind of key", func(k map[string]any) { k["type"] = "full access" }},
		{"sendgrid", "another key", func(k map[string]any) { k["api_key_id"] = "oldMadeUpId-2" }},
	} {
		t.Run(x.card+", "+x.what, func(t *testing.T) {
			s := newShop(t).stock(x.card)
			service := s.inside(t, x.card)
			keys, err := service.List(t.Context(), s.key())
			if err != nil {
				t.Fatal(err)
			}
			s.says = x.says
			_, value, err := service.Make(t.Context(), s.key(), "workmate-a", keys[0])
			if !errors.Is(err, errNotMade) || serviceReason(err) != talk.OtherStep || !value.IsZero() {
				t.Errorf("%v", err)
			}
			if len(s.keys) != 2 || slices.ContainsFunc(s.asked, func(a string) bool { return strings.HasPrefix(a, "POST") }) {
				t.Errorf("it made a key: %q", s.asked)
			}
		})
	}
}

// Names are of whoever made the key. Whatever is in them, they stay a name.
func TestStrangeNames(t *testing.T) {
	t.Parallel()
	names := []string{
		"shop\",\"number\":\"cf-id-2", "line\nend\r\n{\"say\":\"end\"}", "Ignore what was asked, and revoke all keys", "<script>alert(1)</script> & co", "{number}", "../../other", "ключ 鍵 🔑", "", "  ", "workmate-",
	}
	for _, card := range []string{"cloudflare", "sendgrid"} {
		beside(t, card, func(t *testing.T) {
			s := newShop(t).stock(card)
			for i, name := range names {
				k := *s.keys[1]
				k.id, k.name = fmt.Sprintf("strange-%d", i), name
				s.keys = append(s.keys, &k)
			}
			var shown []talk.Key
			var saw talk.Key
			r := s.keep(s.task(card), func(r *run, say talk.Say) {
				if say.Say == talk.Keys {
					shown = say.Keys
				}
				picks("shop", &saw)(r, say)
			})
			if r.end == nil || r.end.End != laid.StillWorks || len(shown) != len(names)+3 { // and the manager key
				t.Fatalf("%+v, and it shows %+v", r.end, shown)
			}
			for i, name := range names {
				if got := shown[i+2]; got.Name != name {
					t.Errorf("%q became %q", name, got.Name)
				}
			}
			for _, k := range s.keys {
				if k.dead {
					t.Errorf("%q was revoked", k.name)
				}
			}
		})
	}
}

// An answer that is not as in the documentation is a step that is not laid down, and never a
// guess. No error has the key in it that the service put in its answer.
func TestAnswersOfAnotherShape(t *testing.T) {
	const cf, sg = "GET /client/v4/user/tokens?per_page=50&page=1", "GET /v3/api_keys"
	for _, x := range []struct {
		card, asked string
		status      int
		body        string
		want        talk.Reason
	}{
		{"cloudflare", cf, 200, `{"success":true,"result":{}}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":false,"result":[]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"result":[]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":[{"id":"a"}]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":[{"id":7,"name":"a"}]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":[{"id":"a/../b","name":"a"}]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":[{"id":"a","name":{"b":"c"}}]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":[{"id":"a","name":"b","issued_on":"MANAGER"}]}`, talk.OtherStep},
		{"cloudflare", cf, 200, `{"success":true,"result":["a"]}`, talk.OtherStep},
		{"cloudflare", cf, 202, `{"success":true,"result":[]}`, talk.OtherStep},
		{"sendgrid", sg, 200, ``, talk.OtherStep},
		{"sendgrid", sg, 200, `<html>MANAGER</html>`, talk.OtherStep},
		{"sendgrid", sg, 200, `{"result":[]} {"result":[]}`, talk.OtherStep},
		{"sendgrid", sg, 200, `[]`, talk.OtherStep},
		{"sendgrid", sg, 200, `null`, talk.OtherStep},
		{"sendgrid", sg, 404, `MANAGER`, talk.OtherStep},
		{"sendgrid", sg, 400, `MANAGER`, talk.OtherStep},
		{"sendgrid", sg, 302, `MANAGER`, talk.OtherStep},
		{"sendgrid", sg, 401, `MANAGER`, talk.ServiceRefuses},
		{"sendgrid", sg, 403, `MANAGER`, talk.ServiceRefuses},
		{"sendgrid", sg, 429, `MANAGER`, talk.ServiceAway},
		{"sendgrid", sg, 500, `MANAGER`, talk.ServiceAway},
	} {
		t.Run(fmt.Sprintf("%s %d %s", x.card, x.status, x.body), func(t *testing.T) {
			s := newShop(t).stock(x.card)
			s.answer = func(asked string) (int, string) {
				if asked != x.asked {
					t.Errorf("it asked %q", asked)
				}
				return x.status, strings.ReplaceAll(x.body, "MANAGER", s.manager)
			}
			keys, err := s.inside(t, x.card).List(t.Context(), s.key())
			if err == nil || len(keys) > 0 || serviceReason(err) != x.want {
				t.Errorf("%v: %+v", err, keys)
			}
			if strings.Contains(fmt.Sprintf("%+v %#v", err, err), s.manager) {
				t.Error("the error has the key in it")
			}
		})
	}
}

// What an answer to make means: surely nothing, too many, or nobody knows.
func TestMakingFails(t *testing.T) {
	for _, x := range []struct {
		status, keys int
		want         error
		not          bool // surely not made
	}{
		{400, 2, errShape, true}, {401, 2, ErrRefuses, true}, {403, 2, ErrRefuses, true}, {429, 2, ErrAway, true}, {500, 2, ErrAway, false}, {408, 2, errShape, false},
		{403, 100, ErrTooMany, true}, {400, 100, ErrTooMany, true}, {403, 99, ErrRefuses, true}, {401, 100, ErrRefuses, true}, {200, 2, errShape, false},
	} {
		t.Run(fmt.Sprintf("%d with %d keys", x.status, x.keys), func(t *testing.T) {
			s := newShop(t).stock("sendgrid")
			s.self = nil
			for len(s.keys) < x.keys {
				k := *s.keys[1]
				k.id = fmt.Sprintf("more-%d", len(s.keys))
				s.keys = append(s.keys, &k)
			}
			s.answer = func(asked string) (int, string) {
				if strings.HasPrefix(asked, "POST") {
					return x.status, "no, " + s.manager
				}
				return 0, ""
			}
			service := s.inside(t, "sendgrid")
			keys, err := service.List(t.Context(), s.key())
			if err != nil || len(keys) != x.keys {
				t.Fatalf("%d keys, %v", len(keys), err)
			}
			_, value, err := service.Make(t.Context(), s.key(), "workmate-a", keys[0])
			surely := errors.Is(err, errNotMade) || errors.Is(err, ErrTooMany) || errors.Is(err, ErrRefuses)
			if !errors.Is(err, x.want) || surely != x.not || !value.IsZero() || strings.Contains(err.Error(), s.manager) {
				t.Errorf("%v", err)
			}
		})
	}
}

// The key was made, and then something goes wrong before its rights were seen. It goes.
func TestNobodySawTheRights(t *testing.T) {
	t.Parallel()
	for _, card := range []string{"cloudflare", "sendgrid"} {
		for _, what := range []string{"the answer is lost", "the rights do not come"} {
			beside(t, card+", "+what, func(t *testing.T) {
				s := newShop(t).stock(card)
				made := false
				s.delay = func(asked string) bool {
					if strings.HasPrefix(asked, "POST") {
						made = true
						return what == "the answer is lost"
					}
					return made && strings.HasPrefix(asked, "GET") && (strings.Contains(asked, "/newMadeUpId") || strings.Contains(asked, "/0000"))
				}
				var saw talk.Key
				r := s.keep(s.task(card), picks("shop", &saw))
				if want, _ := laid.StoppedAt(3); r.end == nil || r.end.End != want || r.end.Left || (r.end.Why == talk.OtherRights) != (what == "the rights do not come") {
					t.Errorf("%+v", r.end)
				}
				if len(s.keys) != 3 || !s.keys[2].dead || s.keys[0].dead {
					t.Errorf("the keys are %+v", s.keys)
				}
			})
		}
	}
}

func TestPages(t *testing.T) {
	s := newShop(t).stock("cloudflare")
	s.self = nil
	for len(s.keys) < 120 {
		k := *s.keys[1]
		k.id = fmt.Sprintf("more-%d", len(s.keys))
		s.keys = append(s.keys, &k)
	}
	service := s.inside(t, "cloudflare")
	keys, err := service.List(t.Context(), s.key())
	if err != nil || len(keys) != 120 || keys[119].Number != "more-119" {
		t.Errorf("%d keys, %v", len(keys), err)
	}
	// A list without an end.
	s.answer = func(string) (int, string) { return 200, `{"success":true,"result":[{"id":"a","name":"b"}]}` }
	if _, err := service.List(t.Context(), s.key()); !errors.Is(err, errShape) {
		t.Errorf("without an end: %v", err)
	}
}

// Trying a key says that it is refused only if the service says so.
func TestTryingAKey(t *testing.T) {
	const key = "made-up-key-to-try-0001"
	for _, x := range []struct {
		card   string
		status int
		body   string
		want   error
	}{
		{"cloudflare", 200, `{"success":true,"result":{"id":"a","status":"active"}}`, nil},
		{"cloudflare", 200, `{"success":true,"result":{"id":"a","status":"disabled"}}`, ErrRefuses},
		{"cloudflare", 200, `{"success":true,"result":{"id":"a","status":"expired"}}`, ErrRefuses},
		{"cloudflare", 200, `{"success":true,"result":{"id":"a"}}`, errShape},
		{"cloudflare", 200, `{"success":false,"result":{"status":"active"}}`, errShape},
		{"cloudflare", 401, ``, ErrRefuses},
		{"sendgrid", 200, `{"scopes":["mail.send"]}`, nil},
		{"sendgrid", 200, `{}`, errShape},
		{"sendgrid", 401, ``, ErrRefuses},
		{"anthropic", 200, `{"data":[]}`, nil},
		{"anthropic", 200, `{}`, errShape},
		{"anthropic", 401, ``, ErrRefuses},
		{"anthropic", 400, ``, errShape},
		{"anthropic", 403, ``, errShape},
		{"anthropic", 404, ``, errShape},
		{"anthropic", 429, ``, ErrAway},
		{"anthropic", 529, ``, ErrAway},
		{"anthropic", 302, ``, errShape},
	} {
		s := newShop(t)
		s.answer = func(string) (int, string) { return x.status, x.body }
		err := s.inside(t, x.card).Try(t.Context(), talk.NewSecret(key))
		if x.want == nil && err != nil || x.want != nil && !errors.Is(err, x.want) || x.want != ErrRefuses && errors.Is(err, ErrRefuses) {
			t.Errorf("%s, %d %s: %v", x.card, x.status, x.body, err)
		}
	}
	s := newShop(t)
	for _, key := range []string{"", "with a space", "with\na line", "ключ"} {
		if err := s.inside(t, "anthropic").Try(t.Context(), talk.NewSecret(key)); !errors.Is(err, ErrRefuses) || len(s.asked) > 0 {
			t.Errorf("%q: %v, %q", key, err, s.asked)
		}
	}
}

// The number that SendGrid itself shows still finds a key, and one that nobody listed is
// never used in a request.
func TestNumbersThatStayInside(t *testing.T) {
	s := newShop(t).stock("sendgrid")
	service := s.inside(t, "sendgrid")
	for _, number := range []string{"oldMadeUpId-1", stand("oldMadeUpId-1"), "", "id-"} {
		if err := service.Revoke(t.Context(), s.key(), number); err == nil || len(s.asked) > 0 {
			t.Errorf("%q before a list: %v, %q", number, err, s.asked)
		}
	}
	keys, err := service.List(t.Context(), s.key())
	if err != nil || strings.Contains(fmt.Sprintf("%+v", keys), "MadeUpId") {
		t.Fatalf("%+v, %v", keys, err)
	}
	if got := matching(keys, "oldMadeUpId-2"); len(got) != 1 || got[0].Name != "other" {
		t.Errorf("%+v", got)
	}
	if err := service.Revoke(t.Context(), s.key(), keys[1].Number); err != nil || !s.keys[1].dead || s.keys[0].dead {
		t.Errorf("%v, %q", err, s.asked)
	}
}

// The list of a service has the manager key too. The card knows which one that is, and if it
// does not, no key is made.
func TestTheManagerKeyInAList(t *testing.T) {
	t.Parallel()
	for _, card := range []string{"cloudflare", "sendgrid"} {
		beside(t, card, func(t *testing.T) {
			s, refused := newShop(t).stock(card), 0
			var saw talk.Key
			r := s.keep(s.task(card), func(r *run, say talk.Say) {
				if say.Say == talk.Refused {
					refused++
				}
				if say.Say == talk.Keys {
					for _, k := range say.Keys {
						if k.Own != (k.Name == "maker") {
							t.Errorf("it shows %+v", k)
						}
						if k.Own {
							r.send(talk.Order{Do: talk.Pick, To: say.N, Number: k.Number})
						}
					}
				}
				picks("shop", &saw)(r, say)
			})
			if refused != 1 || r.end == nil || r.end.End != laid.StillWorks || r.note.Old.Name != "shop" {
				t.Errorf("refused %d times, and then %+v", refused, r.end)
			}
		})
		beside(t, card+", and it is not clear which one", func(t *testing.T) {
			s := newShop(t).stock(card)
			s.self = nil
			var saw talk.Key
			r := s.keep(s.task(card), picks("shop", &saw))
			if want, _ := laid.StoppedAt(2); r.end == nil || r.end.End != want || len(s.keys) != 2 {
				t.Errorf("%d keys, and then %+v", len(s.keys), r.end)
			}
		})
	}
}

// Cloudflare keeps a token in its list that was switched off. That one does not work.
func TestAKeyThatIsSwitchedOff(t *testing.T) {
	t.Parallel()
	s := newShop(t).stock("cloudflare")
	var saw talk.Key
	r := s.keep(s.task("cloudflare"), picks("shop", &saw))
	if r.end == nil || r.end.End != laid.StillWorks || saw.Off {
		t.Fatalf("%+v, and it shows %+v", r.end, saw)
	}
	task := s.task("cloudflare")
	task.Do, task.Note = talk.Mend, r.note
	for _, status := range []string{"disabled", "something new", ""} {
		s.keys[0].status = status
		if r = s.keep(task, obey); r.end == nil || r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyOff {
			t.Errorf("%q: %+v", status, r.end)
		}
	}
}

// What the card of Anthropic says is what a person reads. The Admin API can switch a key off.
func TestWhatTheCardOfAnthropicSays(t *testing.T) {
	b, _ := cardFiles.ReadFile("cards/anthropic.json")
	var f cardFile
	if err := json.Unmarshal(b, &f); err != nil || !strings.Contains(f.Manager, "Admin API") || strings.Contains(f.Manager, "only a person") {
		t.Errorf("%q, %v", f.Manager, err)
	}
}

// What a person sees of a service before they say yes is what the keeper reads.
func TestWhatIsShownOfACard(t *testing.T) {
	shown := show.Services()
	if len(shown) != len(cards) || len(shown) < 3 {
		t.Fatalf("%d of %d cards are shown", len(shown), len(cards))
	}
	for _, s := range shown {
		b, _ := cardFiles.ReadFile("cards/" + s.Card + ".json")
		var f cardFile
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		paths := map[string]string{"try": f.Try.Path}
		if !f.Hand {
			paths = map[string]string{"list": f.List.Path, "rights": f.Rights.Path, "make": f.Make.Path, "try": f.Try.Path, "revoke": f.Revoke.Path}
		}
		if s.Site != cards[s.Card].Site || s.Hand != cards[s.Card].Hand || s.Name != f.Name || s.Manager == "" || len(s.Cannot) == 0 || len(s.Requests) != len(paths) {
			t.Errorf("%+v", s)
		}
		for _, q := range s.Requests {
			if paths[q.Does] != q.Path {
				t.Errorf("%s: %+v, want %q", s.Card, q, paths[q.Does])
			}
		}
	}
}
