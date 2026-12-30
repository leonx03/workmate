package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	network "net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A notice reaches a phone on which Workmate is closed. It goes through the push service of the
// company of that phone or browser, sealed for the browser. That company sees when one goes, and
// not which. So there are only these texts, all go out equally long and with the same headers, and
// no function here takes any other text.
type notice int

const (
	noticeWorked notice = iota + 1
	noticeFailed
	noticeNeeds

	// The same three for a private thread. They do not say what kind of thread it is.
	noticeThreadWorked
	noticeThreadFailed
	noticeThreadNeeds
)

// web/worker.js has the same ones, and shows nothing else.
var noticeTexts = [...]string{noticeWorked: "A key change worked.", noticeFailed: "A key change did not work.", noticeNeeds: "A key change needs you.",
	noticeThreadWorked: "A thread worked.", noticeThreadFailed: "A thread did not work.", noticeThreadNeeds: "A thread needs you."}

// noticeOf says what a person hears of how a key change is, if anything. asked is for what a
// session can bring about without a person.
func noticeOf(c wire.KeyChange) (what notice, asked bool) {
	switch {
	case c.State == wire.KeyAsked:
		return noticeNeeds, true
	case waitsForPerson(c):
		return noticeNeeds, false
	case c.State != wire.KeyOver:
		return 0, false
	case c.Unread != "":
		return noticeNeeds, false
	}
	at8, _ := laid.StoppedAt(8)
	switch c.End {
	case laid.Revoked: // only then the keeper saw all of it
		return noticeWorked, false
	case laid.DidNotStart:
		if c.Why == talk.NoAnswer {
			return noticeFailed, true
		}
		return 0, false // a person or the session said no
	case laid.StillWorks, laid.NotChecked, at8:
		if c.Why == talk.OldKeyGone || c.Why == talk.OldKeyChanged {
			return noticeNeeds, false // the new key is ready, and what uses the old one can stop
		}
		return 0, false // a person ended it there
	}
	return noticeFailed, false
}

const (
	noticesFile = "notices.json"
	mostNotices = 10      // for one device in an hour, whatever a computer says
	mostAsked   = 10      // the same for those that a session brought about, apart from the others
	noticeSize  = 64      // of each text, filled up
	noticeStays = "86400" // seconds that the service keeps one for a phone that is off
	mostTold    = 1000    // key changes of one computer
	signedFor   = 12 * time.Hour
	signedAgain = 6 * time.Hour // Apple refuses a server that signs anew too often

	// A push service wants to know whom to ask about a server that sends too much. That would be
	// a person, so this is an address that belongs to nobody. It is the same for every server.
	noticeContact = "https://example.com"
)

// noticeTo is where the notices of a device go. Nothing of it leaves the server but what its own
// push service needs, and no log or error has it.
type noticeTo struct {
	Address string `json:"address"`
	Key     []byte `json:"key"`  // of the browser
	Auth    []byte `json:"auth"` // the same
	Peer    string `json:"peer"` // the address of the device on the own network, to see that no agents run there
}

// toldKeyChange is what was said of a key change: no name, and nothing of what it is about.
type toldKeyChange struct {
	Since int64  `json:"since"`
	Said  notice `json:"said,omitempty"`
}

type noticesKept struct {
	Key  []byte                              `json:"key,omitempty"`  // with which this server signs, in PKCS #8
	To   map[string]*noticeTo                `json:"to,omitempty"`   // by device
	Told map[string]map[string]toldKeyChange `json:"told,omitempty"` // by computer and key change
}

type noticeBook struct {
	path   string
	client *http.Client
	waits  []time.Duration // before each next try

	mu     sync.Mutex
	kept   noticesKept
	key    *ecdsa.PrivateKey
	signed map[string]signedToken // by push service
	pace   map[string]*noticePace // by device
	spoke  map[string]int64       // when a person last did in the window; by computer
	failed map[string]bool        // the last one never arrived; by device
}

