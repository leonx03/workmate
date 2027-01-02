package keeper

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
)

// All of these are made up. The service puts them in every error.
const (
	managerKey = "mgr-made-up-7f3a9c"
	oldKey     = "old-made-up-51be02"
	newKey     = "new-made-up-c04d88"
	vaultToken = "tok-made-up-e6612d"
)

var allSecrets = []string{managerKey, oldKey, newKey, vaultToken}

// TestMain makes this test program a keeper, with a made-up card and vault, if a test
// starts it as one. So the tests can really kill it, and see all that it leaves.
func TestMain(m *testing.M) {
	site := os.Getenv("KEEPER_SITE")
	if site == "" {
		os.Exit(m.Run())
	}
	block, _ := base64.StdEncoding.DecodeString(os.Getenv("KEEPER_ROOT"))
	cert, err := x509.ParseCertificate(block)
	if err != nil {
		os.Exit(9)
	}
	trust(cert)
	if to := os.Getenv("KEEPER_DIAL"); to != "" { // the real names of services lead to this computer
		dial = func(d *net.Dialer, ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, to)
		}
	}
	pause, retry, patience, writing = 5*time.Millisecond, 30*time.Millisecond, 20*time.Second, 20*time.Second
	if os.Getenv("KEEPER_LATER") != "" {
		behind = 0
	}
	if os.Getenv("KEEPER_HURRY") != "" {
		patience, writing = 150*time.Millisecond, 150*time.Millisecond
	}
	open := func(c *http.Client) Service { return service{caller{c, site}} }
	cards["made-up"] = Card{Site: site, Open: open}
	cards["by-hand"] = Card{Site: site, Open: open, Hand: true}
	kinds["made-up"] = Kind{
		Site: func(talk.Secret) (string, error) { return site, nil },
		Open: func(_ context.Context, c *http.Client, v talk.Vault) (Vault, error) {
			if reaches := os.Getenv("KEEPER_VAULTS"); reaches != "" {
				var all []named
				for i, name := range strings.Split(reaches, ",") {
					all = append(all, named{fmt.Sprint("v", i), name})
				}
				if _, _, err := pick(all, v); err != nil {
					return nil, err
				}
			}
			return vault{caller{c, site}, v.Token}, nil
		},
	}
	if op, n, ok := strings.Cut(os.Getenv("KEEPER_DEAF"), ":"); ok {
		limit = 2 * time.Second
		fmt.Sscan(n, &deaf.at)
		deaf.op = op
	}
	os.Exit(Main(os.Args[1:], os.Stdin, os.Stdout))
}

func trust(cert *x509.Certificate) {
	roots = x509.NewCertPool()
	roots.AddCert(cert)
	mayReach = netip.Addr.IsLoopback
}

// The made-up card and vault, in the keeper.

type message struct {
	Key    string     `json:"key,omitempty"`
	Name   string     `json:"name,omitempty"`
	Number string     `json:"number,omitempty"`
	Value  string     `json:"value,omitempty"`
	Items  []string   `json:"items,omitempty"`
	Keys   []talk.Key `json:"keys,omitempty"`
}

type caller struct {
	client *http.Client
	site   string
}

// deaf is the one request whose code never comes back and never looks at its context.
var deaf struct {
	op string
	at int32
	n  atomic.Int32
}

func (c caller) call(ctx context.Context, op string, m message) (got message, err error) {
	if op == deaf.op && deaf.n.Add(1) == deaf.at {
		c.once(context.Background(), op, m)
		<-make(chan bool)
	}
	return c.once(ctx, op, m)
}

func (c caller) once(ctx context.Context, op string, m message) (got message, err error) {
	b, _ := json.Marshal(m)
	r, err := http.NewRequestWithContext(ctx, "POST", c.site+"/"+op, bytes.NewReader(b))
	if err != nil {
		return got, err
	}
	answer, err := c.client.Do(r)
	if err != nil {
		return got, err
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		return got, err
	}
	switch answer.StatusCode {
	case 200:
		return got, json.Unmarshal(body, &got)
	case 403:
		return got, fmt.Errorf("%s: %w", body, ErrRefuses)
	case 429:
		return got, fmt.Errorf("%s: %w", body, ErrTooMany)
	case 598:
		done := make(chan bool)
		go func() { panic(string(body)) }() // nobody can catch this one
		<-done
	case 599:
		panic(string(body))
	}
	return got, errors.New(string(body))
}

type service struct{ caller }

func (s service) List(ctx context.Context, m talk.Secret) ([]talk.Key, error) {
	got, err := s.call(ctx, "list", message{Key: m.Reveal()})
	return got.Keys, err
}

func (s service) Make(ctx context.Context, m talk.Secret, name string, old talk.Key) (string, talk.Secret, error) {
	got, err := s.call(ctx, "make", message{Key: m.Reveal(), Name: name, Number: old.Number})
	return got.Number, talk.NewSecret(got.Value), err
}

func (s service) Try(ctx context.Context, key talk.Secret) error {
	_, err := s.call(ctx, "try", message{Key: key.Reveal()})
	return err
}

func (s service) Revoke(ctx context.Context, m talk.Secret, number string) error {
	_, err := s.call(ctx, "revoke", message{Key: m.Reveal(), Number: number})
	return err
}

func (s service) Own(ctx context.Context, m talk.Secret) (string, error) {
	got, err := s.call(ctx, "own", message{Key: m.Reveal()})
	return got.Number, err
}

type vault struct {
	caller
	token talk.Secret
}

func (v vault) do(ctx context.Context, op string, m message) (message, error) {
	m.Key = v.token.Reveal()
	return v.call(ctx, op, m)
}

func (v vault) Store(ctx context.Context, name string, value talk.Secret) (string, error) {
	got, err := v.do(ctx, "store", message{Name: name, Value: value.Reveal()})
	return got.Number, err
}

func (v vault) Find(ctx context.Context, name string) ([]string, error) {
	got, err := v.do(ctx, "find", message{Name: name})
	return got.Items, err
}

func (v vault) Read(ctx context.Context, item string) (talk.Secret, error) {
	got, err := v.do(ctx, "read", message{Number: item})
	return talk.NewSecret(got.Value), err
}

func (v vault) Archive(ctx context.Context, item string) error {
	_, err := v.do(ctx, "archive", message{Number: item})
	return err
}

func (v vault) Remove(ctx context.Context, item string) error {
	_, err := v.do(ctx, "remove", message{Number: item})
	return err
}

// The made-up service and vault themselves, in the test.

type fault string

const (
	fine      fault = ""
	refuses   fault = "refuses"      // 403, and nothing was done
	many      fault = "too many"     // 429, and nothing was done
	broken    fault = "broken"       // 500, and nothing was done
	lost      fault = "lost answer"  // it was done, and the connection breaks
	panics    fault = "panic"        // it was done, and the code in the keeper fails
	dies      fault = "deep panic"   // the same, where nothing can catch it
	killFirst fault = "crash before" // the keeper is gone before it was done
	killAfter fault = "crash after"  // and after
	empty     fault = "empty answer" // it was done, and the answer has nothing in it
	other     fault = "other value"  // another value comes back
	theirs    fault = "their number" // a key is made, and the answer has the number of another one
	rolls     fault = "rolls"        // no key is made: the old one gets another value
	replaces  fault = "replaces"     // a key is made, and the old one ends
)

type held struct {
	talk.Key
	value string
	dead  bool
}

type item struct {
	number, name, value string
	archived            bool
}

type world struct {
	t    *testing.T
	site string
	root string

	mu        sync.Mutex
	keys      []held
	items     []item
	makes     int  // keys that were made
	delivered bool // the new key got to the keeper
	late      bool // a new key is not in the list yet
	stuck     bool // the list still has the keys that were revoked
	revoked   []string
	ops       []string
	shown     []talk.Key                   // the last list that came to the keeper after something was changed
	fault     func(i int, op string) fault // i counts the requests of one keeper
	kill      func()
}

func newWorld(t *testing.T) *world {
	w := &world{t: t}
	w.keys = []held{
		{Key: talk.Key{Number: "k1", Name: "shop", Made: "2026-01-02", Used: "2026-12-01"}, value: oldKey},
		{Key: talk.Key{Number: "k2", Name: "copy of " + managerKey, Made: "2026-01-03"}, value: "x2-made-up"},
		{Key: talk.Key{Number: "k3", Name: "twin"}, value: "x3-made-up"},
		{Key: talk.Key{Number: "k4", Name: "twin"}, value: "x4-made-up"},
	}
	w.items = []item{{number: "manager", name: "the manager key", value: managerKey}, {number: "old", name: "shop", value: oldKey}}
	s := httptest.NewUnstartedServer(w)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	w.site, w.root = s.URL, base64.StdEncoding.EncodeToString(s.Certificate().Raw)
	return w
}

func (w *world) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var m message
	json.NewDecoder(r.Body).Decode(&m)
	op := strings.TrimPrefix(r.URL.Path, "/")
	f := fine
	if w.fault != nil {
		f = w.fault(len(w.ops), op)
	}
	w.ops = append(w.ops, op)
	fail := func(status int) {
		out.WriteHeader(status)
		fmt.Fprintf(out, "it failed for %s", strings.Join(allSecrets, " and "))
	}
	switch f {
	case refuses:
		fail(403)
		return
	case many:
		fail(429)
		return
	case broken:
		fail(500)
		return
	case killFirst:
		w.kill()
		return
	}
	if f == other && op == "store" {
		m.Value = "cut o" // the vault keeps something else
	}
	if op == "make" || op == "revoke" {
		w.shown = nil
	}
	if f == rolls {
		w.keys[0].value = newKey
		json.NewEncoder(out).Encode(message{Number: w.keys[0].Number, Value: newKey})
		return
	}
	status, answer := w.do(op, m)
	switch f {
	case replaces:
		w.keys[0].dead = true
	case lost:
		c, _, err := out.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
		return
	case killAfter:
		w.kill()
		return
	case panics:
		fail(599)
		return
	case dies:
		fail(598)
		return
	case empty:
		answer = message{}
	case other:
		answer.Value = "another"
	case theirs:
		answer.Number = "k2"
	}
	if status != 200 {
		fail(status)
		return
	}
	if op == "make" && answer.Value != "" {
		w.delivered = true
	}
	if op == "list" {
		w.shown = answer.Keys
	}
	json.NewEncoder(out).Encode(answer)
}

func (w *world) do(op string, m message) (int, message) {
	wants := vaultToken
	if slices.Contains([]string{"list", "make", "revoke", "own"}, op) {
		wants = managerKey
	}
	if op != "try" && m.Key != wants {
		return 403, message{}
	}
	at := slices.IndexFunc(w.items, func(i item) bool { return i.number == m.Number })
	var got message
	switch op {
	case "list":
		for _, k := range w.keys {
			if (!k.dead || w.stuck) && !(w.late && k.value == newKey) {
				got.Keys = append(got.Keys, k.Key)
			}
		}
	case "own":
		for _, k := range w.keys {
			if k.value == m.Key {
				got.Number = k.Number
			}
		}
	case "make":
		w.makes++
		got = message{Number: fmt.Sprintf("n%d", w.makes), Value: newKey}
		w.keys = append(w.keys, held{Key: talk.Key{Number: got.Number, Name: m.Name, Made: "2026-12-28"}, value: got.Value})
	case "try":
		if !slices.ContainsFunc(w.keys, func(k held) bool { return k.value == m.Key && !k.dead }) {
			return 403, got
		}
	case "revoke":
		w.revoked = append(w.revoked, m.Number)
		for i := range w.keys {
			if w.keys[i].Number == m.Number {
				w.keys[i].dead = true
			}
		}
	case "store":
		got.Number = fmt.Sprintf("i%d", len(w.items))
		w.items = append(w.items, item{number: got.Number, name: m.Name, value: m.Value})
	case "find":
		for _, i := range w.items {
			if i.name == m.Name && !i.archived {
				got.Items = append(got.Items, i.number)
			}
		}
	case "read":
		if at < 0 {
			return 404, got
		}
		got.Value = w.items[at].value
	case "archive", "remove":
		if at < 0 {
			return 404, got
		}
		if op == "archive" {
			w.items[at].archived = true
		} else {
			w.items = slices.Delete(w.items, at, at+1)
		}
	default:
		return 404, got
	}
	return 200, got
}

// works says whether a key works, and saved whether the vault has it.
func (w *world) works(value string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.keys, func(k held) bool { return k.value == value && !k.dead })
}

func (w *world) saved() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.items, func(i item) bool { return i.value == newKey && !i.archived })
}

func (w *world) heal() { w.set(nil) }

