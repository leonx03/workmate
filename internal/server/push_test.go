package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	stdnet "net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
	internet "github.com/leonx03/workmate/internal/outward"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A made-up browser and push service. The service listens on 127.0.0.1 and has a certificate of
// its own for the names of the real ones. Only a test can put the way to it in a server, because
// that is a field that nothing else sets. So no test here reaches a real one.

type pushed struct {
	host, path string
	header     http.Header
	body       []byte
}

type pushService struct {
	mu   sync.Mutex
	got  []pushed
	says func(n int, w http.ResponseWriter) // n counts from 1
	url  *url.URL
	pool *x509.CertPool
}

var pushHosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", "wns2-made-up.notify.windows.com", "elsewhere.example"}

func newPushService(t *testing.T) *pushService {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: pushHosts, IsCA: true, BasicConstraintsValid: true}
	b, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(b)
	p := &pushService{pool: x509.NewCertPool()}
	p.pool.AddCert(cert)
	hs := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, pushed{r.Host, r.URL.RequestURI(), r.Header.Clone(), b})
		n, says := len(p.got), p.says
		p.mu.Unlock()
		if says != nil {
			says(n, w)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	hs.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{b}, PrivateKey: key}}}
	hs.StartTLS()
	t.Cleanup(hs.Close)
	p.url, _ = url.Parse(hs.URL)
	return p
}

// leadTo changes only where the connection of a server goes. All that the client refuses stays.
func (p *pushService) leadTo(s *Server) {
	c := *s.notices.client
	way := c.Transport.(*http.Transport).Clone()
	way.TLSClientConfig = &tls.Config{RootCAs: p.pool}
	way.DialContext = func(ctx context.Context, network, _ string) (stdnet.Conn, error) {
		return (&stdnet.Dialer{}).DialContext(ctx, network, p.url.Host)
	}
	c.Transport = way
	s.notices.mu.Lock()
	s.notices.client, s.notices.waits = &c, []time.Duration{time.Millisecond, time.Millisecond}
	s.notices.mu.Unlock()
}

func (p *pushService) all() []pushed {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.got)
}

// browser is what a phone has: its keys never leave it.
type browser struct {
	address string
	key     *ecdh.PrivateKey
	auth    []byte
}

func newBrowser(name string) *browser {
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	return &browser{"https://fcm.googleapis.com/fcm/send/made-up-address-of-" + name, key, auth}
}

func (b *browser) asks() map[string]any {
	e := base64.RawURLEncoding.EncodeToString
	return map[string]any{"address": b.address, "key": e(b.key.PublicKey().Bytes()), "auth": e(b.auth)}
}

// opens does what a browser does with a message (RFC 8291, 3.4 and RFC 8188, 2).
func (b *browser) opens(body []byte) (string, error) {
	if len(body) < 86 || body[20] != 65 {
		return "", fmt.Errorf("%d bytes", len(body))
	}
	salt, sender, sealed := body[:16], body[21:86], body[86:]
	if size := binary.BigEndian.Uint32(body[16:20]); int(size) < len(sealed) {
		return "", fmt.Errorf("a record of %d for %d bytes", size, len(sealed))
	}
	from, err := ecdh.P256().NewPublicKey(sender)
	if err != nil {
		return "", err
	}
	shared, err := b.key.ECDH(from)
	if err != nil {
		return "", err
	}
	first, _ := hkdf.Key(sha256.New, shared, b.auth, "WebPush: info\x00"+string(b.key.PublicKey().Bytes())+string(sender), 32)
	key, _ := hkdf.Key(sha256.New, first, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, first, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	lock, _ := cipher.NewGCM(block)
	text, err := lock.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", err
	}
	text = bytes.TrimRight(text, "\x00")
	if !bytes.HasSuffix(text, []byte{2}) {
		return "", fmt.Errorf("it is not the last record")
	}
	return string(text[:len(text)-1]), nil
}

