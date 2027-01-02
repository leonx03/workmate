package madeup

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/release"
)

// What it gives is a release as an app takes it, and only for the key that signed it.
func TestAMadeUpGitHubHasARelease(t *testing.T) {
	g := NewGitHub(t)
	get := func(path string) (int, []byte) {
		t.Helper()
		q, err := http.NewRequest(http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("User-Agent", "workmate")
		resp, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}
	if code, _ := get(g.Address()); code != http.StatusNotFound {
		t.Errorf("without a release it answers %d", code)
	}
	trusts := func(k Key) release.Keys {
		name, text, _ := strings.Cut(k.Public(), ":")
		pub, err := base64.StdEncoding.DecodeString(text)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			t.Fatalf("%s is not a key: %v", k.Public(), err)
		}
		return release.Keys{name: pub}
	}
	key, program := NewKey(t, "github"), bytes.Repeat([]byte("a program "), 1000)
	g.Publish(key, "2000.01.02", Program{"app", "linux/amd64", program}, Program{"update", "linux/amd64", []byte("another")})
	_, signed := get(g.Address())
	l, err := release.Open(signed, trusts(key))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := release.Open(signed, trusts(NewKey(t, "github"))); err == nil {
		t.Error("another key of the same name counts too")
	}
	f, err := l.Packed("app", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	path := strings.Replace(strings.TrimSuffix(g.Address(), release.Signed), "/latest/download/", "/download/2000.01.02/", 1) + f.Name
	_, pack := get(path) // the address that the app makes of it
	if got, err := packed.OpenTo(pack, f.Unpacked.Size); err != nil || !bytes.Equal(got, program) || contentOf(pack) != f.Content {
		t.Errorf("the program in it is not the one that was given: %v", err)
	}
	if asked := g.Asked(); len(asked) != 3 || !slices.Contains(asked, "/releases/download/2000.01.02/app.zst") || len(g.Asked()) != 0 {
		t.Errorf("it was asked for %q", asked)
	}
	g.Publish(key, "2000.01.03", Program{"app", "linux/amd64", program})
	if code, _ := get(path); code != http.StatusNotFound {
		t.Errorf("the release of before is still there: %d", code)
	}
}