func (w *world) set(f func(int, string) fault) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fault = f
}

// beside runs one case beside the others, in this one test program.
func beside(t *testing.T, what string, do func(*testing.T)) {
	t.Run(what, func(t *testing.T) { t.Parallel(); do(t) })
}

// A run is one keeper, from its start to its end.
type run struct {
	w      *world
	cmd    *exec.Cmd
	out    io.Closer
	in     io.WriteCloser
	says   []talk.Say
	raw    bytes.Buffer
	note   *talk.Note
	end    *talk.Say
	killed bool
	gone   bool // the app
	code   int
}

func (r *run) send(o talk.Order) {
	b, _ := json.Marshal(o)
	r.in.Write(append(b, '\n'))
}

// obey is an app that does what is usual: it writes down, picks the old key, tries again
// after a hold, and has no answer to a question.
func obey(r *run, s talk.Say) {
	switch {
	case s.Say == talk.About:
		r.send(talk.Order{Do: talk.Go, To: s.N})
	case s.Say == talk.Keys:
		r.send(talk.Order{Do: talk.Pick, To: s.N, Number: "k1"})
	case s.Say == talk.Ask && s.Holds:
		r.w.heal()
		r.send(talk.Order{Do: talk.Again, To: s.N})
	case s.Say == talk.Ask:
		r.send(talk.Order{Do: talk.Stop})
	case s.Say == talk.Refused && len(r.says) == 1: // the task itself, so there is nothing to wait for
		r.send(talk.Order{Do: talk.Stop})
	}
}

func (w *world) start(env ...string) (*run, *bufio.Reader, *bytes.Buffer) {
	w.t.Helper()
	dir := w.t.TempDir()
	r := &run{w: w, cmd: exec.Command(thisProgram())}
	r.cmd.Dir = dir
	r.cmd.Env = append([]string{"KEEPER_SITE=" + w.site, "KEEPER_ROOT=" + w.root, "TMP=" + dir, "TEMP=" + dir, "TMPDIR=" + dir, "HOME=" + dir}, env...)
	stderr := &bytes.Buffer{}
	r.cmd.Stderr = stderr
	r.in, _ = r.cmd.StdinPipe()
	out, _ := r.cmd.StdoutPipe()
	r.out = out
	if err := r.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.ops, w.shown, w.kill = nil, nil, func() { r.killed = true; r.cmd.Process.Kill() }
	w.mu.Unlock()
	w.t.Cleanup(func() { r.cmd.Process.Kill() })
	return r, bufio.NewReader(out), stderr
}

// keep runs one keeper, and looks at all that it left behind.
func (w *world) keep(task talk.Task, app func(*run, talk.Say), env ...string) *run {
	w.t.Helper()
	r, out, stderr := w.start(env...)
	late := time.AfterFunc(40*time.Second, func() { r.cmd.Process.Kill() })
	defer late.Stop()
	r.send(talk.Order{Do: talk.Start, Task: &task})
	lines := bufio.NewScanner(io.TeeReader(out, &r.raw))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var s talk.Say
		if err := json.Unmarshal(lines.Bytes(), &s); err != nil {
			w.t.Fatalf("it said %q", lines.Text())
		}
		r.says = append(r.says, s)
		if s.Note != nil {
			r.note = s.Note
		}
		if s.Say == talk.End {
			r.end = &s
		}
		app(r, s)
	}
	r.cmd.Wait()
	r.code = r.cmd.ProcessState.ExitCode()
	w.mu.Lock()
	defer w.mu.Unlock()
	if stderr.Len() > 0 {
		w.t.Errorf("it wrote an error: %q", stderr)
	}
	for _, s := range allSecrets {
		if strings.Contains(r.raw.String(), s) {
			w.t.Errorf("a key is in what it said: %s", r.raw.String())
		}
	}
	if files, _ := os.ReadDir(r.cmd.Dir); len(files) > 0 {
		w.t.Errorf("it left files: %v", files)
	}
	// Before step 3 nothing was asked of the service that can change a key. After that it has to
	// have looked.
	if before, _ := laid.StoppedAt(2); task.Card == "made-up" && r.end != nil && r.end.End != before && r.end.Note.Step >= 3 && strings.Contains(r.end.End.String(), "old key: still works") {
		if !slices.ContainsFunc(w.shown, func(k talk.Key) bool { return k.Number == r.end.Note.Old.Number && !k.Off }) {
			w.t.Errorf("it says that the old key still works, and did not look: %v\n%s", w.ops, r.raw.String())
		}
	}
	return r
}

func change() talk.Task {
	return talk.Task{Do: talk.Change, Vault: talk.Vault{Kind: "made-up", Token: talk.NewSecret(vaultToken)},
		Card: "made-up", Manager: talk.Source{Item: "manager"}}
}

func mend(note *talk.Note) talk.Task {
	t := change()
	t.Do, t.Note = talk.Mend, note
	return t
}

func revoke(note *talk.Note) talk.Task {
	t := change()
	t.Do, t.Note, t.Yes = talk.Revoke, note, &talk.Key{Number: "k1", Name: "shop", Made: "2026-01-02"}
	return t
}

// sound is what always has to be true after a change, however it went.
func (w *world) sound(what string, r *run) {
	w.t.Helper()
	bad := func(f string, a ...any) {
		w.t.Helper()
		w.t.Errorf("%s: %s\nrequests: %v\nit said: %s", what, fmt.Sprintf(f, a...), w.ops, r.raw.String())
	}
	if !w.works(oldKey) || slices.Contains(w.revoked, "k1") {
		bad("the old key was revoked")
	}
	if w.makes > 1 {
		bad("%d keys were made", w.makes)
	}
	if r.killed {
		return
	}
	if w.delivered && w.works(newKey) && !w.saved() {
		bad("it ended with the only copy of the new key")
	}
	if r.gone && r.end == nil {
		return
	}
	if r.end == nil {
		bad("it ended without saying so, with code %d", r.code)
		return
	}
	works, saved, copies := w.works(newKey), w.saved(), 0
	for _, i := range w.items {
		if i.value == newKey {
			copies++
		}
	}
	switch ready := strings.HasPrefix(r.end.End.String(), "new key ready: yes"); {
	case ready && !(works && saved):
		bad("it says that the new key is ready: works %v, in the vault %v", works, saved)
	case ready && copies != 1:
		bad("the new key is in the vault %d times, with the archive", copies)
	case !ready && !r.end.Left && (works || saved):
		bad("it says that nothing is left: works %v, in the vault %v", works, saved)
	case !r.end.Left && slices.ContainsFunc(w.items, func(i item) bool { return strings.HasSuffix(i.name, "-try") }):
		bad("the made-up value is still in the vault")
	}
}

// settle does what the app does after a crash or with something left, until all is clear.
func (w *world) settle(what string, r *run) {
	w.t.Helper()
	w.heal()
	if !r.killed && !r.gone && (r.end == nil || !r.end.Left) {
		return
	}
	if r.note == nil {
		if w.makes > 0 || len(w.items) > 2 {
			w.t.Errorf("%s: something was made before it was written down", what)
		}
		return
	}
	m := w.keep(mend(r.note), obey)
	w.sound(what+", and then mended", m)
	if m.end != nil && m.end.Left {
		// It did not see the new key. Long after step 3 that is enough.
		m = w.keep(mend(m.note), obey, "KEEPER_LATER=1")
		w.sound(what+", and then mended later", m)
	}
	if m.end != nil && m.end.Left {
		w.t.Errorf("%s: after mending something is left: %s", what, m.raw.String())
	}
}

func TestAChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.keep(change(), obey)
	w.sound("a change", r)
	if r.end == nil || r.end.End != laid.StillWorks || r.end.Why != "" || r.end.Left || r.code != 0 {
		t.Fatalf("it ended with %+v", r.end)
	}
	var steps, about []int
	for _, s := range r.says {
		if s.Say == talk.About {
			about = append(about, s.Step)
		}
		if s.Step > 0 && !slices.Contains(steps, s.Step) {
			steps = append(steps, s.Step)
		}
		if s.Say == talk.Keys && (len(s.Keys) != 4 || s.Keys[0].Name != "shop" || s.Keys[1].Name != "") {
			t.Errorf("it shows %+v: all keys, and no name with a key in it", s.Keys)
		}
	}
	if !slices.Equal(steps, []int{1, 2, 3, 4, 5, 6, 7}) || !slices.Equal(about, []int{1, 3, 4, 7}) {
		t.Errorf("the steps were %v, and before %v it asked to write down", steps, about)
	}
	if n := r.end.Note; n.New != "n1" || n.Old.Number != "k1" {
		t.Errorf("the note is %+v", n)
	}

	w.ops = nil
	r = w.keep(revoke(r.note), obey)
	if r.end == nil || r.end.End != laid.Revoked || r.end.Why != "" || w.works(oldKey) || !w.works(newKey) || !w.saved() {
		t.Fatalf("revoking ended with %+v", r.end)
	}
	if !slices.Equal(w.revoked, []string{"k1"}) {
		t.Errorf("it revoked %v", w.revoked)
	}
}

// Every request of a change goes wrong once, in every way.
func TestEachRequestFailsOnce(t *testing.T) {
	t.Parallel()
	first := newWorld(t)
	first.keep(change(), obey)
	ops := slices.Clone(first.ops)
	if len(ops) < 10 {
		t.Fatalf("only %v", ops)
	}
	for _, f := range []fault{refuses, many, broken, lost, panics, killFirst, killAfter, empty, other} {
		t.Run(string(f), func(t *testing.T) {
			for i, op := range ops {
				what := fmt.Sprintf("%s at request %d, %s", f, i+1, op)
				beside(t, what, func(t *testing.T) {
					w := newWorld(t)
					w.fault = func(n int, _ string) fault {
						if n == i {
							return f
						}
						return fine
					}
					r := w.keep(change(), obey)
					w.sound(what, r)
					w.settle(what, r)
				})
			}
		})
	}
}

// One kind of request goes wrong from some moment on, and does not get better before the
// keeper holds or ends.
// The code of a card or a vault never comes back from a request, and does not look at the
// time. The keeper gives up waiting, and does not know what was done.
func TestCodeThatNeverComesBack(t *testing.T) {
	for _, at := range []string{"find:1", "store:1", "read:1", "remove:1", "read:2", "list:1", "own:1", "make:1", "find:2", "store:2", "read:3", "try:1"} {
		beside(t, at, func(t *testing.T) {
			w := newWorld(t)
			r := w.keep(change(), obey, "KEEPER_DEAF="+at)
			w.sound(at, r)
			held := slices.ContainsFunc(r.says, func(s talk.Say) bool { return s.Holds && s.Why == talk.VaultAway })
			switch at {
			case "find:2", "store:2", "read:3": // it has the only copy
				if !held || r.end == nil || r.end.End != laid.StillWorks {
					t.Errorf("held %v, and it ended with %+v", held, r.end)
				}
			case "make:1":
				if want, _ := laid.StoppedAt(3); r.end == nil || r.end.End != want || w.makes != 1 {
					t.Errorf("%d keys, and it ended with %+v", w.makes, r.end)
				}
			case "try:1": // the second try is right
				if r.end == nil || r.end.End != laid.StillWorks {
					t.Errorf("it ended with %+v", r.end)
				}
			default:
				if last := r.says[len(r.says)-2]; w.makes > 0 || r.end == nil || r.end.Why != talk.ServiceAway && last.Why != talk.VaultAway {
					t.Errorf("%d keys, and it ended with %+v after %+v", w.makes, r.end, last)
				}
			}
			w.settle(at, r)
		})
	}
}

func TestARequestKeepsFailing(t *testing.T) {
	t.Parallel()
	for _, f := range []fault{refuses, many, broken, lost, panics, empty} {
		t.Run(string(f), func(t *testing.T) {
			for _, op := range []string{"find", "store", "read", "archive", "remove", "list", "own", "make", "try", "revoke"} {
				for _, step := range []int{1, 3} {
					what := fmt.Sprintf("%s at each %s, from step %d on", f, op, step)
					beside(t, what, func(t *testing.T) {
						w := newWorld(t)
						after := false
						w.fault = func(_ int, now string) fault {
							after = after || step == 1 || now == "make"
							if after && now == op {
								return f
							}
							return fine
						}
						r := w.keep(change(), obey)
						w.sound(what, r)
						w.settle(what, r)
					})
				}
			}
		})
	}
}