type signedToken struct {
	text string
	at   time.Time
}

// noticePace is what went to a device in the last hour. What a session brought about counts apart,
// so that it never takes the place of what a person has to know.
type noticePace struct {
	sent, asked []time.Time
	there       bool // a person looked or said something after the last one that was asked
}

var errNoSense = errors.New("it makes no sense") // that of json or x509 could show a part of a key

func openNotices(path string) (*noticeBook, error) {
	b := &noticeBook{path: path, client: pushClient(), waits: []time.Duration{30 * time.Second, 5 * time.Minute}, signed: map[string]signedToken{}, pace: map[string]*noticePace{}, spoke: map[string]int64{}, failed: map[string]bool{}}
	text, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil && json.Unmarshal(text, &b.kept) != nil {
		return nil, errNoSense
	}
	if b.kept.Key != nil {
		key, err := x509.ParsePKCS8PrivateKey(b.kept.Key)
		if b.key, _ = key.(*ecdsa.PrivateKey); err != nil || b.key == nil {
			return nil, errNoSense
		}
	}
	if b.kept.To == nil {
		b.kept.To = map[string]*noticeTo{}
	}
	return b, nil
}

func (b *noticeBook) saveLocked() error {
	text, err := json.Marshal(b.kept)
	if err != nil {
		return errNoSense
	}
	return store.WriteFile(b.path, text)
}

// public gives the key by which a push service knows this server. It is made once.
func (b *noticeBook) public() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.key == nil {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if b.kept.Key, err = x509.MarshalPKCS8PrivateKey(key); err != nil {
			return nil, err
		}
		if err := b.saveLocked(); err != nil {
			b.kept.Key = nil
			return nil, err
		}
		b.key = key
	}
	return b.key.PublicKey.Bytes()
}

func (b *noticeBook) to(device string) (noticeTo, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if x := b.kept.To[device]; x != nil {
		return *x, true
	}
	return noticeTo{}, false
}

// put keeps where the notices of a device go. The first one begins from how all is now: before
// that nobody was told anything.
func (b *noticeBook) put(device string, to noticeTo, now map[string]wire.KeyState) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	was, told := b.kept.To[device], b.kept.Told
	if len(b.kept.To) == 0 {
		b.kept.Told = map[string]map[string]toldKeyChange{}
		for computer, x := range now {
			b.hearLocked(computer, x)
		}
	}
	b.kept.To[device] = &to
	if err := b.saveLocked(); err != nil {
		if b.kept.Told = told; was != nil {
			b.kept.To[device] = was
		} else {
			delete(b.kept.To, device)
		}
		return err
	}
	delete(b.failed, device)
	return nil
}

// keep drops each device that may is against, and what was told of computers that are not linked
// any more. What it forgets is gone from the file too.
func (b *noticeBook) keep(may func(device string, to noticeTo) bool, linked func(computer string) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.kept.To) + len(b.kept.Told)
	for id, to := range b.kept.To {
		if !may(id, *to) {
			delete(b.kept.To, id)
			delete(b.failed, id)
		}
	}
	for id := range b.kept.Told {
		if len(b.kept.To) == 0 || linked != nil && !linked(id) {
			delete(b.kept.Told, id)
		}
	}
	if len(b.kept.To)+len(b.kept.Told) == n {
		return nil
	}
	return b.saveLocked()
}

// forget drops one device. With an address only if it still has that one.
func (b *noticeBook) forget(device, address string) error {
	return b.keep(func(id string, to noticeTo) bool { return id != device || address != "" && to.Address != address }, nil)
}

// peer remembers where a device is on the own network now.
func (b *noticeBook) peer(device, at string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	x := b.kept.To[device]
	if x == nil || x.Peer == at {
		return nil
	}
	x.Peer = at
	return b.saveLocked()
}

