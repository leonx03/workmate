package madeup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/release"
)

// GitHub stands in the place of the real one for a program that was built with its address.
// It is on this computer only, and has one release at a time.
type GitHub struct {
	t  testing.TB
	at string

	mu    sync.Mutex
	files map[string][]byte // by the whole path
	asked []string
}

const (
	latest = "/releases/latest/download/"
	named  = "/releases/download/"
)

// NewGitHub gives one without a release.
func NewGitHub(t testing.TB) *GitHub {
	g := &GitHub{t: t, files: map[string][]byte{}}
	hs := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(hs.Close)
	g.at = hs.URL
	return g
}

// Address is where a program has to look.
func (g *GitHub) Address() string { return g.at + latest + release.Signed }

func (g *GitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.asked = append(g.asked, r.URL.Path)
	b, ok := g.files[r.URL.Path]
	g.mu.Unlock()
	if r.UserAgent() != "workmate" || r.Header.Get("Cookie")+r.Header.Get("Authorization")+r.Header.Get("Referer") != "" {
		g.t.Errorf("a request for %s says more than it may: %q", r.URL.Path, r.Header)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

// Asked gives the paths that were asked for since the last time.
func (g *GitHub) Asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := g.asked
	g.asked = nil
	return list
}

// Key signs made-up releases. Its private half is only in the memory of the test.
type Key struct {
	Name    string
	private ed25519.PrivateKey
}

// NewKey makes another one each time, also for the same name.
func NewKey(t testing.TB, name string) Key {
	t.Helper()
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return Key{name, private}
}

// Public is the key as a build trusts it.
func (k Key) Public() string {
	return k.Name + ":" + base64.StdEncoding.EncodeToString(k.private.Public().(ed25519.PublicKey))
}

// Program is one file of a release, not packed yet.
type Program struct {
	For, System string // as in release.File
	Bytes       []byte
}

// Publish takes the place of the release that is there. The release is of now, so it is newer
// than each build of a commit.
func (g *GitHub) Publish(key Key, version string, programs ...Program) {
	g.t.Helper()
	number, err := release.Number(version)
	if err != nil {
		g.t.Fatal(err)
	}
	l := release.List{Repo: release.Repo, Version: version, Number: number, Commit: strings.Repeat("a", 40), Time: time.Now().UTC().Truncate(time.Second),
		News: []release.News{{Version: version, New: []string{"something made up for " + version}}}, Files: make([]release.File, len(programs))}
	packs, errs := make([][]byte, len(programs)), make([]error, len(programs))
	var wg sync.WaitGroup
	for i, p := range programs {
		wg.Go(func() {
			packs[i], errs[i] = packed.Pack(p.Bytes)
			inside := contentOf(p.Bytes)
			l.Files[i] = release.File{Name: p.For + ".zst", For: p.For, System: p.System, Content: contentOf(packs[i]), Unpacked: &inside}
		})
	}
	wg.Wait()
	files := map[string][]byte{}
	for i, f := range l.Files {
		if errs[i] != nil {
			g.t.Fatal(errs[i])
		}
		files[named+version+"/"+f.Name] = packs[i]
	}
	if files[latest+release.Signed], err = release.Sign(l, key.Name, key.private); err != nil {
		g.t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.files = files
}

func contentOf(b []byte) release.Content {
	sum := sha256.Sum256(b)
	return release.Content{Size: int64(len(b)), Sum: hex.EncodeToString(sum[:])}
}
