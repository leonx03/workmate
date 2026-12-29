package ready

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/release"
)

// signs is a release with these two programs, by a key that only this test has.
func signs(t *testing.T, key ed25519.PrivateKey, version, app, update string) []byte {
	t.Helper()
	n, err := release.Number(version)
	if err != nil {
		t.Fatal(err)
	}
	of := func(s string) release.Content { return release.Content{Size: int64(len(s)), Sum: sumOf([]byte(s))} }
	plain, helper := of(app), of(update)
	b, err := release.Sign(release.List{Repo: release.Repo, Version: version, Number: n, Commit: strings.Repeat("c", 40), Time: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
		News: []release.News{{Version: version, New: []string{"A button"}}}, Files: []release.File{
			{Name: "app", For: ForApp, System: System, Content: plain},
			{Name: "app.zst", For: ForApp, System: System, Content: of("packed"), Unpacked: &plain},
			{Name: "update.zst", For: ForUpdate, System: System, Content: of("packed too"), Unpacked: &helper},
		}}, "test", key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAReleaseIsProvedAtEachLook(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	Keys = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }
	defer func() { Keys = release.Trusted }()
	dir := t.TempDir()
	puts := func(name string, b []byte) File {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
		return File{filepath.Join(dir, name), sumOf(b)}
	}
	good := signs(t, key, "2026.12.28", "new", "program")
	list := puts("release.signed", good)
	x := Offer{ID: "a", App: File{Path: "app"}, New: puts("new", []byte("new")), Program: puts("program", []byte("program")), Release: &list}
	write := func(x Offer) {
		t.Helper()
		if err := x.Write(dir); err != nil {
			t.Fatal(err)
		}
	}
	write(x)
	got, err := Read(dir)
	if err != nil || got.List == nil || got.List.Version != "2026.12.28" || got.List.News[0].New[0] != "A button" {
		t.Fatalf("%+v %v", got, err)
	}
	if b, _ := os.ReadFile(Path(dir)); strings.Contains(string(b), "A button") {
		t.Errorf("text that nobody signed is beside the list: %s", b)
	}

	refused := func(what, want string) {
		t.Helper()
		if got, err := Read(dir); got != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %+v, %v, want %q", what, got, err, want)
		}
	}
	changed := append([]byte{}, good...)
	changed[len(changed)-3] ^= 1
	puts("release.signed", changed)
	refused("a list that changed", "not signed")
	list = puts("release.signed", changed) // also with the hash that goes with it
	write(x)
	refused("a list that changed, with its hash", "not signed")
	list = puts("release.signed", signs(t, other, "2026.12.28", "new", "program"))
	write(x)
	refused("a list with another key", "not signed")
	puts("release.signed", signs(t, key, "2026.12.29", "new", "program"))
	refused("a list that was put in its place", "changed after")
	list = puts("release.signed", signs(t, key, "2026.12.29", "newer", "program"))
	write(x)
	refused("a list of another version", "not in the release")
	list = puts("release.signed", signs(t, key, "2026.12.29", "program", "new"))
	write(x)
	refused("the two programs the other way round", "not in the release")
	puts("release.signed", make([]byte, release.MaxList+1))
	refused("a list that is too large", "too large")
	os.Remove(list.Path)
	refused("no list", "")

	list = puts("release.signed", good)
	write(x)
	Keys = release.Trusted
	if k, _ := release.Trusted(); k == nil {
		refused("a build without a key", "no key")
	}
	// One that is refused can still be taken away.
	if err := Drop(dir, func(x Offer) bool { return x.ID == "a" }); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(Path(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Error("it is still there")
	}
	list.Sum = ""
	write(x)
	refused("a list without a hash", "not whole")
	x.Release, x.Docker = nil, true // the image of a server that nobody signed
	write(x)
	refused("a server in Docker without a release", "not whole")
}

func TestTheHighestThatWasProved(t *testing.T) {
	dir := t.TempDir()
	if n, err := Seen(dir); n != 0 || err != nil {
		t.Fatalf("nothing was proved: %d %v", n, err)
	}
	if err := os.MkdirAll(Releases(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, x := range [][2]int64{{2026122801, 2026122801}, {2026122701, 2026122801}, {2026122802, 2026122802}} {
		if err := Saw(dir, x[0]); err != nil {
			t.Fatal(err)
		}
		if n, err := Seen(dir); n != x[1] || err != nil {
			t.Errorf("after %d: %d %v", x[0], n, err)
		}
	}
	at := func(n int64) Offer { return Offer{List: &release.List{Number: n}} }
	now := release.Build{Number: 2026122701}
	for n, want := range map[int64]error{2026122801: release.ErrOld, 2026122802: nil, 2026122803: nil} {
		if err := at(n).Newer(dir, now); !errors.Is(err, want) {
			t.Errorf("%d: %v", n, err)
		}
	}
	if err := (Offer{}).Newer(dir, release.Build{}); err != nil {
		t.Errorf("what a person built: %v", err)
	}
	for _, text := range []string{"", "{", "{}", `{"number":-1}`} {
		os.WriteFile(filepath.Join(Releases(dir), release.Seen), []byte(text), 0o600)
		if err := at(2026122803).Newer(dir, now); err == nil {
			t.Errorf("%q: nobody knows what was proved, and it is allowed", text)
		}
		if err := Saw(dir, 2026122803); err == nil {
			t.Errorf("%q was written over", text)
		}
	}
}

// oldOffer is what an app from before releases knows of it.
type oldOffer struct {
	ID                string
	App, New, Program File
}

func TestAnOlderAppReadsARelease(t *testing.T) {
	list := File{"release.signed", "c"}
	b, _ := json.Marshal(Offer{ID: "a", App: File{Path: "app"}, New: File{"new", "a"}, Program: File{"program", "b"}, Release: &list})
	var x oldOffer
	if err := json.Unmarshal(b, &x); err != nil || x.ID != "a" || x.New.Sum != "a" || x.Program.Path != "program" {
		t.Errorf("%+v %v", x, err)
	}
	b, _ = json.Marshal(Offer{ID: "a"})
	if strings.Contains(string(b), "release") {
		t.Errorf("what a person built looks different: %s", b)
	}
}