// The answer to making a key is lost, and the key is not in the list yet. Whatever the app
// says, no second one is made, and the late one is taken back later.
func TestALateKeyIsNotMadeTwice(t *testing.T) {
	t.Parallel()
	for _, f := range []fault{lost, broken, panics, empty} {
		beside(t, string(f), func(t *testing.T) {
			w := newWorld(t)
			w.late = true
			w.fault = func(_ int, op string) fault {
				if op == "make" {
					return f
				}
				return fine
			}
			r := w.keep(change(), func(r *run, s talk.Say) {
				if s.Say == talk.Ask {
					r.send(talk.Order{Do: talk.Again, To: s.N})
					return
				}
				obey(r, s)
			})
			if n := strings.Count(strings.Join(w.ops, " "), "make"); n != 1 || r.end == nil || !r.end.Left {
				t.Errorf("it asked for a key %d times, and ended with %+v", n, r.end)
			}
			w.sound("late", r)
			w.heal()
			w.stillLate("late", r)
			w.late = false
			w.settle("late", r)
			if w.works(newKey) {
				t.Error("the late key still works")
			}
		})
	}
}

// stillLate mends while the list does not have the new key yet: that says nothing.
func (w *world) stillLate(what string, r *run) {
	w.t.Helper()
	m := w.keep(mend(r.note), obey)
	w.sound(what+", mended too early", m)
	if m.end == nil || !m.end.Left {
		w.t.Errorf("%s: a list that is behind counts as proof: %+v", what, m.end)
	}
}

func TestAListThatIsBehind(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{false, true} {
		beside(t, fmt.Sprintf("the new key fails, app gone %v", gone), func(t *testing.T) {
			w := newWorld(t)
			w.late = true
			w.fault = func(_ int, op string) fault {
				if op == "try" {
					return refuses
				}
				return fine
			}
			r := w.keep(change(), func(r *run, s talk.Say) {
				if r.gone = r.gone || gone && s.Say == talk.Ask; r.gone {
					r.in.Close()
					return
				}
				obey(r, s)
			})
			w.sound("behind", r)
			if w.works(newKey) || slices.ContainsFunc(w.revoked, func(n string) bool { return n != "n1" }) {
				t.Errorf("the new key works %v, and revoked were %v", w.works(newKey), w.revoked)
			}
			if !gone && (r.end == nil || !r.end.Left) {
				t.Errorf("nobody saw that it is gone: %+v", r.end)
			}
			w.heal()
			w.stillLate("behind", r)
			w.settle("behind", r)
			if w.saved() {
				t.Error("the item is still there")
			}
		})
	}
	for _, f := range []fault{killAfter, lost} {
		beside(t, "step 3, "+string(f), func(t *testing.T) {
			w := newWorld(t)
			w.late = true
			w.fault = func(_ int, op string) fault {
				if op == "make" {
					return f
				}
				return fine
			}
			r := w.keep(change(), obey)
			w.sound("behind", r)
			w.heal()
			w.stillLate("behind", r)
			w.late = false
			m := w.keep(mend(r.note), obey)
			w.sound("behind", m)
			if m.end == nil || m.end.Left || m.end.Why != talk.KeyLost || w.works(newKey) {
				t.Errorf("once it is in the list it goes: %+v", m.end)
			}
		})
	}
}

// A service that answers with the number of a key that was there before does not get that
// one revoked.
func TestANumberOfAnotherKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.fault = func(_ int, op string) fault {
		switch op {
		case "make":
			return theirs
		case "try":
			return refuses
		}
		return fine
	}
	r := w.keep(change(), obey)
	w.sound("their number", r)
	if slices.Contains(w.revoked, "k2") || w.works(newKey) {
		t.Errorf("revoked were %v: %+v", w.revoked, r.end)
	}
}

// The person stops it, or the app is gone, at everything that it says.
func TestAStopAtEachMoment(t *testing.T) {
	t.Parallel()
	first := newWorld(t)
	says := len(first.keep(change(), obey).says)
	for _, gone := range []bool{false, true} {
		for i := range says - 1 {
			what := fmt.Sprintf("app gone %v, at %d", gone, i+1)
			beside(t, what, func(t *testing.T) {
				w := newWorld(t)
				n := 0
				r := w.keep(change(), func(r *run, s talk.Say) {
					if n++; n == i+1 {
						if gone {
							r.gone = true
							r.in.Close()
							return
						}
						r.send(talk.Order{Do: talk.Stop})
					}
					obey(r, s)
				})
				w.sound(what, r)
				if w.makes == 0 && r.end != nil && r.end.End == laid.StillWorks {
					t.Errorf("%s: it says that there is a new key", what)
				}
				w.settle(what, r)
			})
		}
	}
}

func TestNothingIsMadeBeforeItIsWrittenDown(t *testing.T) {
	t.Parallel()
	for _, step := range []int{1, 3} {
		w := newWorld(t)
		r := w.keep(change(), func(r *run, s talk.Say) {
			if s.Say != talk.About || s.Step != step {
				obey(r, s)
			}
		}, "KEEPER_HURRY=1")
		w.sound("without go", r)
		if want, _ := laid.StoppedAt(step); r.end == nil || r.end.End != want || r.end.Why != talk.NoAnswer {
			t.Errorf("step %d: %+v", step, r.end)
		}
		if w.makes > 0 || step == 1 && slices.Contains(w.ops, "store") {
			t.Errorf("step %d: it did %v", step, w.ops)
		}
	}
}

// With the only copy of a new key it waits: not for a stop, not for a time, and not for an
// app that is still there.
func TestItHoldsTheOnlyCopy(t *testing.T) {
	t.Parallel()
	storeFails := func(f fault) func(int, string) fault {
		made := false
		return func(_ int, op string) fault {
			made = made || op == "make"
			if made && (op == "store" || op == "find") {
				return f
			}
			return fine
		}
	}
	t.Run("a person throws it away", func(t *testing.T) {
		w := newWorld(t)
		w.fault = storeFails(refuses)
		holds := 0
		r := w.keep(change(), func(r *run, s talk.Say) {
			if !s.Holds {
				obey(r, s)
				return
			}
			if holds++; holds < 4 {
				r.send(talk.Order{Do: talk.Stop})
				r.send(talk.Order{Do: talk.Drop, To: s.N - 1}) // an answer to something else
				r.send(talk.Order{Do: talk.Again, To: s.N})
				return
			}
			w.heal()
			r.send(talk.Order{Do: talk.Drop, To: s.N})
		}, "KEEPER_HURRY=1")
		w.sound("dropped", r)
		if want, _ := laid.StoppedAt(4); r.end == nil || r.end.End != want || r.end.Why != talk.Dropped || holds != 4 {
			t.Errorf("%d times, and then %+v", holds, r.end)
		}
		asks := 0
		for _, s := range r.says {
			if s.Ask != 0 {
				asks++
			}
		}
		if asks != 2 {
			t.Errorf("it asked %d of the eight questions", asks)
		}
	})
	t.Run("time and a stop change nothing", func(t *testing.T) {
		w := newWorld(t)
		w.fault = storeFails(broken)
		var since time.Time
		r := w.keep(change(), func(r *run, s talk.Say) {
			if !s.Holds {
				obey(r, s)
				return
			}
			since = time.Now()
			r.send(talk.Order{Do: talk.Stop})
			time.AfterFunc(time.Second, func() { obey(r, s) })
		}, "KEEPER_HURRY=1")
		w.sound("waited", r)
		if r.end == nil || r.end.End != laid.StillWorks || time.Since(since) < time.Second {
			t.Errorf("%+v after %v", r.end, time.Since(since))
		}
	})
	t.Run("the app is gone", func(t *testing.T) {
		w := newWorld(t)
		w.fault = storeFails(lost)
		r, out, _ := w.start()
		task := change()
		r.send(talk.Order{Do: talk.Start, Task: &task})
		for {
			line, err := out.ReadBytes('\n')
			var s talk.Say
			if err != nil || json.Unmarshal(line, &s) != nil {
				t.Fatalf("%q, %v", line, err)
			}
			if s.Holds {
				break
			}
			obey(r, s)
		}
		// Both ways are gone, as after a crash of the app.
		r.in.Close()
		r.out.Close()
		done := make(chan error, 1)
		go func() { done <- r.cmd.Wait() }()
		select {
		case <-done:
			t.Fatal("it ended with the only copy of the new key")
		case <-time.After(time.Second):
		}
		if !w.works(newKey) || !w.works(oldKey) {
			t.Error("a key was revoked")
		}
		w.heal()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("it did not end after the vault came back")
		}
		if !w.works(newKey) || !w.works(oldKey) || !w.saved() || w.makes != 1 {
			t.Errorf("after the vault came back: %+v", w)
		}
	})
}

func TestQuestions(t *testing.T) {
	t.Parallel()
	ends := func(t *testing.T, r *run, step int, why talk.Reason) {
		t.Helper()
		if want, _ := laid.StoppedAt(step); r.end == nil || r.end.End != want || r.end.Why != why {
			t.Errorf("it ended with %+v\n%s", r.end, r.raw.String())
		}
	}
	// asked gives the questions, and answers each with one order.
	asked := func(answer talk.Order) (*[]laid.Ask, func(*run, talk.Say)) {
		var asks []laid.Ask
		return &asks, func(r *run, s talk.Say) {
			if s.Say != talk.Ask {
				obey(r, s)
				return
			}
			asks = append(asks, s.Ask)
			o := answer
			if o.To = s.N; o.Do == talk.Stop {
				o.To = 0
			}
			r.send(o)
		}
	}
	fails := func(op string, f fault) func(int, string) fault {
		return func(_ int, now string) fault {
			if now == op {
				return f
			}
			return fine
		}
	}
	t.Run("which key", func(t *testing.T) {
		w, task := newWorld(t), change()
		task.Which = "twin"
		asks, app := asked(talk.Order{Do: talk.Pick, Number: "k4"})
		r := w.keep(task, app)
		w.sound("twin", r)
		if !slices.Equal(*asks, []laid.Ask{laid.WhichKey}) || r.note.Old.Number != "k4" || r.end.End != laid.StillWorks {
			t.Errorf("%v, %+v", *asks, r.note)
		}
	})
	t.Run("a key that is not in the list", func(t *testing.T) {
		w, task := newWorld(t), change()
		task.Which = "twin"
		_, app := asked(talk.Order{Do: talk.Pick, Number: "k9"})
		r := w.keep(task, app, "KEEPER_HURRY=1")
		w.sound("k9", r)
		ends(t, r, 2, talk.NoAnswer)
	})
	t.Run("no key fits, at most twice", func(t *testing.T) {
		w, task := newWorld(t), change()
		task.Which = "nothing"
		asks, app := asked(talk.Order{Do: talk.Again})
		r := w.keep(task, app)
		w.sound("nothing", r)
		ends(t, r, 2, talk.NoKeyFits)
		if !slices.Equal(*asks, []laid.Ask{laid.NoKeyFits, laid.NoKeyFits}) {
			t.Errorf("it asked %v", *asks)
		}
	})
	for _, c := range []struct {
		op   string
		f    fault
		ask  laid.Ask
		step int
		why  talk.Reason
	}{
		{"store", refuses, laid.VaultRefuses, 1, talk.VaultRefuses},
		{"store", lost, laid.NoVault, 1, talk.VaultAway},
		{"list", refuses, laid.ServiceRefuses, 2, talk.ServiceRefuses},
		{"list", broken, laid.OtherStep, 2, talk.OtherStep},
		{"make", many, laid.TooManyKeys, 3, talk.TooManyKeys},
		{"make", refuses, laid.ServiceRefuses, 3, talk.ServiceRefuses},
		{"try", refuses, laid.NewKeyFails, 6, talk.NewKeyFails},
	} {
		t.Run(c.op+" "+string(c.f), func(t *testing.T) {
			w := newWorld(t)
			w.fault = fails(c.op, c.f)
			asks, app := asked(talk.Order{Do: talk.Again})
			r := w.keep(change(), app)
			w.sound("asked", r)
			ends(t, r, c.step, c.why)
			if !slices.Equal(*asks, []laid.Ask{c.ask, c.ask}) {
				t.Errorf("it asked %v", *asks)
			}
			if c.op == "try" && (strings.Count(strings.Join(w.ops, " "), "try") != 9 || !slices.Equal(w.revoked, []string{"n1"})) {
				t.Errorf("three tries each time, and then only the new key goes: %v, %v", w.ops, w.revoked)
			}
		})
	}
	t.Run("another key went", func(t *testing.T) {
		w := newWorld(t)
		w.fault = fails("make", many)
		r := w.keep(change(), func(r *run, s talk.Say) {
			if s.Say == talk.Ask {
				w.heal()
				r.send(talk.Order{Do: talk.Again, To: s.N})
				return
			}
			obey(r, s)
		})
		w.sound("another key went", r)
		if r.end.End != laid.StillWorks {
			t.Errorf("%+v", r.end)
		}
	})
	t.Run("the service has no question for being away", func(t *testing.T) {
		w := newWorld(t)
		w.fault = fails("list", lost)
		asks, app := asked(talk.Order{Do: talk.Again})
		r := w.keep(change(), app)
		w.sound("away", r)
		ends(t, r, 2, talk.ServiceAway)
		if len(*asks) > 0 {
			t.Errorf("it asked %v", *asks)
		}
	})
}

