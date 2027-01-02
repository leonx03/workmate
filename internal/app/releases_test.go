package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
)

const (
	runs0 = "2026.12.20" // the release that these apps are
	newer = "2026.12.28"
)

// gitHub is that in these tests: a server on this computer with one release.
type gitHub struct {
	t     *testing.T
	a     *App
	key   ed25519.PrivateKey
	hs    *httptest.Server
	began time.Time

	mu    sync.Mutex
	files map[string][]byte // by the end of their address
	does  func(w http.ResponseWriter, r *http.Request) bool
	asked []*http.Request

	ran atomic.Int32 // how often the program of a release was started
}

func newGitHub(t *testing.T) *gitHub {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys, running := ready.Keys, server.Release
	t.Cleanup(func() { ready.Keys, server.Release = keys, running })
	ready.Keys = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }
	server.Release = runs0
	h := &gitHub{t: t, key: key, files: map[string][]byte{}}
	h.hs = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.hs.Close)
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.works.pending.Wait(); a.outbox.file.Close() })
	h.joins(a)
	if err := a.keep(func(c *Config) { c.Home = HomeHere }); err != nil {
		t.Fatal(err)
	}
	return h
}

// joins lets this app look at the made-up GitHub.
func (h *gitHub) joins(a *App) {
	h.a = a
	r := &a.releases
	r.on = true
	r.address = func() (string, error) { return h.hs.URL + "/releases/latest/download/" + release.Signed, nil }
	r.times.Tick, r.times.Still = 5*time.Millisecond, 5*time.Second
	r.run = h.readies
}

func (h *gitHub) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.asked = append(h.asked, r)
	does, b := h.does, h.files[r.URL.Path]
	h.mu.Unlock()
	if does != nil && does(w, r) {
		return
	}
	if b == nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

func (h *gitHub) set(does func(w http.ResponseWriter, r *http.Request) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.does = does
}

// paths are what was asked since the last time.
func (h *gitHub) paths() (list []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.asked {
		list = append(list, r.URL.Path)
	}
	h.asked = nil
	return list
}

func contentOf(b []byte) release.Content {
	sum := sha256.Sum256(b)
	return release.Content{Size: int64(len(b)), Sum: hex.EncodeToString(sum[:])}
}

func packs(t *testing.T, b []byte) []byte {
	t.Helper()
	pack, err := packed.Pack(b)
	if err != nil {
		t.Fatal(err)
	}
	return pack
}

const (
	latest = "/releases/latest/download/"
	signed = latest + release.Signed
)

func fileAt(version, use string) string { return "/releases/download/" + version + "/" + use + ".zst" }

