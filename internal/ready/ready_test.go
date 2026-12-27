package ready

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWhatIsPutReady(t *testing.T) {
	dir := t.TempDir()
	if x, err := Read(dir); x != nil || err != nil {
		t.Fatalf("nothing was put ready: %+v %v", x, err)
	}
	fresh := filepath.Join(dir, "new")
	if err := os.WriteFile(fresh, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Of(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err := (Offer{ID: "a", App: File{Path: "app"}, New: f, Program: f}).Write(dir); err != nil {
		t.Fatal(err)
	}
	x, err := Read(dir)
	if err != nil || x.ID != "a" || Same(x.All()...) != nil {
		t.Fatalf("%+v %v", x, err)
	}
	if err := os.WriteFile(fresh, []byte("NEW"), 0o600); err != nil { // as long as before
		t.Fatal(err)
	}
	if err := Same(x.All()...); !errors.Is(err, ErrChanged) {
		t.Errorf("it changed: %v", err)
	}
	Drop(dir, func(x Offer) bool { return x.ID == "b" })
	if x, _ := Read(dir); x == nil {
		t.Error("another one was taken away")
	}
	if err := Drop(dir, func(x Offer) bool { return x.ID == "a" }); err != nil {
		t.Error(err)
	}
	if x, _ := Read(dir); x != nil {
		t.Error("it is still there")
	}
	// Without a hash nothing can be checked, so that is no version.
	for _, text := range []string{"{", `{"id":"a","app":{"path":"a"},"new":{"path":"b"},"program":{"path":"c","sum":"d"}}`} {
		os.WriteFile(Path(dir), []byte(text), 0o600)
		if x, err := Read(dir); x != nil || err == nil {
			t.Errorf("%s: %+v %v", text, x, err)
		}
	}
	if _, err := Of(dir); err == nil {
		t.Error("a folder is no program")
	}
}

// The app looks at it every few seconds, and on Windows nobody can replace a file that
// is open.
func TestItIsWrittenWhileTheAppReads(t *testing.T) {
	dir := t.TempDir()
	if err := (Offer{ID: "a"}).Write(dir); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func() error{func() error {
		return Offer{ID: "b", App: File{Path: "a"}, New: File{"b", "c"}, Program: File{"d", "e"}}.Write(dir)
	},
		func() error { return Drop(dir, func(Offer) bool { return true }) }} {
		f, err := os.Open(Path(dir))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(200*time.Millisecond, func() { f.Close() })
		if err := change(); err != nil {
			t.Error(err)
		}
	}
}

func TestVersion(t *testing.T) {
	for given, want := range map[string]string{"0123456789abcdef": "0123456", "v1.2": "v1.2", "two words": "", "": ""} {
		if got := Version(filepath.Join(t.TempDir(), "none"), given); got != want {
			t.Errorf("%q: %q, want %q", given, got, want)
		}
	}
}