// Revoking goes wrong at every request. The old key only goes after a yes and a Go, and
// what it says of that key is true.
func TestEachRequestOfRevokingFails(t *testing.T) {
	t.Parallel()
	first := newWorld(t)
	note := first.keep(change(), obey).note
	first.ops = nil
	first.keep(revoke(note), obey)
	ops := slices.Clone(first.ops)
	for _, f := range []fault{refuses, broken, lost, panics, killFirst, killAfter, empty} {
		t.Run(string(f), func(t *testing.T) {
			for i, op := range ops {
				for _, once := range []bool{true, false} {
					if !once && (f == killFirst || f == killAfter) {
						continue
					}
					what := fmt.Sprintf("%s at request %d, %s, once %v", f, i+1, op, once)
					beside(t, what, func(t *testing.T) {
						w := newWorld(t)
						note := w.keep(change(), obey).note
						w.fault = func(n int, _ string) fault {
							if n == i || n > i && !once {
								return f
							}
							return fine
						}
						r := w.keep(revoke(note), obey)
						if !w.works(newKey) || !w.saved() || len(w.revoked) > 0 && w.revoked[0] != "k1" {
							t.Errorf("%s: the new key is gone, or revoked were %v", what, w.revoked)
						}
						if !r.killed {
							switch end := r.end.End.String(); {
							case strings.Contains(end, "old key: revoked") && w.works(oldKey):
								t.Errorf("%s: it says that the old key is gone", what)
							case strings.Contains(end, "old key: still works") && !w.works(oldKey):
								t.Errorf("%s: it says that the old key still works", what)
							}
						}
						w.heal()
						r = w.keep(revoke(note), obey)
						if r.end == nil || r.end.End != laid.Revoked || w.works(oldKey) || !w.works(newKey) || !w.saved() {
							t.Errorf("%s, and then again: %+v", what, r.end)
						}
					})
				}
			}
		})
	}
}

func TestNoRevokingWithoutAPerson(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	note := w.keep(change(), obey).note
	still := func(what string, r *run, end laid.End, why talk.Reason) {
		t.Helper()
		if !w.works(oldKey) || len(w.revoked) > 0 {
			t.Fatalf("%s: revoked %v", what, w.revoked)
		}
		if r.end == nil || r.end.End != end || r.end.Why != why {
			t.Errorf("%s: %+v", what, r.end)
		}
	}
	stopped, _ := laid.StoppedAt(8)

	r := w.keep(revoke(note), func(r *run, s talk.Say) {
		if s.Say == talk.About {
			r.send(talk.Order{Do: talk.Stop})
			r.send(talk.Order{Do: talk.Go, To: s.N})
		}
	})
	still("a stop just before", r, stopped, talk.Stopped)
	r = w.keep(revoke(note), func(r *run, s talk.Say) {
		if s.Say == talk.About {
			r.in.Close()
		}
	})
	if len(w.revoked) > 0 || r.end != nil {
		t.Fatalf("the app is gone just before: revoked %v, %+v", w.revoked, r.end)
	}
	r = w.keep(revoke(note), func(*run, talk.Say) {}, "KEEPER_HURRY=1")
	still("no answer", r, stopped, talk.NoAnswer)

	for what, yes := range map[string]talk.Key{
		"another name": {Number: "k1", Name: "shop 2", Made: "2026-01-02"},
		"another date": {Number: "k1", Name: "shop", Made: "2026-01-09"},
	} {
		task := revoke(note)
		task.Yes = &yes
		still(what, w.keep(task, obey), stopped, talk.OldKeyDiffers)
	}

	w.mu.Lock()
	for i := range w.keys {
		w.keys[i].dead = w.keys[i].Number == "n1"
	}
	w.mu.Unlock()
	fails, _ := laid.StoppedAt(6) // the step in which a new key is tried
	still("the new key is gone", w.keep(revoke(note), obey), fails, talk.NewKeyFails)
	w.mu.Lock()
	w.items = w.items[:2]
	w.mu.Unlock()
	missing, _ := laid.StoppedAt(5) // the step in which it is read back
	still("not in the vault", w.keep(revoke(note), obey), missing, talk.NotInVault)
}

// The old key is gone, and only then the new one does not work. That is not "revoked",
// because that end also says that the new key is ready.
func TestTheNewKeyFailsAfterRevoking(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	note := w.keep(change(), obey).note
	gone := false
	w.fault = func(_ int, op string) fault {
		if gone = gone || op == "revoke"; gone && op == "try" {
			return refuses
		}
		return fine
	}
	r := w.keep(revoke(note), obey)
	if r.end == nil || r.end.End != laid.NotReady || r.end.Why != talk.NewKeyFails || !slices.Equal(w.revoked, []string{"k1"}) {
		t.Errorf("%+v, revoked %v", r.end, w.revoked)
	}
}

// A person made the key, and pastes it. The keeper revokes nothing there.
func TestAKeyMadeByHand(t *testing.T) {
	t.Parallel()
	pasted := func(w *world) talk.Task {
		w.keys = append(w.keys, held{Key: talk.Key{Number: "p1", Name: "pasted"}, value: newKey})
		task := change()
		task.Card, task.Manager, task.Made = "by-hand", talk.Source{}, talk.NewSecret(newKey)
		return task
	}
	gone := func(note *talk.Note, old talk.Source) talk.Task {
		task := change()
		task.Do, task.Card, task.Manager, task.Note, task.Old = talk.Revoke, "by-hand", talk.Source{}, note, old
		return task
	}
	w := newWorld(t)
	r := w.keep(pasted(w), obey)
	w.sound("pasted", r)
	if r.end.End != laid.NotChecked || r.end.Why != "" || slices.Contains(w.ops, "list") || slices.Contains(w.ops, "make") {
		t.Fatalf("%+v after %v", r.end, w.ops)
	}
	note := r.note
	typed := talk.Source{Typed: talk.NewSecret(oldKey)}
	stopped, _ := laid.StoppedAt(8)
	if r = w.keep(gone(note, talk.Source{}), obey); r.end.End != laid.NotChecked {
		t.Errorf("without the old key: %+v", r.end)
	}
	// The person hears that the old key still works, does something, and says again.
	waits := 0
	after := func(do func(n int) bool) func(*run, talk.Say) {
		waits = 0
		return func(r *run, s talk.Say) {
			if s.Say != talk.Ask {
				obey(r, s)
				return
			}
			if s.Why != talk.OldKeyStays || s.Ask != 0 || s.Holds {
				t.Errorf("it asks %+v", s)
			}
			o := talk.Order{Do: talk.Stop}
			if waits++; do(waits) {
				o = talk.Order{Do: talk.Again, To: s.N}
			}
			r.send(o)
		}
	}
	dies := func(dead bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.keys[0].dead = dead
	}
	if r = w.keep(gone(note, typed), after(func(n int) bool { return n < 4 })); r.end.End != stopped || waits != 4 {
		t.Errorf("the person never revoked it: %+v after %d", r.end, waits)
	}
	for _, old := range []talk.Source{typed, {Item: "old"}} {
		for _, says := range []bool{true, false} { // or stops, after it was revoked
			if r = w.keep(gone(note, old), after(func(int) bool { dies(true); return says })); r.end.End != laid.Revoked || waits != 1 {
				t.Errorf("seen to work, and then gone: %+v after %d", r.end, waits)
			}
			dies(false)
		}
	}
	// The new key given as the old one: nobody is asked to revoke that.
	for _, says := range []bool{true, false} {
		r = w.keep(gone(note, talk.Source{Typed: talk.NewSecret(newKey)}), after(func(int) bool { return says && waits < 3 }))
		if r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyUnknown || waits != 0 {
			t.Errorf("the new key as the old one: %+v after %d", r.end, waits)
		}
	}
	// The person revoked the new key too, or by mistake first.
	pastedDies := func(dead bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.keys[len(w.keys)-1].dead = dead
	}
	r = w.keep(gone(note, typed), after(func(int) bool { dies(true); pastedDies(true); return true }))
	if r.end.End != laid.NotReady || r.end.Why != talk.NewKeyFails || waits != 1 {
		t.Errorf("no key works any more: %+v after %d", r.end, waits)
	}
	dies(false)
	pastedDies(false)
	// After the wait the service refuses every key, for ever or only for the first tries.
	for _, most := range []int{1, 2, 3, 1000} {
		r = w.keep(gone(note, typed), after(func(n int) bool {
			tried := 0
			if n == 1 {
				w.set(func(_ int, op string) fault {
					if tried++; op == "try" && tried <= most {
						return refuses
					}
					return fine
				})
			}
			return n == 1
		}))
		w.heal()
		if most == 1000 {
			if r.end.End != laid.NotReady || r.end.Why != talk.NewKeyFails || waits != 1 {
				t.Errorf("it refuses all: %+v after %d", r.end, waits)
			}
		} else if r.end.End != stopped || r.end.Why != talk.OldKeyStays || waits != 2 {
			t.Errorf("it refuses %d times: %+v after %d", most, r.end, waits)
		}
	}

	// A value that never worked says nothing about the old key.
	wrong := talk.Source{Typed: talk.NewSecret(oldKey[1:])}
	if r = w.keep(gone(note, wrong), obey); r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyUnknown || !w.works(oldKey) {
		t.Errorf("a wrong old key: %+v", r.end)
	}
	dies(true)
	if r = w.keep(gone(note, typed), obey); r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyUnknown {
		t.Errorf("gone before the keeper saw it: %+v", r.end)
	}
	if len(w.revoked) > 0 {
		t.Errorf("it revoked %v", w.revoked)
	}

	// If it does not work, its item goes, and the person has to revoke it there.
	w = newWorld(t)
	task := pasted(w)
	w.keys[len(w.keys)-1].dead = true
	r = w.keep(task, obey)
	if r.end.End != laid.NotReady || r.end.Why != talk.Stopped || w.saved() || len(w.revoked) > 0 { // nobody can look at the old one
		t.Errorf("one that does not work: %+v", r.end)
	}
	for _, f := range []fault{killFirst, killAfter} {
		for i := range 14 {
			w := newWorld(t)
			task := pasted(w)
			w.fault = func(n int, _ string) fault {
				if n == i {
					return f
				}
				return fine
			}
			r := w.keep(task, obey)
			w.heal()
			if !r.killed || r.note == nil {
				continue
			}
			m := mend(r.note)
			m.Card, m.Manager = "by-hand", talk.Source{}
			if e := w.keep(m, obey).end; e == nil || e.Left || (e.End == laid.NotChecked) != w.saved() || len(w.revoked) > 0 {
				t.Errorf("%s at %d: %+v", f, i+1, e)
			}
		}
	}
}

// failing gives a fault for each request of one kind.
func failing(faults map[string]fault) func(int, string) fault {
	return func(_ int, op string) fault { return faults[op] }
}

// The service gave the old key another value. That one is never thrown away, also not much
// later, and the person hears what happened.
func TestTheOldKeyGotAnotherValue(t *testing.T) {
	t.Parallel()
	saved := func(t *testing.T, w *world, what string) {
		t.Helper()
		if !w.saved() || len(w.revoked) > 0 {
			t.Errorf("%s: the only value that can work is gone, or revoked were %v", what, w.revoked)
		}
	}
	beside(t, "it works", func(t *testing.T) {
		w := newWorld(t)
		w.fault = failing(map[string]fault{"make": rolls})
		r := w.keep(change(), obey)
		if r.end == nil || r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyChanged {
			t.Errorf("%+v", r.end)
		}
		saved(t, w, "it works")
		w.heal()
		r = w.keep(revoke(r.note), obey) // also not after a yes
		if r.end == nil || r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyChanged {
			t.Errorf("after a yes: %+v", r.end)
		}
		saved(t, w, "after a yes")
	})
	beside(t, "it does not work", func(t *testing.T) {
		w := newWorld(t)
		w.fault = failing(map[string]fault{"make": rolls, "try": refuses})
		r := w.keep(change(), obey)
		for _, env := range [][]string{nil, {"KEEPER_LATER=1"}} {
			if r.end == nil || r.end.End != laid.NotReady || r.end.Why != talk.OldKeyChanged || !r.end.Left || r.note == nil || !r.note.Rolled {
				t.Errorf("%v: %+v", env, r.end)
			}
			saved(t, w, "it does not work")
			r = w.keep(mend(r.note), obey, env...)
		}
		saved(t, w, "after mending")
	})
	beside(t, "a person throws it away", func(t *testing.T) {
		w := newWorld(t)
		made := false
		w.fault = func(_ int, op string) fault {
			if op == "make" {
				made = true
				return rolls
			}
			if made && op == "read" {
				return broken
			}
			return fine
		}
		r := w.keep(change(), func(r *run, s talk.Say) {
			if s.Holds {
				w.heal()
				r.send(talk.Order{Do: talk.Drop, To: s.N})
				return
			}
			obey(r, s)
		})
		if r.end == nil || r.end.End != laid.NotReady || r.end.Why != talk.OldKeyChanged || !r.end.Left {
			t.Errorf("%+v", r.end)
		}
		saved(t, w, "dropped")
	})
}