// lists makes the list of a release with made-up programs, and lays those there.
func (h *gitHub) lists(version string) *release.List {
	h.t.Helper()
	n, err := release.Number(version)
	if err != nil {
		h.t.Fatal(err)
	}
	l := &release.List{Repo: release.Repo, Version: version, Number: n, Commit: strings.Repeat("c", 40), Time: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
	for use, system := range map[string]string{ready.ForApp: ready.System, ready.ForUpdate: ready.System, ready.ForAdmin: "windows/amd64", ready.ForServer: "linux/amd64", "other": "plan9/386"} {
		program := []byte(strings.Repeat("the "+use+" of "+version+" ", 100))
		pack := packs(h.t, program)
		open := contentOf(program)
		l.Files = append(l.Files, release.File{Name: use + ".zst", For: use, System: system, Content: contentOf(pack), Unpacked: &open})
		h.lays(fileAt(version, use), pack)
	}
	return l
}

func (h *gitHub) lays(path string, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = b
}

func (h *gitHub) signs(l *release.List, key ed25519.PrivateKey) {
	h.t.Helper()
	b, err := release.Sign(*l, "test", key)
	if err != nil {
		h.t.Fatal(err)
	}
	h.lays(signed, b)
}

func (h *gitHub) releases(version string) *release.List {
	h.t.Helper()
	l := h.lists(version)
	h.signs(l, h.key)
	return l
}

func (h *gitHub) looks() ReleaseState {
	h.t.Helper()
	h.a.lookOnce(context.Background())
	return *h.a.releaseState()
}

func (h *gitHub) found(what, want string) ReleaseState {
	h.t.Helper()
	x := h.looks()
	if x.Found != want {
		h.t.Fatalf("%s: got %+v, want %s", what, x, want)
	}
	return x
}

func (h *gitHub) in(path ...string) string {
	return filepath.Join(append([]string{ready.Releases(h.a.opt.Dir)}, path...)...)
}

// there are the files in the folder for releases.
func (h *gitHub) there() (list []string) {
	h.t.Helper()
	filepath.WalkDir(h.in(), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(h.in(), path)
			list = append(list, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(list)
	return list
}

func (h *gitHub) seen() int64 {
	h.t.Helper()
	n, err := ready.Seen(h.a.opt.Dir)
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

// readies does what the workmate-update of a release does with -ready.
func (h *gitHub) readies(_ context.Context, program ready.File, args ...string) (string, error) {
	h.ran.Add(1)
	if err := ready.Same(program); err != nil {
		h.t.Errorf("the program that is started: %v", err)
	}
	return "", putsReady(args)
}

func putsReady(args []string) error {
	var of, app, dir, running string
	f := flag.NewFlagSet("", flag.ContinueOnError)
	is := f.Bool("ready", false, "")
	f.StringVar(&of, "release", "", "")
	f.StringVar(&app, "app", "", "")
	f.StringVar(&dir, "settings", "", "")
	f.StringVar(&running, "running", "", "")
	if err := f.Parse(args); err != nil || !*is || f.NArg() > 0 {
		return fmt.Errorf("the words %q: %v", args, err)
	}
	signed, err := os.ReadFile(of)
	if err != nil {
		return err
	}
	_, body, _ := bytes.Cut(signed, []byte("\n"))
	var l release.List
	if err := json.Unmarshal(body, &l); err != nil {
		return err
	}
	x := ready.Offer{ID: store.NewID(), Version: l.Commit[:7], At: 5, App: ready.File{Path: app}, Dir: dir}
	for _, use := range []string{ready.ForApp, ready.ForUpdate} {
		file, err := l.Packed(use, ready.System)
		if err != nil {
			return err
		}
		pack, err := os.ReadFile(filepath.Join(filepath.Dir(of), file.Name))
		if err != nil {
			return err
		}
		b, err := packed.OpenTo(pack, file.Unpacked.Size)
		if err != nil {
			return err
		}
		at := filepath.Join(filepath.Dir(of), map[string]string{ready.ForApp: "workmate", ready.ForUpdate: "workmate-update"}[use]+exe())
		if use == ready.ForApp {
			if err := os.WriteFile(at, b, 0o700); err != nil {
				return err
			}
			x.New = ready.File{Path: at, Sum: file.Unpacked.Sum}
		} else {
			x.Program = ready.File{Path: at, Sum: file.Unpacked.Sum}
		}
	}
	list, err := ready.Of(of)
	if err != nil {
		return err
	}
	x.Release = &list
	if err := ready.Saw(dir, l.Number); err != nil {
		return err
	}
	return x.Write(dir)
}

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func TestAReleaseIsFoundAndPutReady(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	x := h.found("a newer release", foundReady)
	if x.Version != newer || x.At == 0 || x.Busy || !x.On {
		t.Errorf("Settings hears %+v", x)
	}
	if o := h.a.offered(); o == nil || o.List == nil || o.List.Version != newer {
		t.Errorf("there is no button: %+v", o)
	}
	want := []string{signed, fileAt(newer, ready.ForUpdate), fileAt(newer, ready.ForApp)}
	if ready.System == "windows/amd64" {
		want = append(want, fileAt(newer, ready.ForAdmin))
	}
	if got := h.paths(); !slices.Equal(got, want) {
		t.Errorf("it asked for %q, want only what this computer needs: %q", got, want)
	}
	if got, want := h.there(), []string{newer + "/release.signed", newer + "/workmate" + exe(), newer + "/workmate-update" + exe(), "seen.json"}; !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("there is %q, want %q", got, want)
	}
	// It is there, so nothing is fetched or started for it again.
	h.found("the same one", foundReady)
	if got := h.paths(); !slices.Equal(got, []string{signed}) || h.ran.Load() != 1 {
		t.Errorf("the second look asked for %q, and started it %d times", got, h.ran.Load())
	}
	// A newer one takes its place.
	h.releases("2026.12.29")
	h.found("one that is newer still", foundReady)
	for _, f := range h.there() {
		if strings.HasPrefix(f, newer) {
			t.Errorf("%s is still there", f)
		}
	}
	if o := h.a.offered(); o == nil || o.List.Version != "2026.12.29" {
		t.Errorf("the button is for %+v", o)
	}
	// This is what runs after the update.
	server.Release = "2026.12.29"
	h.found("the one that runs", foundNewest)
}

// A computer with its work on a server needs the image for that too.
func TestAReleaseBringsTheServer(t *testing.T) {
	h := newGitHub(t)
	if err := h.a.keep(func(c *Config) { c.Home = HomeServer }); err != nil {
		t.Fatal(err)
	}
	h.releases(newer)
	h.found("a newer release", foundReady)
	if got := h.paths(); !slices.Contains(got, fileAt(newer, ready.ForServer)) {
		t.Errorf("it asked for %q", got)
	}
}

func TestARequestSaysNothingOfThisComputer(t *testing.T) {
	h := newGitHub(t)
	h.set(func(w http.ResponseWriter, r *http.Request) bool {
		http.SetCookie(w, &http.Cookie{Name: "who", Value: "this one", Path: "/"})
		if !strings.HasPrefix(r.URL.Path, "/moved") {
			http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusFound)
			return true
		}
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/moved")
		h.mu.Lock()
		b := h.files[r.URL.Path]
		h.mu.Unlock()
		w.Write(b)
		return true
	})
	h.releases(newer)
	h.found("a release that is somewhere else at GitHub", foundReady)
	h.found("again", foundReady)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.asked) < 8 {
		t.Fatalf("only %d requests", len(h.asked))
	}
	for _, r := range h.asked {
		if r.Method != "GET" || r.URL.RawQuery != "" || r.ContentLength > 0 || len(r.Header) != 1 || r.Header.Get("User-Agent") != "workmate" {
			t.Errorf("%s %s says %v", r.Method, r.URL, r.Header)
		}
	}
}

// Whatever is not proved is refused and gone, and none of it was started, written or named.
func TestAReleaseThatIsNotProvedIsRefused(t *testing.T) {
	_, other, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	app := fileAt(newer, ready.ForApp)
	// raw signs what release.Sign itself would refuse.
	raw := func(h *gitHub, change func(*release.List)) {
		l := h.lists(newer)
		change(l)
		body, _ := json.Marshal(l)
		b := append([]byte("workmate release 1\n"), body...)
		h.lays(signed, append(fmt.Appendf(nil, "workmate release 1 test %s\n", base64.StdEncoding.EncodeToString(ed25519.Sign(h.key, b))), body...))
	}
	of := func(l *release.List, use string) *release.File {
		return &l.Files[slices.IndexFunc(l.Files, func(f release.File) bool { return f.For == use })]
	}
	for _, c := range []struct {
		name  string
		named bool // the list is right, so the version may be shown
		why   refusal
		makes func(h *gitHub)
	}{
		{"not signed", false, notProved, func(h *gitHub) { b, _ := json.Marshal(h.lists(newer)); h.lays(signed, b) }},
		{"another key", false, notProved, func(h *gitHub) { h.signs(h.lists(newer), other) }},
		{"another repository", false, notProved, func(h *gitHub) { raw(h, func(l *release.List) { l.Repo = "somebody/else" }) }},
		{"a name with a path", false, notProved, func(h *gitHub) { raw(h, func(l *release.List) { of(l, ready.ForApp).Name = "../../config.json" }) }},
		{"a list that changed", false, notProved, func(h *gitHub) {
			h.releases(newer)
			b := bytes.Clone(h.files[signed])
			b[len(b)-3] ^= 1
			h.lays(signed, b)
		}},
		{"a list that is too large", false, "it is larger than it may be", func(h *gitHub) { h.lays(signed, make([]byte, release.MaxList+1)) }},
		{"a list without an end", false, "it is larger than it may be", func(h *gitHub) {
			h.set(func(w http.ResponseWriter, r *http.Request) bool {
				for w.(http.Flusher).Flush(); r.Context().Err() == nil; {
					if _, err := w.Write(make([]byte, 64<<10)); err != nil {
						break
					}
				}
				return true
			})
		}},
		{"a file that changed", true, notProved, func(h *gitHub) {
			h.releases(newer)
			b := bytes.Clone(h.files[app])
			b[len(b)/2] ^= 1
			h.lays(app, b)
		}},
		{"a file that is too large", true, "it is larger than it may be", func(h *gitHub) { h.releases(newer); h.lays(app, append(bytes.Clone(h.files[app]), 0)) }},
		{"a file that is too large and does not say so", true, "it is larger than it may be", func(h *gitHub) {
			h.releases(newer)
			h.set(func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != app {
					return false
				}
				w.(http.Flusher).Flush()
				w.Write(append(bytes.Clone(h.files[app]), 0))
				return true
			})
		}},
		{"a file that is smaller than it says", true, notProved, func(h *gitHub) { h.releases(newer); h.lays(app, h.files[app][:20]) }},
		{"a file with something else in it", true, notProved, func(h *gitHub) {
			l := h.lists(newer)
			pack := packs(t, []byte("something else"))
			of(l, ready.ForApp).Content = contentOf(pack)
			h.lays(app, pack)
			h.signs(l, h.key)
		}},
		{"a file with more in it", true, notProved, func(h *gitHub) {
			l := h.lists(newer)
			of(l, ready.ForApp).Unpacked.Size--
			h.signs(l, h.key)
		}},
		{"a file that nobody can keep in memory", true, "its files are too large", func(h *gitHub) {
			l := h.lists(newer)
			of(l, ready.ForUpdate).Size = maxPacked + 1
			h.signs(l, h.key)
		}},
		{"older than the one that runs", true, olderOne, func(h *gitHub) { h.releases("2026.12.19") }},
		{"older than one that was proved", true, olderOne, func(h *gitHub) {
			if err := os.MkdirAll(h.in(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := ready.Saw(h.a.opt.Dir, 2026122802); err != nil {
				t.Fatal(err)
			}
			h.releases(newer)
		}},
		{"a list from another host", false, offGitHub, func(h *gitHub) { h.leads(signed) }},
		{"a file from another host", true, offGitHub, func(h *gitHub) { h.releases(newer); h.leads(app) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newGitHub(t)
			h.t = t
			c.makes(h)
			was := h.seen()
			x := h.found(c.name, foundRefused)
			if x.Why != string(c.why) || (x.Version != "") != c.named {
				t.Errorf("Settings hears %+v, want %q", x, c.why)
			}
			if n := h.ran.Load(); n > 0 {
				t.Errorf("it was started %d times", n)
			}
			for _, f := range h.there() {
				if f != release.Seen {
					t.Errorf("%s is still there", f)
				}
			}
			if o, err := ready.Read(h.a.opt.Dir); o != nil || err != nil {
				t.Errorf("it was put ready: %+v, %v", o, err)
			}
			if now := h.seen(); now != was {
				t.Errorf("the highest number went from %d to %d", was, now)
			}
		})
	}
}

// leads sends who asks for this to another server on this computer.
func (h *gitHub) leads(path string) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	h.t.Cleanup(func() {
		if other.Close(); reached {
			h.t.Error("the other server was asked")
		}
	})
	h.set(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != path {
			return false
		}
		http.Redirect(w, r, other.URL+path, http.StatusFound)
		return true
	})
}