// hearLocked compares how the key changes of a computer are with what was told of them, and gives
// what is new. A computer that nobody heard of before only says how it is.
func (b *noticeBook) hearLocked(computer string, now wire.KeyState) (news map[notice]bool, changed bool) {
	was, known := b.kept.Told[computer]
	next := map[string]toldKeyChange{}
	if now.Late != "" { // it may have left some out, because it cannot read its list
		for id, x := range was {
			next[id] = x
		}
	}
	news = map[notice]bool{} // with whether all of it came from a session
	for _, c := range now.Changes {
		if len(c.ID) > 64 || len(next) >= mostTold {
			continue
		}
		what, asked := noticeOf(c)
		x, there := was[c.ID]
		if !there || x.Since != c.Since {
			x = toldKeyChange{Since: c.Since}
		}
		if what != 0 && what != x.Said {
			if x.Said = what; known {
				before, twice := news[what]
				news[what] = asked && (before || !twice)
			}
		}
		next[c.ID] = x
	}
	changed = !known || len(was) != len(next)
	for id, x := range next {
		changed = changed || was[id] != x
	}
	if b.kept.Told == nil {
		b.kept.Told = map[string]map[string]toldKeyChange{}
	}
	b.kept.Told[computer] = next
	return news, changed
}

// hear gives what is new to say. As long as no device wants a notice, nothing is kept.
func (b *noticeBook) hear(computer string, now wire.KeyState) map[notice]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.kept.To) == 0 {
		return nil
	}
	news, changed := b.hearLocked(computer, now)
	if changed {
		if err := b.saveLocked(); err != nil {
			log.Printf("storage: %v", err) // a next start can tell something twice
		}
	}
	return news
}

// mayGo says whether a device gets one more now, and counts it. Of those that a session brought
// about, the next one within an hour has to wait until a person was there.
func (b *noticeBook) mayGo(device string, asked bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, now := b.pace[device], time.Now()
	if p == nil {
		p = &noticePace{}
		b.pace[device] = p
	}
	list, most := &p.sent, mostNotices
	if asked {
		list, most = &p.asked, mostAsked
	}
	*list = slices.DeleteFunc(*list, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(*list) >= most || asked && len(*list) > 0 && !p.there {
		return false
	}
	if *list = append(*list, now); asked {
		p.there = false
	}
	return true
}

// opened is for a device on which a person looks at Workmate, so a session may call them again.
func (b *noticeBook) opened(device string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.pace[device]; p != nil {
		p.there = true
	}
}

// said is for a person who said something about a key change, on whatever device: they know of what
// asked until now, so a session may call them again on each.
func (b *noticeBook) said() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.pace {
		p.there = true
	}
}

// saidAt is said for the window of a computer, which tells when that was. The same time once more
// is no news.
func (b *noticeBook) saidAt(computer string, at int64) {
	b.mu.Lock()
	news := at != 0 && at != b.spoke[computer]
	if news {
		b.spoke[computer] = at
	}
	b.mu.Unlock()
	if news {
		b.said()
	}
}

func (b *noticeBook) went(device string, well bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failed[device] = true; well {
		delete(b.failed, device)
	}
}

// ---- Where it goes ----

// pushHost are the push services of Chrome, Firefox, Safari and Edge, and of the browsers that
// are made of these.
var pushHost = regexp.MustCompile(`^(fcm\.googleapis\.com|updates\.push\.services\.mozilla\.com|[a-z0-9-]+\.push\.apple\.com|[a-z0-9-]+\.notify\.windows\.com)$`)

var errAddress = errors.New("this is not the push service of a browser that Workmate knows")

func pushAddress(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	if err != nil || len(text) > 2048 || !strings.HasPrefix(text, "https://") || u.User != nil || u.Opaque != "" || strings.Contains(text, "#") || !pushHost.MatchString(u.Host) || len(u.Path) < 2 {
		return nil, errAddress // that of the library has the address in it
	}
	return u, nil
}

var errInward = errors.New("this address is not on the internet")