// "Old key: still works" is only said after a look, and "revoked" as well.
func TestALookAtTheOldKey(t *testing.T) {
	t.Parallel()
	ends := func(t *testing.T, r *run, end laid.End, why talk.Reason) {
		t.Helper()
		if r.end == nil || r.end.End != end || r.end.Why != why {
			t.Errorf("it ended with %+v", r.end)
		}
	}
	beside(t, "the service ended it", func(t *testing.T) {
		w := newWorld(t)
		w.fault = failing(map[string]fault{"make": replaces})
		ends(t, w.keep(change(), obey), laid.NotChecked, talk.OldKeyGone)
		if !w.works(newKey) || !w.saved() {
			t.Error("the new key is gone")
		}
	})
	beside(t, "no list after the new key was tried", func(t *testing.T) {
		w := newWorld(t)
		tried := false
		w.fault = func(_ int, op string) fault {
			if tried = tried || op == "try"; tried && op == "list" {
				return broken
			}
			return fine
		}
		r := w.keep(change(), obey)
		ends(t, r, laid.NotChecked, talk.OtherStep)
		w.sound("no list", r)
	})
	beside(t, "mended without the manager key", func(t *testing.T) {
		w := newWorld(t)
		task := mend(w.keep(change(), obey).note)
		task.Manager = talk.Source{}
		ends(t, w.keep(task, obey), laid.NotChecked, talk.NoManager)
	})
	beside(t, "the service ended it, and the new one does not work", func(t *testing.T) {
		w := newWorld(t)
		w.fault = failing(map[string]fault{"make": replaces, "try": refuses})
		r := w.keep(change(), obey)
		ends(t, r, laid.NotReady, talk.OldKeyGone)
		if r.end.Left || w.works(newKey) {
			t.Errorf("the new key still has to go: %+v", r.end)
		}
	})
	beside(t, "no list after the new key failed", func(t *testing.T) {
		w := newWorld(t)
		tried := false
		w.fault = func(_ int, op string) fault {
			tried = tried || op == "try"
			switch {
			case op == "try":
				return refuses
			case tried && op == "list":
				return broken
			}
			return fine
		}
		r := w.keep(change(), obey)
		ends(t, r, laid.NotReady, talk.Stopped) // at the question that comes then
		w.settle("no list", r)
	})
	beside(t, "the vault is away while it mends", func(t *testing.T) {
		w := newWorld(t)
		note := w.keep(change(), obey).note
		w.fault = failing(map[string]fault{"find": lost})
		ends(t, w.keep(mend(note), obey), laid.NotReady, talk.VaultAway)
	})
	for op, why := range map[string]talk.Reason{"read": talk.VaultAway, "list": talk.ServiceAway} {
		beside(t, "step 8, and no answer to "+op, func(t *testing.T) {
			w := newWorld(t)
			note := w.keep(change(), obey).note
			w.fault = failing(map[string]fault{op: lost})
			ends(t, w.keep(revoke(note), obey), laid.NotChecked, why)
		})
	}
	beside(t, "it is switched off", func(t *testing.T) {
		w := newWorld(t)
		w.keys[0].Off = true
		note := w.keep(change(), obey).note
		ends(t, w.keep(mend(note), obey), laid.NotChecked, talk.OldKeyOff)
		w.fault = failing(map[string]fault{"try": refuses})
		ends(t, w.keep(mend(note), obey), laid.NotReady, talk.OldKeyOff)
	})
	stopped, _ := laid.StoppedAt(8)
	for _, x := range []struct {
		what string
		f    fault
		end  laid.End
		why  talk.Reason
	}{
		{"revoked, and the list is behind", fine, laid.NotChecked, talk.OldKeyStays},
		{"no answer to revoking", lost, laid.NotChecked, talk.ServiceAway},
		{"revoking is refused", refuses, stopped, talk.ServiceRefuses},
	} {
		beside(t, x.what, func(t *testing.T) {
			w := newWorld(t)
			note := w.keep(change(), obey).note
			w.stuck, w.fault = true, failing(map[string]fault{"revoke": x.f})
			ends(t, w.keep(revoke(note), obey), x.end, x.why)
		})
	}
}

// The new key was seen once, revoking it gives an error, and after that the list is behind.
// So nobody knows that it is gone.
func TestAnErrorOfRevokingTheNewKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.fault = func(_ int, op string) fault {
		switch op {
		case "try":
			return refuses
		case "revoke":
			w.late = true
			return broken
		}
		return fine
	}
	r := w.keep(change(), obey)
	w.sound("an error of revoking", r)
	if r.end == nil || !r.end.Left || !w.works(newKey) || !w.saved() {
		t.Errorf("%+v", r.end)
	}
	w.late = false
	w.settle("an error of revoking", r)
}

// A person pastes a key with something around it that does not show.
func TestKeysAreTrimmed(t *testing.T) {
	t.Parallel()
	around := func(key string) talk.Secret { return talk.NewSecret(" \u200b\t" + key + " \r\n\ufeff") }
	beside(t, "the manager key", func(t *testing.T) {
		for _, from := range []talk.Source{{Typed: around(managerKey)}, {Item: "manager"}} {
			w, task := newWorld(t), change()
			w.items[0].value = around(managerKey).Reveal()
			task.Manager = from
			if r := w.keep(task, obey); r.end == nil || r.end.End != laid.StillWorks {
				t.Errorf("%+v", r.end)
			}
		}
	})
	beside(t, "the new key, also as the old one", func(t *testing.T) {
		w := newWorld(t)
		w.keys = append(w.keys, held{Key: talk.Key{Number: "p1", Name: "pasted"}, value: newKey})
		task := change()
		task.Card, task.Manager, task.Made = "by-hand", talk.Source{}, around(newKey)
		r := w.keep(task, obey)
		if r.end == nil || r.end.End != laid.NotChecked || !w.saved() {
			t.Fatalf("%+v", r.end)
		}
		w.items = append(w.items, item{number: "pasted", name: "pasted", value: around(newKey).Reveal()})
		task.Do, task.Made, task.Note = talk.Revoke, talk.Secret{}, r.note
		for _, old := range []talk.Source{{Typed: around(newKey)}, {Item: "pasted"}} {
			task.Old = old
			r = w.keep(task, func(r *run, s talk.Say) {
				if s.Say == talk.Ask {
					t.Errorf("it asks to revoke the new key: %+v", s)
				}
				obey(r, s)
			})
			if r.end == nil || r.end.End != laid.NotChecked || r.end.Why != talk.OldKeyUnknown {
				t.Errorf("%+v", r.end)
			}
		}
	})
	beside(t, "only spaces", func(t *testing.T) {
		w, task := newWorld(t), change()
		task.Manager = talk.Source{Typed: around("")}
		r, out, _ := w.start()
		r.send(talk.Order{Do: talk.Start, Task: &task})
		if line, err := out.ReadBytes('\n'); err != nil || !bytes.Contains(line, []byte(talk.Refused)) {
			t.Errorf("%q, %v", line, err)
		}
	})
}

// A key is found in a text in other forms and in parts, and an ordinary text stays as it is.
func TestClean(t *testing.T) {
	const key = "Made-Up_7f3A9c.kQ2zX8wL5"
	k := &keeper{}
	k.hide(talk.NewSecret(key), talk.NewSecret("--//--"), talk.Secret{})
	base := base64.StdEncoding.EncodeToString
	for _, text := range []string{
		key, "copy of " + key + " here", strings.ToUpper(key), strings.ToLower(key), key[:12], key[len(key)-9:], key[5:16], "x" + key[3:14] + "x",
		"M a d e U p 7 f 3 A 9 c", "7f3A-9ckQ-2zX8", "a --//-- b",
		base([]byte(key)), base([]byte("x" + key)), base([]byte("xy" + key + "z")), base64.RawURLEncoding.EncodeToString([]byte("Bearer " + key)), base([]byte(key))[4:18],
		fmt.Sprintf("%x", key), fmt.Sprintf("%X", key), fmt.Sprintf("% x", key), fmt.Sprintf("%x", key[4:12]),
		"%4d%61%64%65%2D%55%70%5F%37%66%33%41%39%63", "Made%2dUp%5F7f3A9c", "100% " + strings.ReplaceAll(key, ".", "%2E"),
	} {
		if got := k.clean(text); got != "" {
			t.Errorf("%q still has %q", text, got)
		}
	}
	for _, text := range []string{"", "shop", "Made-Up", "made up shop 7f3a", "2026-12-29T10:11:12Z", "ed17574386854bf78a67040be0a770b0", "ключ 鍵 100%", newName(), stand(key), "--"} {
		if got := k.clean(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
	if got := k.clean(strings.Repeat("é", mostText+50)); got != strings.Repeat("é", mostText) {
		t.Errorf("a long text became %d long", len(got))
	}
	k = &keeper{}
	k.hide(talk.NewSecret("ab-1"))
	if k.clean("x AB1 x") != "" || k.clean("ab 2") != "ab 2" {
		t.Error("a short key")
	}
}

func TestTryingAVault(t *testing.T) {
	t.Parallel()
	try := talk.Task{Do: talk.Try, Vault: change().Vault}
	w := newWorld(t)
	r := w.keep(try, obey)
	if r.end == nil || r.end.End != laid.AtWork || r.end.Why != "" || len(w.items) != 2 {
		t.Errorf("%+v", r.end)
	}
	w.fault = func(_ int, op string) fault {
		if op == "remove" {
			return refuses
		}
		return fine
	}
	r = w.keep(try, obey)
	if want, _ := laid.StoppedAt(1); r.end == nil || r.end.End != want || r.end.Why != talk.Stopped || !r.end.Left {
		t.Errorf("%+v", r.end)
	}
	w.heal()
	m := talk.Task{Do: talk.Mend, Vault: try.Vault, Note: r.note}
	if r = w.keep(m, obey); r.end == nil || r.end.Left || len(w.items) != 2 {
		t.Errorf("%+v, %+v", r.end, w.items)
	}
}

func TestMendingWithoutTheManagerKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.fault = func(_ int, op string) fault {
		if op == "make" {
			return killAfter
		}
		return fine
	}
	r := w.keep(change(), obey)
	w.heal()
	task := mend(r.note)
	task.Manager = talk.Source{}
	r = w.keep(task, obey)
	if r.end == nil || !r.end.Left || r.end.Why != talk.NoManager || !w.works(newKey) {
		t.Errorf("%+v", r.end)
	}
	w.settle("without the manager key", r)
}

// A note is not enough to revoke a key that has another name.
func TestMendingLeavesOtherKeysAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	note := &talk.Note{Step: 3, Name: newName(), Old: talk.Key{Number: "k1"}, New: "k2", Asked: time.Now()}
	r := w.keep(mend(note), obey)
	if len(w.revoked) > 0 || r.end == nil || !r.end.Left {
		t.Errorf("revoked %v: %+v", w.revoked, r.end)
	}
}

