package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
)

// What GitHub takes. Tests make these smaller.
var (
	tooLarge  int64 = 100 << 20 // of one file
	quiteBig  int64 = 50 << 20  // it takes that, and warns
	mostAtOne int64 = 2 << 30   // of one push
)

const (
	mostThings = 2000 // to choose from
	mostNamed  = 50   // files that the screen names
)

const (
	isIgnored = "Named in .gitignore."
	isEmpty   = "Empty, and git keeps no empty folder."
)

// ErrChanged says that something is not as the screen showed it.
var ErrChanged = errors.New("something changed here since this was shown, so nothing is sent. Look at it again")

// Goes is what would go from a folder to a new repository, and what stays.
type Goes struct {
	Mark    string `json:"mark"` // of what is shown
	Problem string `json:"problem,omitempty"`

	// Of a folder without git: the choice.
	Things []Thing `json:"things,omitempty"`

	// Of a repository: the current branch, with its history.
	Git     bool     `json:"git,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Commit  string   `json:"-"`
	Commits int      `json:"commits,omitempty"`
	Bytes   int64    `json:"bytes,omitempty"`
	Secrets []string `json:"secrets,omitempty"` // names in any commit that look like a sign-in or a key
	Big     []string `json:"big,omitempty"`     // files for which GitHub warns
	More    int      `json:"more,omitempty"`    // secrets that are not in the list
	Others  int      `json:"others,omitempty"`  // branches that stay
	Loose   int      `json:"loose,omitempty"`   // files in no commit, which stay
	Skipped string   `json:"skipped,omitempty"` // filters that were not started, so Loose can be too high

	all []entry
}

// Thing is a file or folder that goes, or stays.
type Thing struct {
	Name  string `json:"name"` // from the folder, with "/"
	Dir   bool   `json:"dir,omitempty"`
	Files int    `json:"files,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	Why   string `json:"why,omitempty"`   // what is with it
	Off   bool   `json:"off,omitempty"`   // it has no tick at first
	Never bool   `json:"never,omitempty"` // and cannot get one
	Rest  int    `json:"rest,omitempty"`  // of a folder that a program made: what stays, also with a tick
}

// Sorts knows the folders that are no work of a person.
type Sorts struct {
	Built  func(name string) bool         // a program makes it
	Closed func(path string) (why string) // it may not go
}

type entry struct {
	name  string // with "/"
	dir   bool
	size  int64
	time  int64
	why   string
	off   bool
	never bool
	built bool
	in    string // the Thing that it belongs to
	rest  bool   // it stays, also if that has a tick
}

var (
	secretName = regexp.MustCompile(`(?is)^(?:\.env(?:\..+)?|.+\.env|.+\.(?:pem|key|p8|p12|pfx|jks|keystore|kdbx?|ppk|ovpn|tfstate)|id_(?:rsa|dsa|ecdsa|ed25519)(?:_sk)?|` +
		`[._]netrc|\.(?:npmrc|pypirc|pgpass|git-credentials|htpasswd|dockercfg|boto|s3cfg)|(?:credentials?|secrets?|tokens?|passwords?)(?:\.(?:json|ya?ml|toml|ini|txt|xml|properties|csv|cfg|conf))?|` +
		`.*service[-_]?account.*\.json|client_secret.*\.json|wg\d+\.conf|\.(?:ssh|aws|gnupg|kube|azure))$`).MatchString
	anExample = regexp.MustCompile(`(?i)\.(?:example|sample|template|dist|defaults?)$`).MatchString
)

// looksSecret goes by the names on the way to a file, never by what is in it.
func looksSecret(name string) bool {
	return slices.ContainsFunc(strings.Split(name, "/"), func(s string) bool { return secretName(s) && !anExample(s) })
}

// untouched keeps out what a repository can hold to show another history than
// the one that goes.
var untouched = []string{"GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null", "GIT_NO_LAZY_FETCH=1"}

func real(ctx context.Context, dir string, args ...string) (string, error) {
	return runWith(ctx, untouched, dir, args...)
}

