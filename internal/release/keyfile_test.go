package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// quick is only for tests, so that they take no time and no memory.
var quick = cost{Time: 1, Memory: 64, Threads: 1}

var mainWord, spareWord = []byte("a made-up password"), []byte("another made-up one")

// made has two new keys in folders of this test.
func made(t *testing.T, c cost) (mainFile, spareFile, line string) {
	t.Helper()
	mainFile, spareFile = filepath.Join(t.TempDir(), "main.key"), filepath.Join(t.TempDir(), "spare.key")
	line, err := makeKeys(mainFile, spareFile, mainWord, spareWord, c)
	if err != nil {
		t.Fatal(err)
	}
	return mainFile, spareFile, line
}

func TestKeyFile(t *testing.T) {
	mainFile, spareFile, line := made(t, quick)
	public, err := parse(line)
	if err != nil || len(public) != 2 {
		t.Fatalf("%s: %v", line, err)
	}
	for _, x := range []struct {
		name, file  string
		word, other []byte
	}{{"main", mainFile, mainWord, spareWord}, {"spare", spareFile, spareWord, mainWord}} {
		f, err := readKey(x.file)
		if err != nil || f.Name != x.name || f.Keys != line {
			t.Fatalf("%s: %+v, %v", x.name, f, err)
		}
		key, err := f.open(x.word)
		if err != nil || !public[x.name].Equal(key.Public()) {
			t.Fatalf("%s: %v", x.name, err)
		}
		for _, word := range [][]byte{x.other, nil, {}, x.word[1:], append(bytes.Clone(x.word), ' ')} {
			if key, err := f.open(word); key != nil || !errors.Is(err, errPassword) {
				t.Errorf("%s opens with %q: %v", x.name, word, err)
			}
		}
		// Without the password there is nothing of it in the file.
		b, err := os.ReadFile(x.file)
		if err != nil {
			t.Fatal(err)
		}
		for what, secret := range map[string][]byte{"password": x.word, "key": key.Seed()} {
			for _, form := range [][]byte{secret, []byte(hex.EncodeToString(secret)), []byte(base64.StdEncoding.EncodeToString(secret)), []byte(base64.RawURLEncoding.EncodeToString(secret))} {
				if bytes.Contains(b, form) {
					t.Errorf("%s: its %s is in the file", x.name, what)
				}
			}
		}
		if st, err := os.Stat(x.file); runtime.GOOS != "windows" && (err != nil || st.Mode().Perm() != 0o600) {
			t.Errorf("%s: others can read it: %v, %v", x.name, st.Mode(), err)
		}
	}
	a, _ := readKey(mainFile)
	b, _ := readKey(spareFile)
	if bytes.Equal(a.Salt, b.Salt) || bytes.Equal(a.Nonce, b.Nonce) {
		t.Error("two files have the same salt or nonce")
	}
}