func TestOrdersThatDoNotFit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	name := newName()
	note := func() *talk.Note {
		return &talk.Note{Step: 4, Name: name, Old: talk.Key{Number: "k1", Name: "shop", Made: "2026-01-02"}, New: "n1", Asked: time.Now()}
	}
	with := func(t talk.Task, f func(*talk.Task)) *talk.Task { f(&t); return &t }
	typed := talk.NewSecret(oldKey)
	tasks := map[string]*talk.Task{
		"nothing":                   {},
		"an unknown task":           with(change(), func(t *talk.Task) { t.Do = "show" }),
		"an unknown vault":          with(change(), func(t *talk.Task) { t.Vault.Kind = "other" }),
		"no sign-in":                with(change(), func(t *talk.Task) { t.Vault.Token = talk.Secret{} }),
		"an unknown card":           with(change(), func(t *talk.Task) { t.Card = "other" }),
		"no manager key":            with(change(), func(t *talk.Task) { t.Manager = talk.Source{} }),
		"two manager keys":          with(change(), func(t *talk.Task) { t.Manager.Typed = typed }),
		"a change with a yes":       with(change(), func(t *talk.Task) { t.Yes = &talk.Key{Number: "k1"} }),
		"a change with a note":      with(change(), func(t *talk.Task) { t.Note = note() }),
		"a pasted key":              with(change(), func(t *talk.Task) { t.Made = typed }),
		"by hand without a key":     with(change(), func(t *talk.Task) { t.Card, t.Manager = "by-hand", talk.Source{} }),
		"by hand with a manager":    with(change(), func(t *talk.Task) { t.Card, t.Made = "by-hand", typed }),
		"by hand with two":          with(change(), func(t *talk.Task) { t.Card, t.Made, t.Manager.Typed = "by-hand", typed, typed }),
		"mending without a note":    with(mend(nil), func(*talk.Task) {}),
		"mending another name":      with(mend(note()), func(t *talk.Task) { t.Note.Name = "shop" }),
		"mending a longer name":     with(mend(note()), func(t *talk.Task) { t.Note.Name += "\nshop" }),
		"taking back after step 7":  with(mend(note()), func(t *talk.Task) { t.Note.Step, t.Note.Back = 7, true }),
		"mending step 9":            with(mend(note()), func(t *talk.Task) { t.Note.Step = 9 }),
		"taking back after step 8":  with(mend(note()), func(t *talk.Task) { t.Note.Step, t.Note.Back = 8, true }),
		"taking back the old key":   with(mend(note()), func(t *talk.Task) { t.Note.Rolled, t.Note.Back = true, true }),
		"revoking, but it must go":  with(revoke(note()), func(t *talk.Task) { t.Note.Back = true }),
		"mending without a time":    with(mend(note()), func(t *talk.Task) { t.Note.Asked = time.Time{} }),
		"mending the old key":       with(mend(note()), func(t *talk.Task) { t.Note.New = "k1" }),
		"revoking without a yes":    with(revoke(note()), func(t *talk.Task) { t.Yes = nil }),
		"revoking with an empty":    with(revoke(note()), func(t *talk.Task) { t.Yes, t.Note.Old = &talk.Key{}, talk.Key{} }),
		"revoking another key":      with(revoke(note()), func(t *talk.Task) { t.Yes.Number = "k2" }),
		"revoking the new key":      with(revoke(note()), func(t *talk.Task) { t.Yes.Number, t.Note.Old.Number = "n1", "n1" }),
		"revoking without a note":   with(revoke(nil), func(*talk.Task) {}),
		"revoking, with an old key": with(revoke(note()), func(t *talk.Task) { t.Old.Typed = typed }),
	}
	r, out, stderr := w.start()
	hear := func() (s talk.Say) {
		t.Helper()
		line, err := out.ReadBytes('\n')
		if err != nil || json.Unmarshal(line, &s) != nil {
			t.Fatalf("%q, %v", line, err)
		}
		for _, secret := range allSecrets {
			if bytes.Contains(line, []byte(secret)) {
				t.Errorf("a key is in %q", line)
			}
		}
		return s
	}
	for what, task := range tasks {
		r.send(talk.Order{Do: talk.Start, Task: task})
		if s := hear(); s.Say != talk.Refused {
			t.Errorf("%s: %+v", what, s)
		}
	}
	for _, line := range []string{oldKey, `{"do":"start","task":{"vault":{"token":["` + oldKey + `"]}}}`, `{"do":"go","to":1}`, `{"do":"again"}`, ``} {
		fmt.Fprintln(r.in, line)
		if s := hear(); s.Say != talk.Refused {
			t.Errorf("%q: %+v", line, s)
		}
	}
	if len(w.ops) > 0 {
		t.Fatalf("it did %v", w.ops)
	}

	// Now a good one. No order gets it past a step, or back to one.
	task := change()
	r.send(talk.Order{Do: talk.Start, Task: &task})
	for {
		s := hear()
		if s.Say == talk.End {
			break
		}
		if s.Say != talk.About && s.Say != talk.Keys {
			continue
		}
		before := len(w.ops)
		wrong := []talk.Order{{Do: talk.Start, Task: &task}, {Do: talk.Again, To: s.N}, {Do: talk.Drop, To: s.N},
			{Do: talk.Go, To: s.N - 1}, {Do: talk.Go, To: s.N + 1}, {Do: talk.Go}, {Do: talk.Pick, To: s.N, Number: "k9"}, {Do: "revoke", To: s.N, Number: "k1"}}
		if s.Say == talk.Keys {
			wrong = append(wrong, talk.Order{Do: talk.Go, To: s.N})
		} else {
			wrong = append(wrong, talk.Order{Do: talk.Pick, To: s.N, Number: "k1"})
		}
		for _, o := range wrong {
			r.send(o)
			if got := hear(); got.Say != talk.Refused {
				t.Errorf("%+v after %+v: %+v", o, s, got)
			}
		}
		if len(w.ops) != before {
			t.Errorf("after orders that do not fit it did %v", w.ops[before:])
		}
		obey(r, s)
	}
	r.cmd.Wait()
	if w.makes != 1 || !w.works(oldKey) || stderr.Len() > 0 {
		t.Errorf("%d keys were made; %s", w.makes, stderr)
	}
}

// A crash that nothing can catch, with all keys in its text, says nothing.
func TestACrashShowsNothing(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"store", "list", "make", "try"} {
		w := newWorld(t)
		w.fault = func(_ int, now string) fault {
			if now == op {
				return dies
			}
			return fine
		}
		r := w.keep(change(), obey) // looks at its output, its errors and its files
		if r.end != nil || r.code != 2 {
			t.Errorf("%s: it did not crash: code %d, %s", op, r.code, r.raw.String())
		}
		r.killed = true
		w.sound("a crash at "+op, r)
		w.settle("a crash at "+op, r)
	}
}

func TestItDoesNotStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for what, set := range map[string]func(*exec.Cmd){
		"an argument":           func(c *exec.Cmd) { c.Args = append(c.Args, oldKey) },
		"a memory dump":         func(c *exec.Cmd) { c.Env = append(c.Env, "GOTRACEBACK=crash") },
		"a library that prints": func(c *exec.Cmd) { c.Env = append(c.Env, "EXTISM_ENABLE_WASI_OUTPUT=1") },
		"other certificates":    func(c *exec.Cmd) { c.Env = append(c.Env, "SSL_CERT_FILE=made-up.pem") },
		"a folder of them":      func(c *exec.Cmd) { c.Env = append(c.Env, "SSL_CERT_DIR=made-up") },
		"nothing to do":         func(c *exec.Cmd) { c.Stdin = nil },
		"a stop as first ":      func(c *exec.Cmd) { c.Stdin = strings.NewReader(`{"do":"stop"}`) },
	} {
		c := exec.Command(thisProgram())
		c.Env = []string{"KEEPER_SITE=" + w.site, "KEEPER_ROOT=" + w.root}
		c.Stdin = strings.NewReader("{}\n") // one that did start would refuse this
		set(c)
		out, err := c.CombinedOutput()
		if err == nil || len(out) > 0 {
			t.Errorf("%s: %v, %q", what, err, out)
		}
	}
}

func TestASecretDoesNotShow(t *testing.T) {
	s := talk.NewSecret(oldKey)
	in := struct {
		Open   talk.Secret
		closed talk.Secret
		in     *talk.Secret
	}{s, s, &s}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		for _, v := range []any{s, &s, in, []talk.Secret{s}, change(), talk.Order{Task: &talk.Task{Made: s}}, errors.Join(fmt.Errorf("%v", s))} {
			got := fmt.Sprintf(verb, v)
			for _, secret := range append(slices.Clone(allSecrets), fmt.Sprintf("%x", oldKey), fmt.Sprintf("%X", oldKey)) {
				if strings.Contains(got, secret) {
					t.Errorf("%s of %T shows it", verb, v)
				}
			}
		}
	}
}