// Look tells what would go from a folder to a new repository. It changes
// nothing. In temp, which has to be there, it keeps something for a moment.
func Look(ctx context.Context, folder, temp string, s Sorts) (Goes, error) {
	if _, err := os.Lstat(filepath.Join(folder, ".git")); err == nil {
		return lookAtBranch(ctx, folder, s)
	}
	return lookAtFiles(ctx, folder, temp, s)
}

func lookAtFiles(ctx context.Context, folder, temp string, s Sorts) (out Goes, err error) {
	var built []string
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == folder {
			return err
		}
		rel, _ := filepath.Rel(folder, p)
		e := entry{name: filepath.ToSlash(rel), dir: d != nil && d.IsDir()}
		never := func(why string) error {
			e.why, e.off, e.never = why, true, true
			out.all = append(out.all, e)
			if e.dir {
				return fs.SkipDir
			}
			return nil
		}
		if e.dir && d.Name() == Dir {
			return fs.SkipDir // of Workmate itself
		}
		if why := s.Closed(p); why != "" {
			return never(why)
		}
		if err != nil {
			return never("It cannot be read.")
		}
		if !utf8.ValidString(e.name) {
			return never("Its name has signs that not every system knows.")
		}
		if e.dir {
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				return never("A repository of its own.")
			}
			in := slices.ContainsFunc(built, func(b string) bool { return strings.HasPrefix(e.name, b+"/") })
			if e.built = !in && s.Built(d.Name()); e.built {
				built = append(built, e.name)
				e.why, e.off = "Made by a program, which can make it again.", true
			}
			out.all = append(out.all, e)
			return nil
		}
		info, err := os.Lstat(p) // on Windows a list of a folder can be behind
		if err != nil {
			return never("It cannot be read.")
		}
		if !info.Mode().IsRegular() {
			return never("A link to another place.")
		}
		e.size, e.time = info.Size(), info.ModTime().UnixNano()
		switch {
		case e.size > tooLarge:
			return never("Too large: GitHub takes no file above " + inMB(tooLarge) + ".")
		case looksSecret(e.name):
			e.why, e.off = "Looks like a sign-in or a key.", true
		case e.size > quiteBig:
			e.why = "Large: GitHub takes it, and advises against files above " + inMB(quiteBig) + "."
		}
		out.all = append(out.all, e)
		return nil
	})
	if err != nil {
		return out, err
	}
	if err := ignored(ctx, folder, temp, out.all); err != nil {
		return out, err
	}
	out.Things = things(out.all)
	if len(out.Things) > mostThings {
		out.Things, out.Problem = nil, fmt.Sprintf("There are more than %d things to choose from here. Put them in folders, or begin with git yourself and commit what has to go.", mostThings)
	}
	sum := sha256.New()
	for _, e := range out.all {
		fmt.Fprintf(sum, "%q %v %d %d %q %q\n", e.name, e.dir, e.size, e.time, e.why, e.in)
	}
	out.Mark = "files " + hex.EncodeToString(sum.Sum(nil))
	return out, nil
}

