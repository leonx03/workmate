package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Aside is where something for a new folder is made, before it gets its place: in the
// folder around it, so on the same disk, and where no session looks.
func Aside(folder, name string) string { return filepath.Join(folder, Dir, name) }

// straight says so if a folder of Workmate, or one in it on the way to path, is a link or
// something else than a folder. Git goes on behind a link, so what it makes or removes would be
// somewhere else. The folder that Dir is in can be a link, or lie behind one: a person chose
// that. What is not there yet is fine.
func straight(path string) error {
	if err := straightTo(path); err != nil {
		return err
	}
	if st, err := os.Lstat(path); err == nil && !st.IsDir() {
		return notStraight(path)
	}
	return nil
}

func notStraight(at string) error {
	return fmt.Errorf("%s is a link or something else than a folder, so Workmate changes nothing there", at)
}

// straightTo is straight without path itself, for who removes what is there first.
func straightTo(path string) error {
	parts := []string{} // from Dir on
	for at := filepath.Dir(path); ; at = filepath.Dir(at) {
		if filepath.Dir(at) == at { // not in a folder of Workmate
			return nil
		}
		parts = append(parts, at)
		if filepath.Base(at) == Dir {
			break
		}
	}
	for _, at := range slices.Backward(parts) {
		if st, err := os.Lstat(at); errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		} else if !st.IsDir() { // on Windows, a junction is none either
			return notStraight(at)
		}
	}
	return nil
}

// Move gives a folder that was made aside its place, in one step. It writes over nothing,
// also not over an empty folder.
func Move(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return ErrTaken
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := move(from, to)
	if err == nil {
		return nil
	}
	if _, look := os.Lstat(to); look == nil {
		return ErrTaken
	}
	return whyNot(err)
}

// Print tells one state of what git keeps in a folder from another: its commits, branches,
// addresses, settings, hooks and all else in .git. Only the index is not in it, because a
// look at the folder writes that too.
func Print(dir string) (string, error) {
	top, sum := filepath.Join(dir, ".git"), sha256.New()
	err := filepath.WalkDir(top, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(top, path)
		if err != nil || name == "index" {
			return err
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		if fmt.Fprintf(sum, "%q %s", filepath.ToSlash(name), st.Mode()); st.IsDir() {
			return nil
		}
		if !st.Mode().IsRegular() { // a link, where a person made one
			to, err := os.Readlink(path)
			fmt.Fprintf(sum, " %q", to)
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		in := sha256.New()
		_, err = io.Copy(in, f)
		fmt.Fprintf(sum, " %x", in.Sum(nil))
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Untouched reports whether a folder holds what Begin made of an empty one, and nothing
// that somebody did since: no file, nothing that waits for a commit, and in .git all as it
// was when Print gave this print. What it cannot tell counts as touched.
func Untouched(ctx context.Context, dir, print string) bool {
	in, err := os.ReadDir(dir)
	if err != nil || len(in) != 1 || in[0].Name() != ".git" || !in[0].IsDir() {
		return false
	}
	if now, err := Print(dir); err != nil || now != print {
		return false
	}
	waits, err := run(ctx, dir, "ls-files", "--stage")
	return err == nil && waits == ""
}

// Away removes a folder that was made aside, with all that is in it.
func Away(path string) error { return away(path) }
