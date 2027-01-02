package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// pair makes a key for this test only.
func pair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func example() List {
	sum := strings.Repeat("0a", 32)
	return List{
		Repo: Repo, Version: "2026.12.28.2", Number: 2026122802, Commit: strings.Repeat("c", 40), Time: noon,
		News: []News{{Version: "2026.12.28.2", New: []string{"A <b>button</b>"}}, {Version: "2026.12.27", Fixed: []string{"A line"}}},
		Files: []File{
			{Name: "workmate.exe", For: "app", System: "windows/amd64", Content: Content{Size: 9, Sum: sum}},
			{Name: "workmate-windows.zst", For: "app", System: "windows/amd64", Content: Content{Size: 5, Sum: sum}, Unpacked: &Content{Size: 9, Sum: sum}},
		},
	}
}

// byHand writes the file without Sign, so that a change of its form fails here: apps
// that people have go on reading the form of today.
func byHand(body []byte, name string, priv ed25519.PrivateKey) []byte {
	sig := ed25519.Sign(priv, append([]byte("workmate release 1\n"), body...))
	return append([]byte("workmate release 1 "+name+" "+base64.StdEncoding.EncodeToString(sig)+"\n"), body...)
}

func raw(t *testing.T, l List) []byte {
	t.Helper()
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// refused also looks that nothing of the content comes out.
func refused(t *testing.T, what string, b []byte, keys Keys, want string) {
	t.Helper()
	l, err := Open(b, keys)
	if err == nil || l != nil {
		t.Fatalf("%s: got %+v, %v", what, l, err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("%s: got %q, want %q in it", what, err, want)
	}
}

func TestSigned(t *testing.T) {
	pub, priv := pair(t)
	spare, sparePriv := pair(t)
	keys := Keys{"main": pub, "spare": spare}
	for name, p := range map[string]ed25519.PrivateKey{"main": priv, "spare": sparePriv} {
		b, err := Sign(example(), name, p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, byHand(raw(t, example()), name, p)) {
			t.Errorf("the form is another one: %s", b)
		}
		l, err := Open(b, keys)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := raw(t, *l), raw(t, example()); !bytes.Equal(got, want) {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	// A later version may add to the list, and this one still reads it.
	more := append([]byte(`{"later":{"x":1},`), raw(t, example())[1:]...)
	if _, err := Open(byHand(more, "main", priv), keys); err != nil {
		t.Errorf("something that was added: %v", err)
	}
}

func TestNotSigned(t *testing.T) {
	pub, priv := pair(t)
	other, otherPriv := pair(t)
	keys := Keys{"main": pub}
	body := raw(t, example())
	good := byHand(body, "main", priv)
	const no = "not signed"

	refused(t, "another key under the name of ours", byHand(body, "main", otherPriv), keys, no)
	refused(t, "another key under its own name", byHand(body, "other", otherPriv), keys, no)
	refused(t, "ours under the name of the other", byHand(body, "other", priv), Keys{"main": pub, "other": other}, no)

	// Each byte of the first line, the signature and the list.
	for i := range good {
		for _, bit := range []byte{1, 0x20, 0x80} {
			b := bytes.Clone(good)
			b[i] ^= bit
			refused(t, fmt.Sprintf("byte %d with %#x", i, bit), b, keys, no)
		}
	}
	refused(t, "a byte less", good[:len(good)-1], keys, no)
	refused(t, "a byte more", append(bytes.Clone(good), '\n'), keys, no)
	refused(t, "a line end in the signature", bytes.Replace(good, []byte("=="), []byte("\r=="), 1), keys, no)
	refused(t, "a space more", bytes.Replace(good, []byte(" main "), []byte("  main "), 1), keys, no)
	refused(t, "only the list", body, keys, no)
	refused(t, "nothing", nil, keys, no)

	// The same key signed something else: the list alone, or with other words before it.
	for _, words := range []string{"", "workmate release 2\n", "workmate keys 1\n"} {
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(words), body...)))
		refused(t, "signed as "+words, append([]byte("workmate release 1 main "+sig+"\n"), body...), keys, no)
	}
}

// What is wrong in two ways says which look came first: size, signature, repository
// name, form. The number is another call, that needs a list that was proved.
func TestOrder(t *testing.T) {
	pub, priv := pair(t)
	_, otherPriv := pair(t)
	keys := Keys{"main": pub}
	l := example()
	l.Repo, l.Commit = "somebody/workmate", "x"
	refused(t, "repository before form", byHand(raw(t, l), "main", priv), keys, "another repository")
	refused(t, "signature before repository", byHand(raw(t, l), "main", otherPriv), keys, "not signed")
	refused(t, "signature before form", byHand([]byte("no JSON"), "main", otherPriv), keys, "not signed")
	refused(t, "form", byHand([]byte("no JSON"), "main", priv), keys, "form")

	l.News = []News{{Version: "2026.12.28", New: []string{strings.Repeat("x", MaxList)}}}
	refused(t, "size before signature", byHand(raw(t, l), "main", otherPriv), keys, "too large")
	l = example()
	l.News[0].New[0] += strings.Repeat("x", MaxList-len(byHand(raw(t, l), "main", priv)))
	if b, err := Sign(l, "main", priv); err != nil || len(b) != MaxList {
		t.Fatalf("one of the largest size: %d, %v", len(b), err)
	} else if _, err = Open(b, keys); err != nil {
		t.Errorf("one of the largest size: %v", err)
	}
	l.News[0].New[0] += "x"
	refused(t, "a byte too large", byHand(raw(t, l), "main", priv), keys, "too large")
	if _, err := Sign(l, "main", priv); err == nil {
		t.Error("one that is too large was signed")
	}
}

func TestForm(t *testing.T) {
	pub, priv := pair(t)
	keys := Keys{"main": pub}
	bad := map[string]func(*List){
		"another repository":      func(l *List) { l.Repo = "leonx03/workmate2" },
		"no repository":           func(l *List) { l.Repo = "" },
		"no version":              func(l *List) { l.Version = "" },
		"no such day":             func(l *List) { l.Version, l.Number = "2026.02.30", 2026023001 },
		"a number of another day": func(l *List) { l.Number++ },
		"no commit":               func(l *List) { l.Commit = "" },
		"a short commit":          func(l *List) { l.Commit = "abcdef0" },
		"no time":                 func(l *List) { l.Time = time.Time{} },
		"news without a version":  func(l *List) { l.News[1].Version = "x" },
		"no files":                func(l *List) { l.Files = nil },
		"no purpose":              func(l *List) { l.Files[0].For = "" },
		"no system":               func(l *List) { l.Files[0].System = "" },
		"no size":                 func(l *List) { l.Files[0].Size = 0 },
		"no hash":                 func(l *List) { l.Files[0].Sum = "" },
		"a hash in capitals":      func(l *List) { l.Files[0].Sum = strings.Repeat("0A", 32) },
		"no size unpacked":        func(l *List) { l.Files[1].Unpacked.Size = -1 },
		"no hash unpacked":        func(l *List) { l.Files[1].Unpacked.Sum = "00" },
		"a name twice":            func(l *List) { l.Files[1].Name = "Workmate.EXE" },
	}
	for _, name := range []string{"", ".", "..", "../workmate.exe", `..\workmate.exe`, "a/b", `a\b`, "/workmate", `C:\workmate.exe`,
		"C:workmate.exe", "workmate.exe:x", ".hidden", "-ready", "workmate.exe.", "workmate.exe ", "work\nmate", "work\x00mate", "wörkmate", strings.Repeat("a", 101),
		"NUL", "con.exe", "Aux.tar.zst", "COM1", "lpt9.zst", "seen.json", "Seen.JSON", "release.signed", "RELEASE.signed", "2026.12.28", "2026.12.28.2"} {
		bad[fmt.Sprintf("the file name %q", name)] = func(l *List) { l.Files[0].Name = name }
	}
	for what, change := range bad {
		l := example()
		change(&l)
		refused(t, what, byHand(raw(t, l), "main", priv), keys, "")
		if _, err := Sign(l, "main", priv); err == nil {
			t.Errorf("%s: it was signed", what)
		}
	}
	for _, name := range []string{"console.exe", "com.zst", "com10", "nul-1", "seen.json.zst", "2026.12.28.exe"} {
		l := example()
		l.Files[0].Name = name
		if _, err := Open(byHand(raw(t, l), "main", priv), keys); err != nil {
			t.Errorf("the file name %q: %v", name, err)
		}
	}
	for _, name := range []string{"", "a b", "a\nb"} {
		if _, err := Sign(example(), name, priv); err == nil {
			t.Errorf("a key with the name %q signed", name)
		}
	}
	if _, err := Sign(example(), "main", nil); err == nil {
		t.Error("signed without a key")
	}
}

// The file for who installs it for the first time comes before the packed one.
func TestPacked(t *testing.T) {
	l := example()
	if f, err := l.Packed("app", "windows/amd64"); err != nil || f.Name != "workmate-windows.zst" {
		t.Errorf("got %+v, %v", f, err)
	}
	for _, x := range [][2]string{{"update", "windows/amd64"}, {"app", "linux/amd64"}, {"", ""}} {
		if f, err := l.Packed(x[0], x[1]); err == nil {
			t.Errorf("%q: got %+v", x, f)
		}
	}
}

func TestNumber(t *testing.T) {
	last := int64(0)
	for _, v := range []string{"2026.12.28", "2026.12.28.2", "2026.12.28.10", "2026.12.28.99", "2026.12.29", "2027.01.01"} {
		n, err := Number(v)
		if err != nil || n <= last {
			t.Errorf("%s: got %d after %d, %v", v, n, last, err)
		}
		last = n
	}
	if n, _ := Number("2026.12.28"); n != 2026122801 {
		t.Errorf("got %d", n)
	}
	for _, v := range []string{"", "dev", "v2026.12.28", "2026.12.28.0", "2026.12.28.1", "2026.12.28.02", "2026.12.28.100", "2026.13.01", "2026.1.1", "2026.12.28\n"} {
		if n, err := Number(v); err == nil {
			t.Errorf("%q gave %d", v, n)
		}
	}
}

func TestNewer(t *testing.T) {
	l := example() // 2026.12.28.2, of a commit at noon
	of := func(name string, at string) Build {
		return Of(name, &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.time", Value: at}}})
	}
	const before, same, after = "2026-12-28T11:59:59Z", "2026-12-28T12:00:00Z", "2026-12-28T12:00:01Z"
	for _, x := range []struct {
		what string
		now  Build
		seen int64
		want error
	}{
		{"a release before it", of("2026.12.28", after), 0, nil},
		{"the same release", of("2026.12.28.2", before), 0, ErrOld},
		{"a release after it", of("2026.12.28.3", before), 0, ErrOld},
		{"a later one was seen", of("2026.12.28", ""), 2026122803, ErrOld},
		{"this one was seen, so it is looked at again", of("2026.12.28", ""), 2026122802, nil},
		{"one before it was seen", of("2026.12.28", ""), 2026122801, nil},
		{"an own build that is older", of("", before), 0, nil},
		{"an own build of the same commit", of("", same), 0, ErrOld},
		{"an own build that is newer", of("", after), 0, ErrOld},
		{"an own build that is newer, in another time zone", of("", "2026-12-28T11:30:00-01:00"), 0, ErrOld},
		{"an own build that is older, and a later one was seen", of("", before), 2026122803, ErrOld},
		{"an own build without a time", of("", ""), 0, ErrNoTime},
		{"an own build with a time that is none", of("", "today"), 0, ErrNoTime},
		{"a build that knows nothing", Of("", nil), 0, ErrNoTime},
		{"a name that is none", of("mine", after), 0, ErrOld},
	} {
		if err := l.Newer(x.now, x.seen); !errors.Is(err, x.want) {
			t.Errorf("%s: got %v, want %v", x.what, err, x.want)
		}
	}
}

func TestKeys(t *testing.T) {
	pub, priv := pair(t)
	signed := byHand(raw(t, example()), "main", priv)
	for _, k := range []Keys{nil, {}} {
		if l, err := Open(signed, k); l != nil || !errors.Is(err, ErrNoKey) {
			t.Errorf("without a key: got %v, %v", l, err)
		}
	}
	if k, err := parse(""); k != nil || !errors.Is(err, ErrNoKey) {
		t.Errorf("without a key: got %v, %v", k, err)
	}
	line := base64.StdEncoding.EncodeToString(pub)
	k, err := parse("main:" + line + ",spare:" + line)
	if err != nil || len(k) != 2 || !k["spare"].Equal(pub) {
		t.Errorf("two keys: got %v, %v", k, err)
	}
	for _, s := range []string{"main", line, ":" + line, "main:", "main:" + line[4:], "main:" + line + ",", "main:" + line + ",main:" + line, "ma in:" + line} {
		if k, err := parse(s); k != nil || err == nil || errors.Is(err, ErrNoKey) {
			t.Errorf("%q: got %v, %v", s, k, err)
		}
	}
}

// The way to another key takes two releases: one with the key of before, whose programs trust
// both, and then one with the new key. Who skips the first stays where it is.
func TestAChangeOfKeys(t *testing.T) {
	line := func(name string, pub ed25519.PublicKey) string {
		return name + ":" + base64.StdEncoding.EncodeToString(pub)
	}
	github, githubPriv := pair(t)
	own, ownPriv := pair(t)
	trusts := func(list string) Keys {
		t.Helper()
		k, err := parse(list)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	signs := func(version, name string, priv ed25519.PrivateKey) []byte {
		t.Helper()
		l := example()
		l.Version = version
		l.Number, _ = Number(version)
		b, err := Sign(l, name, priv)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	before := trusts(line(Workflow, github))
	between := trusts(line(Workflow, github) + "," + line("own", own))
	after := trusts(line("own", own))
	first, second := signs("2026.12.29", Workflow, githubPriv), signs("2026.12.30", "own", ownPriv)
	for what, x := range map[string]struct {
		list []byte
		keys Keys
	}{"the first, where only the old key counts": {first, before}, "the second, where both count": {second, between}, "the second, where only the new key counts": {second, after}} {
		if _, err := Open(x.list, x.keys); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused(t, "the second, where only the old key counts", second, before, "not signed")
	refused(t, "the new key under the name of the old one", signs("2026.12.30", Workflow, ownPriv), between, "not signed")
	refused(t, "the old key once it does not count any more", signs("2026.12.31", Workflow, githubPriv), after, "not signed")
}

// For each of these keys somebody without the private one can make a signature.
func TestWeakKeys(t *testing.T) {
	var points [][]byte
	for _, s := range small {
		for _, sign := range []byte{0, 0x80} {
			b, err := hex.DecodeString(s)
			if err != nil || len(b) != ed25519.PublicKeySize {
				t.Fatalf("%s: %v", s, err)
			}
			b[31] |= sign
			points = append(points, b)
		}
	}
	forged := 0
	for _, pub := range points {
		if k, err := parse("main:" + base64.StdEncoding.EncodeToString(pub)); k != nil || err == nil || errors.Is(err, ErrNoKey) {
			t.Errorf("%x: got %v, %v", pub, k, err)
		}
		for i := range 64 * len(points) {
			sig := append(bytes.Clone(points[i%len(points)]), make([]byte, 32)...)
			if ed25519.Verify(pub, fmt.Append(nil, i), sig) {
				forged++
				break
			}
		}
	}
	// Two ways to write a sign that is not there are no point for some versions of Go.
	if forged < len(small) {
		t.Errorf("only %d of %d keys took a made-up signature, so the list is not of weak ones", forged, len(points))
	}
	for range 100 {
		if pub, _ := pair(t); weak(pub) {
			t.Errorf("refuses the good key %x", pub)
		}
	}
}

func TestAddress(t *testing.T) {
	for _, s := range []string{"https://github.com/x", "http://127.0.0.1:81/x"} {
		if got, err := check(s); err != nil || got != s {
			t.Errorf("%s: got %q, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "http://github.com/x", "http://127.0.0.1.example.com/x", "http://127.0.0.1@example.com/x", "http://localhost/x",
		"http://127.0.0.2/x", "https:///x", "https://me@github.com/x", "ftp://127.0.0.1/x", "file:///x", "release.signed"} {
		if got, err := check(s); err == nil || got != "" {
			t.Errorf("%s: got %q, %v", s, got, err)
		}
	}
}

// TestFixed looks at what the program that people get has. With WORKMATE_TEST_LINKED it
// is started by TestLinked, in a build that got others.
func TestFixed(t *testing.T) {
	if pub, ok := os.LookupEnv("WORKMATE_TEST_LINKED"); ok {
		k, err := Trusted()
		if err != nil || len(k) != 1 || base64.StdEncoding.EncodeToString(k["test"]) != pub {
			t.Errorf("got the keys %v, %v", k, err)
		}
		if a, err := Address(); err != nil || a != "http://127.0.0.1:9/release.signed" {
			t.Errorf("got the address %s, %v", a, err)
		}
		return
	}
	if a, err := Address(); err != nil || a != "https://github.com/leonx03/workmate/releases/latest/download/release.signed" {
		t.Errorf("got %s, %v", a, err)
	}
	if k, err := Trusted(); keys == "" && !errors.Is(err, ErrNoKey) || keys != "" && err != nil {
		t.Errorf("got %v, %v", k, err)
	}
	if !Looks {
		t.Error("the app does not look for releases")
	}
}

// Only a build can give others, and never a setting or the environment.
func TestLinked(t *testing.T) {
	pub, _ := pair(t)
	line := base64.StdEncoding.EncodeToString(pub)
	const at = "github.com/leonx03/workmate/internal/release."
	c := exec.Command("go", "test", "-count=1", "-run=^TestFixed$", "-v",
		"-ldflags=-X "+at+"address=http://127.0.0.1:9/release.signed -X "+at+"keys=test:"+line, ".")
	c.Env = append(os.Environ(), "WORKMATE_TEST_LINKED="+line)
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestFixed") {
		t.Errorf("%v: %s", err, out)
	}
	for _, file := range []string{"release.go", "keys.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(".", file), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			switch i.Path.Value {
			case `"os"`, `"syscall"`, `"flag"`, `"embed"`:
				t.Errorf("%s uses %s", file, i.Path.Value)
			}
		}
	}
}