func inMB(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// asRepo lets git work on a folder without git, with a repository elsewhere. Only
// a .gitignore in the folder counts, so that the screen does not go by a list
// that nobody sees there.
func asRepo(folder, gitDir string) []string {
	return []string{"--git-dir=" + gitDir, "--work-tree=" + folder, "-c", "core.excludesFile=", "-c", "core.safecrlf=false"}
}

// ignored marks what a .gitignore in the folder names.
func ignored(ctx context.Context, folder, temp string, all []entry) error {
	if !slices.ContainsFunc(all, func(e entry) bool { return path.Base(e.name) == ".gitignore" }) {
		return nil
	}
	dir, err := os.MkdirTemp(temp, "look-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if _, err := run(ctx, dir, "init", "--quiet", "--template="); err != nil {
		return err
	}
	var list bytes.Buffer
	for _, e := range all {
		list.WriteString(e.name + "\x00")
	}
	named, err := ignoredOf(ctx, folder, asRepo(folder, filepath.Join(dir, ".git")), list.Bytes())
	if err != nil {
		return err
	}
	for i := range all {
		if e := &all[i]; named[e.name] {
			e.why, e.off, e.never, e.built = isIgnored, true, true, false
		}
	}
	return nil
}

// things puts together what a person chooses from: what is directly in the
// folder, and what is deeper but needs a choice of its own.
func things(all []entry) []Thing {
	out, at := []Thing{}, map[string]int{}
	closed := map[string]bool{} // nothing in it is a choice of its own
	for i := range all {
		e := &all[i]
		up, inside := "", false
		for p := path.Dir(e.name); p != "." && up == ""; p = path.Dir(p) {
			if _, ok := at[p]; ok {
				up, inside = p, closed[p]
			}
		}
		if inside {
			e.in, e.rest = up, e.never || e.off
			if t := &out[at[up]]; e.rest && !t.Never {
				t.Rest++
			} else if !e.dir {
				t.Files, t.Bytes = t.Files+1, t.Bytes+e.size
			}
			continue
		}
		if up != "" && e.why == "" {
			e.in = up
			if !e.dir {
				t := &out[at[up]]
				t.Files, t.Bytes = t.Files+1, t.Bytes+e.size
			}
			continue
		}
		e.in, at[e.name], closed[e.name] = e.name, len(out), e.dir && (e.built || e.never)
		t := Thing{Name: e.name, Dir: e.dir, Why: e.why, Off: e.off, Never: e.never}
		if !e.dir {
			t.Files, t.Bytes = 1, e.size
		}
		out = append(out, t)
	}
	// Git keeps no empty folder. One in which each thing has a choice of its own
	// needs none itself.
	list := out[:0:0]
	for _, t := range out {
		if t.Dir && t.Files == 0 && t.Rest == 0 && t.Why == "" {
			if slices.ContainsFunc(out, func(x Thing) bool { return strings.HasPrefix(x.Name, t.Name+"/") }) {
				continue
			}
			t.Why, t.Off, t.Never = isEmpty, true, true
		}
		list = append(list, t)
	}
	return list
}

// MarkOf is the mark of a branch at a commit.
func MarkOf(branch, commit string) string { return "branch " + branch + " " + commit }

// Fits says why a choice does not go with what is there, if it does not.
func (g Goes) Fits(take []string) error {
	if g.Git {
		return nil
	}
	_, _, err := g.chosen(take)
	return err
}

// chosen gives the files that go, and what .gitignore gets for the rest.
func (g Goes) chosen(take []string) (files, left []string, err error) {
	ticked := map[string]bool{}
	for _, t := range g.Things {
		ticked[t.Name] = slices.Contains(take, t.Name)
		if ticked[t.Name] && t.Never {
			return nil, nil, errors.New(t.Name + " cannot go to GitHub")
		}
		if t.Why == isEmpty {
			ticked[t.Name] = true // so there is nothing to leave out
		}
	}
	for _, n := range take {
		if !slices.ContainsFunc(g.Things, func(t Thing) bool { return t.Name == n }) {
			return nil, nil, ErrChanged
		}
	}
	// A thing goes only if all that it is in goes as well.
	goes := func(name string) bool {
		for p := name; p != "."; p = path.Dir(p) {
			if on, ok := ticked[p]; ok && !on {
				return false
			}
		}
		return true
	}
	size := int64(0)
	for _, e := range g.all {
		on := goes(e.name) && !e.rest
		if on && !e.dir {
			files, size = append(files, e.name), size+e.size
		}
		if !on && (e.in == e.name && goes(path.Dir(e.name)) || e.rest && goes(e.in)) && e.why != isIgnored {
			left = append(left, ignoreLine(e))
		}
	}
	if size > mostAtOne {
		return nil, nil, errors.New("this is more than the " + inMB(mostAtOne) + " that GitHub takes at once; leave something out")
	}
	return files, left, nil
}

// ignoreLine names one file or folder in a .gitignore, and nothing else. A line
// cannot have a line break in it, so there it takes any sign.
func ignoreLine(e entry) string {
	var b strings.Builder
	b.WriteByte('/')
	for _, r := range []byte(e.name) {
		switch r {
		case '\n', '\r':
			b.WriteByte('?')
			continue
		case '*', '?', '[', ']', '\\', ' ', '#', '!':
			b.WriteByte('\\')
		}
		b.WriteByte(r)
	}
	if e.dir {
		b.WriteByte('/')
	}
	return b.String()
}

// Begin makes a folder without git a repository, with what was chosen in its
// first commit. It is made aside in temp, on the same disk, and gets its place
// when all is ready: a break before that leaves the folder as it was.
func Begin(ctx context.Context, folder, temp, mark string, take []string, s Sorts) (commit, branch string, err error) {
	if err := Plain(temp); err != nil {
		return "", "", err
	}
	if err := errors.Join(Away(temp), os.MkdirAll(temp, 0o755)); err != nil {
		return "", "", err
	}
	defer Away(temp)
	look := func() (Goes, error) {
		g, err := Look(ctx, folder, temp, s)
		if err == nil && (g.Git || g.Mark != mark) {
			err = ErrChanged
		} else if err == nil && g.Problem != "" {
			err = errors.New(g.Problem)
		}
		return g, err
	}
	shown, err := look()
	if err != nil {
		return "", "", err
	}
	files, left, err := shown.chosen(take)
	if err != nil {
		return "", "", err
	}
	args := []string{"init", "--quiet"}
	if name, _ := run(ctx, temp, "config", "--get", "init.defaultBranch"); name == "" {
		args = append(args, "--initial-branch=main")
	}
	if _, err := run(ctx, temp, args...); err != nil {
		return "", "", err
	}
	made := filepath.Join(temp, ".git")
	at := asRepo(folder, made)
	if len(files) > 0 {
		if err := feed(ctx, folder, strings.NewReader(strings.Join(files, "\x00")+"\x00"), append(at, "update-index", "--add", "-z", "--stdin")...); err != nil {
			return "", "", err
		}
	}

	// The .gitignore in the commit is the one that the folder gets at the end.
	ignore := filepath.Join(folder, ".gitignore")
	old, readErr := os.ReadFile(ignore)
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		return "", "", readErr
	}
	now := withLines(old, left)
	if len(left) > 0 && (slices.Contains(files, ".gitignore") || errors.Is(readErr, fs.ErrNotExist)) {
		var id bytes.Buffer
		if err := feedWith(ctx, nil, folder, bytes.NewReader(now), &id, append(at, "hash-object", "-w", "--path=.gitignore", "--stdin")...); err != nil {
			return "", "", err
		}
		if _, err := run(ctx, folder, append(at, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(id.String())+",.gitignore")...); err != nil {
			return "", "", err
		}
		if !slices.Contains(files, ".gitignore") {
			files = append(files, ".gitignore")
		}
	}
	tree, err := run(ctx, folder, append(at, "write-tree")...)
	if err != nil {
		return "", "", err
	}
	// What git made of it, and not what it was asked.
	var held bytes.Buffer
	if err := into(ctx, temp, &held, "ls-tree", "-r", "-z", "--name-only", tree); err != nil {
		return "", "", err
	}
	got := strings.FieldsFunc(held.String(), func(r rune) bool { return r == 0 })
	slices.Sort(got)
	slices.Sort(files)
	if !slices.Equal(got, files) {
		return "", "", errors.New("git would send something else than what was shown, so nothing is sent")
	}
	if uses, err := usesLFS(ctx, temp, tree); err != nil {
		return "", "", err
	} else if uses {
		return "", "", errors.New(noLFS)
	}
	name, email, _ := About(ctx, temp)
	if commit, err = run(ctx, temp, "-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", "--no-gpg-sign", "-m", "First version", tree); err != nil {
		return "", "", err
	}
	if _, err := run(ctx, temp, "update-ref", "HEAD", commit); err != nil {
		return "", "", err
	}
	branch = Branch(ctx, temp)
	// Folders in it can hold copies of sessions too.
	hide := filepath.Join(made, "info", "exclude")
	there, _ := os.ReadFile(hide)
	if err := errors.Join(os.MkdirAll(filepath.Dir(hide), 0o755), os.WriteFile(hide, withLines(there, []string{Dir + "/"}), 0o644)); err != nil {
		return "", "", err
	}
	if _, err := look(); err != nil { // somebody wrote while git read
		return "", "", err
	}
	if len(left) > 0 {
		if err := replace(ignore, now); err != nil {
			return "", "", err
		}
	}
	if err := os.Rename(made, filepath.Join(folder, ".git")); err != nil {
		if len(left) > 0 && readErr == nil {
			replace(ignore, old)
		} else if len(left) > 0 {
			os.Remove(ignore)
		}
		return "", "", err
	}
	return commit, branch, nil
}