func TestReach(t *testing.T) {
	was, wasRoots := mayReach, roots
	defer func() { mayReach, roots = was, wasRoots }()
	elsewhere := 0
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer target.Close()
	hits := 0
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		case "/self":
			http.Redirect(w, r, "/", http.StatusFound)
		case "/large":
			io.CopyN(w, zeros{}, mostAnswer+1)
		}
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	defer s.Close()
	get := func(site, url string) error {
		t.Helper()
		c, err := reach(site)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := c.Get(url)
		if err != nil {
			return err
		}
		defer answer.Body.Close()
		_, err = io.Copy(io.Discard, answer.Body)
		return err
	}

	mayReach = netip.Addr.IsLoopback
	var unknown x509.UnknownAuthorityError
	if err := get(s.URL, s.URL); !errors.As(err, &unknown) || hits > 0 {
		t.Errorf("a certificate that nobody knows: %v", err)
	}
	trust(s.Certificate())
	port := s.URL[strings.LastIndex(s.URL, ":"):]
	var wrong x509.HostnameError
	if err := get("https://localhost"+port, "https://localhost"+port); !errors.As(err, &wrong) || hits > 0 {
		t.Errorf("a certificate of another name: %v", err)
	}
	if err := get(s.URL, s.URL); err != nil || hits != 1 {
		t.Fatalf("the site itself: %v", err)
	}
	for _, path := range []string{"/away", "/self"} {
		if err := get(s.URL, s.URL+path); !errors.Is(err, errRedirect) {
			t.Errorf("a redirect, %s: %v", path, err)
		}
	}
	if err := get(s.URL, s.URL+"/large"); !errors.Is(err, errLarge) {
		t.Errorf("a large answer: %v", err)
	}
	for _, url := range []string{target.URL, "http" + strings.TrimPrefix(s.URL, "https"), "https://localhost" + port} {
		if err := get(s.URL, url); !errors.Is(err, errElsewhere) {
			t.Errorf("%s: %v", url, err)
		}
	}
	c, _ := reach(s.URL)
	r, _ := http.NewRequest("GET", s.URL, nil)
	r.Host = "other.example"
	if _, err := c.Do(r); !errors.Is(err, errElsewhere) {
		t.Errorf("another name in the request: %v", err)
	}
	if elsewhere > 0 {
		t.Error("it went somewhere else")
	}

	// As it is for people: nothing on this computer, whatever its name is.
	mayReach, hits = public, 0
	for _, site := range []string{s.URL, "https://localhost" + port} {
		if err := get(site, site); !errors.Is(err, errInside) || hits > 0 {
			t.Errorf("%s: %v", site, err)
		}
	}
	for _, site := range []string{"", "api.example.com", "http://api.example.com", "https://", "https://:443", "https://api.example.com/", "https://api.example.com/v1", "https://me@api.example.com", "https://api.example.com?a", "https://api.example.com#a", "HTTPS://api.example.com"} {
		if _, err := reach(site); err == nil {
			t.Errorf("%q is taken as a site", site)
		}
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { return len(b), nil }

func TestPublic(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.100.100.100", "0.0.0.0", "0.1.2.3", "224.0.0.1", "255.255.255.255", "240.0.0.1", "198.18.0.1", "192.0.0.1",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "::127.0.0.1", "fe80::1", "fc00::1", "fd7a:115c:a1e0::1", "ff02::1", "64:ff9b::7f00:1", "2002:7f00:1::", "2001::1"} {
		if public(netip.MustParseAddr(a)) {
			t.Errorf("%s counts as the internet", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111", "::ffff:1.1.1.1"} {
		if !public(netip.MustParseAddr(a)) {
			t.Errorf("%s does not count as the internet", a)
		}
	}
}

// The app starts the keeper as a program, and may only take in how to talk with it. The
// library of a vault is only in the keeper.
func TestApart(t *testing.T) {
	const own, library = `"github.com/leonx03/workmate/internal/keeper"`, `"github.com/1password/`
	root := filepath.Join("..", "..")
	looked := 0
	each := func(from string, do func(path string, text []byte)) {
		t.Helper()
		err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path != from && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			looked++
			b, err := os.ReadFile(path)
			do(path, b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	each(root, func(path string, b []byte) {
		if bytes.Contains(b, []byte(own)) && filepath.Base(filepath.Dir(path)) != "workmate-keeper" {
			t.Errorf("%s takes in the keeper", path)
		}
		if bytes.Contains(b, []byte(library)) && filepath.ToSlash(path) != "../../internal/keeper/onepassword.go" {
			t.Errorf("%s takes in the library of a vault", path)
		}
	})
	if looked < 50 {
		t.Fatalf("only %d files", looked)
	}
	looked = 0
	for _, folder := range []string{".", "../../cmd/workmate-keeper"} { // with all folders in it
		each(folder, func(path string, b []byte) {
			for _, bad := range unfit(filepath.ToSlash(path), string(b)) {
				t.Errorf("%s has %s", path, bad)
			}
		})
	}
	if files, _ := filepath.Glob("*.go"); looked < len(files)-1 { // two of these are tests, and there are two more folders
		t.Errorf("only %d files of the keeper", looked)
	}
}

// The checks run the whole of it with a made-up service and vault in the keeper itself, see
// check/keeper. Only those checks can put that in one, and let an app take it.
func TestTheMadeUpPartIsInNoKeeper(t *testing.T) {
	root := filepath.Join("..", "..")
	// This test has the names too. The third is the site of the made-up vault, which
	// check/keeper.sh looks for in what it built.
	const here = "internal/keeper/keeper_test.go"
	may := map[string][]string{
		"madeupkeeper":  {here, "check/keeper/madeup.go", "check/keychange_test.go"},
		"TakeKeeper":    {here, "internal/app/keeper_check.go", "check/keychange_test.go"},
		"vault.example": {here, "check/keeper/madeup.go", "check/keychange_test.go", "check/keeper.sh"},
	}
	looked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") && name != ".github" || name == "node_modules" || name == "bin" || name == "look") {
				return filepath.SkipDir
			}
			return nil
		}
		if !slices.Contains([]string{".go", ".sh", ".yml", ".yaml", ".json", ""}, filepath.Ext(name)) {
			return nil
		}
		looked++
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for text, files := range may {
			if bytes.Contains(b, []byte(text)) && !slices.Contains(files, filepath.ToSlash(rel)) {
				t.Errorf("%s has %s", rel, text)
			}
		}
		return nil
	})
	if err != nil || looked < 200 {
		t.Fatalf("%d files, %v", looked, err)
	}

	read := func(path string) string {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	if !strings.HasPrefix(read("internal/app/keeper_check.go"), "//go:build check\n") || !strings.HasPrefix(read("check/keeper/madeup.go"), "//go:build madeupkeeper\n") {
		t.Error("a build without the tag of the checks has one of them")
	}
	tags := strings.TrimSpace(read("cmd/workmate/tags"))
	if slices.Contains(strings.Split(tags, ","), "check") {
		t.Error("the app is built with the tag of the checks")
	}
	if text := read("check/keeper.sh"); strings.Contains(text, "-overlay") || strings.Contains(text, "-tags") || !strings.Contains(text, "vault.example") {
		t.Error("check/keeper.sh builds it in another way, or does not look for the made-up vault")
	}
	files := func(of, tags string) string {
		c := exec.Command("go", "list", "-tags", tags, "-f", "{{.GoFiles}}", of)
		c.Dir = root
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if with, without := files("./internal/keeper", "madeupkeeper"), files("./internal/keeper", ""); with != without || !strings.Contains(with, "reach.go") {
		t.Errorf("the tag alone changes the keeper: %s and %s", with, without)
	}
	if text := files("./internal/app", tags); strings.Contains(text, "keeper_check.go") || !strings.Contains(text, "vault.go") {
		t.Errorf("the app is built with %s", text)
	}
}

// What each file of the keeper may use of these packages. It has nothing with which it could
// write a file, start a program or print, and only reach.go can make a connection.
var may = map[string]string{
	"os":   "Args DevNull Exit Getenv Interrupt O_WRONLY OpenFile Stderr Stdin Stdout",
	"http": "Client Header Request Response RoundTripper NewRequestWithContext NoBody",
	"net":  "Error",
	"log":  "SetOutput",
}

var (
	imported = regexp.MustCompile("(?m)^(?:import)?[ \t]*([\\w.]*)[ \t]*[\"`]([\\w./-]+)[\"`][ \t]*(?://.*)?$")
	used     = regexp.MustCompile(`(\S?)\b(os|http|net|log)\.([A-Z]\w*)(\{?)`)
	ofMethod = regexp.MustCompile(`^(Method|Status)[A-Z]`)
	outside  = []string{"net/http/httputil", "net/http/httptest", "net/rpc", "net/smtp", "net/textproto", "crypto/tls", "os/exec", "plugin", "syscall", "unsafe"}
)

// unfit says what a file has that it may not have.
func unfit(file, text string) (bad []string) {
	reaches := file == "reach.go"
	for _, m := range imported.FindAllStringSubmatch(text, -1) {
		name, path := m[1], m[2]
		if _, watched := may[path[strings.LastIndex(path, "/")+1:]]; name != "" && watched {
			bad = append(bad, "another name for "+path)
		}
		if slices.Contains(outside, path) && !reaches && !(path == "syscall" && file == "keeper.go") {
			bad = append(bad, path)
		}
	}
	for _, m := range used.FindAllStringSubmatch(text, -1) {
		before, pack, name, open := m[1], m[2], m[3], m[4]
		ok := slices.Contains(strings.Fields(may[pack]), name) || pack == "http" && ofMethod.MatchString(name)
		if pack == "http" && name == "Client" { // one that somebody else made
			ok = before == "*" && open == ""
		}
		if !ok && !(reaches && (pack == "http" || pack == "net")) {
			bad = append(bad, pack+"."+name)
		}
	}
	for _, no := range []string{"fmt.Print", "fmt.Fprint", "println(", "print("} {
		if strings.Contains(text, no) {
			bad = append(bad, no)
		}
	}
	return bad
}

// The look of TestApart finds what it has to find.
func TestUnfit(t *testing.T) {
	for _, text := range []string{
		"c := http.Client{}", "c := &http.Client{Timeout: limit}", "var c http.Client", "c := new(http.Client)", "http.DefaultClient.Do(r)", "t := http.DefaultTransport", "http.Get(site)", "http.Post(site)", "&http.Transport{}", "http.ListenAndServe()",
		"net.Dial(a, b)", "net.Dialer{}", "(&net.Dialer{}).DialContext", "net.Listen(a)", "net.LookupHost(a)", "import \"crypto/tls\"", "import (\n\t\"crypto/tls\"\n)", "import web \"net/http\"", "import (\n\t. \"net\"\n)", "import `os/exec`",
		"os.WriteFile(a)", "os.Create(a)", "log.Print(a)", "fmt.Println(a)", "fmt.Fprint(w)", "import \"syscall\"",
	} {
		for _, file := range []string{"steps.go", "cards/some.go", "cards/reach.go", "../../cmd/workmate-keeper/main.go"} {
			if len(unfit(file, text)) == 0 {
				t.Errorf("%s may have %s", file, text)
			}
		}
	}
	for _, text := range []string{"func Open(c *http.Client) Service", "http.NewRequestWithContext(ctx, http.MethodGet, site, nil)", "http.StatusOK", "import (\n\t\"net/http\"\n)", "var e net.Error"} {
		if bad := unfit("cards/some.go", text); len(bad) > 0 {
			t.Errorf("%s: %q", text, bad)
		}
	}
	if bad := unfit("reach.go", "import \"crypto/tls\"\nhttp.Client{Transport: &http.Transport{}}; net.Dialer{}"); len(bad) > 0 {
		t.Errorf("reach.go may not have %q", bad)
	}
}

// The new key had to go, and that did not work. When the app mends, that key is in the vault
// and works, and still it goes.
func TestMendingTakesBack(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		what   string
		faults map[string]fault // from the moment that there is a new key
	}{
		{"it does not work", map[string]fault{"try": refuses, "revoke": broken}},
		{"a crash while it goes", map[string]fault{"try": refuses, "revoke": killFirst}},
		{"a person throws it away", map[string]fault{"read": broken, "revoke": broken}},
	} {
		beside(t, x.what, func(t *testing.T) {
			w := newWorld(t)
			made := false
			w.fault = func(_ int, op string) fault {
				made = made || op == "make"
				if made {
					return x.faults[op]
				}
				return fine
			}
			r := w.keep(change(), func(r *run, s talk.Say) {
				if s.Holds {
					r.send(talk.Order{Do: talk.Drop, To: s.N})
					return
				}
				obey(r, s)
			})
			w.sound(x.what, r)
			if !r.killed && (r.end == nil || !r.end.Left) || r.note == nil || !r.note.Back || !w.works(newKey) || !w.saved() {
				t.Fatalf("%+v, and the note is %+v", r.end, r.note)
			}
			w.heal()
			m := w.keep(mend(r.note), obey)
			w.sound(x.what+", and then mended", m)
			if m.end == nil || m.end.Left || strings.Contains(m.end.End.String(), "ready: yes") || w.works(newKey) || w.saved() {
				t.Errorf("%+v, the new key works %v, and is in the vault %v", m.end, w.works(newKey), w.saved())
			}
		})
	}
}

// Something of the change was left in the vault, and then came step 8. That can still go, and
// no key goes with it.
func TestMendingAfterStep8(t *testing.T) {
	t.Parallel()
	after := func(t *testing.T, app func(*run, talk.Say), faults map[string]fault) (*world, *talk.Note) {
		w := newWorld(t)
		note := w.keep(change(), obey).note
		w.items = append(w.items, item{number: "t1", name: note.Name + "-try", value: "made up"}, item{number: "t2", name: note.Name, value: newKey})
		w.fault = failing(faults)
		note = w.keep(revoke(note), app).note
		w.heal()
		if note.Step != 8 {
			t.Fatalf("the note is %+v", note)
		}
		return w, note
	}
	mended := func(t *testing.T, w *world, note *talk.Note, end laid.End, why talk.Reason, revoked ...string) {
		t.Helper()
		r := w.keep(mend(note), obey)
		if r.end == nil || r.end.End != end || r.end.Why != why || r.end.Left {
			t.Errorf("%+v\n%s", r.end, r.raw.String())
		}
		if !w.saved() || !slices.Equal(w.revoked, revoked) {
			t.Errorf("the new key is in the vault %v, and revoked were %v", w.saved(), w.revoked)
		}
		if slices.ContainsFunc(w.items, func(i item) bool { return strings.HasSuffix(i.name, "-try") }) {
			t.Error("the made-up value is still in the vault")
		}
	}
	beside(t, "the old key is gone", func(t *testing.T) {
		w, note := after(t, obey, nil)
		mended(t, w, note, laid.Revoked, "", "k1")
		left := 0
		for _, i := range w.items {
			if i.value == newKey && !i.archived {
				left++
			}
		}
		if left != 1 {
			t.Errorf("the new key is in the vault %d times", left)
		}
	})
	beside(t, "a crash just before", func(t *testing.T) {
		w, note := after(t, obey, map[string]fault{"revoke": killFirst})
		mended(t, w, note, laid.NotChecked, talk.OldKeyStays) // nobody knows that it was before, and not after
	})
	beside(t, "nobody can try the new key", func(t *testing.T) {
		w, note := after(t, obey, nil)
		w.fault = failing(map[string]fault{"try": lost})
		if r := w.keep(mend(note), obey); r.end == nil || r.end.End != laid.NotReady || !r.end.Left || !w.saved() {
			t.Errorf("%+v", r.end)
		}
	})
	beside(t, "the new key does not work any more", func(t *testing.T) {
		w, note := after(t, obey, nil)
		for i := range w.keys {
			w.keys[i].dead = w.keys[i].dead || w.keys[i].Number == "n1"
		}
		mended(t, w, note, laid.NotReady, talk.OldKeyGone, "k1")
	})
}

// One order that is too long is refused as a whole, and the app is still there.
func TestALongOrder(t *testing.T) {
	t.Parallel()
	pad := func(n int) string { return `{"do":"stop"` + strings.Repeat(" ", n-len(`{"do":"stop"}`)) + "}" }
	var got []string
	for o := range orders(strings.NewReader(pad(mostOrder) + "\n" + pad(mostOrder+1) + "\n" + pad(5*mostOrder) + "\n" + `{"do":"go"}` + "\n\n" + `{"do":"pick"}`)) {
		got = append(got, o.Do)
	}
	if !slices.Equal(got, []string{talk.Stop, "", "", talk.Go, "", talk.Pick}) {
		t.Errorf("the orders are %q", got)
	}

	// Also while it has the only copy.
	w := newWorld(t)
	made, long := false, 0
	w.fault = func(_ int, op string) fault {
		made = made || op == "make"
		if made && op == "store" {
			return broken
		}
		return fine
	}
	var holds talk.Say
	r := w.keep(change(), func(r *run, s talk.Say) {
		switch {
		case s.Say == talk.Refused:
			long++
			if holds.Holds {
				obey(r, holds)
			}
		case s.Holds:
			holds = s
			fmt.Fprintln(r.in, pad(3*mostOrder))
		default:
			obey(r, s)
		}
	})
	w.sound("a long order", r)
	if long != 1 || r.end == nil || r.end.End != laid.StillWorks {
		t.Errorf("refused %d times, and then %+v", long, r.end)
	}
}

// The key that makes keys can be in the list too. It is never the one to replace, and it never
// revokes itself.
func TestTheManagerKeyItself(t *testing.T) {
	t.Parallel()
	with := func(t *testing.T) *world {
		w := newWorld(t)
		w.keys = append(w.keys, held{Key: talk.Key{Number: "k5", Name: "maker"}, value: managerKey})
		return w
	}
	beside(t, "a person picks it", func(t *testing.T) {
		w, refused := with(t), 0
		r := w.keep(change(), func(r *run, s talk.Say) {
			switch s.Say {
			case talk.Keys:
				for _, k := range s.Keys {
					if k.Own != (k.Number == "k5") {
						t.Errorf("it shows %+v", k)
					}
				}
				r.send(talk.Order{Do: talk.Pick, To: s.N, Number: "k5"})
			case talk.Refused:
				refused++
			}
			obey(r, s)
		})
		w.sound("picked", r)
		if refused != 1 || r.end == nil || r.end.End != laid.StillWorks || r.note.Old.Number != "k1" {
			t.Errorf("refused %d times, and then %+v", refused, r.end)
		}
	})
	for _, which := range []string{"k5", "maker"} {
		beside(t, "a hint names "+which, func(t *testing.T) {
			w, task := with(t), change()
			task.Which = which
			r := w.keep(task, obey)
			if want, _ := laid.StoppedAt(2); r.end == nil || r.end.End != want || w.makes > 0 {
				t.Errorf("%d keys, %+v", w.makes, r.end)
			}
			if !slices.ContainsFunc(r.says, func(s talk.Say) bool { return s.Ask == laid.NoKeyFits }) {
				t.Errorf("it said %s", r.raw.String())
			}
		})
	}
	// Another manager key at step 8 than at the change: the one that is to go.
	for f, want := range map[fault]struct {
		why talk.Reason
	}{fine: {talk.OldKeyMakes}, lost: {talk.ServiceAway}} {
		beside(t, "step 8, "+string(f), func(t *testing.T) {
			w := with(t)
			w.keys[0].value = managerKey
			w.keys = w.keys[:4]
			w.fault = failing(map[string]fault{"own": broken}) // the change itself does not go on
			if r := w.keep(change(), obey); w.makes > 0 || r.end == nil {
				t.Fatalf("nobody knows which one it is, and a key was made: %+v", r.end)
			}
			name := newName()
			w.keys = append(w.keys, held{Key: talk.Key{Number: "n1", Name: name}, value: newKey})
			w.items = append(w.items, item{number: "i9", name: name, value: newKey})
			w.fault = failing(map[string]fault{"own": f})
			r := w.keep(revoke(&talk.Note{Step: 4, Name: name, Old: w.keys[0].Key, New: "n1", Asked: time.Now()}), obey)
			if stopped, _ := laid.StoppedAt(8); r.end == nil || r.end.End != stopped || r.end.Why != want.why || len(w.revoked) > 0 {
				t.Errorf("%+v, revoked %v", r.end, w.revoked)
			}
		})
	}
}

// afterMake gives these faults from the moment that there is a new key.
func afterMake(faults map[string]fault) func(int, string) fault {
	made := false
	return func(_ int, op string) fault {
		if made = made || op == "make"; made {
			return faults[op]
		}
		return fine
	}
}

func (w *world) trials() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.items, func(i item) bool { return strings.HasSuffix(i.name, "-try") })
}

