// Make makes what goes in a release, for .github/workflows/release.yml:
//
//	key                whether this version trusts the key of the workflow
//	start ...          the list without its files, and the page at GitHub
//	list ...           packs the programs, and makes the message that is signed
//	prove ...          whether a signed list and the files beside it are right
//	name NAME          whether that is the name of a release
//	holds NAME FILE... whether these programs know that they are that release
//	fixed APP UPDATE   whether these look only at GitHub, and trust only the keys of this version
//
// It signs nothing and sends nothing. The titles of pull requests are text of others:
// they only go into files, and never to its output, which GitHub reads.
package main

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/release"
)

// listFile is the list without its files, from start to list. It is in no release:
// release.signed has all of it.
const listFile = "release.json"

const (
	maxText  = 160 // letters of one line of news
	maxLines = 50  // of what is new in one release, and as many of what is repaired
	maxNews  = 20  // releases of which the news are in the list
)

// programs are what check/build.sh and check/keeper.sh built, and as which files they go in a
// release. Apps that people have look for them by what they are for, their system and being
// packed. Only the keeper is asked for by its name: an app takes the one version it knows.
var programs = []struct{ built, name, use, system string }{
	{"workmate.exe", "workmate-windows.zst", "app", "windows/amd64"},
	{"workmate", "workmate-linux.zst", "app", "linux/amd64"},
	{"workmate-update.exe", "workmate-update-windows.zst", "update", "windows/amd64"},
	{"workmate-update", "workmate-update-linux.zst", "update", "linux/amd64"},
	{"workmate-admin.exe", "workmate-admin-windows.zst", "admin", "windows/amd64"},
	{"workmate-server.tar", "workmate-server.tar.zst", "server", "linux/amd64"},
	{"workmate-keeper.exe", "workmate-keeper-windows.zst", "keeper", "windows/amd64"},
}