// withLines adds lines to a file that a person may have, and keeps all of it.
func withLines(old []byte, lines []string) []byte {
	end := "\n"
	if bytes.Contains(old, []byte("\r\n")) {
		end = "\r\n"
	}
	out := slices.Clone(old)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, end...)
	}
	for _, l := range lines {
		out = append(out, l+end...)
	}
	return out
}

// replace writes a file in one step, so that a break leaves the old or the new
// one.
func replace(file string, b []byte) error {
	mode := fs.FileMode(0o644)
	if st, err := os.Lstat(file); err == nil {
		mode = st.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".gitignore-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close(), os.Chmod(f.Name(), mode)); err != nil {
		return err
	}
	return store.Replace(f.Name(), file)
}

const noLFS = "This folder uses Git LFS, for large files outside the commits. Workmate cannot send those; push it yourself with git, and link it here after that."

// usesLFS reports whether a .gitattributes in a commit or tree says so.
func usesLFS(ctx context.Context, dir, at string) (bool, error) {
	out, err := real(ctx, dir, "grep", "--no-color", "-l", "--no-textconv", "-e", "filter=lfs", at, "--", ":(glob)**/.gitattributes")
	if f := (*failure)(nil); errors.As(err, &f) && f.text == "" { // nothing was found
		return false, nil
	}
	return out != "", err
}