// What is refused takes nothing away of a release that is ready.
func TestWhatIsReadyStaysWhenANewerOneIsRefused(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	h.found("a release", foundReady)
	h.releases("2026.12.29")
	h.lays(fileAt("2026.12.29", ready.ForApp), []byte("something else"))
	h.found("a changed file", foundRefused)
	if o := h.a.offered(); o == nil || o.List.Version != newer {
		t.Errorf("the button is for %+v", o)
	}
	if h.seen() != 2026122801 {
		t.Errorf("the highest number is %d", h.seen())
	}
}

// Where a request may go on to, from GitHub and from the server of a test.
func TestARequestOnlyGoesToGitHub(t *testing.T) {
	const real = "https://github.com/leonx03/workmate/releases/latest/download/release.signed"
	for _, c := range []struct {
		from, to string
		may      bool
	}{
		{real, "https://github.com/leonx03/workmate/releases/download/2026.12.28/release.signed", true},
		{real, "https://release-assets.githubusercontent.com/a?b=c", true},
		{real, "https://objects.githubusercontent.com:443/a", true},
		{real, "http://github.com/a", false},
		{real, "http://release-assets.githubusercontent.com/a", false},
		{real, "https://github.com:8443/a", false},
		{real, "https://github.com.example.com/a", false},
		{real, "https://notgithub.com/a", false},
		{real, "https://evilgithubusercontent.com/a", false},
		{real, "https://githubusercontent.com.example.com/a", false},
		{real, "https://user@github.com/a", false},
		{real, "https://127.0.0.1/a", false},
		{real, "http://127.0.0.1/a", false},
		{"http://127.0.0.1:9/a", "http://127.0.0.1:9/b", true},
		{"http://127.0.0.1:9/a", "http://127.0.0.1:8/b", false},
		{"http://127.0.0.1:9/a", "http://localhost:9/b", false},
	} {
		from, err1 := url.Parse(c.from)
		to, err2 := url.Parse(c.to)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if got := maySend(from, to); got != c.may {
			t.Errorf("from %s to %s: %v", c.from, c.to, got)
		}
	}
}