func raw(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The example of RFC 8291, section 5 and appendix A.
func TestANoticeIsSealedAsTheStandardSays(t *testing.T) {
	private := func(s string) *ecdh.PrivateKey {
		k, err := ecdh.P256().NewPrivateKey(raw(t, s))
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	b := &browser{key: private("q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"), auth: raw(t, "BTBZMqHH6r4Tts7J_aSIgg")}
	want := raw(t, `DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml
		mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT
		pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN`)
	text := "When I grow up, I want to be a watermelon"
	got, err := seal([]byte(text), len(text), b.key.PublicKey(), b.auth, private("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"), raw(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("%x, %v", got, err)
	}
	if s, err := b.opens(want); s != text || err != nil {
		t.Errorf("the made-up browser reads %q, %v", s, err)
	}
}

// The example of RFC 8292, section 2.4.
func TestANoticeIsSignedAsTheStandardSays(t *testing.T) {
	const token = "eyJ0eXAiOiJKV1QiLCJhbGciOiJFUzI1NiJ9.eyJhdWQiOiJodHRwczovL3B1c2guZXhhbXBsZS5uZXQiLCJleHAiOjE0NTM1MjM3NjgsInN1YiI6Im1haWx0bzpwdXNoQGV4YW1wbGUuY29tIn0" +
		".i3CYb7t4xfxCDquptFOepC9GAu_HLGkMlMuCGSK2rpiUfnK9ojFwDXb1JrErtmysazNjjvW2L9OkSSHzvoD1oA"
	theirs, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw(t, "BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs"))
	if err != nil {
		t.Fatal(err)
	}
	if !signedBy(t, token, theirs) {
		t.Error("the test cannot read the example")
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	got, err := signFor(key, "https://push.example.net", time.Unix(1453523768, 0), "mailto:push@example.com")
	if err != nil || got[:strings.LastIndex(got, ".")] != token[:strings.LastIndex(token, ".")] || !signedBy(t, got, &key.PublicKey) {
		t.Errorf("%s, %v", got, err)
	}
}

func signedBy(t *testing.T, token string, key *ecdsa.PublicKey) bool {
	t.Helper()
	at := strings.LastIndex(token, ".")
	sum, sig := sha256.Sum256([]byte(token[:at])), raw(t, token[at+1:])
	return len(sig) == 64 && ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

// pushNet has a computer with a vault, a browser on that computer, and a phone that gets notices.
type pushNet struct {
	*keyNet
	push  *pushService
	phone *browser
	id    string // of the phone
}

func newPushNet(t *testing.T) *pushNet {
	t.Helper()
	p := &pushNet{keyNet: newKeyNet(t, true), push: newPushService(t), phone: newBrowser("the-phone")}
	p.push.leadTo(p.srv)
	for _, d := range p.srv.Devices() {
		if d.Name == "phone" {
			p.id = d.ID
		}
	}
	p.tellAll()
	p.switchOn("phone", p.phone)
	return p
}

func (p *pushNet) switchOn(peer string, b *browser) {
	p.t.Helper()
	if code, text := p.said(peer, "", "POST", "/api/notices", b.asks()); code != 204 {
		p.t.Fatalf("%s: %d %s", peer, code, text)
	}
}

// came waits until so many came, and looks that no more do.
func (p *pushNet) came(n int) []pushed {
	p.t.Helper()
	p.until(fmt.Sprint(n, " notices came"), func() bool { return len(p.push.all()) >= n })
	return p.no(n)
}

func (p *pushNet) no(n int) []pushed {
	p.t.Helper()
	time.Sleep(60 * time.Millisecond)
	all := p.push.all()
	if len(all) != n {
		p.t.Fatalf("%d notices came, and not %d", len(all), n)
	}
	return all
}

func (p *pushNet) reads(x pushed) string {
	p.t.Helper()
	text, err := p.phone.opens(x.body)
	if err != nil {
		p.t.Errorf("the phone cannot read it: %v", err)
	}
	return text
}

func (p *pushNet) kept() string {
	b, _ := os.ReadFile(filepath.Join(p.srv.opt.Dir, noticesFile))
	return string(b)
}

func over(id string, end laid.End, why talk.Reason) wire.KeyChange {
	return wire.KeyChange{ID: id, N: 9, State: wire.KeyOver, Since: 9, Card: "cloudflare", Vault: "Example keys", End: end, Why: why, New: "new-made-up-number", Name: "workmate-made-up"}
}

var threeTexts = []string{"A key change worked.", "A key change did not work.", "A key change needs you."}

const driveText = "A drive is almost full."

var threadTexts = []string{"A thread worked.", "A thread did not work.", "A thread needs you."}

// Whatever a computer says of a key change, only these texts can come of it, and nothing that goes
// out tells one key change from another.
func TestOnlyThreeTextsGoOut(t *testing.T) {
	if got := noticeTexts[1:]; !slices.Equal(got, slices.Concat(threeTexts, threadTexts, []string{driveText})) {
		t.Fatalf("%q", got)
	}
	states := []string{wire.KeyAsked, wire.KeyAtWork, wire.KeyWaits, wire.KeyHolds, wire.KeyAlone, wire.KeyClears, wire.KeyRevokes, wire.KeyOver, "", "a state that nobody made"}
	whys := []talk.Reason{"", talk.Stopped, talk.NoAnswer, talk.OldKeyGone, talk.OldKeyChanged, talk.NewKeyFails, "a reason that nobody made"}
	for _, state := range states {
		for end := laid.End(-1); end < 20; end++ {
			for _, why := range whys {
				if n, _ := noticeOf(wire.KeyChange{State: state, End: end, Why: why, Needs: []string{"x"}}); n < 0 || n > noticeNeeds {
					t.Fatalf("%s %d %s gives %d", state, end, why, n)
				}
			}
		}
	}

	p := newPushNet(t)
	names := []string{keyName, "cloudflare", "Cloudflare", "Example keys", "made-up-number", "workmate-made-up", p.boss, p.pc, p.id, "phone", "\"me\"", "/w", "one", "two"}
	p.tellAll(p.change(wire.KeyRevokes))
	p.came(1)
	p.tellAll(over("one", laid.Revoked, ""))
	p.came(2)
	p.tellAll(over("one", laid.Revoked, ""), wire.KeyChange{ID: "two", State: wire.KeyAtWork, Since: 7})
	p.tellAll(over("one", laid.Revoked, ""), over("two", laid.NotReady, talk.NewKeyFails))
	all := p.came(3)
	key, first := p.srv.notices.key.PublicKey, fmt.Sprint(all[0].header)
	for i, text := range []string{threeTexts[2], threeTexts[0], threeTexts[1]} {
		x := all[i]
		if got := p.reads(x); got != text {
			t.Errorf("%d: %q, and not %q", i, got, text)
		}
		if len(x.body) != len(all[0].body) || x.host != "fcm.googleapis.com" || "https://"+x.host+x.path != p.phone.address {
			t.Errorf("%d: %d bytes to %s%s", i, len(x.body), x.host, x.path)
		}
		sign := x.header.Get("Authorization")
		token, k, ok := strings.Cut(strings.TrimPrefix(sign, "vapid t="), ", k=")
		if !ok || !signedBy(t, token, &key) || !bytes.Equal(raw(t, k), must(key.Bytes())) {
			t.Errorf("%d: it is signed as %q", i, sign)
		}
		var says map[string]any
		json.Unmarshal(raw(t, strings.Split(token, ".")[1]), &says)
		if until := time.Until(time.Unix(int64(says["exp"].(float64)), 0)); len(says) != 3 || says["aud"] != "https://fcm.googleapis.com" || says["sub"] != "https://example.com" || until <= 0 || until > 24*time.Hour {
			t.Errorf("%d: it says %v", i, says)
		}
		// What is not sealed is the same for each of the three.
		if fmt.Sprint(x.header) != first {
			t.Errorf("%d: %v\nand the first %s", i, x.header, first)
		}
		for name := range x.header {
			if !slices.Contains([]string{"Authorization", "Content-Encoding", "Content-Length", "Content-Type", "Ttl", "Urgency", "User-Agent"}, name) {
				t.Errorf("%d: the header %s goes out", i, name)
			}
		}
		x.header.Del("Authorization") // looked at above
		open := fmt.Sprint(x.header, says, text)
		for _, name := range names {
			if strings.Contains(open, name) {
				t.Errorf("%d: %q goes out in %s", i, name, open)
			}
		}
	}

	// The worker in the browser knows the same ones and no other.
	b, err := os.ReadFile("../../web/worker.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range noticeTexts[1:] {
		if !strings.Contains(string(b), "'"+text+"'") {
			t.Errorf("the worker does not know %q", text)
		}
	}
	if n := strings.Count(string(b), "'A "); n != len(noticeTexts)-1 {
		t.Errorf("the worker has %d texts", n)
	}
}

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

// No request has a place for a text, a kind or a device.
func TestNoRequestSendsAnotherNotice(t *testing.T) {
	p := newPushNet(t)
	for name, x := range map[string]any{"text": "made-up-text", "title": "made-up-text", "device": p.id, "for": p.id, "topic": "made-up-text", "url": "https://made-up.example"} {
		q := p.phone.asks()
		q[name] = x
		if code, text := p.said("phone", "", "POST", "/api/notices", q); code != 400 || strings.Contains(text, "made-up") {
			t.Errorf("with %s: %d %s", name, code, text)
		}
	}
	for _, path := range []string{"/api/notices/send", "/api/notices/test", "/api/notices/" + p.id, "/api/app/notices"} {
		for _, method := range []string{"POST", "PUT"} {
			for _, key := range []string{"", "key"} {
				peer := map[string]string{"": "phone", "key": "pc"}[key]
				if code, _ := p.said(peer, key, method, path, map[string]string{"text": "made-up-text"}); code < 400 {
					t.Errorf("%s %s of %s: %d", method, path, peer, code)
				}
			}
		}
	}
	p.no(0)
}

func TestWhatANoticeSays(t *testing.T) {
	const none = notice(0)
	at := func(state string) wire.KeyChange { return wire.KeyChange{State: state} }
	at4, _ := laid.StoppedAt(4)
	at8, _ := laid.StoppedAt(8)
	left, unread := over("x", laid.NotReady, ""), over("x", laid.AtWork, "")
	left.Left, unread.Unread = true, "it could not be read"
	clears := at(wire.KeyClears)
	clears.Needs = []string{wire.NeedsPassword}
	for i, x := range []struct {
		c     wire.KeyChange
		want  notice
		asked bool
	}{
		{at(wire.KeyAsked), noticeNeeds, true},
		{at(wire.KeyWaits), noticeNeeds, false},
		{at(wire.KeyHolds), noticeNeeds, false},
		{at(wire.KeyRevokes), noticeNeeds, false},
		{clears, noticeNeeds, false},
		{at(wire.KeyClears), none, false}, // it goes on by itself
		{at(wire.KeyAtWork), none, false},
		{at(wire.KeyAlone), none, false},
		{over("x", laid.Revoked, ""), noticeWorked, false},
		{over("x", at4, talk.VaultRefuses), noticeFailed, false},
		{over("x", laid.NotReady, talk.NewKeyFails), noticeFailed, false},
		{left, noticeFailed, false},
		{unread, noticeNeeds, false},
		// The new key works, but nobody saw the old one go. That is not called worked.
		{over("x", laid.NotChecked, talk.OldKeyGone), noticeNeeds, false},
		{over("x", laid.NotChecked, talk.OldKeyChanged), noticeNeeds, false},
		// A person ended these, so they know.
		{over("x", laid.StillWorks, ""), none, false},
		{over("x", laid.NotChecked, ""), none, false},
		{over("x", at8, talk.OldKeyStays), none, false},
		{over("x", laid.DidNotStart, ""), none, false},
		{over("x", laid.DidNotStart, talk.NoAnswer), noticeFailed, true},
	} {
		if got, asked := noticeOf(x.c); got != x.want || asked != x.asked {
			t.Errorf("%d: %d %v, and not %d %v: %+v", i, got, asked, x.want, x.asked, x.c)
		}
	}
}

var badAddresses = []string{
	"", "made-up", "http://fcm.googleapis.com/fcm/send/x", "https://fcm.googleapis.com:444/x", "https://fcm.googleapis.com:443/x", "https://fcm.googleapis.com:/x",
	"https://me@fcm.googleapis.com/x", "https://me:word@fcm.googleapis.com/x", "https://fcm.googleapis.com@evil.example/x", "https://evil.example/x", "https://evil.example/fcm.googleapis.com/x",
	"https://fcm.googleapis.com.evil.example/x", "https://evil-fcm.googleapis.com/x", "https://x.fcm.googleapis.com/x", "https://googleapis.com/x", "https://storage.googleapis.com/x", "https://fcm.googleapis.com./x",
	"https://notify.windows.com/x", "https://evilnotify.windows.com/x", "https://a.b.notify.windows.com/x", "https://.notify.windows.com/x", "https://wns2-x.notify.windows.com.evil.example/x",
	"https://push.apple.com/x", "https://evilpush.apple.com/x", "https://web.push.apple.com.evil.example/x", "https://push.services.mozilla.com/x", "https://127.0.0.1/x", "https://[::1]/x", "https://localhost/x", "https://100.64.0.1/x",
	"https://fcm.googleapis.com/x#part", "https://fcm.googleapis.com", "https://fcm.googleapis.com/", "//fcm.googleapis.com/x", "https:fcm.googleapis.com/x", "ftp://fcm.googleapis.com/x", "https://fcm.googleapis.com/a\nb", " https://fcm.googleapis.com/x",
	"https://fcm.googleapis.com/" + strings.Repeat("x", 3000), "https://ｆcm.googleapis.com/x", "https://fcm.googleapis.com\\@evil.example/x",
}

// Only the push services of the browsers that are known get anything: not another host that a
// device gives, and not one that came in the file in another way.
func TestOnlyPushServicesOfKnownBrowsers(t *testing.T) {
	for _, address := range []string{"https://fcm.googleapis.com/fcm/send/a:b-c_d", "https://fcm.googleapis.com/wp/a", "https://updates.push.services.mozilla.com/wpush/v2/a", "https://web.push.apple.com/Qa", "https://wns2-par02p.notify.windows.com/w/?token=a%2fb%3d"} {
		if _, err := pushAddress(address); err != nil {
			t.Errorf("%s is refused", address)
		}
	}
	p := newPushNet(t)
	for i, address := range badAddresses {
		q := p.phone.asks()
		q["address"] = address
		if code, text := p.said("phone", "", "POST", "/api/notices", q); code != 400 || address != "" && strings.Contains(text, address) {
			t.Errorf("given: %.60s: %d %s", address, code, text)
		}
		to, _ := p.srv.notices.to(p.id)
		if to.Address = address; p.srv.notices.post(t.Context(), to, noticeWorked) != pushNo {
			t.Errorf("used: %.60s", address)
		}
		p.srv.notices.mu.Lock()
		p.srv.notices.kept.To[p.id].Address = address
		p.srv.notices.mu.Unlock()
		p.tellAll(wire.KeyChange{ID: fmt.Sprint("bad-", i), State: wire.KeyWaits, Since: 5})
		p.until("it is gone", func() bool { _, there := p.srv.notices.to(p.id); return !there })
		p.switchOn("phone", p.phone)
	}
	for _, more := range []map[string]any{{"key": "AAAA"}, {"auth": "AAAA"}, {"key": base64.RawURLEncoding.EncodeToString(make([]byte, 65))}, {"key": "not base64 !"}, {"auth": ""}} {
		q := p.phone.asks()
		for name, x := range more {
			q[name] = x
		}
		if code, _ := p.said("phone", "", "POST", "/api/notices", q); code != 400 {
			t.Errorf("%v: %d", more, code)
		}
	}
	p.no(0)

	// The service itself cannot lead it elsewhere.
	p.push.says = func(n int, w http.ResponseWriter) {
		w.Header().Set("Location", "https://elsewhere.example/made-up")
		w.WriteHeader([]int{301, 302, 303, 307, 308}[(n-1)%5])
	}
	for i := range 5 {
		p.tellAll(wire.KeyChange{ID: fmt.Sprint("led-", i), State: wire.KeyWaits, Since: 5})
		for _, x := range p.came(i + 1) {
			if x.host != "fcm.googleapis.com" {
				t.Errorf("it went on to %s", x.host)
			}
		}
	}
}

// A name of a push service that points inward reaches nothing. This is the client as a server has
// it, without a made-up service.
func TestANoticeNeverGoesInward(t *testing.T) {
	here, err := stdnet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer here.Close()
	came := make(chan struct{}, 9)
	go func() {
		for {
			c, err := here.Accept()
			if err != nil {
				return
			}
			c.Close()
			came <- struct{}{}
		}
	}()
	_, port, _ := stdnet.SplitHostPort(here.Addr().String())
	client := pushClient()
	for _, host := range []string{"127.0.0.1", "localhost"} {
		if resp, err := client.Get("https://" + host + ":" + port + "/"); err == nil || !strings.Contains(err.Error(), internet.ErrInward.Error()) {
			t.Errorf("%s: %v %v", host, resp, err)
		}
	}
	if len(came) > 0 {
		t.Error("something came in")
	}
	if client.Transport.(*http.Transport).Proxy != nil {
		t.Error("a proxy could be anywhere")
	}
}

// Only a device that may approve asks for notices, and only for itself.
func TestWhoCanAskForNotices(t *testing.T) {
	p := newPushNet(t)
	other := newBrowser("another")
	for _, x := range [][2]string{{"browser", ""}, {"pc", "key"}, {"stranger", ""}} { // a browser beside agents, that computer itself, and one that waits
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if code, text := p.said(x[0], x[1], method, "/api/notices", other.asks()); code != 403 || strings.Contains(text, "made-up") {
				t.Errorf("%s %s: %d %s", method, x[0], code, text)
			}
		}
		if code, _ := p.said(x[0], x[1], "POST", "/api/notices/shown", map[string]any{"tab": "t", "shown": true}); code != 403 {
			t.Errorf("%s says that it is open: %d", x[0], code)
		}
	}
	if to, ok := p.srv.notices.to(p.id); !ok || to.Address != p.phone.address || strings.Contains(p.kept(), "another") {
		t.Error("one of them changed who gets notices")
	}

	// Another device has its own, and hears nothing of the first.
	p.join("tablet", "")
	if code, text := p.said("tablet", "", "GET", "/api/notices", nil); code != 200 || strings.Contains(text, `"mark"`) { // in quotes, as the key in it is random
		t.Errorf("the tablet: %d %s", code, text)
	}
	p.switchOn("tablet", other)
	if code, _ := p.said("tablet", "", "DELETE", "/api/notices", nil); code != 204 {
		t.Error(code)
	}
	if _, ok := p.srv.notices.to(p.id); !ok || strings.Contains(p.kept(), "another") {
		t.Error("one device switches it off for another, or stays in the file")
	}
	// The window of an app that is its own server is a computer with agents too.
	if mayAskNotices(caller{isComputer: true, person: true, mayApprove: true}) {
		t.Error("the window of a computer can ask for them")
	}
}

// Without a keeper or a vault there are only notices about drives, and a page hears that. One that
// gets notices still hears of those about keys while the computer with them is off.
func TestNoticesWithoutAKeyChange(t *testing.T) {
	k := newKeyNet(t, true)
	look := func() string {
		t.Helper()
		code, text := k.said("phone", "", "GET", "/api/notices", nil)
		if code != 200 {
			t.Fatal(code, text)
		}
		return strings.TrimSpace(text)
	}
	about := func(when, want string) {
		t.Helper()
		if text := look(); !strings.Contains(text, `"about":`+want) || !strings.Contains(text, `"key":`) {
			t.Errorf("%s: %s", when, text)
		}
	}
	about("without a vault", `["drives"]`)
	k.tellAll()
	about("with a vault", `["keys","drives"]`)
	k.srv.forgetKeys(k.pc)
	about("gone before anybody asked", `["drives"]`)
	if code, text := k.said("phone", "", "POST", "/api/notices", newBrowser("the-phone").asks()); code != 204 {
		t.Errorf("without a vault: %d %s", code, text)
	}
	about("switched on without a vault", `["drives"]`)
	k.tellAll()
	k.srv.forgetKeys(k.pc)
	about("on, and the computer with the vault is off", `["keys","drives"]`)
}

// Who was removed or may not approve any more gets nothing, and the server has nothing of it.
func TestWhoGetsNoNoticeAnyMore(t *testing.T) {
	for what, ends := range map[string]func(p *pushNet){
		"removed": func(p *pushNet) {
			if err := p.srv.Remove(p.id); err != nil {
				t.Fatal(err)
			}
		},
		"now a computer with agents": func(p *pushNet) {
			hello := p.srv.linkOf(p.pc).hello
			hello.Addrs = append(hello.Addrs, "addr-of-phone")
			p.connect("pc", "key", hello)
		},
		"switched off": func(p *pushNet) { p.do("phone", "", "DELETE", "/api/notices", nil) },
		"gone at the service": func(p *pushNet) {
			p.push.says = func(_ int, w http.ResponseWriter) { w.WriteHeader(410) }
			p.tellAll(wire.KeyChange{ID: "first", State: wire.KeyWaits, Since: 5})
			p.came(1)
			p.push.mu.Lock()
			p.push.says, p.push.got = nil, nil
			p.push.mu.Unlock()
		},
		"not known at the service": func(p *pushNet) {
			p.push.says = func(_ int, w http.ResponseWriter) { w.WriteHeader(404) }
			p.tellAll(wire.KeyChange{ID: "first", State: wire.KeyWaits, Since: 5})
			p.came(1)
			p.push.mu.Lock()
			p.push.says, p.push.got = nil, nil
			p.push.mu.Unlock()
		},
	} {
		t.Run(what, func(t *testing.T) {
			p := newPushNet(t)
			q := p.phone.asks()
			if !strings.Contains(p.kept(), p.phone.address) {
				t.Fatal("the test looks in the wrong file")
			}
			ends(p)
			p.until("it is out of the file", func() bool { return !strings.Contains(p.kept(), p.phone.address) })
			for _, x := range []string{p.id, std(q["key"]), std(q["auth"])} {
				if strings.Contains(p.kept(), x) {
					t.Errorf("%s stays in the file", x)
				}
			}
			p.tellAll(wire.KeyChange{ID: "second", State: wire.KeyWaits, Since: 6}, over("third", laid.Revoked, ""))
			p.no(0)
		})
	}
}

// std is how these bytes stand in a file of Go.
func std(x any) string {
	b, _ := base64.RawURLEncoding.DecodeString(x.(string))
	return base64.StdEncoding.EncodeToString(b)
}

// An older server can have removed a device without knowing of this file.
func TestNoticesOfADeviceThatIsGoneAtTheStart(t *testing.T) {
	p := newPushNet(t)
	p.srv.Close()
	dev, err := openDevices(filepath.Join(p.srv.opt.Dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.remove(p.id); err != nil {
		t.Fatal(err)
	}
	s, err := New(p.srv.opt)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok := s.notices.to(p.id); ok || strings.Contains(p.kept(), p.phone.address) {
		t.Error("it is still there")
	}
}

// One key change that needs a person gives one notice, however often its computer tells of it, and
// also if the server or that computer starts again.
func TestOneNoticeForEachTime(t *testing.T) {
	p := newPushNet(t)
	needs := func(id string, since int64) wire.KeyChange {
		return wire.KeyChange{ID: id, State: wire.KeyRevokes, Since: since}
	}
	for n := range 5 {
		c := needs("one", 5)
		c.N = int64(n)
		p.tellAll(c)
	}
	p.came(1)
	p.srv.forgetKeys(p.pc) // its line broke
	p.tellAll(needs("one", 5))
	late := wire.KeyState{Late: "its list cannot be read now", Vaults: []wire.KeyVault{{ID: "v"}}}
	if code := p.do("pc", "key", "POST", "/api/app/keychanges", late); code != 204 {
		t.Fatal(code)
	}
	p.tellAll(needs("one", 5))
	p.no(1)

	dir, opt := p.srv.opt.Dir, p.srv.opt
	p.srv.Close()
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p.push.leadTo(s)
	s.tellNotices(p.pc, wire.KeyState{Changes: []wire.KeyChange{needs("one", 5)}})
	p.no(1)
	s.tellNotices(p.pc, wire.KeyState{Changes: []wire.KeyChange{needs("one", 7)}}) // it was at work in between
	p.came(2)
	s.tellNotices(p.pc, wire.KeyState{Changes: []wire.KeyChange{over("one", laid.Revoked, "")}})
	p.came(3)
	if b, _ := os.ReadFile(filepath.Join(dir, noticesFile)); strings.Contains(string(b), "Example keys") || strings.Contains(string(b), "cloudflare") || strings.Contains(string(b), "made-up-number") {
		t.Errorf("a name is in the file: %s", b)
	}
}

// What was there before a device asked is no news to it, also not of a computer that was off then.
func TestWhatWasThereGivesNoNotice(t *testing.T) {
	k := newKeyNet(t, true)
	p := &pushNet{keyNet: k, push: newPushService(t), phone: newBrowser("the-phone")}
	p.push.leadTo(p.srv)
	p.tellAll(over("long-ago", laid.Revoked, ""), k.change(wire.KeyRevokes))
	p.switchOn("phone", p.phone)
	p.tellAll(over("long-ago", laid.Revoked, ""), k.change(wire.KeyRevokes))
	p.srv.tellNotices("another", wire.KeyState{Changes: []wire.KeyChange{over("there", laid.Revoked, "")}})
	p.no(0)
	p.srv.tellNotices("another", wire.KeyState{Changes: []wire.KeyChange{over("there", laid.Revoked, ""), over("new", laid.Revoked, "")}})
	p.came(1)
}

// A session can ask for a key change again and again. That is no way to make a phone sound all day.
func TestASessionCannotMakeAPhoneSoundAllDay(t *testing.T) {
	p := newPushNet(t)
	asks := func(from, to int) (list []wire.KeyChange) {
		for i := from; i < to; i++ {
			list = append(list, wire.KeyChange{ID: fmt.Sprint("ask-", i), State: wire.KeyAsked, Since: 5})
		}
		return list
	}
	p.tellAll(asks(0, 3)...)
	p.came(1) // three at once say the same
	p.tellAll(asks(3, 9)...)
	p.no(1)
	p.tellAll(p.change(wire.KeyWaits)) // what a person began still comes
	p.came(2)
	for i := range 3 * mostNotices {
		p.tellAll(wire.KeyChange{ID: fmt.Sprint("more-", i), State: wire.KeyWaits, Since: 5})
	}
	p.until("the most came", func() bool { return len(p.push.all()) >= mostNotices+1 })
	p.no(mostNotices + 1) // the first one was of a session, which counts apart
}

// What a session can cause never takes the place of what the owner needs, however often it asks and
// however often the owner looks. And it has a limit of its own.
func TestSessionsDoNotUseUpWhatAPersonNeeds(t *testing.T) {
	p := newPushNet(t)
	for i := range 3 * mostNotices {
		if code := p.do("phone", "", "POST", "/api/notices/shown", map[string]any{"tab": "t", "shown": true}); code != 204 {
			t.Fatal(code)
		}
		p.tellAll(wire.KeyChange{ID: fmt.Sprint("ask-", i), State: wire.KeyAsked, Since: 5})
	}
	p.came(mostNotices)
	for i := range mostNotices {
		p.tellAll(wire.KeyChange{ID: fmt.Sprint("holds-", i), State: wire.KeyHolds, Since: 5})
		p.came(mostNotices + i + 1)
	}
	p.tellAll(wire.KeyChange{ID: "one-more", State: wire.KeyHolds, Since: 5})
	p.no(2 * mostNotices)
}

// A person who says something about a key change, on any device or in the window of the computer,
// is there again for the next one that asks. What a session does by itself changes nothing.
func TestAWordOfAPersonLetsASessionCallAgain(t *testing.T) {
	p := newPushNet(t)
	p.join("tablet", "")
	n, spoke := 0, int64(0)
	asks := func() {
		n++
		c := wire.KeyChange{ID: fmt.Sprint("ask-", n), N: 1, State: wire.KeyAsked, Since: 5}
		if code := p.do("pc", "key", "POST", "/api/app/keychanges", wire.KeyState{Changes: []wire.KeyChange{c}, Vaults: []wire.KeyVault{{ID: "v", Name: "Example keys"}}, Spoke: spoke}); code != 204 {
			t.Fatal(code)
		}
	}
	refuses := func(peer string, id string) int {
		code, _ := p.said(peer, "", "POST", "/api/keychanges", map[string]any{"computer": p.pc, "id": id, "n": 1, "do": wire.KeyRefuse})
		return code
	}
	asks()
	p.came(1)
	asks() // the one before was taken back by its session
	asks()
	p.no(1)
	if code := refuses("tablet", "ask-3"); code != 202 {
		t.Fatal(code)
	}
	asks()
	p.came(2)
	asks()
	p.no(2)
	if code := refuses("browser", "ask-5"); code != 403 { // beside agents, so that is no person
		t.Fatal(code)
	}
	if code := refuses("tablet", "ask-1"); code != 409 { // about nothing that is there
		t.Fatal(code)
	}
	asks()
	p.no(2)
	spoke = 100 // in the window
	asks()
	p.came(3)
	asks() // it is still the same word
	p.no(3)
}

// Who has Workmate open sees it there. A page that is hidden, or a tab beside it, does not count.
func TestNoNoticeWhereWorkmateIsOpen(t *testing.T) {
	p := newPushNet(t)
	n := 0
	needs := func() { n++; p.tellAll(wire.KeyChange{ID: fmt.Sprint("c", n), State: wire.KeyWaits, Since: 5}) }
	open := func(query string) func() {
		ctx, cancel := context.WithCancel(t.Context())
		resp := p.request(ctx, "phone", "", "GET", "/api/live"+query, nil)
		go io.Copy(io.Discard, resp.Body)
		return cancel
	}
	watches := func(want int) {
		p.until("the pages are open", func() bool { p.srv.mu.Lock(); defer p.srv.mu.Unlock(); return len(p.srv.watchers) == want })
	}
	shown := func(tab string, is bool) {
		if code := p.do("phone", "", "POST", "/api/notices/shown", map[string]any{"tab": tab, "shown": is}); code != 204 {
			t.Fatal(code)
		}
	}
	first := open("?tab=a&shown=1")
	watches(1)
	needs()
	p.no(0)
	shown("a", false)
	needs()
	p.came(1)
	second := open("?tab=b&shown=1")
	watches(2)
	needs()
	shown("a", false) // the hidden one says so once more
	needs()
	p.no(1)
	second()
	watches(1)
	needs()
	p.came(2)
	shown("a", true)
	needs()
	p.no(2)
	first()
	watches(0)
	defer open("")() // a page from before this does not say whether it shows
	watches(1)
	needs()
	p.came(3)
	// Another device that has it open changes nothing.
	resp := p.request(t.Context(), "browser", "", "GET", "/api/live?tab=c&shown=1", nil)
	defer resp.Body.Close()
	watches(2)
	needs()
	p.came(4)
}

// A service that cannot take it now gets it again, and a person sees if it never came.
func TestANoticeThatDoesNotArrive(t *testing.T) {
	p := newPushNet(t)
	failed := func() bool {
		_, text := p.said("phone", "", "GET", "/api/notices", nil)
		return strings.Contains(text, `"failed":true`)
	}
	p.push.says = func(n int, w http.ResponseWriter) { w.WriteHeader([]int{503, 429, 201, 500, 500, 500, 403, 201}[n-1]) }
	at := func(id string) { p.tellAll(wire.KeyChange{ID: id, State: wire.KeyWaits, Since: 5}) }
	at("a")
	p.came(3)
	if failed() {
		t.Error("it came at the third try")
	}
	at("b")
	p.came(6)
	p.until("the page says so", failed)
	at("c") // a refusal is not tried again
	p.came(7)
	at("d")
	p.came(8)
	p.until("it is over", func() bool { return !failed() })
}

// The keys and the addresses are in one file and nowhere else.
func TestNoticesStayAtTheServer(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	p := newPushNet(t)
	ctx, cancel := context.WithCancel(t.Context())
	stream, done := &strings.Builder{}, make(chan struct{})
	resp := p.request(ctx, "browser", "", "GET", "/api/live", nil)
	go func() { io.Copy(stream, resp.Body); close(done) }()
	p.push.says = func(n int, w http.ResponseWriter) { http.Error(w, "no: "+p.phone.address, 500) }
	p.tellAll(p.change(wire.KeyRevokes))
	p.came(3)
	p.srv.notices.client = &http.Client{Transport: broken{}} // its errors have the address in them
	p.tellAll(over("one", laid.Revoked, ""))
	time.Sleep(50 * time.Millisecond)
	said := map[string]string{"the log": logged.String()}
	for _, path := range []string{"/api/notices", "/api/me", "/api/diagnostics", "/api/keychanges"} {
		_, said["phone "+path] = p.said("phone", "", "GET", path, nil)
		_, said["pc "+path] = p.said("pc", "key", "GET", path, nil)
	}
	cancel()
	<-done
	said["the stream of a page"] = stream.String()
	q, private := p.phone.asks(), p.srv.notices.kept.Key
	secrets := []string{p.phone.address, "made-up-address", q["key"].(string), q["auth"].(string), std(q["key"]), std(q["auth"]), base64.StdEncoding.EncodeToString(private), base64.RawURLEncoding.EncodeToString(private)}
	for path, text := range all(t, p.srv.opt.Dir) {
		if filepath.Base(path) != noticesFile {
			said[path] = text
		}
	}
	for what, text := range said {
		for _, x := range secrets {
			if strings.Contains(text, x) {
				t.Errorf("%s has %.20s…", what, x)
			}
		}
	}
	if !strings.Contains(p.kept(), secrets[6]) {
		t.Error("the test looks for something else than the key")
	}
	// A damaged file does not show what is in it either.
	p.srv.Close()
	path := filepath.Join(p.srv.opt.Dir, noticesFile)
	for _, text := range []string{p.kept()[:len(p.kept())/2], `{"key": "bWFkZS11cA=="}`, `{"to": "made-up-address"}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if s, err := New(p.srv.opt); err == nil {
			s.Close()
			t.Error("a server starts without what is in the file")
		} else if err.Error() != "notices.json cannot be read: it makes no sense" {
			t.Errorf("%v", err)
		}
	}
}

type broken struct{}

func (broken) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("the line to %s broke", r.URL)
}

// dipNet has a computer with made-up drives and no keeper or vault, and a phone that gets notices.
type dipNet struct {
	*drivesNet
	push *pushNet
}

func newDipNet(t *testing.T) *dipNet {
	t.Helper()
	d := &dipNet{drivesNet: newDrivesNet(t)}
	d.push = &pushNet{keyNet: &keyNet{net: d.net}, push: newPushService(t), phone: newBrowser("the-phone")}
	d.push.push.leadTo(d.srv)
	d.push.switchOn("phone", d.push.phone)
	return d
}

func (d *dipNet) restart() {
	d.t.Helper()
	d.drivesNet.restart(nil)
	d.push.net = d.net
	d.push.push.leadTo(d.srv)
}

// looked is a person who looked at the phone, so that the limits on notices hold nothing back.
func (d *dipNet) looked() {
	d.t.Helper()
	if code := d.do("phone", "", "POST", "/api/notices/shown", map[string]any{"tab": "t", "shown": true}); code != 204 {
		d.t.Fatal(code)
	}
}

func (d *dipNet) none(when string, n int) {
	d.t.Helper()
	time.Sleep(60 * time.Millisecond)
	if got := len(d.push.push.all()); got != n {
		d.t.Fatalf("%s: %d notices came, and not %d", when, got, n)
	}
}

func TestOneNoticeForEachDipOfADrive(t *testing.T) {
	d := newDipNet(t) // with a tablet that did not ask for any
	d.tells(roomy)
	d.tells(getting)
	d.none("under the first limit", 0)
	d.tells(almost)
	x := d.push.came(1)[0]
	if text := d.push.reads(x); text != driveText {
		t.Errorf("it says %q", text)
	}

	still := func(when string, does func()) {
		t.Helper()
		d.looked()
		does()
		d.none(when, 1)
	}
	less := almost
	less.Free -= 2 << 30
	still("with less room", func() { d.tells(less) })
	still("closed by a person", func() { d.mustClose(wire.AlmostFull); d.tells(almost) })
	still("the drive was away", func() { d.tells(); d.tells(almost) })
	still("after a new link", func() { d.relink(wire.Hello{Drives: []wire.Drive{almost}}) })
	still("after a new start of the app", func() { d.relink(wire.Hello{}); d.tells(almost) })
	still("after a restart of the server", func() { d.restart(); d.relink(wire.Hello{Drives: []wire.Drive{almost}}) })
	still("after both", func() { d.restart(); d.relink(wire.Hello{}); d.tells(almost) })
	// 11 GB is above the limit, and no end of it: see store.Level. An app that starts calls it so.
	still("around the limit", func() { d.relink(wire.Hello{}); d.tells(driveWith("C:", wire.GettingFull, 11)); d.tells(almost) })

	d.looked()
	d.tells(getting) // 20 GB
	d.none("with room again", 1)
	d.tells(almost)
	d.push.came(2)
	d.looked()
	d.tells(roomy)
	d.restart()
	d.looked()
	d.relink(wire.Hello{Drives: []wire.Drive{almost}}) // it got there while the server was off
	d.push.came(3)
}

// What goes out tells no drive from another, and not that it is about a drive.
func TestANoticeOfADriveNamesNothing(t *testing.T) {
	d := newDipNet(t)
	secret := driveWith("made-up-drive", wire.AlmostFull, 7)
	secret.On = []wire.OnDrive{{What: wire.OnFolder, Folder: "/made-up/folder"}}
	d.tells(secret)
	x := d.push.came(1)[0]
	if text := d.push.reads(x); text != driveText {
		t.Errorf("it says %q", text)
	}
	d.srv.notify(map[notice]bool{noticeNeeds: false})
	key := d.push.came(2)[1]
	if fmt.Sprint(x.header) != fmt.Sprint(key.header) || len(x.body) != len(key.body) || x.path != key.path {
		t.Errorf("%v with %d bytes, and one about a key %v with %d", x.header, len(x.body), key.header, len(key.body))
	}
	kept := d.push.kept()
	x.header.Del("Authorization") // the same as of the other one
	for _, name := range []string{"made-up-drive", "/made-up/folder", d.pc, "almost", "drive"} {
		if strings.Contains(fmt.Sprint(x.header), name) || strings.Contains(kept, name) {
			t.Errorf("%q is in %v or in %s", name, x.header, kept)
		}
	}
}

func TestDrivesThatGetLowTogetherGiveOneNotice(t *testing.T) {
	second := driveWith("D:", wire.AlmostFull, 5)
	t.Run("two drives", func(t *testing.T) {
		d := newDipNet(t)
		d.tells(almost, second)
		d.push.came(1)
		d.looked()
		d.tells(second, almost)
		d.none("the same two", 1)
		d.tells(almost, driveWith("D:", "", 500))
		d.tells(almost, second)
		d.push.came(2) // the second one alone again
	})
	t.Run("two computers", func(t *testing.T) {
		d := newDipNet(t)
		other := d.join("other", "other-key")
		d.connect("other", "other-key", wire.Hello{})
		var both sync.WaitGroup
		for peer, key := range map[string]string{"pc": "key", "other": "other-key"} {
			both.Go(func() { d.do(peer, key, "POST", "/api/app/disk", []wire.Drive{almost}) })
		}
		both.Wait()
		d.push.came(1)
		d.srv.mu.Lock()
		told := d.srv.drives.kept.Told
		if told[d.pc]["C:"] == "" || told[other]["C:"] == "" {
			t.Errorf("it knows %v", told)
		}
		d.srv.mu.Unlock()
		d.looked()
		d.tells(almost)
		d.none("once more", 1)
	})
}

// A session can fill and empty a drive all day.
func TestADriveCannotMakeAPhoneSoundAllDay(t *testing.T) {
	d := newDipNet(t)
	dips := func(n int, person bool) {
		for range n {
			if person {
				d.looked()
			}
			d.tells(almost)
			d.tells(roomy)
		}
	}
	dips(5, false)
	d.push.came(1)
	dips(2*mostAsked, true)
	d.push.came(mostAsked)
	d.srv.notify(map[notice]bool{noticeNeeds: false}) // what a person needs has its own place
	d.push.came(mostAsked + 1)
}

// What is low before anybody asks for notices is no news to who asks later.
func TestADriveThatWasLowGivesNoNotice(t *testing.T) {
	d := newDrivesNet(t)
	p := &pushNet{keyNet: &keyNet{net: d.net}, push: newPushService(t), phone: newBrowser("the-phone")}
	p.push.leadTo(d.srv)
	d.tells(almost)
	p.switchOn("phone", p.phone)
	d.tells(almost)
	p.no(0)
	d.tells(roomy)
	d.tells(almost)
	p.came(1)
}

// If it cannot be kept that it went, it goes only when this server saw the drive get there. So a
// server that starts again and again on a full disk makes no phone sound.
func TestANoticeOfADriveOnADiskThatTakesNothing(t *testing.T) {
	d := newDipNet(t)
	d.tells(roomy)
	undo := store.Refuse(func(path string) error {
		if strings.Contains(filepath.Base(path), drivesFile) {
			return errors.New("full")
		}
		return nil
	})
	defer func() { undo() }()
	d.tells(almost)
	d.push.came(1)
	for range 3 {
		d.looked()
		d.tells(almost)
		d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	}
	d.none("while it runs", 1)
	for range 3 {
		d.restart()
		d.relink(wire.Hello{Drives: []wire.Drive{almost}})
		d.tells(almost)
	}
	d.none("after each start", 1)
	undo()
	d.looked()
	d.tells(almost)
	d.none("once the disk takes it again", 1)
	d.restart()
	d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	d.none("and after one more start", 1)
}

func TestANoticeOfTheDriveOfTheServer(t *testing.T) {
	var free atomic.Int64
	free.Store(500)
	p := &pushNet{keyNet: &keyNet{}, push: newPushService(t), phone: newBrowser("the-phone")}
	dir := t.TempDir()
	open := func() *Server {
		s, err := New(Options{Dir: dir, DriveOf: func(string) (string, store.Disk, error) {
			return "/made-up", store.Disk{Free: free.Load() << 30, Total: 1000 << 30}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		p.net = &net{t: t, srv: s}
		p.push.leadTo(s)
		p.until("it looked at the start", func() bool { return len(drivesAt(s, "")) == 1 })
		return s
	}
	s := open()
	phone, _ := s.devices.meet(wire.Peer{ID: "phone", Name: "phone"}, "phone", "")
	if err := s.devices.approve(phone.ID); err != nil {
		t.Fatal(err)
	}
	q := p.phone
	if err := s.notices.put(phone.ID, noticeTo{Address: q.address, Key: q.key.PublicKey().Bytes(), Auth: q.auth}, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		free int64
		want int
	}{{29, 0}, {9, 1}, {7, 1}, {11, 1}, {9, 1}, {13, 1}, {9, 2}} {
		free.Store(x.free)
		s.notices.opened(phone.ID)
		s.lookOwnDrive()
		p.came(x.want)
	}
	if text := p.reads(p.push.all()[0]); text != driveText {
		t.Errorf("it says %q", text)
	}
	s.Close()
	s = open()
	if _, on := s.notices.to(phone.ID); !on {
		t.Fatal("the phone does not get them any more")
	}
	p.no(2)
}