// Whole reports whether all of the history is on this computer.
func Whole(ctx context.Context, dir string) (bool, error) {
	shallow, err := run(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	partial, _ := run(ctx, dir, "config", "--get-regexp", `^(extensions\.partialclone|remote\..*\.promisor)$`)
	return shallow == "false" && partial == "", nil
}

func lookAtBranch(ctx context.Context, folder string, s Sorts) (out Goes, err error) {
	out.Git = true
	if out.Loose, out.Skipped, err = changed(ctx, folder); err != nil {
		return out, err
	}
	if out.Branch = Branch(ctx, folder); out.Branch == "" {
		out.Problem = "This folder is not on a branch now. Go to the one that has to go to GitHub first."
		return out, nil
	}
	if ok, err := has(ctx, folder, "HEAD"); err != nil {
		return out, err
	} else if !ok {
		out.Problem = "There is no commit here yet. Commit first what has to go to GitHub."
		return out, nil
	}
	if out.Commit, err = real(ctx, folder, "rev-parse", "--verify", "refs/heads/"+out.Branch+"^{commit}"); err != nil {
		return out, err
	}
	out.Mark = MarkOf(out.Branch, out.Commit)
	names, err := run(ctx, folder, "for-each-ref", "--format=%(refname)", "refs/heads")
	if err != nil {
		return out, err
	}
	out.Others = len(strings.Fields(names)) - 1
	if whole, err := Whole(ctx, folder); err != nil {
		return out, err
	} else if !whole {
		out.Problem = "Only a part of the history is on this computer. Get the rest first, with git fetch --unshallow."
		return out, nil
	}
	var commits bytes.Buffer
	if err := intoWith(ctx, untouched, folder, &commits, "rev-list", out.Commit); err != nil {
		return out, err
	}
	out.Commits = bytes.Count(commits.Bytes(), []byte{'\n'})
	size, err := real(ctx, folder, "rev-list", "--objects", "--disk-usage", out.Commit)
	if err != nil {
		return out, err
	}
	if out.Bytes, err = strconv.ParseInt(size, 10, 64); err != nil {
		return out, errors.New("git gave no size")
	}
	files, err := everIn(ctx, folder, commits.Bytes())
	if err != nil {
		return out, err
	}
	large, attributes, closed := []string{}, map[string]bool{}, []string{}
	seen, asked := map[string]bool{}, map[string]string{}
	why := func(name string) string {
		if _, ok := asked[name]; !ok {
			asked[name] = s.Closed(filepath.Join(folder, filepath.FromSlash(name)))
		}
		return asked[name]
	}
	named := map[string]bool{}
	for _, f := range files {
		if path.Base(f.name) == ".gitattributes" {
			attributes[f.id] = true
		}
		if seen[f.name] {
			continue
		}
		if !named[f.name] {
			named[f.name] = true
			for i, c := range f.name + "/" { // each folder on the way, and then the file
				if c != '/' || why(f.name[:i]) == "" {
					continue
				}
				if !slices.Contains(closed, f.name[:i]) {
					closed = append(closed, f.name[:i])
				}
				break
			}
		}
		switch {
		case f.size > tooLarge:
			large = append(large, f.name)
		case looksSecret(f.name):
			if len(out.Secrets) < mostNamed {
				out.Secrets = append(out.Secrets, f.name)
			} else {
				out.More++
			}
		case f.size > quiteBig:
			if len(out.Big) < mostNamed {
				out.Big = append(out.Big, f.name)
			}
		default:
			continue // it can be larger in another commit
		}
		seen[f.name] = true
	}
	for id := range attributes {
		if b, err := Blob(ctx, folder, id); err != nil {
			return out, err
		} else if bytes.Contains(b, []byte("filter=lfs")) {
			out.Problem = noLFS
			return out, nil
		}
	}
	some := func(list []string) string {
		if n := len(list) - 5; n > 0 {
			return strings.Join(list[:5], ", ") + fmt.Sprintf(" and %d more", n)
		}
		return strings.Join(list, ", ")
	}
	if len(closed) > 0 {
		out.Problem = "This has to stay here, and it is in a commit, so it would go along: " + some(closed) + ". " + why(closed[0]) + " If a folder that is unlinked may go too, link it again on its own page first."
	} else if len(large) > 0 {
		out.Problem = "GitHub takes no file above " + inMB(tooLarge) + ", and this is in a commit here: " + some(large) + ". It counts also if it was deleted later."
	} else if out.Bytes > mostAtOne {
		out.Problem = "This is more than the " + inMB(mostAtOne) + " that GitHub takes at once. Push it yourself in parts, and link it here after that."
	}
	return out, nil
}

type held struct {
	name, id string
	size     int64
}

// everIn lists each file that some commits ever brought, under each name that it
// had. A name that is only in a merge counts too.
func everIn(ctx context.Context, folder string, commits []byte) ([]held, error) {
	var b bytes.Buffer
	if err := feedWith(ctx, untouched, folder, bytes.NewReader(commits), &b, "diff-tree", "--stdin", "-r", "-c", "--root", "-z", "--no-commit-id", "--no-renames", "--no-abbrev", "--no-ext-diff", "--raw"); err != nil {
		return nil, err
	}
	out, seen, ids := []held{}, map[[2]string]bool{}, map[string]int64{}
	parts := strings.Split(strings.TrimSuffix(b.String(), "\x00"), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		// A colon for each parent, their modes and the new one, their contents and
		// the new one, and what happened.
		head := strings.TrimLeft(parts[i], ":")
		from, f := len(parts[i])-len(head), strings.Fields(head)
		if from == 0 || len(f) != 2*(from+1)+1 {
			return nil, errors.New("git gave an unknown answer")
		}
		mode, id, name := f[from], f[2*from+1], parts[i+1]
		if strings.Trim(id, "0") == "" || mode == "160000" || seen[[2]string{name, id}] {
			continue // gone, or a repository in it, of which only the address goes
		}
		seen[[2]string{name, id}] = true
		ids[id] = 0
		out = append(out, held{name: name, id: id})
	}
	var ask strings.Builder
	for id := range ids {
		ask.WriteString(id + "\n")
	}
	b.Reset()
	if err := feedWith(ctx, untouched, folder, strings.NewReader(ask.String()), &b, "cat-file", "--batch-check=%(objectname) %(objectsize)"); err != nil {
		return nil, err
	}
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		id, size, _ := strings.Cut(l, " ")
		n, err := strconv.ParseInt(size, 10, 64)
		if _, asked := ids[id]; l != "" && (err != nil || !asked) {
			return nil, errors.New("git misses a part of the history")
		}
		ids[id] = n
	}
	for i := range out {
		out[i].size = ids[out[i].id]
	}
	return out, nil
}