// What people get looks only at GitHub, whatever is in the environment. For now it does
// not look at all, and Settings has no line for it.
func TestTheRealAppLooksOnlyAtGitHub(t *testing.T) {
	for _, name := range []string{"WORKMATE_RELEASES", "WORKMATE_ADDRESS", "WORKMATE_KEYS", "WORKMATE_LOOKS"} {
		t.Setenv(name, "http://127.0.0.1:9/")
	}
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, FindsReleases: true}) // as cmd/workmate does; it never runs here
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	if at, err := a.releases.address(); err != nil || at != "https://github.com/leonx03/workmate/releases/latest/download/release.signed" {
		t.Errorf("it looks at %s, %v", at, err)
	}
	_, noKey := release.Trusted()
	if want := release.Looks && noKey == nil; a.releases.on != want {
		t.Errorf("it looks: %v", a.releases.on)
	}
	b, err := os.ReadFile("releases.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"Getenv", "LookupEnv", "Environ", "InsecureSkipVerify"} {
		if bytes.Contains(b, []byte(word)) {
			t.Errorf("releases.go has %s in it", word)
		}
	}
	if a.releases.on {
		return
	}
	if a.releaseState() != nil || a.LookNow() == nil || a.SetUpdates(false) == nil {
		t.Error("a build that does not look has something of it")
	}
	a.watchReleases(context.Background()) // ends at once
	w := httptest.NewRecorder()
	a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(w, httptest.NewRequest("GET", "/app/status", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), `"releases"`) {
		t.Errorf("Settings hears of releases: %d %s", w.Code, w.Body)
	}
}

