package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// asGH makes a copy of this test a gh that writes down how it was started.
const asGH = "WORKMATE_TEST_GH"

func TestMain(m *testing.M) {
	if to := os.Getenv(asGH); to != "" {
		b, _ := json.Marshal([][]string{os.Args[1:], os.Environ()})
		if err := os.WriteFile(to, b, 0o600); err != nil {
			panic(err)
		}
		if slices.Contains(os.Args, "fail") {
			fmt.Fprintln(os.Stderr, "gh: Not Found (HTTP 404)")
			os.Exit(1)
		}
		if slices.Contains(os.Args, "reads") {
			io.Copy(os.Stdout, os.Stdin)
			os.Exit(0)
		}
		os.Stdout.Write([]byte{0, 1, '\n', 0xff})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type file struct {
	asset
	content []byte
}

type rel struct {
	draft
	files []*file
	read  [2]string // the title and the text, as they were last given to who asked
}

// hub is a made-up GitHub, and the gh that asks it.
type hub struct {
	t        *testing.T
	releases []*rel
	tags     map[string]string // the commit of each
	attested map[string]string // of which commit a file is, by its hash
	noPush   bool
	next     int64
	calls    []string
	publish  int // how often it was asked to make a draft a release

	cut   int               // at this call it all ends, counted from 1
	after bool              // but that call was still done
	meet  func(call string) // before each call
	fails map[string]bool   // calls that fail, by how they begin
}

var errCut = errors.New("the power failed")

func sumOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (h *hub) id() int64 { h.next++; return h.next }

func (h *hub) add(r *rel, name string, content []byte) *file {
	f := &file{asset{ID: h.id(), Name: name, State: "uploaded", Size: int64(len(content))}, content}
	r.files = append(r.files, f)
	return f
}

func (h *hub) find(id int64) *rel {
	for _, r := range h.releases {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (h *hub) released() (list []*rel) {
	for _, r := range h.releases {
		if !r.Draft {
			list = append(list, r)
		}
	}
	return list
}

func (r *rel) view() draft {
	d := r.draft
	d.Assets = nil
	for _, f := range r.files {
		d.Assets = append(d.Assets, f.asset)
	}
	return d
}

var errNone = errors.New("gh: Not Found (HTTP 404)")

func (h *hub) gh(_ context.Context, out io.Writer, args ...string) error {
	call := strings.Join(args, " ")
	h.calls = append(h.calls, call)
	if h.cut > 0 && len(h.calls) > h.cut {
		return errCut
	}
	last := h.cut == len(h.calls)
	if last && !h.after {
		return errCut
	}
	if h.meet != nil {
		h.meet(call)
	}
	for begin := range h.fails {
		if strings.HasPrefix(call, begin) {
			return errors.New("gh: Bad Gateway (HTTP 502)")
		}
	}
	err := h.answer(out, args)
	if last {
		return errCut
	}
	return err
}

func (h *hub) answer(out io.Writer, args []string) error {
	if args[0] == "attestation" {
		b, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		commit, ok := h.attested[sumOf(b)]
		want := []string{"attestation", "verify", args[2], "--hostname", "github.com", "--repo", "leonx03/workmate",
			"--cert-identity", "https://github.com/leonx03/workmate/.github/workflows/release.yml@refs/heads/main",
			"--source-ref", "refs/heads/main", "--source-digest", commit, "--deny-self-hosted-runners"}
		if !ok || !slices.Equal(args, want) {
			return errors.New("Error: no attestations found")
		}
		return nil
	}
	if !slices.Equal(args[:3], []string{"api", "--hostname", "github.com"}) {
		h.t.Errorf("gh gets something else: %q", args)
		return errNone
	}
	method, at, input, pages, raw := "GET", "", "", false, false
	for i := 3; i < len(args); i++ {
		switch a := args[i]; a {
		case "--method":
			i++
			method = args[i]
		case "--input":
			i++
			input = args[i]
		case "-H":
			i++
			raw = args[i] == "Accept: application/octet-stream"
		case "--paginate":
			pages = true
		default:
			at = a
		}
	}
	say := func(v any) error { return json.NewEncoder(out).Encode(v) }
	var id int64
	const repo = "repos/leonx03/workmate"
	is := func(m, form string) bool {
		if m != method {
			return false
		}
		id = 0
		n, _ := fmt.Sscanf(at, form, &id)
		return n == 1 && at == fmt.Sprintf(form, id)
	}
	switch {
	case method == "GET" && at == repo:
		return say(map[string]any{"permissions": map[string]bool{"push": !h.noPush}})
	case method == "GET" && at == repo+"/releases?per_page=100" && pages:
		for _, r := range h.releases { // each on a page of its own
			if h.noPush && r.Draft {
				continue
			}
			if err := say([]draft{r.view()}); err != nil {
				return err
			}
		}
		return nil
	case method == "GET" && strings.HasPrefix(at, repo+"/git/ref/tags/"):
		if h.tags[strings.TrimPrefix(at, repo+"/git/ref/tags/")] == "" {
			return errNone
		}
		return say(map[string]string{"ref": "x"})
	case is("GET", repo+"/releases/%d"):
		if r := h.find(id); r != nil {
			r.read = [2]string{r.Name, r.Body}
			return say(r.view())
		}
	case is("GET", repo+"/releases/assets/%d"), is("DELETE", repo+"/releases/assets/%d"):
		for _, r := range h.releases {
			for i, f := range r.files {
				if f.ID != id {
					continue
				}
				if method == "GET" {
					if !raw {
						return say(f.asset)
					}
					_, err := out.Write(f.content)
					return err
				}
				if !r.Draft {
					h.t.Error("a file of a release is deleted")
				}
				r.files = slices.Delete(r.files, i, i+1)
				return nil
			}
		}
	case is("POST", "https://uploads.github.com/"+repo+"/releases/%d/assets?name=release.signed"):
		r := h.find(id)
		if r == nil {
			return errNone
		}
		if !r.Draft {
			h.t.Error("a file goes in a release")
		}
		if r.file("release.signed") != nil {
			return errors.New("gh: Validation Failed (HTTP 422)")
		}
		b, err := os.ReadFile(input)
		if err != nil {
			return err
		}
		return say(h.add(r, "release.signed", b).asset)
	case is("PATCH", repo+"/releases/%d"):
		r := h.find(id)
		if r == nil {
			return errNone
		}
		b, err := os.ReadFile(input)
		if err != nil {
			return err
		}
		var fields map[string]any
		if err := json.Unmarshal(b, &fields); err != nil {
			h.t.Errorf("it asks for %q: %v", b, err)
			return err
		}
		tag, _ := fields["tag_name"].(string)
		name, _ := fields["name"].(string)
		body, _ := fields["body"].(string)
		if _, ok := fields["draft"]; !ok {
			// GitHub takes the tag away if it is not named.
			if r.Tag = tag; len(fields) != 3 || name == "" || body == "" {
				h.t.Errorf("it asks for something else: %v", fields)
			}
			r.Name, r.Body = name, body
			return say(r.view())
		}
		h.publish++
		want := map[string]any{"tag_name": r.Tag, "target_commitish": r.Target, "name": name, "body": body, "draft": false, "prerelease": false, "make_latest": "true"}
		if !maps.Equal(fields, want) {
			h.t.Errorf("it asks for something else: %v", fields)
		}
		if r.read != [2]string{name, body} {
			h.t.Errorf("it releases a title and text that it did not read back: %q, and there was %q", []string{name, body}, r.read)
		}
		if r.Draft && h.tags[r.Tag] != "" {
			return errors.New("gh: Validation Failed (HTTP 422)")
		}
		r.Name, r.Body = name, body
		r.Draft, r.Published = false, noon
		h.tags[r.Tag] = r.Target
		return say(r.view())
	}
	h.t.Logf("not there: %s %s", method, at)
	return errNone
}

// night adds a draft as the workflow makes it.
func (h *hub) night(version, commit string, news ...News) *rel {
	r := &rel{draft: draft{ID: h.id(), Draft: true, Tag: version, Target: commit, Page: "https://github.com/leonx03/workmate/releases/x",
		Name: "Not of the list", Body: "[Not of the list](https://example.com)"}}
	r.Author.Login = "github-actions[bot]"
	n, err := Number(version)
	if err != nil {
		h.t.Fatal(err)
	}
	l := List{Repo: Repo, Version: version, Number: n, Commit: commit, Time: noon, News: news}
	if news == nil {
		l.News = []News{{Version: version, New: []string{"A button"}, Fixed: []string{"A line"}}}
	}
	for _, name := range []string{"workmate.exe", "workmate-windows.zst", "workmate-server.tar.zst"} {
		b := []byte(name + " of " + version + commit)
		f := File{Name: name, For: "app", System: "windows/amd64", Content: Content{int64(len(b)), sumOf(b)}}
		l.Files = append(l.Files, f)
		h.attested[f.Sum] = commit
		h.add(r, name, b)
	}
	h.list(r, l)
	h.releases = append(h.releases, r)
	return r
}

// list gives a draft this release.json, with its proof.
func (h *hub) list(r *rel, l List) {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		h.t.Fatal(err)
	}
	h.attested[sumOf(b)] = r.Target
	r.files = slices.DeleteFunc(r.files, func(f *file) bool { return f.Name == "release.json" })
	h.add(r, "release.json", b)
}

func (r *rel) file(name string) *file {
	for _, f := range r.files {
		if f.Name == name {
			return f
		}
	}
	return nil
}

var commitA, commitB = strings.Repeat("a", 40), strings.Repeat("b", 40)

// desk is the owner behind the program.
type desk struct {
	*Owner
	hub    *hub
	said   *bytes.Buffer
	words  [][]byte // what is typed as passwords, one by one
	lines  []string
	asked  int // for a password
	signed Keys
	typing func() // while the owner reads
}

// atDesk has keys that are in the program already, and a draft that is newer than a release.
func atDesk(t *testing.T) *desk {
	t.Helper()
	h := &hub{t: t, tags: map[string]string{}, attested: map[string]string{}, next: 100}
	old := h.night("2026.12.27", commitB)
	old.Draft, old.Published = false, noon.Add(-24*time.Hour)
	h.tags[old.Tag] = old.Target
	h.night("2026.12.28", commitA)
	d := newDesk(t, h)
	mainFile, spareFile, line := made(t, quick)
	d.Dir = filepath.Dir(mainFile)
	d.lines = []string{spareFile} // only asked for if there is no main one
	d.words = [][]byte{mainWord}
	k, err := parse(line)
	if err != nil {
		t.Fatal(err)
	}
	d.signed = k
	d.keys = func() (Keys, error) { return k, nil }
	return d
}

func newDesk(t *testing.T, h *hub) *desk {
	d := &desk{hub: h, said: &bytes.Buffer{}}
	d.Owner = &Owner{Session: func() bool { return false }, Window: true, Out: d.said, GH: h.gh, Dir: filepath.Join(t.TempDir(), "keys"), cost: quick,
		keys: func() (Keys, error) { return nil, ErrNoKey },
		Line: func(ask string) (string, error) {
			d.said.WriteString(ask + "\n")
			if len(d.lines) == 0 {
				return "", io.EOF
			}
			s := d.lines[0]
			d.lines = d.lines[1:]
			return s, nil
		},
		Secret: func(ask string) ([]byte, error) {
			d.said.WriteString(ask + "\n")
			d.asked++
			if d.typing != nil {
				d.typing()
			}
			if len(d.words) == 0 {
				return nil, io.EOF
			}
			s := bytes.Clone(d.words[0]) // the program wipes what it gets
			d.words = d.words[1:]
			return s, nil
		},
	}
	return d
}

// start runs the program once, from the beginning.
func (d *desk) start(t *testing.T) int {
	t.Helper()
	d.said.Reset()
	d.hub.calls, d.hub.publish, d.asked = nil, 0, 0
	d.Temp = filepath.Join(t.TempDir(), "temp")
	code := d.Run(t.Context(), nil)
	// A password shows nowhere, and gh never hears of one.
	for _, b := range append([][]byte{mainWord, spareWord}, d.words...) {
		if len(b) > 0 && (bytes.Contains(d.said.Bytes(), b) || strings.Contains(strings.Join(d.hub.calls, "\n"), string(b))) {
			t.Error("a password shows")
		}
	}
	return code
}

// whole looks whether a release is what it has to be.
func (d *desk) whole(t *testing.T, r *rel) {
	t.Helper()
	if r.file("release.json") != nil || r.file("release.signed") == nil || len(r.files) != 4 {
		t.Errorf("%s has %v", r.Tag, r.view().Assets)
		return
	}
	l, err := Open(r.file("release.signed").content, d.signed)
	if err != nil || l.Version != r.Tag || l.Commit != r.Target || d.hub.tags[r.Tag] != r.Target {
		t.Errorf("%s: %+v, %v", r.Tag, l, err)
		return
	}
	last, high := "", int64(0)
	for _, x := range d.hub.released() {
		if n, _ := Number(x.Tag); n < l.Number && n > high {
			last, high = x.Tag, n
		}
	}
	if want := Page(l.News[0], last, l.Commit); r.Name != l.Version || r.Body != want {
		t.Errorf("%s: the page has the title %q and the text %q, and not %q", r.Tag, r.Name, r.Body, want)
	}
	for _, f := range l.Files {
		if got := r.file(f.Name); got == nil || sumOf(got.content) != f.Sum {
			t.Errorf("%s: %s is another file", r.Tag, f.Name)
		}
	}
}

func TestReleased(t *testing.T) {
	d := atDesk(t)
	if code := d.start(t); code != exitDone {
		t.Fatalf("%d: %s", code, d.said)
	}
	list := d.hub.released()
	if len(list) != 2 || list[1].Tag != "2026.12.28" {
		t.Fatalf("%d releases: %s", len(list), d.said)
	}
	d.whole(t, list[1])
	said := d.said.String()
	for _, want := range []string{"Workmate 2026.12.28, from commit " + commitA, "before it is 2026.12.27, of 27 December 2026", "1. New: A button", "2. Repaired: A line", "workmate.exe: app", "is released: https://github.com/"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	if left, err := os.ReadDir(d.Temp); err != nil || len(left) > 6 {
		t.Errorf("large files stay behind: %v, %v", left, err)
	}
	// And once more: there is nothing left to do.
	d.words = [][]byte{mainWord}
	if code := d.start(t); code != exitOff || d.asked != 0 || len(d.hub.released()) != 2 || !strings.Contains(d.said.String(), "no draft") {
		t.Errorf("once more: %d: %s", code, d.said)
	}
}

// The spare key does the same, if the file of the other one is gone.
func TestTheSpareKey(t *testing.T) {
	d := atDesk(t)
	if err := os.Remove(filepath.Join(d.Dir, "main.key")); err != nil {
		t.Fatal(err)
	}
	d.lines, d.words = []string{` "` + d.lines[0] + `" `}, [][]byte{spareWord}
	if code := d.start(t); code != exitDone {
		t.Fatalf("%d: %s", code, d.said)
	}
	d.whole(t, d.hub.released()[1])
	// Without either it makes no new ones: the apps have the old ones.
	d = atDesk(t)
	if err := os.Remove(filepath.Join(d.Dir, "main.key")); err != nil {
		t.Fatal(err)
	}
	d.lines = []string{""}
	if code := d.start(t); code != exitCannot || d.asked != 0 || len(d.hub.calls) != 0 {
		t.Errorf("%d: %s", code, d.said)
	}
}

// Nothing is asked, read or made where no owner sits.
func TestRefusesToStart(t *testing.T) {
	for what, change := range map[string]func(*desk) []string{
		"a session":   func(d *desk) []string { d.Session = func() bool { return true }; return nil },
		"no window":   func(d *desk) []string { d.Window = false; return nil },
		"with a word": func(d *desk) []string { return []string{"-password=x"} },
	} {
		d := newDesk(t, &hub{t: t})
		d.lines, d.words = []string{""}, [][]byte{mainWord, mainWord}
		args := change(d)
		if code := d.Run(t.Context(), args); code != exitCannot || d.asked != 0 || len(d.lines) != 1 || len(d.hub.calls) != 0 {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if _, err := os.Stat(d.Dir); err == nil {
			t.Errorf("%s: it made its folder", what)
		}
	}
}

// All that is wrong ends before the password, and leaves GitHub as it is.
func TestNotSignedOrReleased(t *testing.T) {
	news := func(lines ...string) func(*hub, *rel) {
		return func(h *hub, r *rel) {
			var l List
			if err := json.Unmarshal(r.file("release.json").content, &l); err != nil {
				h.t.Fatal(err)
			}
			l.News[0].New = lines
			h.list(r, l)
		}
	}
	list := func(change func(*List)) func(*hub, *rel) {
		return func(h *hub, r *rel) {
			var l List
			if err := json.Unmarshal(r.file("release.json").content, &l); err != nil {
				h.t.Fatal(err)
			}
			change(&l)
			h.list(r, l)
		}
	}
	for what, x := range map[string]struct {
		change func(*hub, *rel)
		code   int
	}{
		"no draft":                 {func(h *hub, r *rel) { h.releases = h.releases[:1] }, exitOff},
		"a draft of a person":      {func(h *hub, r *rel) { r.Author.Login = "example" }, exitOff},
		"a draft of another name":  {func(h *hub, r *rel) { r.Tag = "mine" }, exitOff},
		"an account of another":    {func(h *hub, r *rel) { h.noPush = true }, exitCannot},
		"no answer":                {func(h *hub, r *rel) { h.fails = map[string]bool{"api": true} }, exitCannot},
		"no answer about the tag":  {func(h *hub, r *rel) { h.fails = map[string]bool{"api --hostname github.com " + inRepo + "git/": true} }, exitCannot},
		"not newer":                {func(h *hub, r *rel) { h.releases[0].Tag = "2026.12.28.2" }, exitCannot},
		"the same name":            {func(h *hub, r *rel) { h.releases[0].Tag = r.Tag }, exitCannot},
		"a tag of that name":       {func(h *hub, r *rel) { h.tags[r.Tag] = commitB }, exitCannot},
		"no proof of a file":       {func(h *hub, r *rel) { delete(h.attested, sumOf(r.file("workmate.exe").content)) }, exitCannot},
		"no proof of the list":     {func(h *hub, r *rel) { delete(h.attested, sumOf(r.file("release.json").content)) }, exitCannot},
		"proof of another commit":  {func(h *hub, r *rel) { h.attested[sumOf(r.file("workmate.exe").content)] = commitB }, exitCannot},
		"another target":           {func(h *hub, r *rel) { r.Target = commitB }, exitCannot},
		"a branch as target":       {func(h *hub, r *rel) { r.Target = "main" }, exitCannot},
		"a changed file":           {func(h *hub, r *rel) { r.file("workmate.exe").content[0] ^= 1 }, exitCannot},
		"a file of another build":  {func(h *hub, r *rel) { r.file("workmate.exe").content = h.releases[0].file("workmate.exe").content }, exitCannot},
		"two files changed places": {func(h *hub, r *rel) { r.file("workmate.exe").content = r.file("workmate-windows.zst").content }, exitCannot},
		"a file less":              {func(h *hub, r *rel) { r.files = r.files[1:] }, exitCannot},
		"a half file":              {func(h *hub, r *rel) { r.file("workmate.exe").State = "starter" }, exitCannot},
		"a file more":              {func(h *hub, r *rel) { h.add(r, "more.exe", []byte("x")) }, exitCannot},
		"no list":                  {func(h *hub, r *rel) { r.files = r.files[:3] }, exitCannot},
		"the list of another":      {list(func(l *List) { l.Version, l.Number = "2026.12.29", 2026122901 }), exitCannot},
		"another repository":       {list(func(l *List) { l.Repo = "example/workmate" }), exitCannot},
		"no news":                  {list(func(l *List) { l.News = nil }), exitCannot},
		"news of another":          {list(func(l *List) { l.News[0].Version = "2026.12.27" }), exitCannot},
		"a use that hides":         {list(func(l *List) { l.Files[0].For = "app\r" }), exitCannot},
		"a line that clears":       {news("A button", "x\x1b[2Jy"), exitCannot},
		"a line that goes back":    {news("bad\rgood"), exitCannot},
		"a line that is two":       {news("one\n  2. New: two"), exitCannot},
		"a line that turns around": {news("a \u202egnp.exe"), exitCannot},
		"a line with a gap":        {news("a\u200bb"), exitCannot},
		"a line of nothing":        {news("A button", ""), exitCannot},
		"a line of spaces":         {news("a\u2003b"), exitCannot},
		"signed by another": {func(h *hub, r *rel) {
			_, priv := pair(h.t)
			var l List
			if err := json.Unmarshal(r.file("release.json").content, &l); err != nil {
				h.t.Fatal(err)
			}
			r.files = r.files[:3]
			h.add(r, "release.signed", byHand(raw(h.t, l), "main", priv))
		}, exitCannot},
	} {
		t.Run(what, func(t *testing.T) {
			d := atDesk(t)
			d.hub.t = t
			x.change(d.hub, d.hub.releases[1])
			before := len(d.hub.released())
			if code := d.start(t); code != x.code || d.asked != 0 {
				t.Errorf("%d, and asked %d times: %s", code, d.asked, d.said)
			}
			if len(d.hub.released()) != before || strings.Contains(strings.Join(d.hub.calls, "\n"), "--method") {
				t.Errorf("it changed something: %q", d.hub.calls)
			}
			if strings.ContainsAny(d.said.String(), "\x1b\r\u202e\u200b") {
				t.Errorf("it shows %q", d.said)
			}
		})
	}
}

// hidden are texts with something in them that does not show, of each kind.
var hidden = map[string]string{
	"a Hangul filler":               "a\u3164b",
	"a filler of a first letter":    "a\u115fb",
	"a filler of a vowel":           "a\u1160b",
	"a half filler":                 "a\uffa0b",
	"an empty Braille letter":       "a\u2800b",
	"an empty hieroglyph":           "a\U00013441b",
	"a note without a head":         "a\U0001d159b",
	"an object that is not there":   "a\ufffcb",
	"the first variation":           "a\ufe00b",
	"the variation of an emoji":     "\u2764\ufe0f",
	"a variation of a character":    "漢\U000e0100",
	"the last variation":            "漢\U000e01ef",
	"a Mongolian variation":         "a\u180bb",
	"a joiner of letters":           "a\u034fb",
	"a Khmer vowel":                 "a\u17b4b",
	"a tag":                         "a\U000e0041b",
	"what is kept for such":         "a\U000e0fffb",
	"what no letter is yet":         "a\u0378b",
	"a private letter":              "a\ue000b",
	"a soft hyphen":                 "a\u00adb",
	"a joiner of emoji":             "a\u200db",
	"half a letter":                 "a\xffb",
	"an accent at the begin":        "\u0301ab",
	"an accent on a space":          "a \u0301b",
	"an accent on a sign":           "a:\u0301b",
	"a circle around a space":       "a \u20ddb",
	"an accent on what is not seen": "a \u3164\u0301b",
}

// Each is refused wherever it stands, before the password.
func TestWhatDoesNotShow(t *testing.T) {
	for what, text := range hidden {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			for where, change := range map[string]func(*rel, *List){
				"new":                     func(_ *rel, l *List) { l.News[0].New = []string{"A button", text} },
				"repaired":                func(_ *rel, l *List) { l.News[0].Fixed = []string{text} },
				"before":                  func(_ *rel, l *List) { l.News = append(l.News, News{Version: "2026.12.27", New: []string{text}}) },
				"a use":                   func(_ *rel, l *List) { l.Files[0].For = text },
				"the version of the list": func(_ *rel, l *List) { l.Version += text },
				"the version":             func(r *rel, l *List) { l.Version += text; r.Tag = l.Version },
				"a version of before":     func(_ *rel, l *List) { l.News = append(l.News, News{Version: "2026.12.27" + text, New: []string{"x"}}) },
			} {
				d := atDesk(t)
				r := d.hub.releases[1]
				var l List
				if err := json.Unmarshal(r.file("release.json").content, &l); err != nil {
					t.Fatal(err)
				}
				change(r, &l)
				d.hub.list(r, l)
				if code := d.start(t); code == exitDone || d.asked != 0 || strings.Contains(strings.Join(d.hub.calls, "\n"), "--method") {
					t.Errorf("%s in %s: %d, and asked %d times: %s", what, where, code, d.asked, d.said)
				}
				if strings.Contains(d.said.String(), text) {
					t.Errorf("%s in %s: it shows as it is: %q", what, where, d.said)
				}
			}
		})
	}
}

func TestLine(t *testing.T) {
	for what, text := range hidden {
		got := Line(text)
		if got == text || got == "" || got != Line(got) {
			t.Errorf("%s: %q became %q", what, text, got)
		}
	}
	// Default_Ignorable_Code_Point, as Unicode has it in DerivedCoreProperties.txt.
	for _, x := range [][2]rune{{0xad, 0xad}, {0x34f, 0x34f}, {0x61c, 0x61c}, {0x115f, 0x1160}, {0x17b4, 0x17b5}, {0x180b, 0x180f}, {0x200b, 0x200f},
		{0x202a, 0x202e}, {0x2060, 0x206f}, {0x3164, 0x3164}, {0xfe00, 0xfe0f}, {0xfeff, 0xfeff}, {0xffa0, 0xffa0}, {0xfff0, 0xfff8},
		{0x1bca0, 0x1bca3}, {0x1d173, 0x1d17a}, {0xe0000, 0xe0fff}} {
		for r := x[0]; r <= x[1]; r++ {
			if got := Line("a" + string(r) + "b"); got != "ab" {
				t.Errorf("%U stays: %q", r, got)
			}
		}
	}
	for text, want := range map[string]string{
		" one\r\n two\u2028three\u3000 four ":      "one two three four",
		"\u2764\ufe0f 1\ufe0f\u20e3 #\ufe0f\u20e3": "\u2764 1\u20e3 #",
		"\u0301 \u3164": "",
	} {
		if got := Line(text); got != want {
			t.Errorf("%q became %q, and not %q", text, got, want)
		}
	}
	// What people type stays as it is, with accents in one letter or behind it.
	for _, text := range []string{"Één café, naïef: ½ € 100% “ja” – 3×", "E\u0301e\u0301n cafe\u0301, a\u0323\u0302", "Tiếng Việt", "हिन्दी में", "ภาษาไทยที่นี่", "עִבְרִית", "العَرَبِيَّة",
		"漢字 かな が か\u3099 한국어 \u1112\u1161\u11ab", "ខ្មែរ", "🎉 👍🏽 🇳🇱 ❤ →", "<b>x</b> `y` $z #1 @a"} {
		if got := Line(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// What is on the page at GitHub shows as it was typed, and calls nobody. How GitHub shows
// this form was tried with its own api for Markdown.
func TestPage(t *testing.T) {
	n := News{Version: "2026.12.28", New: []string{"<b>x</b> [a](http://b) for @someone", ":smile: $x$ a/b#1", "[ ] é_*"}, Fixed: []string{"`y`"}}
	want := "**New**\n\n- \\<b\\>x\\<\\/b\\> \\[\u200ba\\]\\(http\\:\u200b\\/\\/b\\) for \\@\u200bsomeone\n" +
		"- \\:\u200bsmile\\:\u200b \u200b\\$\u200bx\u200b\\$\u200b a\\/b\\#\u200b1\n- \\[\u200b \\] é\\_\\*\n\n**Repaired**\n\n- \\`y\\`\n\n" +
		"[All changes](https://github.com/leonx03/workmate/compare/2026.12.27..." + commitA + ")\n"
	if got := Page(n, "2026.12.27", commitA); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	want = "**Repaired**\n\n- \\`y\\`\n\n[All changes](https://github.com/leonx03/workmate/commits/" + commitA + ")\n"
	if got := Page(News{Fixed: n.Fixed}, "", commitA); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Whatever title and text a draft has, the release has those of the list.
func TestTheTitleAndTextOfTheDraft(t *testing.T) {
	for what, change := range map[string]func(*rel){
		"another title": func(r *rel) { r.Name = "Workmate 3" },
		"another text":  func(r *rel) { r.Body = "Get it at https://example.com" },
		"both":          func(r *rel) { r.Name, r.Body = "Workmate 3", "Get it at https://example.com" },
		"none":          func(r *rel) { r.Name, r.Body = "", "" },
		"the right one": func(*rel) {},
	} {
		d := atDesk(t)
		r := d.hub.releases[1]
		r.Name, r.Body = r.Tag, Page(News{New: []string{"A button"}, Fixed: []string{"A line"}}, "2026.12.27", commitA)
		change(r)
		if code := d.start(t); code != exitDone || r.Draft {
			t.Errorf("%s: %d: %s", what, code, d.said)
			continue
		}
		d.whole(t, r)
		if want := "**New**\n\n- A button\n\n**Repaired**\n\n- A line\n\n[All changes](https://github.com/leonx03/workmate/compare/2026.12.27..." + commitA + ")\n"; r.Name != "2026.12.28" || r.Body != want {
			t.Errorf("%s: %q, %q", what, r.Name, r.Body)
		}
	}

	// The first release has nothing to compare with.
	d := atDesk(t)
	d.hub.releases, d.hub.tags = d.hub.releases[1:], map[string]string{}
	if code := d.start(t); code != exitDone || !strings.HasSuffix(d.hub.releases[0].Body, "/commits/"+commitA+")\n") {
		t.Errorf("the first: %d: %s", code, d.said)
	}

	// The longest news there can be do not fit in a command on Windows.
	d = atDesk(t)
	d.hub.releases = d.hub.releases[:1]
	n := News{Version: "2026.12.28"}
	for range 50 {
		n.New, n.Fixed = append(n.New, strings.Repeat("<", 160)), append(n.Fixed, strings.Repeat("$", 160))
	}
	r := d.hub.night(n.Version, commitA, n)
	if code := d.start(t); code != exitDone {
		t.Fatalf("long: %d: %s", code, d.said)
	}
	d.whole(t, r)
	for _, call := range d.hub.calls {
		if len(call) > 1000 {
			t.Errorf("a command of %d letters", len(call))
		}
	}
}

// Somebody else who may write changes the page after it was set: then it is no release.
func TestATextNobodyCompared(t *testing.T) {
	for what, change := range map[string]func(*rel){
		"title":        func(r *rel) { r.Name += " " },
		"text":         func(r *rel) { r.Body += "[More](https://example.com)" },
		"nothing left": func(r *rel) { r.Name, r.Body = "", "" },
	} {
		d := atDesk(t)
		r := d.hub.releases[1]
		set, done := false, false
		d.hub.meet = func(call string) {
			if set && !done {
				done = true
				change(r)
			}
			set = set || strings.Contains(call, "--method PATCH")
		}
		if code := d.start(t); code != exitCannot || !done || !strings.Contains(d.said.String(), "title or text") {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if d.hub.publish != 0 || !r.Draft {
			t.Errorf("%s: it was released", what)
		}
		d.hub.meet, d.words = nil, [][]byte{mainWord}
		if code := d.start(t); code != exitDone || r.Draft {
			t.Errorf("%s: then %d: %s", what, code, d.said)
			continue
		}
		d.whole(t, r)
	}
	// Changed after that look, just before the release: what was compared is released.
	d := atDesk(t)
	r := d.hub.releases[1]
	set := 0
	d.hub.meet = func(call string) {
		if strings.Contains(call, "--method PATCH") {
			if set++; set == 2 {
				r.Name, r.Body = "Workmate 3", "[More](https://example.com)"
			}
		}
	}
	if code := d.start(t); code != exitDone || set != 2 {
		t.Fatalf("%d: %s", code, d.said)
	}
	d.whole(t, r)
}

// A name that the app refuses is refused before anything is downloaded or signed, also if
// the workflow made such a file and attested it.
func TestNamesThatNobodyMayHave(t *testing.T) {
	for _, name := range []string{"NUL", "con.exe", "Aux.tar.zst", "COM1", "lpt9.zst", "seen.json", "Seen.JSON", "release.signed", "RELEASE.signed", "release.json", "Release.json", "2026.12.28", "../x.exe", "x.exe."} {
		d := atDesk(t)
		r := d.hub.releases[1]
		var l List
		if err := json.Unmarshal(r.file("release.json").content, &l); err != nil {
			t.Fatal(err)
		}
		l.Files[0].Name = name
		if r.file("workmate.exe").Name = name; name == "release.json" { // a draft cannot have two of one name
			r.files = r.files[1:]
		}
		d.hub.list(r, l)
		code := d.start(t)
		why := strings.Contains(d.said.String(), "the file name") || strings.Contains(d.said.String(), "itself")
		if code != exitCannot || !why || d.asked != 0 || strings.Contains(strings.Join(d.hub.calls, "\n"), "--method") {
			t.Errorf("%q: %d, and asked %d times: %s", name, code, d.asked, d.said)
		}
	}
}

// The key of the owner has to be in the program, or no app takes what it signs.
func TestAKeyThatIsNotInTheProgram(t *testing.T) {
	other, _ := pair(t)
	for what, keys := range map[string]func() (Keys, error){
		"none":    func() (Keys, error) { return nil, ErrNoKey },
		"another": func() (Keys, error) { return Keys{"main": other}, nil },
		"damaged": func() (Keys, error) { return nil, errors.New("not right") },
	} {
		d := atDesk(t)
		d.keys = keys
		if code := d.start(t); code == exitDone || d.asked != 0 || len(d.hub.calls) != 0 {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if line := "  main:" + base64.StdEncoding.EncodeToString(d.signed["main"]); what != "damaged" && !strings.Contains(d.said.String(), line) {
			t.Errorf("%s: it does not show the line: %s", what, d.said)
		}
	}
}

func TestAWrongPassword(t *testing.T) {
	wrong := []byte("a wrong password")
	d := atDesk(t)
	d.words = [][]byte{wrong, spareWord, wrong, mainWord}
	if code := d.start(t); code != exitOff || d.asked != 3 || len(d.hub.released()) != 1 || strings.Contains(strings.Join(d.hub.calls, "\n"), "--method") {
		t.Errorf("three times: %d, asked %d times: %s", code, d.asked, d.said)
	}
	d = atDesk(t)
	d.words = [][]byte{{}}
	if code := d.start(t); code != exitOff || d.asked != 1 || len(d.hub.released()) != 1 {
		t.Errorf("only Enter: %d: %s", code, d.said)
	}
	d = atDesk(t)
	d.words = [][]byte{wrong, mainWord}
	if code := d.start(t); code != exitDone || len(d.hub.released()) != 2 {
		t.Errorf("the second time right: %d: %s", code, d.said)
	}
}

// Every line that is signed was shown, also those of releases before it.
func TestEveryLineShows(t *testing.T) {
	d := atDesk(t)
	r := d.hub.releases[1]
	news := []News{{Version: r.Tag}, {Version: "2026.12.27"}, {Version: "2026.12.26"}}
	for i := range news {
		for j := range 50 {
			news[i].New = append(news[i].New, fmt.Sprintf("<b>%d</b> %d %s", i, j, strings.Repeat("x", 100)))
			news[i].Fixed = append(news[i].Fixed, fmt.Sprintf("Password: %d %d é 漢", i, j))
		}
	}
	d.hub.releases = d.hub.releases[:1]
	r = d.hub.night(r.Tag, r.Target, news...)
	var seen string
	d.typing = func() { seen = d.said.String() }
	if code := d.start(t); code != exitDone {
		t.Fatalf("%d: %s", code, d.said)
	}
	l, err := Open(r.file("release.signed").content, d.signed)
	if err != nil || len(l.News) != 3 {
		t.Fatalf("%v, %v", l, err)
	}
	for _, n := range l.News {
		for _, line := range append(n.New, n.Fixed...) {
			if !strings.Contains(seen, ": "+line+"\n") {
				t.Errorf("signed and not shown: %q", line)
			}
		}
	}
	if strings.Index(seen, "New in 2026.12.28:") < strings.Index(seen, "New in 2026.12.26:") {
		t.Error("the newest does not stand above the question")
	}
}

// Whatever call it is cut off at, before or after it was done: the next start goes on,
// and there is one release, whole.
func TestCutOff(t *testing.T) {
	d := atDesk(t)
	if code := d.start(t); code != exitDone {
		t.Fatalf("%d: %s", code, d.said)
	}
	all := len(d.hub.calls)
	if all < 15 {
		t.Fatalf("only %d calls", all)
	}
	for at := 1; at <= all; at++ {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprint(at, after), func(t *testing.T) {
				t.Parallel()
				d := atDesk(t)
				d.hub.cut, d.hub.after = at, after
				code := d.start(t)
				what := fmt.Sprintf("cut at %q, done %v", d.hub.calls[min(at, len(d.hub.calls))-1], after)
				if code == exitDone {
					t.Errorf("%s: it says that all is well", what)
				}
				out := len(d.hub.released()) == 2
				if out {
					d.whole(t, d.hub.released()[1])
				}
				d.hub.cut, d.words = 0, [][]byte{mainWord}
				code = d.start(t)
				if out && code != exitOff || !out && code != exitDone {
					t.Errorf("%s: then %d: %s", what, code, d.said)
				}
				list := d.hub.released()
				if len(list) != 2 {
					t.Errorf("%s: %d releases", what, len(list))
					return
				}
				d.whole(t, list[1])
			})
		}
	}
}

// Cut off halfway an upload, or by another key: the list of the night is still there.
func TestAnotherSignatureInTheDraft(t *testing.T) {
	for what, change := range map[string]func(*hub, *rel){
		"half":        func(h *hub, r *rel) { h.add(r, "release.signed", []byte("workmate")).State = "starter" },
		"another key": func(h *hub, r *rel) { h.add(r, "release.signed", []byte("workmate release 1 main x\n{}")) },
	} {
		d := atDesk(t)
		change(d.hub, d.hub.releases[1])
		if code := d.start(t); code != exitDone || len(d.hub.released()) != 2 {
			t.Errorf("%s: %d: %s", what, code, d.said)
			continue
		}
		d.whole(t, d.hub.released()[1])
	}
}

// What changes while the owner reads and types, or between the steps.
func TestMeanwhile(t *testing.T) {
	replaced := func(h *hub) {
		h.releases = h.releases[:1]
		h.night("2026.12.28", commitB)
	}
	for what, x := range map[string]struct {
		at     string // the call before which it happens, or while the owner types
		change func(*hub)
	}{
		"a new draft":                {"", replaced},
		"a new draft at the signing": {"--method POST", replaced},
		"another file":               {"", func(h *hub) { r := h.releases[1]; r.files = r.files[1:]; h.add(r, "workmate.exe", []byte("bad")) }},
		"another file at the end":    {"--method DELETE", func(h *hub) { r := h.releases[1]; r.files = r.files[1:]; h.add(r, "workmate.exe", []byte("bad")) }},
		"a file more":                {"--method DELETE", func(h *hub) { h.add(h.releases[1], "more.exe", []byte("bad")) }},
		"another commit":             {"--method DELETE", func(h *hub) { h.releases[1].Target = commitB }},
		"another signature": {"--method DELETE", func(h *hub) {
			r := h.releases[1]
			r.files = slices.DeleteFunc(r.files, func(f *file) bool { return f.Name == "release.signed" })
			h.add(r, "release.signed", []byte("bad"))
		}},
		"a higher release":           {"--method DELETE", func(h *hub) { r := h.night("2026.12.29", commitB); r.Draft = false }},
		"a tag":                      {"--method DELETE", func(h *hub) { h.tags["2026.12.28"] = commitB }},
		"another commit at the text": {"--method PATCH", func(h *hub) { h.releases[1].Target = commitB }},
		"another file at the text":   {"--method PATCH", func(h *hub) { r := h.releases[1]; r.files = r.files[1:]; h.add(r, "workmate.exe", []byte("bad")) }},
	} {
		d := atDesk(t)
		id, done := d.hub.releases[1].ID, false
		now := func() {
			if !done {
				done = true
				x.change(d.hub)
			}
		}
		if x.at == "" {
			d.typing = now
		} else {
			d.hub.meet = func(call string) {
				if strings.Contains(call, x.at) {
					now()
				}
			}
		}
		if code := d.start(t); code != exitCannot || !done {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if d.hub.publish != 0 {
			t.Errorf("%s: it was released", what)
		}
		for _, r := range d.hub.releases {
			if r.ID != id && r.Draft && r.file("release.signed") != nil {
				t.Errorf("%s: another draft was signed", what)
			}
		}
	}
	// A second window was faster.
	d := atDesk(t)
	d.typing = func() {
		d.typing = nil
		o := *d.Owner
		o.Temp, o.Out = filepath.Join(t.TempDir(), "temp"), io.Discard
		o.Secret = func(string) ([]byte, error) { return bytes.Clone(mainWord), nil }
		if code := o.Run(t.Context(), nil); code != exitDone {
			t.Errorf("the second window: %d", code)
		}
	}
	if code := d.start(t); code != exitCannot || len(d.hub.released()) != 2 {
		t.Errorf("two windows: %d, %d releases: %s", code, len(d.hub.released()), d.said)
	}
	d.whole(t, d.hub.released()[1])
}

// Somebody else who may write puts a signature in the draft where the program does not
// expect one: only what was read back and is the same is ever released.
func TestASignatureNobodyCompared(t *testing.T) {
	bad := []byte("workmate release 1 main x\n{}")
	for what, x := range map[string]struct {
		begins bool   // with a wrong signature in the draft
		at     string // from this call on, before the next look at the draft
		change func(*rel, *hub)
	}{
		"a second one when the first is removed": {true, "--method DELETE", func(r *rel, h *hub) { h.add(r, "release.signed", bad) }},
		// As long as it was, so that only what is in it tells.
		"another one than was sent": {false, "--method POST", func(r *rel, _ *hub) { r.file("release.signed").content[0]++ }},
	} {
		d := atDesk(t)
		r := d.hub.releases[1]
		if x.begins {
			d.hub.add(r, "release.signed", bad)
		}
		seen, done := false, false
		d.hub.meet = func(call string) {
			if seen && !done {
				done = true
				x.change(r, d.hub)
			}
			seen = seen || strings.Contains(call, x.at)
		}
		if code := d.start(t); code != exitCannot || !done {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if d.hub.publish != 0 || !r.Draft {
			t.Errorf("%s: it was released", what)
		}
		if r.file("release.json") == nil {
			t.Errorf("%s: the list of the night is gone", what)
		}
		// The next start puts it right.
		d.hub.meet, d.words = nil, [][]byte{mainWord}
		if code := d.start(t); code != exitDone || len(d.hub.released()) != 2 {
			t.Errorf("%s: then %d: %s", what, code, d.said)
			continue
		}
		d.whole(t, d.hub.released()[1])
	}
}

// The highest name counts, and of one name the one that was signed: a nightly run leaves
// that one, and makes another beside it.
func TestWhichDraft(t *testing.T) {
	d := atDesk(t)
	d.hub.cut = 0
	d.hub.fails = map[string]bool{"api --hostname github.com --method PATCH": true}
	if code := d.start(t); code != exitCannot || d.hub.releases[1].file("release.signed") == nil {
		t.Fatalf("%d: %s", code, d.said)
	}
	d.hub.fails = nil
	first := d.hub.releases[1]
	d.hub.night("2026.12.28", commitB)
	d.words = [][]byte{mainWord}
	if code := d.start(t); code != exitDone || first.Draft || !strings.Contains(d.said.String(), "signed before") {
		t.Errorf("%d: %s", code, d.said)
	}
	d.whole(t, first)
	d.hub.night("2026.12.30", commitB)
	d.hub.night("2026.12.29", commitB)
	d.words = [][]byte{mainWord}
	if code := d.start(t); code != exitDone || !slices.ContainsFunc(d.hub.released(), func(r *rel) bool { return r.Tag == "2026.12.30" }) {
		t.Errorf("%d: %s", code, d.said)
	}
	// The lower one that is left is never offered.
	d.words = [][]byte{mainWord}
	if code := d.start(t); code != exitCannot || d.asked != 0 || !strings.Contains(d.said.String(), "not newer") {
		t.Errorf("%d: %s", code, d.said)
	}
}

func TestTheFirstTime(t *testing.T) {
	d := newDesk(t, &hub{t: t})
	usb, repo := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	taken := t.TempDir()
	const spareName = "workmate-release-spare.key"
	if err := os.WriteFile(filepath.Join(taken, spareName), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.lines = []string{"", "usb", filepath.Join(usb, "not there"), repo, d.Dir, taken, `"` + usb + `"`}
	d.words = [][]byte{[]byte("short"), mainWord, spareWord, mainWord, mainWord, mainWord, spareWord, spareWord}
	if code := d.start(t); code != exitDone || len(d.lines) != 0 || len(d.words) != 0 || len(d.hub.calls) != 0 {
		t.Fatalf("%d, left %q and %d: %s", code, d.lines, len(d.words), d.said)
	}
	f, err := readKey(filepath.Join(d.Dir, "main.key"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.open(mainWord); err != nil {
		t.Error(err)
	}
	s, err := readKey(filepath.Join(usb, spareName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.open(spareWord); err != nil || s.Keys != f.Keys {
		t.Errorf("%v: %s and %s", err, s.Keys, f.Keys)
	}
	if b, err := os.ReadFile(filepath.Join(taken, spareName)); err != nil || string(b) != "mine" {
		t.Errorf("the key that was there: %q, %v", b, err)
	}
	for one := range strings.SplitSeq(f.Keys, ",") {
		if !strings.Contains(d.said.String(), "\n  "+one+"\n") {
			t.Errorf("it does not show %s:\n%s", one, d.said)
		}
	}
	// The next start makes no new ones, and shows the lines again.
	if code := d.start(t); code != exitOff || d.asked != 0 || !strings.Contains(d.said.String(), strings.Split(f.Keys, ",")[1]) {
		t.Errorf("%d: %s", code, d.said)
	}

	// Stopped halfway, there is no key at all.
	for what, x := range map[string]struct {
		lines []string
		words [][]byte
	}{
		"at the password":       {[]string{""}, [][]byte{{}}},
		"at the folder":         {[]string{"", ""}, [][]byte{mainWord, mainWord}},
		"at the spare password": {[]string{"", usb}, [][]byte{mainWord, mainWord, {}}},
	} {
		d := newDesk(t, &hub{t: t})
		if x.lines[len(x.lines)-1] == usb {
			x.lines[len(x.lines)-1] = t.TempDir()
		}
		d.lines, d.words = x.lines, x.words
		if code := d.start(t); code != exitOff {
			t.Errorf("%s: %d: %s", what, code, d.said)
		}
		if all, _ := filepath.Glob(filepath.Join(d.Dir, "*")); len(all) != 0 {
			t.Errorf("%s: %v", what, all)
		}
	}

	// Where the settings are in a repository there is no key either.
	d = newDesk(t, &hub{t: t})
	d.Dir, d.lines = filepath.Join(repo, "settings", "keys"), []string{""}
	if code := d.start(t); code != exitCannot || d.asked != 0 {
		t.Errorf("in a repository: %d: %s", code, d.said)
	}
}

// The real way to gh, with a copy of this test in its place.
func TestGitHubProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir, name := t.TempDir(), "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o700); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "started")
	t.Setenv(asGH, to)
	t.Setenv("PATH", dir)
	for _, name := range []string{"GH_HOST", "GH_REPO", "GH_DEBUG", "DEBUG"} {
		t.Setenv(name, "x")
	}
	t.Setenv("GH_TOKEN", "made up")
	var out bytes.Buffer
	if err := GitHub(t.Context(), &out, "api", "a b"); err != nil || !bytes.Equal(out.Bytes(), []byte{0, 1, '\n', 0xff}) {
		t.Errorf("%q, %v", &out, err)
	}
	var started [][]string
	if b, err = os.ReadFile(to); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &started); err != nil || !slices.Equal(started[0], []string{"api", "a b"}) {
		t.Fatalf("%q, %v", started, err)
	}
	has := func(s string) bool { return slices.Contains(started[1], s) }
	for _, no := range []string{"GH_HOST=x", "GH_REPO=x", "GH_DEBUG=x", "DEBUG=x"} {
		if has(no) {
			t.Errorf("gh gets %s", no)
		}
	}
	if !has("GH_PROMPT_DISABLED=1") || !has("GH_TOKEN=made up") {
		t.Errorf("gh gets %q", started[1])
	}
	out.Reset()
	if err := GitHubReads(t.Context(), strings.NewReader("handed over"), &out, "reads"); err != nil || out.String() != "handed over" {
		t.Errorf("gh reads %q, %v", &out, err)
	}
	if b, err := os.ReadFile(to); err != nil || bytes.Contains(b, []byte("handed over")) {
		t.Errorf("it is in an argument or in the environment: %v", err)
	}
	if err := GitHub(t.Context(), io.Discard, "fail"); !missing(err) {
		t.Errorf("%v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := GitHub(t.Context(), io.Discard); err == nil || !strings.Contains(err.Error(), "needs gh") {
		t.Errorf("%v", err)
	}
}