// Each change of the file shows, also of what can be read without the password.
func TestAChangedKeyFile(t *testing.T) {
	file, _, _ := made(t, quick)
	_, _, others := made(t, quick)
	for what, change := range map[string]func(*keyFile){
		"name": func(f *keyFile) { f.Name = "spare" },
		"keys": func(f *keyFile) { f.Keys = others },
		"the other key": func(f *keyFile) {
			own, _, _ := strings.Cut(f.Keys, ",")
			_, other, _ := strings.Cut(others, ",")
			f.Keys = own + "," + other
		},
		"time":     func(f *keyFile) { f.Cost.Time++ },
		"memory":   func(f *keyFile) { f.Cost.Memory *= 2 },
		"threads":  func(f *keyFile) { f.Cost.Threads++ },
		"salt":     func(f *keyFile) { f.Salt[0] ^= 1 },
		"nonce":    func(f *keyFile) { f.Nonce[0] ^= 1 },
		"sealed":   func(f *keyFile) { f.Sealed[0] ^= 1 },
		"its end":  func(f *keyFile) { f.Sealed[len(f.Sealed)-1] ^= 1 },
		"no form":  func(f *keyFile) { f.Form = "" },
		"no time":  func(f *keyFile) { f.Cost.Time = 0 },
		"all RAM":  func(f *keyFile) { f.Cost.Memory = 1 << 31 },
		"no salt":  func(f *keyFile) { f.Salt = nil },
		"no nonce": func(f *keyFile) { f.Nonce = nil },
		"cut off":  func(f *keyFile) { f.Sealed = f.Sealed[:20] },
	} {
		f, err := readKey(file)
		if err != nil {
			t.Fatal(err)
		}
		change(f)
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(t.TempDir(), "x.key")
		if err := os.WriteFile(other, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if f, err = readKey(other); err == nil {
			var key ed25519.PrivateKey
			if key, err = f.open(mainWord); key != nil {
				t.Errorf("%s: it still opens", what)
			}
		}
		if err == nil {
			t.Errorf("%s: no error", what)
		}
	}
}

func TestAKeyIsNeverOverwritten(t *testing.T) {
	for _, exists := range []string{"main.key", "spare.key"} {
		dir := t.TempDir()
		at := filepath.Join(dir, exists)
		if err := os.WriteFile(at, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if line, err := makeKeys(filepath.Join(dir, "main.key"), filepath.Join(dir, "spare.key"), mainWord, spareWord, quick); err == nil || line != "" {
			t.Errorf("%s was there: %q, %v", exists, line, err)
		}
		if b, err := os.ReadFile(at); err != nil || string(b) != "mine" {
			t.Errorf("%s changed: %q, %v", exists, b, err)
		}
		if all, err := os.ReadDir(dir); err != nil || len(all) != 1 {
			t.Errorf("%s was there: half of the keys is left: %v, %v", exists, all, err)
		}
	}
}

func TestNoKeyInARepository(t *testing.T) {
	mkdir := func(parts ...string) string {
		dir := filepath.Join(parts...)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	root := t.TempDir()
	inside := []string{mkdir(root, "a", ".git"), mkdir(root, "a"), mkdir(root, "a", "b", "c")}
	worktree := mkdir(root, "tree", "in")
	if err := os.WriteFile(filepath.Join(root, "tree", ".git"), []byte("gitdir: x"), 0o600); err != nil {
		t.Fatal(err)
	}
	bare := mkdir(root, "bare", "objects")
	if err := os.WriteFile(filepath.Join(root, "bare", "HEAD"), []byte("ref: x"), 0o600); err != nil {
		t.Fatal(err)
	}
	inside = append(inside, worktree, bare, filepath.Join(root, "not there"))
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "a", "b"), link); err == nil {
		inside = append(inside, link)
	} else if runtime.GOOS != "windows" { // there it needs a right
		t.Fatal(err)
	}
	for _, dir := range inside {
		if !inRepository(dir) {
			t.Errorf("%s counts as outside", dir)
		}
		at := filepath.Join(dir, "x.key")
		if err := writeKey(at, []byte("x")); !errors.Is(err, errInside) {
			t.Errorf("%s: %v", dir, err)
		}
		if _, err := os.Lstat(at); err == nil {
			t.Errorf("%s: it was written", dir)
		}
	}
	if dir := mkdir(root, "free"); inRepository(dir) {
		t.Errorf("%s counts as inside", dir)
	}
}

// Only this one uses what a real key does.
func TestTheRealCost(t *testing.T) {
	if c := usualCost; !c.right() || c.Memory < 64<<10 || c.Time < 3 {
		t.Fatalf("too little: %+v", c)
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	line := "main:" + base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	b, err := seal("main", line, key, mainWord, usualCost)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "x.key")
	if err := writeKey(file, b); err != nil {
		t.Fatal(err)
	}
	f, err := readKey(file)
	if err != nil || f.Cost != usualCost {
		t.Fatalf("%+v, %v", f, err)
	}
	if got, err := f.open(mainWord); err != nil || !got.Equal(key) {
		t.Errorf("%v", err)
	}
}