// onlyOutward looks at the address that is really used, so a name that points to this computer,
// the network at home or the private network does not help. As in internal/box.
func onlyOutward(_, address string, _ syscall.RawConn) error {
	at, err := netip.ParseAddrPort(address)
	a := at.Addr().Unmap()
	if err != nil || !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !internet6.Contains(a) || slices.ContainsFunc(inward, func(p netip.Prefix) bool { return p.Contains(a) }) {
		return errInward
	}
	return nil
}

var internet6 = netip.MustParsePrefix("2000::/3")

var inward = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	// These hide an IPv4 address, which could be one of the above.
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

// pushClient has no proxy, because then nobody here sees where it goes, and follows nothing.
func pushClient() *http.Client {
	return &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:         (&network.Dialer{Timeout: 10 * time.Second, Control: onlyOutward}).DialContext,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     30 * time.Second,
		},
	}
}

// ---- How it goes ----

// seal locks a text for one browser (RFC 8291), in one record that is filled up to size.
func seal(text []byte, size int, to *ecdh.PublicKey, auth []byte, once *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(text) > size {
		return nil, errNoSense
	}
	shared, err := once.ECDH(to)
	if err != nil {
		return nil, err
	}
	sender := once.PublicKey().Bytes()
	first, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(to.Bytes())+string(sender), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, first, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, first, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	lock, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	record := make([]byte, size+1) // the text, a 2 because no other record follows, and nothing
	record[copy(record, text)] = 2
	out := binary.BigEndian.AppendUint32(slices.Clone(salt), 4096)
	out = append(append(out, byte(len(sender))), sender...)
	return lock.Seal(out, nonce, record, nil), nil
}

