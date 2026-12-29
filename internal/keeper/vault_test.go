package keeper

import (
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/1password/onepassword-sdk-go"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
)

// library is a made-up 1Password behind the functions of its library. Each error of it has a
// key in it.
type library struct {
	mu     sync.Mutex
	vaults []onepassword.VaultOverview
	items  []onepassword.Item
	gone   map[string]bool // archived
}

func (l *library) find(vault, item string) (int, error) {
	at := slices.IndexFunc(l.items, func(x onepassword.Item) bool { return x.VaultID == vault && x.ID == item })
	if at < 0 {
		return at, errors.New("no item for " + vaultToken)
	}
	return at, nil
}

func (l *library) Create(_ context.Context, p onepassword.ItemCreateParams) (onepassword.Item, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	x := onepassword.Item{ID: fmt.Sprint("i", len(l.items)), Title: p.Title, Category: p.Category, VaultID: p.VaultID, Fields: p.Fields}
	l.items = append(l.items, x)
	return x, nil
}

func (l *library) Get(_ context.Context, vault, item string) (onepassword.Item, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, err := l.find(vault, item)
	if err != nil {
		return onepassword.Item{}, err
	}
	return l.items[at], nil
}

func (l *library) Delete(_ context.Context, vault, item string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, err := l.find(vault, item)
	if err == nil {
		l.items[at].ID = "" // and the numbers of the others stay theirs
	}
	return err
}

func (l *library) Archive(_ context.Context, vault, item string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.find(vault, item)
	if err == nil {
		l.gone[item] = true
	}
	return err
}

// List also gives what is archived, so that the keeper has to look at the state.
func (l *library) List(_ context.Context, vault string, _ ...onepassword.ItemListFilter) (out []onepassword.ItemOverview, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.items {
		if x.VaultID == vault && x.ID != "" {
			state := onepassword.ItemStateActive
			if l.gone[x.ID] {
				state = onepassword.ItemStateArchived
			}
			out = append(out, onepassword.ItemOverview{ID: x.ID, Title: x.Title, VaultID: vault, State: state})
		}
	}
	return out, nil
}

type vaultsOf struct{ *library }

func (v vaultsOf) List(context.Context, ...onepassword.VaultListParams) ([]onepassword.VaultOverview, error) {
	return v.vaults, nil
}

func newLibrary(names ...string) *library {
	l := &library{gone: map[string]bool{}}
	for i, name := range names {
		l.vaults = append(l.vaults, onepassword.VaultOverview{ID: fmt.Sprint("v", i), Title: name})
	}
	return l
}

func (l *library) open(v talk.Vault) (*onePassword, error) {
	return newOnePassword(context.Background(), &calm{}, l, vaultsOf{l}, v)
}

// restored puts back what a test changes of the network.
func restored(t *testing.T) {
	was, wasRoots, wasDial, client, transport := mayReach, roots, dial, http.DefaultClient, http.DefaultTransport
	t.Cleanup(func() {
		mayReach, roots, dial, http.DefaultClient, http.DefaultTransport = was, wasRoots, wasDial, client, transport
	})
}