func main() {
	if err := run(os.Args[1:], os.Stdout, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer, now time.Time) error {
	if len(args) == 0 {
		return errors.New("what to make?")
	}
	switch what, args := args[0], args[1:]; {
	case what == "key" && len(args) == 0:
		_, err := ours()
		return err
	case what == "start":
		return start(args, out, now)
	case what == "list":
		return list(args)
	case what == "prove":
		return prove(args)
	case what == "name" && len(args) == 1:
		_, err := release.Number(args[0])
		return err
	case what == "holds" && len(args) > 1:
		for _, file := range args[1:] {
			if err := holds(args[0], file); err != nil {
				return err
			}
		}
		return nil
	case what == "fixed" && len(args) == 2:
		return fixed(args[0], args[1])
	}
	return fmt.Errorf("%q is not something to make", args)
}

// trusted are the keys of this version.
var trusted = release.Trusted

// ours are those keys, if the one of the workflow is among them.
func ours() (release.Keys, error) {
	const where = "internal/release/keys.go"
	keys, err := trusted()
	if err != nil && !errors.Is(err, release.ErrNoKey) {
		return nil, fmt.Errorf("%s: %w", where, err)
	}
	if keys[release.Workflow] == nil {
		return nil, fmt.Errorf("there is no key %q in %s, so no app would take this release; workmate-release-key makes one", release.Workflow, where)
	}
	return keys, nil
}

// next is the name for a release of today, higher than the last one, and not one of the
// tags: a release on a tag that is there already would be of the commit of that tag.
func next(last string, tags []string, now time.Time) (string, error) {
	day, before := now.UTC().Format("2006.01.02"), int64(0)
	if last != "" {
		var err error
		if before, err = release.Number(last); err != nil {
			return "", err
		}
	}
	for nth := 1; nth < 100; nth++ {
		name := day
		if nth > 1 {
			name = fmt.Sprintf("%s.%d", day, nth)
		}
		if n, err := release.Number(name); err != nil {
			return "", err
		} else if n > before && !slices.Contains(tags, name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no name of today is higher than %s", last)
}

// pull is a pull request, as gh pr list gives it.
type pull struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	MergeCommit struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

var (
	titleForm = regexp.MustCompile(`^([a-z]+)(?:\([^()]*\))?!?: *(.*)$`)
	newsForm  = regexp.MustCompile(`(?m)^News:(.*)$`)
)

// news is what these commits brought for people, the newest first as the commits are.
func news(version string, pulls []pull, commits []string) release.News {
	by := map[string]pull{}
	for _, p := range pulls {
		by[p.MergeCommit.Oid] = p
	}
	n := release.News{Version: version}
	for _, c := range commits {
		p, ok := by[c]
		if !ok || c == "" {
			continue
		}
		kind, text := "", ""
		if m := titleForm.FindStringSubmatch(release.Line(p.Title)); m != nil {
			kind, text = m[1], m[2]
		}
		own := ""
		if m := newsForm.FindStringSubmatch(p.Body); m != nil {
			own = release.Line(m[1])
		}
		if strings.EqualFold(own, "none") || own == "" && kind != "feat" && kind != "fix" {
			continue
		}
		if text = cut(cmp.Or(own, text)); text == "" {
			continue
		}
		to := &n.New
		if kind == "fix" {
			to = &n.Fixed
		}
		if len(*to) < maxLines {
			*to = append(*to, text)
		}
	}
	return n
}

func cut(s string) string {
	if r := []rune(s); len(r) > maxText {
		return strings.TrimSpace(string(r[:maxText-1])) + "…"
	}
	return s
}

// start says the version to GitHub, or nothing if nothing changed for people and no person
// asked for a release.
func start(args []string, out io.Writer, now time.Time) error {
	f := flag.NewFlagSet("start", flag.ContinueOnError)
	pullsFile := f.String("pulls", "", "the merged pull requests, from gh pr list")
	commitsFile := f.String("commits", "", "the commits since the last release, the newest first")
	commit := f.String("commit", "", "the commit of this release")
	when := f.String("time", "", "the time of that commit")
	before := f.String("last", "", "the last release, or empty")
	signed := f.String("before", "", "release.signed of that one, if there is one")
	tagsFile := f.String("tags", "", "all tags, which are names that are taken")
	asked := f.Bool("asked", false, "a person asked for it, so also if nothing changed for people")
	dir := f.String("out", "", "the folder for the list and the page")
	if err := f.Parse(args); err != nil {
		return err
	}
	l := release.List{Repo: release.Repo, Commit: *commit}
	at, err := time.Parse(time.RFC3339, *when)
	if err != nil {
		return err
	}
	l.Time = at.UTC()
	tags, err := os.ReadFile(*tagsFile)
	if err != nil {
		return err
	}
	if l.Version, err = next(*before, strings.Fields(string(tags)), now); err != nil {
		return err
	}
	if l.Number, err = release.Number(l.Version); err != nil {
		return err
	}
	b, err := os.ReadFile(*pullsFile)
	if err != nil {
		return err
	}
	var pulls []pull
	if err := json.Unmarshal(b, &pulls); err != nil {
		return err
	}
	commits, err := os.ReadFile(*commitsFile)
	if err != nil {
		return err
	}
	n := news(l.Version, pulls, strings.Fields(string(commits)))
	if len(n.New)+len(n.Fixed) == 0 && !*asked {
		fmt.Fprintln(os.Stderr, "nothing changed for people since the last release")
		return nil
	}
	l.News = append([]release.News{n}, older(*signed)...)
	l.News = l.News[:min(len(l.News), maxNews)]
	if err := save(*dir, l); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dir, "notes.md"), []byte(release.Page(n, *before, *commit)), 0o644); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "version=%s\n", l.Version)
	return err
}

