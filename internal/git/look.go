package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// change is one line of git status.
type change struct {
	what string // two signs: in the index, and in the folder
	path string // from the top of the repository; after a rename the old and the new one
}

// found is what a look saw.
type found struct {
	changes []change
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
		"--git-path", "info/exclude", "--git-path", "info/attributes", "--git-path", "info/sparse-checkout",
		"--show-object-format", "--show-prefix", "--revs-only", "HEAD"); err != nil {
		return out, err
	}
	at := strings.Split(strings.TrimSuffix(strings.ReplaceAll(b.String(), "\r\n", "\n"), "\n"), "\n")
	if len(at) == 8 {
		at = append(at, "") // no commit yet
	}
	if len(at) != 9 || !isCommit.MatchString(at[8]) {
		return out, errors.New("git gave an unknown answer")
	}
	top, index, objects, format, prefix, head := at[0], at[1], at[2], at[6], at[7], at[8]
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
	env = also(env, append(theirs, taken(list)...))
	b.Reset()
	if err := intoWith(ctx, env, folder, &b, "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=dirty", "--", "."); err != nil {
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