// Each kind of vault keeps what the keeper relies on. A new kind gets a line here.
func TestVaults(t *testing.T) {
	restored(t)
	for kind, open := range map[string]func(*testing.T) Vault{
		"made-up": func(t *testing.T) Vault {
			w := newWorld(t)
			block, _ := base64.StdEncoding.DecodeString(w.root)
			cert, err := x509.ParseCertificate(block)
			if err != nil {
				t.Fatal(err)
			}
			trust(cert)
			c, err := reach(w.site)
			if err != nil {
				t.Fatal(err)
			}
			return vault{caller{c, w.site}, talk.NewSecret(vaultToken)}
		},
		"1password": func(t *testing.T) Vault {
			v, err := newLibrary("keys").open(talk.Vault{Name: "keys"})
			if err != nil {
				t.Fatal(err)
			}
			return v
		},
	} {
		t.Run(kind, func(t *testing.T) {
			v, ctx := open(t), context.Background()
			store := func(name, value string) string {
				t.Helper()
				item, err := v.Store(ctx, name, talk.NewSecret(value))
				if err != nil || item == "" {
					t.Fatalf("%q, %v", item, err)
				}
				if back, err := v.Read(ctx, item); err != nil || back.Reveal() != value {
					t.Fatalf("another value came back: %v", err)
				}
				return item
			}
			find := func(name string, want ...string) {
				t.Helper()
				got, err := v.Find(ctx, name)
				slices.Sort(got)
				slices.Sort(want)
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("%s: found %q, want %q: %v", name, got, want, err)
				}
			}
			find("workmate-a")
			one, longer := store("workmate-a", newKey), store("workmate-a-try", "made up")
			two := store("workmate-a", "a value \"with\" ünusual\nthings in it")
			if one == two {
				t.Fatal("the second item took the place of the first")
			}
			find("workmate-a", one, two)
			find("workmate-a-try", longer)
			find("WORKMATE-A")
			if err := v.Archive(ctx, one); err != nil {
				t.Error(err)
			}
			find("workmate-a", two)
			if err := v.Remove(ctx, two); err != nil {
				t.Error(err)
			}
			find("workmate-a")
			if back, err := v.Read(ctx, two); err == nil && !back.IsZero() {
				t.Error("what was removed can still be read")
			}
			for _, item := range []string{"", "nothing", "nothing/x"} {
				if back, err := v.Read(ctx, item); err == nil && !back.IsZero() {
					t.Errorf("%q can be read", item)
				}
			}
		})
	}
}

func TestPick(t *testing.T) {
	list := func(names ...string) (all []named) {
		for i, name := range names {
			all = append(all, named{fmt.Sprint(i), name})
		}
		return all
	}
	for _, x := range []struct {
		all         []named
		name, reads string
		want        error
		is          string
	}{
		{list("keys"), "keys", "", nil, "0,"},
		{list("managers", "keys"), "keys", "managers", nil, "1,0"},
		{list("keys", "private"), "keys", "", errTooWide, ""},
		{list("keys", "managers", "private"), "keys", "managers", errTooWide, ""},
		{list("keys", "keys"), "keys", "", errTooWide, ""},
		{list("keys", "managers", "managers"), "keys", "managers", errTooWide, ""},
		{list("private"), "keys", "", errTooWide, ""},
		{list("Keys"), "keys", "", errTooWide, ""},
		{list(""), "keys", "", errTooWide, ""},
		{list("keys"), "keys", "managers", errUnknown, ""},
		{list("keys"), "keys", "keys", errUnknown, ""},
		{list("managers"), "keys", "managers", errUnknown, ""},
		{nil, "keys", "", errUnknown, ""},
		{list(""), "", "", errUnknown, ""},
		{[]named{{"", "keys"}}, "keys", "", errShape, ""},
	} {
		writes, reads, err := pick(x.all, talk.Vault{Name: x.name, Reads: x.reads})
		if !errors.Is(err, x.want) || err == nil && writes+","+reads != x.is {
			t.Errorf("%v for %q and %q: %q, %q, %v", x.all, x.name, x.reads, writes, reads, err)
		}
	}
}

// A sign-in that is wider than the person said is refused before anything is asked of the
// vault, and nobody gets a question about it.
func TestASignInThatReachesMore(t *testing.T) {
	t.Parallel()
	try := talk.Task{Do: talk.Try, Vault: change().Vault}
	try.Vault.Name = "keys"
	for reaches, want := range map[string]talk.Reason{"keys": "", "keys,private": talk.VaultTooWide, "keys,keys": talk.VaultTooWide} {
		w := newWorld(t)
		r := w.keep(try, obey, "KEEPER_VAULTS="+reaches)
		if r.end == nil || r.end.Why != want || (want == "") != (r.end.End == laid.AtWork) || (want == "") != (len(w.ops) > 0) {
			t.Errorf("%s: %+v, after %v", reaches, r.end, w.ops)
		}
		if slices.ContainsFunc(r.says, func(s talk.Say) bool { return s.Say == talk.Ask }) {
			t.Errorf("%s: it asks", reaches)
		}
	}
	w := newWorld(t)
	try.Vault.Name = "others"
	if r := w.keep(try, obey, "KEEPER_VAULTS=keys"); r.end == nil || r.end.Why != talk.VaultTooWide {
		t.Errorf("%+v", r.end)
	}
}