// older are the news of the releases of before. After a change of the keys the list of
// before can be one that this version does not trust. Then the news start again, because
// they are no reason to have no release.
func older(file string) []release.News {
	if file == "" {
		return nil
	}
	keys, err := trusted()
	var b []byte
	if err == nil {
		b, err = os.ReadFile(file)
	}
	var l *release.List
	if err == nil {
		l, err = release.Open(b, keys)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "the news of releases of before are left out:", err)
		return nil
	}
	return l.News
}

func save(dir string, l release.List) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, listFile), append(b, '\n'), 0o644)
}

func content(b []byte) release.Content {
	sum := sha256.Sum256(b)
	return release.Content{Size: int64(len(b)), Sum: hex.EncodeToString(sum[:])}
}

// list makes the files of a release, and the message to sign with the list of them in it.
func list(args []string) error {
	f := flag.NewFlagSet("list", flag.ContinueOnError)
	from := f.String("start", "", "the folder that start made")
	built := f.String("built", "", "the folder with the programs that were built")
	dir := f.String("out", "", "the folder for the files of the release")
	unsigned := f.String("unsigned", "", "the file for what has to be signed")
	if err := f.Parse(args); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(*from, listFile))
	if err != nil {
		return err
	}
	var l release.List
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	var first, updates []release.File
	for _, p := range programs {
		b, err := os.ReadFile(filepath.Join(*built, p.built))
		if err != nil {
			return err
		}
		if len(b) == 0 {
			return fmt.Errorf("%s is empty", p.built)
		}
		plain := content(b)
		if p.use == "app" || p.use == "admin" { // people download it as it is, for their first time
			first = append(first, release.File{Name: p.built, For: p.use, System: p.system, Content: plain})
			if err := os.WriteFile(filepath.Join(*dir, p.built), b, 0o755); err != nil {
				return err
			}
		}
		pack, err := packed.Pack(b)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*dir, p.name), pack, 0o644); err != nil {
			return err
		}
		updates = append(updates, release.File{Name: p.name, For: p.use, System: p.system, Content: content(pack), Unpacked: &plain})
	}
	l.Files = append(first, updates...)
	if err := fit(&l); err != nil {
		return err
	}
	if b, err = release.Unsigned(l); err != nil {
		return err
	}
	return os.WriteFile(*unsigned, b, 0o644)
}

// prove looks at a signed list as an app does, with the keys of this version, and at each
// file of it. There may be no other file beside them.
func prove(args []string) error {
	f := flag.NewFlagSet("prove", flag.ContinueOnError)
	signed := f.String("signed", "", "release.signed")
	dir := f.String("files", "", "the folder with the files of the release")
	version := f.String("version", "", "the version that it has to be")
	commit := f.String("commit", "", "the commit that it has to be of")
	if err := f.Parse(args); err != nil {
		return err
	}
	keys, err := ours()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(*signed)
	if err != nil {
		return err
	}
	// Only the key of the workflow: another one that apps trust did not sign here.
	l, err := release.Open(b, release.Keys{release.Workflow: keys[release.Workflow]})
	if err != nil {
		return fmt.Errorf("the secret key at GitHub does not belong to the key %q in internal/release/keys.go, or the list is not right: %w", release.Workflow, err)
	}
	if l.Version != *version || l.Commit != *commit {
		return fmt.Errorf("the list is of %s from %s, and has to be of %s from %s", l.Version, l.Commit, *version, *commit)
	}
	for _, x := range l.Files {
		b, err := os.ReadFile(filepath.Join(*dir, x.Name))
		if err != nil {
			return err
		}
		if content(b) != x.Content {
			return fmt.Errorf("%s is not what the list says", x.Name)
		}
		if x.Unpacked == nil {
			continue
		}
		if b, err = packed.OpenTo(b, x.Unpacked.Size); err != nil {
			return fmt.Errorf("%s does not open: %w", x.Name, err)
		}
		if content(b) != *x.Unpacked {
			return fmt.Errorf("%s holds something else than the list says", x.Name)
		}
	}
	all, err := os.ReadDir(*dir)
	if err != nil {
		return err
	}
	if len(all) != len(l.Files) { // no name is twice in a list
		return fmt.Errorf("there are %d files, and %d in the list", len(all), len(l.Files))
	}
	return nil
}