// signFor says to a push service that this is the server which the browser named (RFC 8292).
func signFor(key *ecdsa.PrivateKey, service string, until time.Time, contact string) (string, error) {
	says, err := json.Marshal(struct {
		To      string `json:"aud"`
		Until   int64  `json:"exp"`
		Contact string `json:"sub"`
	}{service, until.Unix(), contact})
	if err != nil {
		return "", err
	}
	text := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + base64.RawURLEncoding.EncodeToString(says)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return text + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (b *noticeBook) sign(service string) (string, error) {
	public, err := b.public()
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	x, now := b.signed[service], time.Now()
	if age := now.Sub(x.at); x.text == "" || age < 0 || age > signedAgain {
		token, err := signFor(b.key, service, now.Add(signedFor), noticeContact)
		if err != nil {
			return "", err
		}
		x = signedToken{"vapid t=" + token + ", k=" + base64.RawURLEncoding.EncodeToString(public), now}
		b.signed[service] = x
	}
	return x.text, nil
}

// What came of one try. No error is given on: that of the client has the address in it.
type pushAnswer int

const (
	pushWent  pushAnswer = iota
	pushLater            // the service cannot take it now
	pushNo               // it will not take it
	pushGone             // the browser does not want them any more
)

// post brings one of the three texts to a push service.
func (b *noticeBook) post(ctx context.Context, to noticeTo, what notice) pushAnswer {
	u, err := pushAddress(to.Address)
	if err != nil || what < 1 || int(what) >= len(noticeTexts) {
		return pushNo
	}
	browser, err := ecdh.P256().NewPublicKey(to.Key)
	if err != nil {
		return pushNo
	}
	once, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return pushNo
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	body, err := seal([]byte(noticeTexts[what]), noticeSize, browser, to.Auth, once, salt)
	if err != nil {
		return pushNo
	}
	signed, err := b.sign("https://" + u.Host)
	if err != nil {
		return pushNo
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	if err != nil {
		return pushNo
	}
	h := r.Header
	h.Set("Authorization", signed)
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Encoding", "aes128gcm")
	h.Set("TTL", noticeStays)
	h.Set("Urgency", "high") // of each one, because this is not sealed
	resp, err := b.client.Do(r)
	if err != nil {
		return pushLater
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	resp.Body.Close()
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		return pushWent
	case code == http.StatusNotFound || code == http.StatusGone:
		return pushGone
	case code == http.StatusTooManyRequests || code >= 500:
		return pushLater
	}
	return pushNo
}

// ---- Who gets one ----

// mayAskNotices is for a device that may approve and runs no agents. The window of an app that is
// its own server is a computer with agents.
func mayAskNotices(c caller) bool { return c.mayApprove && !c.isComputer }

// mayHave says whether a device may still get them, long after it asked.
func (s *Server) mayHave(device string, to noticeTo) bool {
	_, err := pushAddress(to.Address)
	return err == nil && s.devices.person(device) && !s.devices.runsAgents(to.Peer)
}

// siftNotices forgets each device that may not have them any more.
func (s *Server) siftNotices() {
	if err := s.notices.keep(s.mayHave, s.devices.has); err != nil {
		log.Printf("storage: %v", err) // the next look tries it again, and so does the next start
	}
}

// showsWorkmate says whether somebody has a page of Workmate in sight on this device.
func (s *Server) showsWorkmate(device string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w := range s.watchers {
		if w.id == device && w.shown {
			return true
		}
	}
	return false
}

// tellNotices says what is new of the key changes of a computer to who asked for that.
func (s *Server) tellNotices(computer string, now wire.KeyState) {
	s.notices.saidAt(computer, now.Spoke)
	if news := s.notices.hear(computer, now); len(news) > 0 {
		s.notify(news)
	}
}

// noticePrivate says something of a private thread. It counts as brought about by a session, so it
// never takes the place of a notice about a key change, and the next one waits until a person looked.
func (s *Server) noticePrivate(what notice) {
	if wire.PrivatesOpen(wire.PrivateReading) {
		s.beside(func() { s.notify(map[notice]bool{what: true}) })
	}
}

func (s *Server) notify(news map[notice]bool) {
	s.siftNotices()
	s.notices.mu.Lock()
	var devices []string
	for id := range s.notices.kept.To {
		devices = append(devices, id)
	}
	s.notices.mu.Unlock()
	for _, id := range devices {
		if s.showsWorkmate(id) {
			continue
		}
		for what := noticeWorked; int(what) < len(noticeTexts); what++ {
			if asked, is := news[what]; is && s.notices.mayGo(id, asked) {
				s.beside(func() { s.sendNotice(id, what) })
			}
		}
	}
}

// sendNotice brings one to a device, and tries it again if its service cannot take it now.
func (s *Server) sendNotice(device string, what notice) {
	b := s.notices
	for i := 0; ; i++ {
		to, ok := b.to(device)
		if !ok || !s.mayHave(device, to) || s.showsWorkmate(device) {
			return
		}
		switch b.post(s.closing.life, to, what) {
		case pushWent:
			b.went(device, true)
			return
		case pushGone:
			if err := b.forget(device, to.Address); err != nil {
				log.Printf("storage: %v", err)
			}
			return
		case pushNo:
			b.went(device, false)
			return
		}
		if i >= len(b.waits) {
			b.went(device, false)
			return
		}
		if !s.rests(b.waits[i]) {
			return
		}
	}
}

// ---- What a device asks ----

var (
	errNoticeWho  = errors.New("a computer that runs agents cannot ask for notices or see who gets them; use a phone")
	errNoNotices  = errors.New("no key can be changed on a computer of this server, so there is nothing to notice")
	errNoticeForm = errors.New("unreadable request")
)

func (s *Server) noticeGuard(next func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return s.viewer(func(w http.ResponseWriter, r *http.Request, c caller) {
		if !mayAskNotices(c) {
			http.Error(w, errNoticeWho.Error(), http.StatusForbidden)
			return
		}
		next(w, r, c)
	})
}

// keysSomewhere says whether a computer is there on which a key can be changed: one with a keeper
// and a vault, or with key changes from when it had them.
func (s *Server) keysSomewhere() bool {
	s.keys.mu.Lock()
	defer s.keys.mu.Unlock()
	return wire.KeyChangesOpen() && len(s.keys.all) > 0
}

// privatesSomewhere says the same of private threads that read files.
func (s *Server) privatesSomewhere() bool {
	return wire.PrivatesOpen(wire.PrivateReading) && slices.ContainsFunc(s.devices.list(), func(d wire.Device) bool {
		l := s.linkOf(d.ID)
		return l != nil && l.hello.Orders
	})
}

// noticeMark is by what a page sees that the notices of its device come to this browser, and not
// to another one there. The address itself never goes back.
func noticeMark(address string) string {
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:8])
}