// Items of another vault stay closed, and in the second one nothing is changed.
func TestOnePasswordItems(t *testing.T) {
	l, ctx := newLibrary("managers", "keys"), context.Background()
	item := func(vault, id string, fields ...onepassword.ItemField) {
		l.items = append(l.items, onepassword.Item{ID: id, VaultID: vault, Title: id, Fields: fields})
	}
	item("v0", "manager", onepassword.ItemField{ID: "username", Value: "somebody"}, onepassword.ItemField{ID: "password", Value: managerKey})
	item("v0", "without", onepassword.ItemField{ID: "notes", Value: oldKey})
	item("v9", "private", onepassword.ItemField{ID: field, Value: oldKey})
	v, err := l.open(talk.Vault{Name: "keys", Reads: "managers"})
	if err != nil {
		t.Fatal(err)
	}
	if key, err := v.Read(ctx, "v0/manager"); err != nil || key.Reveal() != managerKey {
		t.Errorf("the manager key: %v", err)
	}
	for _, item := range []string{"v9/private", "v0/without", "/private", "v0/", "v0/manager/x", "manager"} {
		if key, err := v.Read(ctx, item); err == nil || !key.IsZero() {
			t.Errorf("%s can be read", item)
		}
	}
	for _, item := range []string{"v0/manager", "v9/private"} {
		if v.Archive(ctx, item) == nil || v.Remove(ctx, item) == nil {
			t.Errorf("%s can be changed", item)
		}
	}
	if got, err := v.Store(ctx, "new", talk.NewSecret(newKey)); err != nil || !strings.HasPrefix(got, "v1/") {
		t.Errorf("a new key goes to %q: %v", got, err)
	}
	if x := l.items[len(l.items)-1]; len(x.Fields) != 1 || x.Fields[0].FieldType != onepassword.ItemFieldTypeConcealed || strings.Contains(x.Title, newKey) {
		t.Errorf("the item is %+v", x)
	}
	if got, err := v.Find(ctx, "manager"); err != nil || len(got) > 0 {
		t.Errorf("found in the second vault: %q, %v", got, err)
	}
}

// signIn makes a token as 1Password makes one for a service account. All of it is made up.
func signIn(site string) talk.Secret {
	some := func(n int) string { return base64.RawURLEncoding.EncodeToString(make([]byte, n)) }
	b, _ := json.Marshal(map[string]any{
		"signInAddress": site, "email": "made-up@example.com", "deviceUuid": "madeupmadeupmadeupmadeupma",
		"userAuth":       map[string]any{"method": "SRPg-4096", "alg": "PBES2g-HS256", "iterations": 650000, "salt": some(16)},
		"srpX":           strings.Repeat("ab", 32),
		"muk":            map[string]any{"alg": "A256GCM", "ext": true, "k": some(32), "key_ops": []string{"encrypt", "decrypt"}, "kty": "oct", "kid": "mp"},
		"secretKey":      "A3-AAAAAA-AAAAAA-AAAAA-AAAAA-AAAAA-AAAAA",
		"throttleSecret": map[string]any{"seed": strings.Repeat("0f", 32), "uuid": "MADEUPMADEUPMADEUPMADEUPMA"},
	})
	return talk.NewSecret("ops_" + base64.RawURLEncoding.EncodeToString(b))
}

func TestOnePasswordSite(t *testing.T) {
	for host, want := range map[string]string{
		"made-up.1password.com": "https://made-up.1password.com", "https://made-up.1password.eu": "https://made-up.1password.eu", "https://made-up.1password.ca/": "https://made-up.1password.ca",
		"made-up.ent.1password.com": "https://made-up.ent.1password.com",
		"":                          "", "1password.com": "", "made-up.example.com": "", "1password.com.example.com": "", "made-up1password.com": "", "x@made-up.1password.com": "", "made-up.1password.com:8443": "",
		"http://made-up.1password.com": "", "made-up.1password.com/x": "", "made-up.1password.com?x": "", "example.com/.1password.com": "", "example.com#.1password.com": "", "127.0.0.1": "", "made-up.1password.com\n": "", "https://https://made-up.1password.com": "",
	} {
		got, err := onePasswordSite(signIn(host))
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", host, got, err)
		}
		if want != "" {
			if _, err := reach(got); err != nil {
				t.Errorf("%s: %v", got, err)
			}
		}
	}
	for _, token := range []string{"", "ops_", "ops_x", "ops_!!", vaultToken, strings.TrimPrefix(signIn("made-up.1password.com").Reveal(), "ops_")} {
		if site, err := onePasswordSite(talk.NewSecret(token)); err == nil || strings.Contains(err.Error(), cmp.Or(token, "-")) {
			t.Errorf("%q gives %q, %v", token, site, err)
		}
	}
}