// fit leaves out the oldest news until the list can be signed. The first line of the
// signed file, with the name of the key and the signature, needs less than 1 KB.
func fit(l *release.List) error {
	for {
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if len(b) <= release.MaxList-1<<10 {
			return nil
		}
		if len(l.News) < 2 {
			return errors.New("the list is too large, also without the news of before")
		}
		l.News = l.News[:len(l.News)-1]
	}
}

// inside is the name of a release as the linker writes it: with a zero behind it. A
// program that is built with -trimpath does not say what was set with -X, and the linker
// is silent if it leaves the name out because nothing uses it.
var inside = regexp.MustCompile(`20\d\d\.\d\d\.\d\d(?:\.\d+)?\x00`)

// holds looks in a program itself. An empty name is an own build: that has none.
func holds(name, file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var found []string
	for _, m := range inside.FindAll(b, -1) {
		one := string(m[:len(m)-1])
		if _, err := release.Number(one); err == nil && !slices.Contains(found, one) {
			found = append(found, one)
		}
	}
	if name == "" && len(found) == 0 || name != "" && slices.Equal(found, []string{name}) {
		return nil
	}
	return fmt.Errorf("%s has to be the release %q, and has %q in it", file, name, found)
}

var (
	keyInside   = regexp.MustCompile(`:([A-Za-z0-9+/]{43}=)`)
	localInside = regexp.MustCompile(`http://127\.0\.0\.1:\d+/[A-Za-z0-9/._-]*release\.signed`)
)

// trialProject is the project in Docker of a program that check/build.sh built for a test.
const trialProject = "workmate-install"

// otherKey gives a key in a program that is not one of ours. Go writes the hash of each
// library in it too, in the same form, and says itself which those are.
func otherKey(file string, b []byte, keys release.Keys) string {
	var libraries []string
	if info, err := buildinfo.ReadFile(file); err == nil {
		for _, m := range append(info.Deps, &info.Main) {
			for ; m != nil; m = m.Replace {
				libraries = append(libraries, m.Sum)
			}
		}
	}
	for _, m := range keyInside.FindAllSubmatch(b, -1) {
		key := string(m[1])
		pub, err := base64.StdEncoding.DecodeString(key)
		if err != nil || slices.Contains(libraries, "h1:"+key) {
			continue
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(keys)), func(k ed25519.PublicKey) bool { return bytes.Equal(k, pub) }) {
			return key
		}
	}
	return ""
}

// fixed looks in the app and the workmate-update that people get. A test builds both with
// another address and other keys, and nothing of that may ever get to people.
func fixed(app, update string) error {
	at, err := release.Address()
	if err != nil {
		return err
	}
	keys, err := trusted()
	if err != nil && !errors.Is(err, release.ErrNoKey) {
		return err
	}
	for _, file := range []string{app, update} {
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		for name, pub := range keys {
			if one := name + ":" + base64.StdEncoding.EncodeToString(pub); !bytes.Contains(b, []byte(one)) {
				return fmt.Errorf("%s does not trust the key %s", file, one)
			}
		}
		if key := otherKey(file, b, keys); key != "" {
			return fmt.Errorf("%s has the key %s in it, which is not in internal/release/keys.go", file, key)
		}
		if m := localInside.Find(b); m != nil {
			return fmt.Errorf("%s looks for releases at %s", file, m)
		}
		if bytes.Contains(b, []byte(trialProject)) {
			return fmt.Errorf("%s is built for a test: it has %s in it", file, trialProject)
		}
		if file == app && !bytes.Contains(b, []byte(at)) { // the other one never looks
			return fmt.Errorf("%s does not look for releases at %s", file, at)
		}
	}
	return nil
}