// An app that a test makes has the real address, and with a key in this build it would ask
// GitHub. So it only looks if it is told to.
func TestOnlyTheRealAppLooks(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := ready.Keys
	defer func() { ready.Keys = keys }()
	ready.Keys = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }
	for _, looks := range []bool{true, false} {
		var r releases
		if r.open(looks); r.on != looks {
			t.Errorf("told %v, it looks: %v", looks, r.on)
		}
	}
}

func TestADownloadThatIsCutOffBeginsAgain(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	app := fileAt(newer, ready.ForApp)
	h.set(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != app {
			return false
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(h.files[app])))
		w.Write(h.files[app][:20])
		panic(http.ErrAbortHandler)
	})
	h.found("cut off", foundAway)
	if got, want := h.there(), []string{newer + "/update.zst"}; !slices.Equal(got, want) || h.ran.Load() > 0 || h.seen() != 0 {
		t.Errorf("there is %q, want only the whole file %q; started %d times, highest %d", got, want, h.ran.Load(), h.seen())
	}
	h.paths()
	// What lies there now is no longer what was proved, so that does not count.
	if err := os.WriteFile(h.in(newer, "update.zst"), []byte("something else"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.found("cut off, with a file that changed", foundAway)
	if got := h.paths(); !slices.Contains(got, fileAt(newer, ready.ForUpdate)) {
		t.Errorf("a file that changed was not fetched again: %q", got)
	}
	h.set(nil)
	h.found("again", foundReady)
	if got := h.paths(); slices.Contains(got, fileAt(newer, ready.ForUpdate)) || !slices.Contains(got, app) {
		t.Errorf("the second time it asked for %q", got)
	}
}

func TestAConnectionThatStandsStill(t *testing.T) {
	h := newGitHub(t)
	h.a.releases.times.Still = 50 * time.Millisecond
	h.releases(newer)
	h.set(func(w http.ResponseWriter, r *http.Request) bool {
		w.Write([]byte("wor"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return true
	})
	h.found("nothing comes", foundAway)
}

func TestAFullDisk(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	no := error(syscall.ENOSPC)
	if runtime.GOOS == "windows" {
		no = syscall.Errno(112)
	}
	h.a.releases.write = func(path string, _ []byte) error { return &os.PathError{Op: "write", Path: path, Err: no} }
	if x := h.found("a full disk", foundDisk); x.Why != "the disk is full" || x.Version != newer {
		t.Errorf("Settings hears %+v", x)
	}
	if h.ran.Load() > 0 || h.seen() != 0 || h.a.offered() != nil {
		t.Error("something of it is used")
	}
	h.a.releases.write = store.WriteFile
	h.found("with room again", foundReady)
}

func TestWithoutAConnection(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	h.found("a release", foundReady)
	at := h.a.releaseState().At
	h.hs.Close()
	if x := h.found("no connection", foundAway); x.At != at {
		t.Errorf("it answered last at %d, not %d", x.At, at)
	}
	if h.a.offered() == nil {
		t.Error("what was ready is gone")
	}
}

// handClock is one that a test sets.
type handClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *handClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *handClock) goes(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// watched runs the loop of the app with a clock of the test.
func (h *gitHub) watched() *handClock {
	c := &handClock{at: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)}
	h.a.releases.now = c.now
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.a.watchReleases(ctx); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
	eventually(h.t, "it knows when to look", func() bool {
		h.a.releases.mu.Lock()
		defer h.a.releases.mu.Unlock()
		return !h.a.releases.next.IsZero()
	})
	return c
}

// quietFor reports what was asked in a moment, in which the loop goes round many times.
func (h *gitHub) quietFor() []string {
	time.Sleep(100 * time.Millisecond)
	return h.paths()
}

func TestWhenTheAppLooks(t *testing.T) {
	h := newGitHub(t)
	c := h.watched()
	looked := func(what string) {
		t.Helper()
		eventually(t, what, func() bool { return len(h.paths()) > 0 })
		eventually(t, what+", to the end", func() bool { return !h.a.releaseState().Busy })
		h.paths()
	}
	not := func(what string) {
		t.Helper()
		if got := h.quietFor(); len(got) > 0 {
			t.Errorf("%s: it asked for %q", what, got)
		}
	}
	h.a.releases.mu.Lock()
	first := h.a.releases.next.Sub(c.now())
	h.a.releases.mu.Unlock()
	if first < 2*time.Minute || first > 10*time.Minute {
		t.Errorf("the first look comes after %s", first)
	}
	c.goes(2*time.Minute - time.Second)
	not("before 2 minutes")
	c.goes(8*time.Minute + time.Second)
	looked("the first look") // there is no release, which is a failure
	c.goes(time.Hour - time.Second)
	not("within an hour after a failure")
	h.releases(runs0)
	c.goes(time.Second)
	looked("an hour after a failure")
	c.goes(6*time.Hour - time.Second)
	not("within 6 hours")
	c.goes(time.Second)
	looked("after 6 hours")
	// The computer slept for three days: the clock goes on and the timers did not.
	c.goes(72 * time.Hour)
	looked("after a long sleep")
	c.goes(-1000 * time.Hour)
	looked("a clock that was set back")

	press := func(want int) {
		t.Helper()
		if code := atWindow(h.a, "POST", "/app/releases/look", nil); code != want {
			t.Errorf("Look now gives %d, want %d", code, want)
		}
	}
	press(400)
	not("Look now within a minute")
	c.goes(time.Minute)
	press(204)
	looked("Look now")
	press(400)
}

func TestSwitchedOff(t *testing.T) {
	h := newGitHub(t)
	c := h.watched()
	set := func(on bool) {
		t.Helper()
		if code := atWindow(h.a, "POST", "/app/releases", map[string]bool{"on": on}); code != 204 {
			t.Fatalf("switching it: %d", code)
		}
	}
	h.releases(newer)
	c.goes(10 * time.Minute)
	eventually(t, "a release is ready", func() bool { return h.a.releaseState().Found == foundReady && !h.a.releaseState().Busy })
	set(false)
	eventually(t, "what was ready goes away", func() bool { return h.a.offered() == nil && h.a.Config().Updates == updatesOff })
	if got := h.there(); !slices.Equal(got, []string{release.Seen}) {
		t.Errorf("there is still %q", got)
	}
	if x := h.a.releaseState(); *x != (ReleaseState{}) {
		t.Errorf("Settings hears %+v", x)
	}
	h.paths()
	c.goes(100 * time.Hour)
	if got := h.quietFor(); len(got) > 0 {
		t.Errorf("switched off it asks for %q", got)
	}
	if code := atWindow(h.a, "POST", "/app/releases/look", nil); code != 400 {
		t.Errorf("Look now while it is off: %d", code)
	}

	// Once more, and now in the middle of the download.
	began, gone := make(chan struct{}, 1), make(chan struct{}, 1)
	h.set(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != fileAt(newer, ready.ForApp) {
			return false
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(h.files[r.URL.Path])))
		w.Write(h.files[r.URL.Path][:20])
		w.(http.Flusher).Flush()
		began <- struct{}{}
		<-r.Context().Done()
		gone <- struct{}{}
		return true
	})
	ran := h.ran.Load()
	set(true)
	<-began
	eventually(t, "Settings shows how far it is", func() bool {
		x := h.a.releaseState()
		return x.Found == foundFetch && x.Busy && x.Version == newer && x.Got > 0 && x.Got < x.All
	})
	set(false)
	select {
	case <-gone:
	case <-time.After(inTime):
		t.Fatal("the download goes on")
	}
	eventually(t, "it is off", func() bool { return h.a.Config().Updates == updatesOff })
	if got := h.there(); !slices.Equal(got, []string{release.Seen}) || h.ran.Load() != ran || h.a.releaseState().Found != "" {
		t.Errorf("there is still %q, and Settings hears %+v", got, h.a.releaseState())
	}
}