// The real library connects only through the client that the keeper lends it, and to the site
// in the sign-in. Here that name leads to this computer: nothing goes to 1Password.
func TestOnePasswordConnects(t *testing.T) {
	restored(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	form := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"made-up.1password.com"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, form, form, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	var mu sync.Mutex
	var asked, dialled []string
	status, more := 503, func(http.ResponseWriter, *http.Request) {}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		io.Copy(io.Discard, r.Body)
		asked = append(asked, r.Host)
		more(w, r)
		w.WriteHeader(status)
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	s.StartTLS()
	defer s.Close()
	trust(cert)
	down := false
	dial = func(d *net.Dialer, ctx context.Context, network, address string) (net.Conn, error) {
		mu.Lock()
		dialled = append(dialled, address)
		off := down
		mu.Unlock()
		if off {
			return nil, errors.New("made-up: no network")
		}
		return d.DialContext(ctx, network, s.Listener.Addr().String())
	}
	try := func(token talk.Secret, lent string) (err error, requests, dials []string) {
		t.Helper()
		client, err := reach(lent)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		asked, dialled = nil, nil
		mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err = openOnePassword(ctx, client, talk.Vault{Name: "keys", Token: token})
		mu.Lock()
		defer mu.Unlock()
		return err, asked, dialled
	}
	const site = "https://made-up.1password.com"
	right := signIn("made-up.1password.com")
	want := func(what string, all []string, one string) {
		t.Helper()
		if len(all) == 0 || slices.ContainsFunc(all, func(x string) bool { return x != one }) {
			t.Errorf("%s: %q, and it has to be %q", what, all, one)
		}
	}

	// No network, and after that a site that is out of order. The library goes on after both.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9") // nobody goes by this
	down = true
	err, requests, dials := try(right, site)
	want("dialled without a network", dials, "made-up.1password.com:443")
	if !errors.Is(err, ErrAway) || vaultReason(err) != talk.VaultAway || len(requests) > 0 {
		t.Errorf("without a network: %v", err)
	}
	down = false
	err, requests, dials = try(right, site)
	want("asked", requests, "made-up.1password.com")
	want("dialled", dials, "made-up.1password.com:443")
	if !errors.Is(err, ErrAway) {
		t.Errorf("out of order: %v", err)
	}
	status = 401
	if err, requests, _ = try(right, site); err == nil || vaultReason(err) != talk.VaultRefuses || len(requests) == 0 {
		t.Errorf("a sign-in that is refused: %v, %q", err, requests)
	}

	// Another site in the token than the one that the client is for, and a redirect.
	for _, host := range []string{"other.1password.com", "made-up.b5test.com"} {
		if err, requests, dials = try(signIn(host), site); err == nil || len(requests)+len(dials) > 0 {
			t.Errorf("it went to %s: %v, %q, %q", host, err, requests, dials)
		}
	}
	status, more = 307, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://other.1password.com/")
	}
	err, requests, dials = try(right, site)
	want("dialled after a redirect", dials, "made-up.1password.com:443")
	if err == nil || len(requests) != len(dials) {
		t.Errorf("a redirect: %v, %q", err, requests)
	}

	// Without a loan there is nothing: that is how the keeper starts.
	lend(nil)
	mu.Lock()
	dialled = nil
	mu.Unlock()
	if _, err := http.Get(site); !errors.Is(err, errElsewhere) || len(dialled) > 0 {
		t.Errorf("the client of all: %v, %q", err, dialled)
	}
	if _, err := (&http.Client{}).Get(site); !errors.Is(err, errElsewhere) || len(dialled) > 0 {
		t.Errorf("a client without a way of its own: %v, %q", err, dialled)
	}
	mayReach = netip.Addr.IsLoopback
}
