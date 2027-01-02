package main

import (
	"bytes"
	"crypto/ed25519"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/release"
)

const today = "2026.12.28"

var (
	noon   = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	commit = strings.Repeat("c", 40)
)

// merged is a made-up pull request, merged with the commit that has its number.
func merged(n int, title, body string) pull {
	p := pull{Number: n, Title: title, Body: body}
	p.MergeCommit.Oid = oid(n)
	return p
}

func oid(n int) string { return fmt.Sprintf("%040d", n) }

func write(t *testing.T, file string, v any) string {
	t.Helper()
	b, ok := v.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func read(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWhatIsNew(t *testing.T) {
	const long = 5000
	pulls := []pull{
		merged(1, "feat(app): a button for updates \u2764\ufe0f", ""),
		merged(2, "fix: a Stop arrives", "Refs #1"),
		merged(3, "docs: how to build", ""),
		merged(4, "Merge something by hand", ""),
		merged(5, "feat(web)!: folders look other", "About it.\r\n\r\nNews: Folders have colours \r\nMore."),
		merged(6, "fix(app): something inside", "News: none"),
		merged(7, "refactor(app): one way less", "News: It starts faster"),
		merged(8, "feat: not in this release", ""),
		merged(9, "feat(web): <img src=x onerror=alert(1)> & \"quotes\" $(touch x) `id` ${{ github.token }}", ""),
		merged(10, "fix: one\r\nversion=2099.01.01\nline\u2028and\x00 \u202eanother", ""),
		merged(11, "feat: "+strings.Repeat("é", long), ""),
		merged(12, "feat:", ""),
		merged(13, "feature: no such kind", ""),
		merged(14, "fix(web): an empty line of news", "News:   \n"),
		merged(15, "fix: said in the middle of a line", "No News: here"),
		{Number: 16, Title: "feat: without a commit"},
	}
	// The newest first, with a commit that is of no pull request.
	var commits []string
	for _, n := range []int{99, 15, 14, 13, 12, 11, 10, 9, 7, 6, 5, 4, 3, 2, 1} {
		commits = append(commits, oid(n))
	}
	got := news(today, pulls, commits)
	want := release.News{Version: today,
		New: []string{
			strings.Repeat("é", maxText-1) + "…",
			"<img src=x onerror=alert(1)> & \"quotes\" $(touch x) `id` ${{ github.token }}",
			"It starts faster",
			"Folders have colours",
			"a button for updates \u2764",
		},
		Fixed: []string{
			"said in the middle of a line",
			"an empty line of news",
			"one version=2099.01.01 line and another",
			"a Stop arrives",
		},
	}
	if !slices.Equal(got.New, want.New) || !slices.Equal(got.Fixed, want.Fixed) || got.Version != want.Version {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// What does not show is left out, so that the owner never gets a draft that is refused.
func TestNewsThatDoNotShow(t *testing.T) {
	for text, want := range map[string]string{
		"a\u3164b\u115f\u1160\uffa0\u2800":       "ab",
		"1\ufe0f\u20e3 \u2764\ufe0f 漢\U000e0100": "1\u20e3 \u2764 漢",
		"👩\u200d💻 at work":                       "👩💻 at work",
		"\u0301a \u0301b":                        "a b",
		"Één cafe\u0301":                         "Één cafe\u0301",
		strings.Repeat("e\u0301", maxText):       strings.Repeat("e\u0301", maxText/2-1) + "e…",
	} {
		got := news(today, []pull{merged(1, "feat: "+text, ""), merged(2, "fix: x", "News: "+text)}, []string{oid(1), oid(2)})
		if !slices.Equal(got.New, []string{want}) || !slices.Equal(got.Fixed, []string{want}) {
			t.Errorf("%q became %q", text, got)
		}
		if release.Line(want) != want {
			t.Errorf("%q would be refused", want)
		}
	}
	if got := news(today, []pull{merged(1, "feat: \u3164\u0301", ""), merged(2, "fix: x", "News: \u2800")}, []string{oid(1), oid(2)}); len(got.New) != 0 || !slices.Equal(got.Fixed, []string{"x"}) {
		t.Errorf("nothing that shows became %q", got)
	}
}

// begin runs the first half as the workflow does, and gives what it says to GitHub.
func begin(t *testing.T, out, last string, before []byte, pulls ...pull) (said string, err error) {
	t.Helper()
	dir := t.TempDir()
	var commits strings.Builder
	for _, p := range slices.Backward(pulls) {
		fmt.Fprintln(&commits, p.MergeCommit.Oid)
	}
	args := []string{"start", "-pulls", write(t, filepath.Join(dir, "pulls.json"), pulls), "-commits", write(t, filepath.Join(dir, "commits"), []byte(commits.String())),
		"-commit", commit, "-time", noon.Format(time.RFC3339), "-last", last, "-out", out, "-tags", write(t, filepath.Join(dir, "tags"), []byte(last))}
	if before != nil {
		args = append(args, "-before", write(t, filepath.Join(dir, "release.signed"), before))
	}
	var b bytes.Buffer
	err = run(args, &b, noon)
	return b.String(), err
}

func TestTheNameOfARelease(t *testing.T) {
	one := merged(1, "feat: a button", "")
	for last, want := range map[string]string{"": today, "2026.12.27.3": today, today: today + ".2", today + ".2": today + ".3", today + ".9": today + ".10"} {
		if said, err := begin(t, t.TempDir(), last, nil, one); err != nil || said != "version="+want+"\n" {
			t.Errorf("after %q: got %q, %v", last, said, err)
		}
	}
	// Never one that is not higher.
	for _, last := range []string{"2026.12.29", today + ".99", "v1", "2026.12.28.1"} {
		if said, err := begin(t, t.TempDir(), last, nil, one); err == nil || said != "" {
			t.Errorf("after %q: got %q, %v", last, said, err)
		}
	}
}

func TestNothingNewForPeople(t *testing.T) {
	out := t.TempDir()
	said, err := begin(t, out, "2026.12.27", nil, merged(1, "docs: a word", ""), merged(2, "feat: inside", "News: none"))
	if err != nil || said != "" {
		t.Errorf("got %q, %v", said, err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Errorf("it left %v", left)
	}
}

// The draft has the page that the release gets.
func TestThePageOfARelease(t *testing.T) {
	out := t.TempDir()
	if _, err := begin(t, out, "2026.12.27", nil, merged(1, "feat: <b>x</b> [a](http://b) for @someone", ""), merged(2, "fix: `y`", "")); err != nil {
		t.Fatal(err)
	}
	want := release.Page(release.News{New: []string{"<b>x</b> [a](http://b) for @someone"}, Fixed: []string{"`y`"}}, "2026.12.27", commit)
	if got := string(read(t, filepath.Join(out, "notes.md"))); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Who skipped releases sees what those brought. Only a list that is proved counts.
func TestTheNewsOfBefore(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func(old func() (release.Keys, error)) { trusted = old }(trusted)
	trusted = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }

	l := release.List{Repo: release.Repo, Version: "2026.12.27", Number: 2026122701, Commit: commit, Time: noon,
		Files: []release.File{{Name: "x", For: "app", System: "linux/amd64", Content: release.Content{Size: 1, Sum: strings.Repeat("0a", 32)}}}}
	for day := 27; day > 2; day-- {
		l.News = append(l.News, release.News{Version: fmt.Sprintf("2026.12.%02d", day), New: []string{"something"}})
	}
	signed, err := release.Sign(l, "test", priv)
	if err != nil {
		t.Fatal(err)
	}
	one := merged(1, "feat: a button", "")
	versions := func(before []byte) (v []string) {
		out := t.TempDir()
		if _, err := begin(t, out, "2026.12.27", before, one); err != nil {
			t.Fatal(err)
		}
		var got release.List
		if err := json.Unmarshal(read(t, filepath.Join(out, listFile)), &got); err != nil {
			t.Fatal(err)
		}
		for _, n := range got.News {
			v = append(v, n.Version)
		}
		return v
	}
	if got := versions(signed); len(got) != 20 || got[0] != today || got[1] != "2026.12.27" || got[19] != "2026.12.09" {
		t.Errorf("got %v", got)
	}
	changed := bytes.Replace(signed, []byte("something"), []byte("Something"), 1)
	if got := versions(changed); len(got) != 1 {
		t.Errorf("a list that nobody signed counts: %v", got)
	}
}

func TestNames(t *testing.T) {
	for name, right := range map[string]bool{today: true, today + ".2": true, "": false, "v" + today: false, today + ".1": false, "2026.02.30": false, today + " -X a.b=c": false} {
		if err := run([]string{"name", name}, io.Discard, noon); (err == nil) != right {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// The linker leaves out the name without a word if nothing uses it, so the check looks
// for the bytes that it writes: the name with a zero behind it.
func TestTheNameInAProgram(t *testing.T) {
	file := func(text string) string { return write(t, filepath.Join(t.TempDir(), "program"), []byte(text)) }
	second := file("MZ...." + today + ".2\x00...")
	own := file("MZ.... since 2026.12.28, or 2026.99.99\x00 ...")
	for _, x := range []struct {
		name, file string
		right      bool
	}{
		{today + ".2", second, true}, {today, second, false}, {"", second, false},
		{"", own, true}, {today, own, false}, {today, second + "x", false},
	} {
		if err := run([]string{"holds", x.name, x.file}, io.Discard, noon); (err == nil) != x.right {
			t.Errorf("%q: %v", x.name, err)
		}
	}
	if err := run([]string{"holds", today + ".2", second, own}, io.Discard, noon); err == nil {
		t.Error("only the first program was looked at")
	}
	if err := run([]string{"holds", today}, io.Discard, noon); err == nil {
		t.Error("no program at all is right")
	}
}

// What a test gives to check/build.sh is never in what people get.
func TestWhatPeopleGetIsFixed(t *testing.T) {
	at, err := release.Address()
	if err != nil {
		t.Fatal(err)
	}
	keys, err := trusted()
	if err != nil && !errors.Is(err, release.ErrNoKey) {
		t.Fatal(err)
	}
	ours := "MZ.."
	for name, pub := range keys {
		ours += name + ":" + base64.StdEncoding.EncodeToString(pub) + "\n"
	}
	another := "test:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	short := "text:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 24)) // no key
	file := func(text string) string { return write(t, filepath.Join(t.TempDir(), "program"), []byte(text)) }
	for _, x := range []struct {
		what, app, update string
		right             bool
	}{
		{"both are right", ours + at, ours, true},
		{"something like a key", ours + at + short, ours + short, true},
		{"the app looks nowhere", ours, ours, false},
		{"the app looks elsewhere", ours + "https://example.com/release.signed", ours, false},
		{"the app looks at a test too", ours + at + "http://127.0.0.1:4711/x/release.signed", ours, false},
		{"the app trusts a key of a test", ours + at + another, ours, false},
		{"workmate-update trusts a key of a test", ours + at, ours + another, false},
		{"the app has the project of a test", ours + at + trialProject, ours, false},
		{"workmate-update has the project of a test", ours + at, ours + trialProject, false},
	} {
		if err := run([]string{"fixed", file(x.app), file(x.update)}, io.Discard, noon); (err == nil) != x.right {
			t.Errorf("%s: %v", x.what, err)
		}
	}
	for name := range keys {
		without := strings.ReplaceAll(ours, name+":", "x"+name+";")
		if err := run([]string{"fixed", file(ours + at), file(without)}, io.Discard, noon); err == nil {
			t.Errorf("workmate-update does not trust %s", name)
		}
	}
	if err := run([]string{"fixed", file(ours + at)}, io.Discard, noon); err == nil {
		t.Error("it did not ask for both programs")
	}
}

// A program names the hash of each library in it, which looks like a key.
func TestTheHashOfALibraryIsNoKey(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := trusted()
	b := read(t, self)
	info, err := buildinfo.ReadFile(self)
	if err != nil || len(info.Deps) == 0 || !bytes.Contains(b, []byte(info.Deps[0].Sum)) {
		t.Fatalf("this program names no library: %v", err)
	}
	if key := otherKey(self, b, keys); key != "" {
		t.Errorf("%s counts as a key", key)
	}
	another := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	for _, name := range []string{"test", "h1"} { // whatever somebody calls it
		if key := otherKey(self, append(slices.Clone(b), name+":"+another...), keys); key != another {
			t.Errorf("the key %s of a test is not seen: %q", name, key)
		}
	}
}

// Only a test makes programs with another address and other keys, and it hands none on.
func TestNoWorkflowMakesATrial(t *testing.T) {
	all, err := filepath.Glob(filepath.Join(filepath.Dir(workflow), "*.yml"))
	if err != nil || len(all) < 2 {
		t.Fatal(all, err)
	}
	for _, file := range all {
		if regexp.MustCompile(`build\.sh\s+\S+\s+trial`).Match(read(t, file)) {
			t.Errorf("%s makes a build for a test", file)
		}
	}
}

// built makes files in the place of the programs.
func built(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range programs {
		write(t, filepath.Join(dir, p.built), []byte(strings.Repeat(p.built+" ", 1000)))
	}
	return dir
}

// proved makes the files, signs them with a key that is made here, and proves it all in the
// way of the workflow. It gives the folder with the files too.
func proved(t *testing.T, start, built string) (*release.List, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func(old func() (release.Keys, error)) { trusted = old }(trusted)
	trusted = func() (release.Keys, error) { return release.Keys{release.Workflow: pub}, nil }

	dir := t.TempDir()
	out, unsigned := filepath.Join(dir, "files"), filepath.Join(dir, "unsigned")
	if err := run([]string{"list", "-start", start, "-built", built, "-out", out, "-unsigned", unsigned}, io.Discard, noon); err != nil {
		t.Fatal(err)
	}
	words, body, _ := strings.Cut(string(read(t, unsigned)), "\n")
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, read(t, unsigned)))
	signed := write(t, filepath.Join(dir, release.Signed), fmt.Appendf(nil, "%s %s %s\n%s", words, release.Workflow, signature, body))
	l, err := release.Open(read(t, signed), release.Keys{release.Workflow: pub})
	if err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"prove", "-signed", signed, "-files", out, "-version", l.Version, "-commit", commit}, io.Discard, noon); err != nil {
		t.Error(err)
	}
	for _, f := range l.Files {
		if f.Unpacked != nil {
			t.Logf("%-28s %9d bytes, unpacked %9d", f.Name, f.Size, f.Unpacked.Size)
		}
	}
	return l, out
}

func TestTheList(t *testing.T) {
	start := t.TempDir()
	if _, err := begin(t, start, "2026.12.27", nil, merged(1, "feat: <b>a button</b>", "")); err != nil {
		t.Fatal(err)
	}
	l, _ := proved(t, start, built(t))
	if l.Version != today || l.Number != 2026122801 || l.Commit != commit || !l.Time.Equal(noon) || len(l.News) != 1 || l.News[0].New[0] != "<b>a button</b>" {
		t.Errorf("got %+v", l)
	}
	var names []string
	for _, f := range l.Files {
		names = append(names, fmt.Sprintf("%s %s %s %v", f.Name, f.For, f.System, f.Unpacked != nil))
	}
	want := []string{
		"workmate.exe app windows/amd64 false",
		"workmate app linux/amd64 false",
		"workmate-admin.exe admin windows/amd64 false",
		"workmate-windows.zst app windows/amd64 true",
		"workmate-linux.zst app linux/amd64 true",
		"workmate-update-windows.zst update windows/amd64 true",
		"workmate-update-linux.zst update linux/amd64 true",
		"workmate-admin-windows.zst admin windows/amd64 true",
		"workmate-server.tar.zst server linux/amd64 true",
		"workmate-keeper-windows.zst keeper windows/amd64 true",
	}
	if !slices.Equal(names, want) {
		t.Errorf("got  %q\nwant %q", names, want)
	}

	// A program that is not there or empty is no release.
	for _, p := range programs {
		dir := built(t)
		write(t, filepath.Join(dir, p.built), []byte{})
		if err := run([]string{"list", "-start", start, "-built", dir, "-out", t.TempDir(), "-unsigned", filepath.Join(t.TempDir(), "unsigned")}, io.Discard, noon); err == nil {
			t.Errorf("made without %s", p.built)
		}
	}
}

// The largest news that can be there still fit in a list that an app reads.
func TestALargeList(t *testing.T) {
	var pulls []pull
	for i := range 3 * maxLines {
		pulls = append(pulls, merged(2*i+1, "feat: "+strings.Repeat("<", 1000), ""), merged(2*i+2, "fix: "+strings.Repeat("&", 1000), ""))
	}
	start := t.TempDir()
	if _, err := begin(t, start, "", nil, pulls...); err != nil {
		t.Fatal(err)
	}
	var l release.List
	if err := json.Unmarshal(read(t, filepath.Join(start, listFile)), &l); err != nil {
		t.Fatal(err)
	}
	if n := l.News[0]; len(n.New) != maxLines || len(n.Fixed) != maxLines {
		t.Fatalf("got %d and %d lines", len(n.New), len(n.Fixed))
	}
	for len(l.News) < 20 {
		older := l.News[0]
		older.Version = fmt.Sprintf("2026.12.%02d", 28-len(l.News))
		l.News = append(l.News, older)
	}
	write(t, filepath.Join(start, listFile), l)
	signed, _ := proved(t, start, built(t))
	if n := len(signed.News); n < 1 || n >= 20 {
		t.Errorf("the news of %d releases are left", n)
	}
}

// real has the programs of this run at GitHub, with the name of a release that never was.
const real = "WORKMATE_TEST_BUILT"

// The checks make a release of what they built, and prove it with a key of their own.
func TestAReleaseOfThisBuild(t *testing.T) {
	dir := os.Getenv(real)
	if dir == "" {
		t.Skip("only where all programs were built, with " + real)
	}
	start := t.TempDir()
	if _, err := begin(t, start, "", nil, merged(1, "feat: a button", "")); err != nil {
		t.Fatal(err)
	}
	l, _ := proved(t, start, dir)
	for _, f := range l.Files {
		if f.For == "app" && f.Unpacked != nil && f.Unpacked.Size >= 40_000_000 {
			t.Errorf("%s holds an app of %d bytes", f.Name, f.Unpacked.Size)
		}
	}
}