// What a person built and put ready does not come from there, so it stays.
func TestSwitchedOffLeavesAnOwnBuild(t *testing.T) {
	h := newGitHub(t)
	x := h.ownOffer()
	if err := h.a.SetUpdates(false); err != nil {
		t.Fatal(err)
	}
	h.a.endReleases()
	if o := h.a.offered(); o == nil || o.ID != x.ID || h.a.Config().Updates != updatesOff {
		t.Errorf("got %+v, %s", o, h.a.Config().Updates)
	}
}

// ownOffer puts this program itself ready, as an own build script does.
func (h *gitHub) ownOffer() ready.Offer {
	h.t.Helper()
	self, err := os.Executable()
	if err != nil {
		h.t.Fatal(err)
	}
	fresh := filepath.Join(h.t.TempDir(), "new")
	if err := os.WriteFile(fresh, []byte("an own build"), 0o700); err != nil {
		h.t.Fatal(err)
	}
	f, err := ready.Of(fresh)
	if err != nil {
		h.t.Fatal(err)
	}
	x := ready.Offer{ID: store.NewID(), At: 5, App: ready.File{Path: self}, New: f, Program: f, Dir: h.t.TempDir()}
	if err := x.Write(h.a.opt.Dir); err != nil {
		h.t.Fatal(err)
	}
	return x
}

