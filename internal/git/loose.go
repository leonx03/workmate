package git

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// What a folder without git may hold to go into a sandbox.
const (
	mostFiles = 20_000
	mostBytes = 1 << 30
)

var errMuch = errors.New("it holds more than 20,000 files or 1 GB; start the session in a folder deeper, or directly on the computer")

// Snapshot makes a repository in a new folder beside a folder without git, with
// the files as they are now in its only commit. The folder itself gets nothing.
// Links stay out, and so does what skip says, what a .gitignore names, and what
// is a repository itself.
func Snapshot(ctx context.Context, folder, to string, skip func(path string) bool) (commit string, err error) {
	files, size := 0, int64(0)
	var list bytes.Buffer
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil { // not for this user
			if d != nil && d.IsDir() && p != folder {
				return fs.SkipDir
			}
			return err
		}
		if p == folder {
			return nil
		}
		if skip(p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if files, size = files+1, size+info.Size(); files > mostFiles || size > mostBytes {
			return errMuch
		}
		rel, _ := filepath.Rel(folder, p)
		list.WriteString(filepath.ToSlash(rel) + "\x00")
		return nil
	})
	if err != nil {
		return "", err
	}
	temp := to + ".new"
	if err := errors.Join(os.RemoveAll(temp), os.MkdirAll(temp, 0o700)); err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	if err := Init(ctx, temp); err != nil {
		return "", err
	}
	// The bytes as they are, whatever a .gitattributes in the folder says.
	if err := os.MkdirAll(filepath.Join(temp, ".git", "info"), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(temp, ".git", "info", "attributes"), []byte("* -text -filter -ident -eol -working-tree-encoding\n"), 0o600); err != nil {
		return "", err
	}
	at := []string{"--git-dir=" + filepath.Join(temp, ".git"), "--work-tree=" + folder, "-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.excludesFile="}
	ignored, err := ignoredOf(ctx, folder, at, list.Bytes())
	if err != nil {
		return "", err
	}
	var add bytes.Buffer
	for _, f := range strings.Split(strings.TrimSuffix(list.String(), "\x00"), "\x00") {
		if f != "" && !ignored[f] {
			add.WriteString(f + "\x00")
		}
	}
	if add.Len() > 0 {
		if err := feed(ctx, folder, &add, append(at, "--literal-pathspecs", "add", "--pathspec-from-file=-", "--pathspec-file-nul")...); err != nil {
			return "", err
		}
	}
	name, email, _ := About(ctx, temp)
	if _, err := run(ctx, temp, "-c", "user.name="+name, "-c", "user.email="+email, "-c", "commit.gpgSign=false", "commit", "--quiet", "--allow-empty", "--message", "The folder as it was"); err != nil {
		return "", err
	}
	if commit, err = Commit(ctx, temp, "HEAD"); err != nil {
		return "", err
	}
	return commit, os.Rename(temp, to)
}

func ignoredOf(ctx context.Context, folder string, at []string, list []byte) (map[string]bool, error) {
	return askIgnored(ctx, folder, at, list, "--no-index")
}

func askIgnored(ctx context.Context, folder string, at []string, list []byte, more ...string) (map[string]bool, error) {
	out := map[string]bool{}
	var b bytes.Buffer
	args := append(append(slices.Clone(at), "check-ignore", "--stdin", "-z"), more...)
	err := feedWith(ctx, nil, folder, bytes.NewReader(list), &b, args...)
	for _, f := range strings.Split(b.String(), "\x00") {
		out[f] = true
	}
	var f *failure
	if errors.As(err, &f) && f.text == "" { // nothing is ignored
		err = nil
	}
	return out, err
}

// Changed is one file that differs between two commits.
type Changed struct {
	Path     string // with "/"
	Old, New string // the contents, as blobs; empty if there is no such file
	Mode     string // of the new one
}

// Changes lists what differs between two commits.
func Changes(ctx context.Context, repo, from, to string) ([]Changed, error) {
	var b bytes.Buffer
	if err := into(ctx, repo, &b, "diff-tree", "-r", "-z", "--no-renames", "--no-abbrev", from, to); err != nil {
		return nil, err
	}
	out := []Changed{}
	parts := strings.Split(strings.TrimSuffix(b.String(), "\x00"), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		f := strings.Fields(strings.TrimPrefix(parts[i], ":")) // old mode, new mode, old, new, what
		if len(f) != 5 {
			return nil, errors.New("git gave an unknown answer")
		}
		c := Changed{Path: parts[i+1], Old: f[2], New: f[3], Mode: f[1]}
		if strings.Trim(c.Old, "0") == "" {
			c.Old = ""
		}
		if strings.Trim(c.New, "0") == "" {
			c.New = ""
		}
		out = append(out, c)
	}
	return out, nil
}

// Diff shows the changes to a person.
func Diff(ctx context.Context, repo, from, to string) (string, error) {
	return run(ctx, repo, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", from, to)
}

// Blob returns the contents of a file in a repository.
func Blob(ctx context.Context, repo, id string) ([]byte, error) {
	var b bytes.Buffer
	err := into(ctx, repo, &b, "cat-file", "blob", id)
	return b.Bytes(), err
}