// The new key was called ready, and only the made-up value is still in the vault. From there on
// mending clears that up, and the new key stays, also if the service refuses it for a moment.
func TestMendingAfterAChangeOnlyClearsUp(t *testing.T) {
	t.Parallel()
	beside(t, "a service that makes keys", func(t *testing.T) {
		w := newWorld(t)
		stuck := map[string]fault{"remove": broken}
		w.fault = afterMake(stuck)
		r := w.keep(change(), func(r *run, s talk.Say) {
			if s.Say == talk.About && s.Step == 4 { // one that an earlier try left
				w.mu.Lock()
				w.items = append(w.items, item{number: "t1", name: s.Note.Name + "-try", value: "made up"})
				w.mu.Unlock()
			}
			obey(r, s)
		})
		if r.end == nil || r.end.End != laid.StillWorks || !r.end.Left || r.note.Step != 7 {
			t.Fatalf("%+v, and the note is %+v", r.end, r.note)
		}
		w.set(failing(map[string]fault{"try": refuses}))
		m := w.keep(mend(r.note), obey)
		if m.end == nil || m.end.End == laid.StillWorks || m.end.Left || !w.works(newKey) || !w.saved() || len(w.revoked) > 0 {
			t.Errorf("%+v, revoked %v, in the vault %v", m.end, w.revoked, w.saved())
		}
		if w.trials() {
			t.Error("the made-up value is still in the vault")
		}
		w.heal()
		if m = w.keep(mend(r.note), obey); m.end == nil || m.end.End != laid.StillWorks {
			t.Errorf("%+v", m.end)
		}
	})
	beside(t, "a service where a person revokes", func(t *testing.T) {
		w := newWorld(t)
		w.keys = append(w.keys, held{Key: talk.Key{Number: "p1", Name: "pasted"}, value: newKey})
		task := change()
		task.Card, task.Manager, task.Made = "by-hand", talk.Source{}, talk.NewSecret(newKey)
		note := w.keep(task, obey).note
		if note.Step != 7 {
			t.Errorf("after the change the note is %+v", note)
		}
		early := *note
		early.Step = 4 // the app could not write down the last one
		task = change()
		task.Do, task.Card, task.Manager, task.Note, task.Old = talk.Revoke, "by-hand", talk.Source{}, &early, talk.Source{Typed: talk.NewSecret(oldKey)}
		r := w.keep(task, obey)
		if r.note.Step != 8 {
			t.Errorf("after step 8 the note is %+v", r.note)
		}
		w.set(failing(map[string]fault{"try": refuses}))
		for _, n := range []*talk.Note{note, r.note} {
			m := mend(n)
			m.Card, m.Manager = "by-hand", talk.Source{}
			if e := w.keep(m, obey).end; e == nil || e.End != laid.NotReady || e.Left || !w.saved() {
				t.Errorf("mending %+v: %+v, and in the vault %v", n, e, w.saved())
			}
		}
	})
}

// What was left of a change is not forgotten over step 8.
func TestStep8ClearsUpToo(t *testing.T) {
	t.Parallel()
	for _, stays := range []bool{false, true} {
		beside(t, fmt.Sprint("it stays ", stays), func(t *testing.T) {
			w := newWorld(t)
			note := w.keep(change(), obey).note
			w.items = append(w.items, item{number: "t1", name: note.Name + "-try", value: "made up"})
			if stays {
				w.fault = failing(map[string]fault{"remove": broken})
			}
			r := w.keep(revoke(note), obey)
			if r.end == nil || r.end.End != laid.Revoked || r.end.Left != stays || w.trials() != stays {
				t.Errorf("%+v, and the made-up value is there %v", r.end, w.trials())
			}
		})
	}
	beside(t, "where a person revokes", func(t *testing.T) {
		w := newWorld(t)
		w.keys = append(w.keys, held{Key: talk.Key{Number: "p1", Name: "pasted"}, value: newKey})
		task := change()
		task.Card, task.Manager, task.Made = "by-hand", talk.Source{}, talk.NewSecret(newKey)
		note := w.keep(task, obey).note
		w.items = append(w.items, item{number: "t1", name: note.Name + "-try", value: "made up"})
		task = change()
		task.Do, task.Card, task.Manager, task.Note = talk.Revoke, "by-hand", talk.Source{}, note
		if r := w.keep(task, obey); r.end == nil || r.end.Left || w.trials() {
			t.Errorf("%+v, and the made-up value is there %v", r.end, w.trials())
		}
	})
}

// It was asked to revoke the old key, and then the keeper was gone. A list that still has that
// key says nothing, because it can be behind.
func TestMendingAfterRevokingWithAListThatIsBehind(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	note := w.keep(change(), obey).note
	w.fault, w.stuck = failing(map[string]fault{"revoke": killAfter}), true
	r := w.keep(revoke(note), obey)
	w.heal()
	if !r.killed || r.note.Step != 8 {
		t.Fatalf("killed %v, and the note is %+v", r.killed, r.note)
	}
	if e := w.keep(mend(r.note), obey).end; e == nil || e.End != laid.NotChecked || e.Why != talk.OldKeyStays || e.Left {
		t.Errorf("%+v", e)
	}
	w.stuck = false
	if e := w.keep(mend(r.note), obey).end; e == nil || e.End != laid.Revoked {
		t.Errorf("once the list has it: %+v", e)
	}
}

// Only a keeper that tried the new key itself says that it is ready.
func TestMendingSaysReadyOnlyAfterALook(t *testing.T) {
	t.Parallel()
	for _, step := range []int{7, 8} {
		for _, away := range []string{"find", "read", "try"} {
			beside(t, fmt.Sprint(step, " ", away), func(t *testing.T) {
				w := newWorld(t)
				note := w.keep(change(), obey).note
				note.Step = step
				w.fault = failing(map[string]fault{away: broken})
				e := w.keep(mend(note), obey).end
				if e == nil || !e.Left || strings.Contains(e.End.String(), "ready: yes") || e.End.String() == "" || e.End == laid.AtWork {
					t.Errorf("%+v", e)
				}
				if !w.saved() || !w.works(newKey) {
					t.Error("the new key went")
				}
			})
		}
	}
}

// At step 8 only a refusal says that the new key does not work. A service that is busy says
// nothing about it, and then the question about revoking stays open.
func TestABusyServiceAtStep8(t *testing.T) {
	t.Parallel()
	ready := func(what string, e *talk.Say) {
		t.Helper()
		if e == nil || !strings.HasPrefix(e.End.String(), "new key ready: yes") || e.End == laid.Revoked || e.Why == "" || e.Why == talk.NewKeyFails {
			t.Errorf("%s: %+v", what, e)
		}
	}
	for _, f := range []fault{broken, lost, panics} {
		for _, after := range []bool{false, true} {
			beside(t, fmt.Sprintf("%s, after revoking %v", f, after), func(t *testing.T) {
				w := newWorld(t)
				note := w.keep(change(), obey).note
				gone := !after
				w.fault = func(_ int, op string) fault {
					if gone = gone || op == "revoke"; gone && op == "try" {
						return f
					}
					return fine
				}
				r := w.keep(revoke(note), obey)
				ready("the service is busy", r.end)
				if w.works(oldKey) == after {
					t.Errorf("the old key works: %v", !after)
				}
				w.heal()
				if r = w.keep(revoke(r.note), obey); r.end == nil || r.end.End != laid.Revoked {
					t.Errorf("once more: %+v", r.end)
				}
			})
		}
	}
	beside(t, "where a person revokes", func(t *testing.T) {
		w := newWorld(t)
		w.keys = append(w.keys, held{Key: talk.Key{Number: "p1", Name: "pasted"}, value: newKey})
		task := change()
		task.Card, task.Manager, task.Made = "by-hand", talk.Source{}, talk.NewSecret(newKey)
		note := w.keep(task, obey).note
		task = change()
		task.Do, task.Card, task.Manager, task.Note, task.Old = talk.Revoke, "by-hand", talk.Source{}, note, talk.Source{Typed: talk.NewSecret(oldKey)}
		w.fault = failing(map[string]fault{"try": broken})
		ready("before", w.keep(task, obey).end)
		w.heal()
		ready("after the person revoked it", w.keep(task, func(r *run, s talk.Say) {
			if s.Say != talk.Ask {
				obey(r, s)
				return
			}
			w.mu.Lock()
			w.keys[0].dead = true
			w.mu.Unlock()
			tried := 0
			w.set(func(_ int, op string) fault {
				if op != "try" {
					return fine
				}
				if tried++; tried == 1 { // of the old key
					return fine
				}
				return broken
			})
			r.send(talk.Order{Do: talk.Again, To: s.N})
		}).end)
	})
}

// thisProgram is its full path. os.Args[0] is only what somebody typed.
func thisProgram() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}