// Before somebody chose where the work is, nothing is asked, whatever the clock says.
func TestNobodyChoseYetAsksNothing(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	if err := h.a.keep(func(c *Config) { c.Home = HomeAsk }); err != nil {
		t.Fatal(err)
	}
	c := h.watched()
	c.goes(100 * time.Hour)
	if err := h.a.LookNow(); err == nil {
		t.Error("Look now works")
	}
	h.a.lookOnce(context.Background())
	if got := h.quietFor(); len(got) > 0 {
		t.Errorf("it asked for %q", got)
	}
	if err := h.a.keep(func(c *Config) { c.Home = HomeHere }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it looks once somebody chose", func() bool { return len(h.paths()) > 0 })
}

func TestAnOwnBuildAndARelease(t *testing.T) {
	h := newGitHub(t)
	server.Release = ""
	l := h.releases(newer)
	h.a.releases.build = func() release.Build { return release.Build{} }
	h.found("a build that does not know its time", foundNoTime)
	if got := h.paths(); len(got) > 0 {
		t.Errorf("it asked for %q", got)
	}
	at := l.Time.Add(time.Hour)
	h.a.releases.build = func() release.Build { return release.Build{Time: at} }
	if x := h.found("a build that is newer", foundOwn); x.Own != at.UnixMilli() {
		t.Errorf("Settings hears %+v", x)
	}
	at = l.Time.Add(-time.Hour)
	var args []string
	h.a.releases.run = func(ctx context.Context, program ready.File, words ...string) (string, error) {
		args = words
		return h.readies(ctx, program, words...)
	}
	h.found("a build that is older", foundReady)
	if slices.Contains(args, "-running") {
		t.Errorf("it is started with %q", args)
	}
}

// An own build that was put ready stays if the release is not newer. The program of the
// release says so where this app cannot know it.
func TestAnOwnBuildThatIsReady(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	own := h.ownOffer()
	h.a.releases.run = func(context.Context, ready.File, ...string) (string, error) {
		return "What was put ready before is newer than this release, so that stays.", nil
	}
	h.found("an own build that is newer", foundStays)
	if o := h.a.offered(); o == nil || o.ID != own.ID {
		t.Errorf("the button is for %+v", o)
	}
}

// While an update is busy, what is ready and its files stay as they are.
func TestAnUpdateThatIsNotOver(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	h.found("a release", foundReady)
	was, files := h.a.offered(), h.there()
	h.releases("2026.12.29")
	same := func(what string) {
		t.Helper()
		if o, err := ready.Read(h.a.opt.Dir); err != nil || o == nil || o.ID != was.ID || !slices.Equal(h.there(), files) {
			t.Errorf("%s: what is ready changed: %+v, %v, %q", what, o, err, h.there())
		}
	}
	for _, step := range []string{"", ready.Waits, "server", stepApp, stepBack, ready.Over} {
		if step != "" { // else it runs, and wrote nothing down yet
			h.went(ready.Went{Began: 1, Step: step, Offer: was.ID})
		}
		free := h.updaterRuns()
		h.paths()
		h.found(step, foundBusy)
		if got := h.paths(); len(got) > 0 {
			t.Errorf("%s: it asked for %q", step, got)
		}
		same(step)
		if err := h.a.SetUpdates(false); err != nil {
			t.Fatal(err)
		}
		h.a.endReleases()
		same(step + ", and it is switched off")
		if h.a.Config().Updates != updatesEnd {
			t.Errorf("%s: it forgets that something has to go", step)
		}
		if err := h.a.SetUpdates(true); err != nil {
			t.Fatal(err)
		}
		free()
	}
	h.found("the update is over", foundReady)
	if o := h.a.offered(); o == nil || o.List.Version != "2026.12.29" {
		t.Errorf("the button is for %+v", o)
	}
}

// The same if it begins while a newer release is being fetched. That update has to find its
// own release as the highest one still, or it would stop.
func TestAnUpdateBeginsDuringADownload(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	h.found("a release", foundReady)
	was := h.a.offered()
	h.releases("2026.12.29")
	h.set(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == fileAt("2026.12.29", ready.ForApp) {
			h.a.update.mu.Lock()
			h.a.update.begun, h.a.update.which = time.Now(), was.ID
			h.a.update.mu.Unlock()
		}
		return false
	})
	h.found("an update began", foundBusy)
	if o := h.a.offered(); o == nil || o.ID != was.ID || h.ran.Load() != 1 || h.seen() != 2026122801 {
		t.Errorf("the update is for %+v, the program ran %d times, and the highest is %d", o, h.ran.Load(), h.seen())
	}
}

