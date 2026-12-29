package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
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
		"-commit", commit, "-time", noon.Format(time.RFC3339), "-last", last, "-out", out}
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

func TestTheLastRelease(t *testing.T) {
	for tags, want := range map[string]string{
		"": "\n", "v1\nnext\n": "\n",
		"2026.12.09\r\n2026.12.28.10\n2026.12.28.9\nv9\n2026.13.01\n2026.12.28.1\n": "2026.12.28.10\n",
	} {
		file := write(t, filepath.Join(t.TempDir(), "tags"), []byte(tags))
		var b bytes.Buffer
		if err := run([]string{"last", file}, &b, noon); err != nil || b.String() != want {
			t.Errorf("%q: got %q, %v", tags, &b, err)
		}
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

// built makes files in the place of the programs.
func built(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range programs {
		write(t, filepath.Join(dir, p.built), []byte(strings.Repeat(p.built+" ", 1000)))
	}
	return dir
}

// prove signs the list in dir with a key that is made here, and proves it and each file.
func prove(t *testing.T, dir string) *release.List {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var made release.List
	if err := json.Unmarshal(read(t, filepath.Join(dir, listFile)), &made); err != nil {
		t.Fatal(err)
	}
	signed, err := release.Sign(made, "this-run", priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := release.Open(signed, release.Keys{"this-run": pub[:31:31]}); err == nil {
		t.Error("it is proved with a key that is none")
	}
	l, err := release.Open(signed, release.Keys{"this-run": pub})
	if err != nil {
		t.Fatal(err)
	}
	there := map[string]bool{listFile: true}
	for _, f := range l.Files {
		there[f.Name] = true
		b := read(t, filepath.Join(dir, f.Name))
		if content(b) != f.Content {
			t.Errorf("%s is not what the list says", f.Name)
		}
		if f.Unpacked == nil {
			continue
		}
		r, err := zstd.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		program, err := io.ReadAll(io.LimitReader(r, f.Unpacked.Size+1))
		r.Close()
		if err != nil || content(program) != *f.Unpacked {
			t.Errorf("%s holds something else than the list says: %v", f.Name, err)
		}
		t.Logf("%-28s %9d bytes, unpacked %9d", f.Name, f.Size, f.Unpacked.Size)
	}
	all, err := os.ReadDir(dir)
	if err != nil || len(all) != len(there) {
		t.Errorf("there are %d files, and the list and what is in it are %d: %v", len(all), len(there), err)
	}
	return l
}

func TestTheList(t *testing.T) {
	start, out := t.TempDir(), filepath.Join(t.TempDir(), "release")
	if _, err := begin(t, start, "2026.12.27", nil, merged(1, "feat: <b>a button</b>", "")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"list", "-start", start, "-built", built(t), "-out", out}, io.Discard, noon); err != nil {
		t.Fatal(err)
	}
	l := prove(t, out)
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
		if err := run([]string{"list", "-start", start, "-built", dir, "-out", t.TempDir()}, io.Discard, noon); err == nil {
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
	start, out := t.TempDir(), t.TempDir()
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
	if err := run([]string{"list", "-start", start, "-built", built(t), "-out", out}, io.Discard, noon); err != nil {
		t.Fatal(err)
	}
	if n := len(prove(t, out).News); n < 1 || n >= 20 {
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
	start, out := t.TempDir(), t.TempDir()
	if _, err := begin(t, start, "", nil, merged(1, "feat: a button", "")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"list", "-start", start, "-built", dir, "-out", out}, io.Discard, noon); err != nil {
		t.Fatal(err)
	}
	for _, f := range prove(t, out).Files {
		if f.For == "app" && f.Unpacked != nil && f.Unpacked.Size >= 40_000_000 {
			t.Errorf("%s holds an app of %d bytes", f.Name, f.Unpacked.Size)
		}
	}
}

const workflow = "../../../.github/workflows/release.yml"

// parts gives the jobs of the workflow by name, without comments, and what is before them.
func parts(t *testing.T) (head string, order []string, jobs map[string]string) {
	t.Helper()
	text := regexp.MustCompile(`(?m)^ *#.*\n`).ReplaceAllString(strings.ReplaceAll(string(read(t, workflow)), "\r", ""), "")
	head, rest, _ := strings.Cut(text, "\njobs:\n")
	jobs = map[string]string{}
	for line := range strings.Lines(rest) {
		if m := regexp.MustCompile(`^  ([a-z]+):\n$`).FindStringSubmatch(line); m != nil {
			order = append(order, m[1])
		}
		if len(order) == 0 {
			t.Fatalf("no job begins with %q", line)
		}
		jobs[order[len(order)-1]] += line
	}
	return head, order, jobs
}

// What the workflow for releases may not do, whoever changes it.
func TestTheRulesOfTheWorkflow(t *testing.T) {
	head, order, jobs := parts(t)
	if want := "name: release\non:\n  schedule:\n"; !strings.HasPrefix(head, want) || strings.Count(head, "\n  ") != 3 || !strings.Contains(head, "\n  workflow_dispatch:\npermissions: {}\n") {
		t.Errorf("it starts by something else than the clock and the button, or has rights for all jobs:\n%s", head)
	}
	if len(order) < 2 || order[len(order)-1] != "draft" {
		t.Fatalf("the jobs are %v", order)
	}
	uses := regexp.MustCompile(`^actions/(checkout|setup-go|upload-artifact|download-artifact|attest)@[0-9a-f]{40} # v\d`)
	value := regexp.MustCompile(`^ +[A-Za-z_]+: \$\{\{ (github\.token|(steps|needs)\.[a-z]+\.outputs\.version) \}\}$`)
	for name, job := range jobs {
		rights := regexp.MustCompile(`(?m)^    permissions: \{(.*)\}$`).FindStringSubmatch(job)
		if rights == nil {
			t.Errorf("%s does not say what it may", name)
		} else if name != "draft" && strings.Contains(job, "write") {
			t.Errorf("%s may write: %s", name, rights[1])
		}
		for _, no := range []string{"npm", "npx", "secrets.", "pull_request", "--draft=false", "draft=false", "--latest", "release edit", "PATCH"} {
			if strings.Contains(job, no) {
				t.Errorf("%s has %q in it", name, no)
			}
		}
		for line := range strings.Lines(job) {
			line = strings.TrimRight(line, "\n")
			if _, what, ok := strings.Cut(line, "uses: "); ok && !uses.MatchString(what) {
				t.Errorf("%s uses an action that is not one of the few, or without its full commit: %s", name, what)
			}
			// So nothing that GitHub fills in is ever part of a script.
			if strings.Contains(line, "${{") && !value.MatchString(line) {
				t.Errorf("%s fills in something else than a plain value: %s", name, line)
			}
		}
	}
	for _, no := range []string{"checkout", "setup-go", "check/", "internal/", "go run", "go build", "sh "} {
		if strings.Contains(jobs["draft"], no) {
			t.Errorf("the job that may write runs code of the repository: %q", no)
		}
	}
	if n := strings.Count(jobs["draft"], "gh release "); n != 1 || !strings.Contains(jobs["draft"], ` --draft --target "$GITHUB_SHA" `) {
		t.Error("the last job makes something else than one draft")
	}
}

// madeUp is gh for the scripts of the workflow. It answers from files in FAKE, and writes
// down what it was asked to change.
const madeUp = `#!/bin/sh
what="$1 $2" filter=. method=GET
if [ "$1" = release ]; then
  echo "$*" >> "$FAKE/done"
  if [ -e "$FAKE/then" ]; then cp "$FAKE/then" "$FAKE/releases"; fi
  [ ! -e "$FAKE/fails" ]
  exit
fi
while [ $# -gt 0 ]; do
  case $1 in --jq) filter=$2 ;; --method) method=$2 ;; esac
  shift
done
if [ $method != GET ]; then
  echo "$method $what" >> "$FAKE/done"
  exit
fi
file="$FAKE/$(echo "$what" | sed 's/[?].*//; s/.*example.workmate.//; s/[^A-Za-z0-9.]/-/g')"
case $what in *event=schedule*) [ ! -e "$file-schedule" ] || file="$file-schedule" ;; esac
if [ ! -e "$file" ]; then
  echo "gh: Not Found (HTTP ${NO:-404})" >&2
  exit 1
fi
jq -r "$filter" "$file" | tr -d '\r'
`

// script runs one step of the workflow, with the answers of GitHub by their address.
func script(t *testing.T, job, step string, answers map[string]string, env ...string) (did, said string, err error) {
	t.Helper()
	for _, program := range []string{"sh", "jq"} {
		if _, err := exec.LookPath(program); err != nil {
			if runtime.GOOS == "linux" && os.Getenv("GITHUB_ACTIONS") != "" {
				t.Fatal(err)
			}
			t.Skip("the scripts of the workflow need ", program)
		}
	}
	_, _, jobs := parts(t)
	_, text, _ := strings.Cut(jobs[job], "- name: "+step+"\n")
	_, text, ok := strings.Cut(text, "        run: |\n")
	if !ok {
		t.Fatalf("%s has no step %q with a script", job, step)
	}
	var run strings.Builder
	for line := range strings.Lines(text) {
		in, ok := strings.CutPrefix(line, "          ")
		if !ok {
			break
		}
		run.WriteString(in)
	}
	dir, fake, bin := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(madeUp), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, answer := range answers {
		write(t, filepath.Join(fake, name), []byte(answer))
	}
	write(t, filepath.Join(fake, "done"), []byte{})
	write(t, filepath.Join(dir, "output"), []byte{})
	if err := os.Mkdir(filepath.Join(dir, "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "files", "one"), []byte("1"))
	c := exec.Command("sh", "-e", "-c", run.String())
	c.Dir = dir
	c.Env = append(os.Environ(), append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "FAKE=" + filepath.ToSlash(fake),
		"GITHUB_REPOSITORY=example/workmate", "GITHUB_SHA=" + commit, "GITHUB_OUTPUT=output", "VERSION=" + today}, env...)...)
	b, err := c.CombinedOutput()
	t.Logf("%s", b)
	if job == "look" {
		return string(read(t, filepath.Join(dir, "output"))), string(b), err
	}
	return string(read(t, filepath.Join(fake, "done"))), string(b), err
}

func TestOnlyIfMainIsGreen(t *testing.T) {
	const builds, runs = "actions-workflows-build.yml-runs", "actions-workflows-release.yml-runs"
	green := `{"workflow_runs": [{"conclusion": "success", "status": "completed"}]}`
	red := `{"workflow_runs": [{"conclusion": "failure", "status": "completed"}]}`
	none := `{"workflow_runs": []}`
	two := `{"workflow_runs": [{"id": 7}, {"id": 8}]}`
	skipped, made := `{"jobs": [{"id": 1, "name": "look", "conclusion": "success"}, {"id": 2, "name": "draft", "conclusion": "skipped"}]}`,
		`{"jobs": [{"id": 3, "name": "draft", "conclusion": "success"}]}`
	for _, x := range []struct {
		what, event string
		answers     map[string]string
		goes        bool
	}{
		{"green", "schedule", map[string]string{builds: green, runs: none}, true},
		{"not started", "workflow_dispatch", map[string]string{builds: none}, false},
		{"at work", "schedule", map[string]string{builds: `{"workflow_runs": [{"conclusion": null, "status": "in_progress"}]}`}, false},
		{"red", "workflow_dispatch", map[string]string{builds: `{"workflow_runs": [{"conclusion": "failure", "status": "completed"}]}`}, false},
		{"green, and not looked at in the night", "schedule", map[string]string{builds: green, builds + "-schedule": none, runs: none}, true},
		{"red in the night", "schedule", map[string]string{builds: green, builds + "-schedule": red, runs: none}, false},
		{"at work in the night", "schedule", map[string]string{builds: green, builds + "-schedule": `{"workflow_runs": [{"conclusion": null, "status": "in_progress"}]}`, runs: none}, false},
		{"red, and green in the night", "schedule", map[string]string{builds: red, builds + "-schedule": green, runs: none}, false},
		{"looked before", "schedule", map[string]string{builds: green, runs: two, "actions-runs-7-jobs": skipped, "actions-runs-8-jobs": skipped}, true},
		{"made before", "schedule", map[string]string{builds: green, runs: two, "actions-runs-7-jobs": skipped, "actions-runs-8-jobs": made}, false},
		{"made before, and the button", "workflow_dispatch", map[string]string{builds: green, runs: two, "actions-runs-8-jobs": made}, true},
	} {
		got, said, err := script(t, "look", "Is main green", x.answers, "GITHUB_EVENT_NAME="+x.event)
		if err != nil || (got == "go=yes\n") != x.goes || !x.goes && (got != "" || !strings.Contains(said, "::notice::")) {
			t.Errorf("%s: got %q, %v", x.what, got, err)
		}
	}
	// No answer to one of the questions is not "no draft yet".
	for _, answers := range []map[string]string{nil, {builds: green}, {builds: green, runs: two, "actions-runs-7-jobs": skipped}} {
		if got, _, err := script(t, "look", "Is main green", answers, "GITHUB_EVENT_NAME=schedule", "NO=502"); err == nil || got != "" {
			t.Errorf("no answer of GitHub, but to %d questions: got %q, %v", len(answers), got, err)
		}
	}
}

func TestOnlyAnEarlierDraftIsReplaced(t *testing.T) {
	const bot, person = `"author": {"login": "github-actions[bot]"}`, `"author": {"login": "example"}`
	all := `[{"id": 1, "draft": true, "tag_name": "2026.12.27", ` + bot + `}, {"id": 2, "draft": false, "tag_name": "2026.12.26", ` + bot + `},
		{"id": 3, "draft": true, "tag_name": "2026.12.25", ` + person + `}, {"id": 4, "draft": true, "tag_name": "mine", ` + bot + `},
		{"id": 5, "draft": true, "tag_name": "2026.12.28.2", ` + bot + `}, {"id": 6, "draft": true, "tag_name": "2026.12.24", ` + bot + `},
		{"id": 7, "draft": true, "tag_name": "2026.12.23", ` + bot + `}, {"id": 8, "draft": true, "tag_name": "2026.12.22", ` + bot + `}]`
	const files, signed = `"assets": [{"name": "workmate.exe"}, {"name": "release.json"}]`, `"assets": [{"name": "workmate.exe"}, {"name": "release.signed"}]`
	// Of the last three, one became a release between the two looks, one was signed, and
	// one is both. None of them may go.
	answers := map[string]string{"releases": all, "releases-6": `{"draft": false, ` + files + `}`,
		"releases-7": `{"draft": true, ` + signed + `}`, "releases-8": `{"draft": false, ` + signed + `}`}
	for _, id := range []string{"1", "2", "3", "4", "5"} { // also those that it may not even look at
		answers["releases-"+id] = `{"draft": true, ` + files + `}`
	}
	const step = "Replace the draft"
	create := "release create 2026.12.28 files/one --repo example/workmate --draft --target " + commit + " --title 2026.12.28 --notes-file start/notes.md\n"
	want := create + "DELETE api repos/example/workmate/releases/1\nDELETE api repos/example/workmate/releases/5\n"
	if did, _, err := script(t, "draft", step, answers); err != nil || did != want {
		t.Errorf("got  %q, %v\nwant %q", did, err, want)
	}
	answers["releases-tags-2026.12.28"] = `{"draft": false}`
	if did, _, err := script(t, "draft", step, answers); err == nil || did != "" {
		t.Errorf("it was released meanwhile: %q, %v", did, err)
	}
	delete(answers, "releases-tags-2026.12.28")
	if did, _, err := script(t, "draft", step, answers, "NO=502"); err == nil || did != "" {
		t.Errorf("GitHub does not answer: %q, %v", did, err)
	}
	answers["fails"] = ""
	if did, _, err := script(t, "draft", step, answers); err == nil || did != create {
		t.Errorf("no new draft, so the old one stays: %q, %v", did, err)
	}
	// What an upload that broke off leaves is no draft that somebody could sign.
	answers["then"] = strings.TrimSuffix(all, "]") + `, {"id": 12, "draft": true, "tag_name": "2026.12.28", ` + bot + `}]`
	answers["releases-12"] = `{"draft": true, "assets": [{"name": "workmate.exe"}]}`
	if did, _, err := script(t, "draft", step, answers); err == nil || did != create+"DELETE api repos/example/workmate/releases/12\n" {
		t.Errorf("a half draft: %q, %v", did, err)
	}
}