// readNotice says how it is for the device that asks, and nothing if there is no such thing here.
func (s *Server) readNotice(w http.ResponseWriter, _ *http.Request, c caller) {
	to, on := s.notices.to(c.id)
	if !on && !s.keysSomewhere() && !s.privatesSomewhere() {
		reply(w, map[string]any{})
		return
	}
	key, err := s.notices.public()
	if err != nil {
		fail(w, errStorage)
		return
	}
	out := map[string]any{"key": base64.RawURLEncoding.EncodeToString(key)}
	if on {
		s.notices.mu.Lock()
		out["mark"], out["failed"] = noticeMark(to.Address), s.notices.failed[c.id]
		s.notices.mu.Unlock()
	}
	reply(w, out)
}

// readStrictly takes a request with nothing in it that is not known. Its error shows nothing.
func readStrictly(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		http.Error(w, errNoticeForm.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// askNotices switches them on for the device that asks: a request has no place for another one.
func (s *Server) askNotices(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Address, Key, Auth string }
	if !readStrictly(w, r, &q) {
		return
	}
	if !s.keysSomewhere() && !s.privatesSomewhere() {
		http.Error(w, errNoNotices.Error(), http.StatusConflict)
		return
	}
	if _, err := pushAddress(q.Address); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	plain := func(text string) []byte {
		b, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
		return b
	}
	to := noticeTo{Address: q.Address, Key: plain(q.Key), Auth: plain(q.Auth), Peer: c.addr}
	if _, err := ecdh.P256().NewPublicKey(to.Key); err != nil || len(to.Auth) != 16 {
		http.Error(w, errNoticeForm.Error(), http.StatusBadRequest)
		return
	}
	s.keys.mu.Lock()
	now := map[string]wire.KeyState{}
	for id, x := range s.keys.all {
		now[id] = x
	}
	s.keys.mu.Unlock()
	if err := s.notices.put(c.id, to, now); err != nil {
		log.Printf("storage: %v", err)
		fail(w, errStorage)
		return
	}
	s.siftNotices() // it could have been removed just now
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) endNotices(w http.ResponseWriter, _ *http.Request, c caller) {
	if err := s.notices.forget(c.id, ""); err != nil {
		log.Printf("storage: %v", err)
		fail(w, errStorage)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// noticeShown takes whether a page of this device is in sight now. A hidden one can keep its line
// for a while, and its person sees nothing there.
func (s *Server) noticeShown(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		Tab   string
		Shown bool
	}
	if !readStrictly(w, r, &q) {
		return
	}
	s.mu.Lock()
	for x := range s.watchers {
		if x.id == c.id && x.tab == q.Tab && q.Tab != "" {
			x.shown = q.Shown
		}
	}
	s.mu.Unlock()
	if q.Shown {
		s.notices.opened(c.id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// noticesLook is for a page that opens its line: who may not have notices loses them, and of who
// may the server knows again where it is.
func (s *Server) noticesLook(c caller, shown bool) {
	err := error(nil)
	if !mayAskNotices(c) {
		err = s.notices.forget(c.id, "")
	} else if err = s.notices.peer(c.id, c.addr); shown {
		s.notices.opened(c.id)
	}
	if err != nil {
		log.Printf("storage: %v", err)
	}
}