// still is how long a sending or a clone may stand still. How long it takes as a
// whole depends on the connection.
const still = 5 * time.Minute

// stillTimer calls a function once that is over. A test has a clock of its own here.
var stillTimer = func(over func()) resetter { return time.AfterFunc(still, over) }

type resetter interface {
	Reset(time.Duration) bool
	Stop() bool
}

// ErrStill says that nothing moved any more.
var ErrStill = errors.New("nothing moved for a while")

// moving sees that git goes on, by what it tells of that, and keeps the rest.
type moving struct {
	timer resetter
	line  []byte
	text  strings.Builder
}

var progress = regexp.MustCompile(`^(?:remote: )?(?:[A-Z][a-z]+(?: [a-z]+)*: +\d+(?:%|,|$)|Total \d+ \(delta|Delta compression using |Cloning into '.*'\.\.\.$)`)

func (m *moving) Write(b []byte) (int, error) {
	m.timer.Reset(still)
	for _, c := range b {
		if c != '\r' && c != '\n' {
			m.line = append(m.line, c)
			continue
		}
		m.end()
	}
	return len(b), nil
}

func (m *moving) end() {
	if len(m.line) > 0 && !progress.Match(m.line) {
		m.text.Write(append(m.line, '\n'))
	}
	m.line = m.line[:0]
}