// And a person cannot begin one while the program of the release changes what is ready.
func TestNoUpdateBeginsWhileAReleaseIsPutReady(t *testing.T) {
	h := newGitHub(t)
	h.releases(newer)
	own := h.ownOffer()
	h.a.releases.run = func(ctx context.Context, program ready.File, args ...string) (string, error) {
		if err := h.a.beginUpdate(false, "", own.ID); !errors.Is(err, errPutting) {
			t.Errorf("pressing Update gives %v", err)
		}
		return h.readies(ctx, program, args...)
	}
	h.found("a release", foundReady)
	if err := h.a.beginUpdate(false, "", own.ID); !errors.Is(err, errNoOffer) {
		t.Errorf("pressing it after that gives %v", err)
	}
}

// The program itself is started, with a list and files that this app proved. One that says
// no is heard, and its files wait for the next look.
func TestTheProgramOfAReleaseIsStarted(t *testing.T) {
	h := newGitHub(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	fast, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		t.Fatal(err)
	}
	pack := fast.EncodeAll(program, nil)
	l := h.lists(newer)
	f := &l.Files[slices.IndexFunc(l.Files, func(f release.File) bool { return f.For == ready.ForUpdate })]
	open := contentOf(program)
	f.Content, f.Unpacked = contentOf(pack), &open
	h.lays(fileAt(newer, ready.ForUpdate), pack)
	h.signs(l, h.key)
	h.a.releases.run = func(ctx context.Context, program ready.File, args ...string) (string, error) {
		return program.Run(ctx, args...)
	}

	x := h.found("a server that does not fit", foundUnfit)
	if x.Why != updateSaysNo || x.Version != newer {
		t.Errorf("Settings hears %+v", x)
	}
	h.paths()
	if err := os.WriteFile(filepath.Join(h.a.opt.Dir, "fits"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.found("now it fits", foundReady)
	if got := h.paths(); !slices.Equal(got, []string{signed}) {
		t.Errorf("it fetched the files once more: %q", got)
	}
	b, err := os.ReadFile(filepath.Join(h.a.opt.Dir, "words"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-ready", "-release", h.in(newer, release.Signed), "-app", self, "-settings", h.a.opt.Dir, "-running", runs0}
	if got := strings.Split(string(b), "\n"); !slices.Equal(got, want) {
		t.Errorf("it is started with %q, want %q", got, want)
	}
}

const updateSaysNo = "Nothing was put ready: the server in Docker was not made here."

// actsAsUpdate is the program of a release, as this test itself under that name.
func actsAsUpdate(args []string) int {
	dir := args[slices.Index(args, "-settings")+1]
	if os.WriteFile(filepath.Join(dir, "words"), []byte(strings.Join(args, "\n")), 0o600) != nil {
		return 1
	}
	if _, err := os.Stat(filepath.Join(dir, "fits")); err != nil {
		fmt.Println(updateSaysNo + "\nWhat was put ready before was not touched.")
		return 2
	}
	if err := putsReady(args); err != nil {
		fmt.Println(err)
		return 1
	}
	return 0
}
