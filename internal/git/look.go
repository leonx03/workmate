package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// change is one line of git status.
type change struct {
	what string // two signs: in the index, and in the folder
	path string // from the top of the repository; after a rename the old and the new one
}

// found is what a look saw.
type found struct {
	changes []change
	skipped []string // filters that only the folder names, and that were not started
}

// counts are the values in the settings of a folder that count for a look. None
// of them names a program. What is not here does not count, also what a later git
// adds.
var counts = strings.Fields(`core.autocrlf core.eol core.safecrlf core.filemode core.symlinks core.ignorecase core.precomposeunicode
	core.trustctime core.checkstat core.bigfilethreshold core.sparsecheckout core.sparsecheckoutcone index.sparse
	status.renames status.renamelimit diff.renames diff.renamelimit core.excludesfile core.attributesfile`)

// inFolder reports whether a setting comes from the repository itself.
func (s setting) inFolder() bool { return s.scope == "local" || s.scope == "worktree" }

var isCommit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})?$`)

// look tells what changed in a folder, as git status does. It happens in an empty
// repository aside that uses the files, the index and the commits of the folder,
// and of its settings only those in counts. So nothing in the folder decides which
// programs run, and nothing there is written. What was read is what is used: git
// does not see the settings of the folder again.
func look(ctx context.Context, folder string, full bool) (out found, err error) {
	// Here git also checks who owns the folder.
	var b bytes.Buffer
	if err := into(ctx, folder, &b, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-path", "index", "--git-path", "objects",
		"--git-path", "info/exclude", "--git-path", "info/attributes", "--git-path", "info/sparse-checkout", "--git-path", "git-crypt/keys",
		"--show-object-format", "--show-prefix", "--revs-only", "HEAD"); err != nil {
		return out, err
	}
	at := strings.Split(strings.TrimSuffix(strings.ReplaceAll(b.String(), "\r\n", "\n"), "\n"), "\n")
	if len(at) == 9 {
		at = append(at, "") // no commit yet
	}
	if len(at) != 10 || !isCommit.MatchString(at[9]) {
		return out, errors.New("git gave an unknown answer")
	}
	top, index, objects, keys, format, prefix, head := at[0], at[1], at[2], at[6], at[7], at[8], at[9]
	// The settings can name another folder for the files.
	if !same(folder, filepath.Join(top, prefix)) {
		return out, errors.New("git has the files of this folder at another place")
	}
	list, err := settings(ctx, nil, folder)
	if err != nil {
		return out, err
	}

	dir, err := os.MkdirTemp("", "workmate-look-")
	if err != nil {
		return out, err
	}
	defer gone(dir)
	if err := empty(dir, head, format, objects); err != nil {
		return out, err
	}
	for i, name := range []string{"exclude", "attributes", "sparse-checkout"} {
		if err := copied(at[3+i], filepath.Join(dir, "info", name)); err != nil {
			return out, err
		}
	}
	// The index can go on from another file beside it, and git marks that one as used.
	beside, err := filepath.Glob(filepath.Join(globbed(filepath.Dir(index)), "sharedindex.*"))
	if err != nil {
		return out, err
	}
	for _, p := range beside {
		if err := copied(p, filepath.Join(dir, filepath.Base(p))); err != nil {
			return out, err
		}
	}

	env := []string{"GIT_DIR=" + dir, "GIT_WORK_TREE=" + top, "GIT_INDEX_FILE=" + index, "GIT_OBJECT_DIRECTORY=" + filepath.Join(dir, "objects"), "GIT_OPTIONAL_LOCKS=0"}
	theirs, err := placed(ctx, env, dir, list)
	if err != nil {
		return out, err
	}
	known, skipped := filters(list, keys)
	out.skipped = skipped
	env = also(env, slices.Concat(theirs, taken(list), known))
	b.Reset()
	// Git LFS writes its hooks where they belong, and a file cannot hold them.
	if err := intoWith(ctx, env, folder, &b, "-c", "core.hooksPath="+filepath.ToSlash(filepath.Join(dir, "hooks")), "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=dirty", "--", "."); err != nil {
		return out, err
	}
	out.changes = readStatus(b.String())
	return out, nil
}

// readStatus reads what git status says with -z.
func readStatus(s string) (out []change) {
	parts := strings.Split(s, "\x00")
	for i := 0; i < len(parts); i++ {
		if len(parts[i]) < 4 {
			continue // the end
		}
		c := change{what: parts[i][:2], path: parts[i][3:]}
		if strings.ContainsAny(c.what, "RC") && i+1 < len(parts) {
			i++
			c.path = parts[i] + " -> " + c.path
		}
		out = append(out, c)
	}
	return out
}

// taken gives the settings of a folder that count, and after them what git puts
// before those: what goes along with the command.
func taken(list []setting) (out []setting) {
	for _, s := range list {
		if !s.inFolder() || !slices.Contains(counts, s.key) {
			continue
		}
		// Asking for a file at another computer can give away who asks. Without it more
		// files count, and never less.
		if (s.key == "core.excludesfile" || s.key == "core.attributesfile") && !onDisk(strings.TrimPrefix(s.value, ":(optional)")) {
			s.value = ""
		}
		out = append(out, s)
	}
	for _, s := range list {
		if s.scope == "command" {
			out = append(out, s)
		}
	}
	return out
}

var ofGitCrypt = regexp.MustCompile(`^git-crypt(?:-([A-Za-z0-9_-]+))?$`)

// filters gives the programs for the filters that only the settings of a folder
// name. What is written there is never used. For Git LFS that is its own standard
// text, and for git-crypt the one on this computer with the key of the repository.
// The names of the others come back: a file that needs one of those counts as
// changed, unless it is byte for byte what the commit holds.
func filters(list []setting, keys string) (known []setting, skipped []string) {
	names, theirs := []string{}, map[string]bool{}
	for _, s := range list {
		rest, ok := strings.CutPrefix(s.key, "filter.")
		i := strings.LastIndex(rest, ".")
		if !ok || i < 0 || rest[i:] != ".clean" && rest[i:] != ".process" {
			continue
		}
		if name := rest[:i]; !s.inFolder() {
			theirs[name] = true
		} else if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if theirs[name] {
			continue
		}
		set := func(key, value string) {
			known = append(known, setting{key: "filter." + name + "." + key, value: value})
		}
		if name == "lfs" {
			set("clean", "git-lfs clean -- %f")
			set("process", "git-lfs filter-process")
			set("required", "true")
		} else if m := ofGitCrypt.FindStringSubmatch(name); m != nil {
			key := m[1]
			if key == "" {
				key = "default"
			}
			// If it is not here, a file that needs it cannot be read, and that is an error.
			clean := "exit 1"
			if path, err := exec.LookPath("git-crypt"); err == nil {
				clean = quoted(filepath.ToSlash(path)) + " clean --key-file=" + quoted(keys+"/"+key)
			}
			set("clean", clean)
			set("required", "true")
		} else if name = shown(name); len(skipped) < 3 && name != "" {
			skipped = append(skipped, name)
		}
	}
	return known, skipped
}

// quoted makes one word of a text in the command of a filter. The shell reads that
// after git, for which a percent sign means something.
func quoted(s string) string {
	return "'" + strings.NewReplacer("'", `'\''`, "%", "%%").Replace(s) + "'"
}

// shown keeps of a name what a person can see.
func shown(name string) string {
	list := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, name))
	return strings.TrimSpace(string(list[:min(len(list), 40)]))
}

// empty writes a repository with nothing in it, at a commit of another one.
func empty(dir, head, format, objects string) error {
	config := "[core]\n\trepositoryformatversion = 0\n"
	if format != "sha1" {
		config = "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = " + format + "\n"
	}
	if head == "" {
		head = "ref: refs/heads/none"
	}
	for _, name := range []string{"info", "refs", "objects/info"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			return err
		}
	}
	// Whatever git would write stays here.
	for name, text := range map[string]string{"HEAD": head, "config": config, "objects/info/alternates": filepath.ToSlash(objects)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// copied copies a file, if it is there.
func copied(from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New(from + " is no ordinary file")
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600)
}

// globbed is a path in which no sign stands for others.
func globbed(p string) string {
	if filepath.Separator == '\\' {
		return strings.ReplaceAll(p, "[", "[[]")
	}
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(p)
}

// gone takes a folder away. What git started can still be busy in it for a moment.
func gone(dir string) {
	for end := time.Now().Add(3 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
}

// same reports whether two names lead to one folder.
func same(a, b string) bool {
	one, err := os.Stat(a)
	two, err2 := os.Stat(b)
	return err == nil && err2 == nil && os.SameFile(one, two)
}