// asLongAs runs a git that tells how far it is, for as long as something moves. With
// all, what git started ends together with it.
func asLongAs(ctx context.Context, env []string, dir string, out io.Writer, all bool, args ...string) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	told := &moving{timer: stillTimer(func() { stop(ErrStill) })}
	defer told.timer.Stop()
	c, err := command(ctx, env, dir, args...)
	if err != nil {
		return err
	}
	if all {
		whole(c)
	}
	c.Stdout, c.Stderr = out, told
	if err = c.Run(); err == nil {
		return nil
	} else if context.Cause(ctx) == ErrStill {
		return ErrStill
	}
	told.end()
	return failed(told.text.String(), err)
}

// Send pushes one commit to one branch at an address, and nothing else. It goes
// from a repository aside, which only reads the commits of the folder. So no
// setting that somebody wrote in the folder sends it elsewhere, adds a tag or
// starts a program. It takes as long as something moves.
func Send(ctx context.Context, folder, temp, url, commit, branch, token string) error {
	a, done, err := besides(ctx, folder, temp, url, token)
	if err != nil {
		return err
	}
	defer done()
	out := &strings.Builder{}
	err = asLongAs(ctx, append(a.env, "GIT_NO_LAZY_FETCH=1"), a.dir, out, false, "push", "--progress", "--porcelain", "--no-follow-tags", "--no-signed", "--no-verify", "--recurse-submodules=no",
		"--", url, commit+":refs/heads/"+branch)
	if err != nil && err != ErrStill && out.Len() > 0 {
		err = errors.New(err.Error() + "\n" + strings.TrimSpace(out.String())) // why GitHub refused it is there
	}
	return err
}
