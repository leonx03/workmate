package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder without git has no commits to go in and out of a sandbox. Workmate
// then keeps a repository of its own beside it, one for each session: the files
// as they were, and what the session made of them. The folder itself only
// changes when a person says so.

// mostGone is how many files auto mode may remove from a folder at once.
const mostGone = 20

var putTool = agent.Tool{Name: "put_back", Description: "Puts what you changed in the user's folder. Only for a session in the sandbox with a copy of a folder without git. The user sees all changes and approves or refuses; you get the answer. You do not have to commit.",
	Input: map[string]any{"type": "object", "properties": map[string]any{
		"reason": map[string]any{"type": "string", "description": "What you did, in one sentence for the user."}}}}

const looseNote = "You work on a copy of the user's folder, which has no git. The user sees none of your changes until you put them back with the tool put_back. Do that when a piece of the work is done.\n"

func (a *App) looseAt(session string) string {
	return filepath.Join(a.opt.Dir, "loose", filepath.Base(session))
}

// isLoose reports whether a session gets loose files in its sandbox.
func (a *App) isLoose(ctx context.Context, c wire.Command) bool {
	w := a.works.get(c.Session)
	return w.Put != "" || c.Place == wire.Sandbox && w.Box == "" && !a.withRepos(ctx, c) && !git.Inside(ctx, c.Folder)
}

// notLoose says which paths a session may not have from a folder, or put there.
func (a *App) notLoose(w work) func(path string) bool {
	list := a.Config().Folders
	here, rules := rights.Around(list, w.Folder), rulerOf(list)
	closed := append(a.closedFrom(w.Folder), a.hidden(list, w.Folder, w.Account, w.Real)...)
	return func(p string) bool {
		return protected(filepath.Base(p)) || shut(closed, p) || rules.never(p, w.Account, w.Real) || rights.Around(list, p) != here || len(rules.others(w, p)) > 0
	}
}

// fillLoose puts the files of a folder without git in a sandbox.
func (a *App) fillLoose(ctx context.Context, b *box.Box, session, name, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	w, repo := a.works.get(session), a.looseAt(session)
	if _, err := os.Stat(repo); err != nil || w.Put == "" {
		folder, err := filepath.EvalSymlinks(w.Folder)
		if err != nil {
			return err
		}
		if err := errors.Join(os.RemoveAll(repo), os.MkdirAll(filepath.Dir(repo), 0o700)); err != nil {
			return err
		}
		start, err := git.Snapshot(ctx, folder, repo, a.notLoose(w))
		if err != nil {
			return err
		}
		a.works.change(session, func(w *work) { w.Put, w.Seen = start, nil })
	}
	from := "HEAD"
	if git.HasBranch(ctx, repo, branch) { // the sandbox was lost, this was not
		from = "refs/heads/" + branch
	}
	commit, err := git.Commit(ctx, repo, from)
	if err != nil {
		return err
	}
	who, email, _ := git.About(ctx, repo)
	if err := b.TakeIn(ctx, name, commit, branch, who, email, "", func(w io.Writer) error { return git.Bundle(ctx, repo, from, w) }); err != nil {
		return err
	}
	a.works.change(session, func(w *work) { w.Base = commit })
	return nil
}

// bringLoose keeps the files of a session as they are in its sandbox now, in
// the repository beside the folder, and returns the commit with them.
func (a *App) bringLoose(ctx context.Context, b *box.Box, session string) (string, error) {
	w := a.works.get(session)
	if err := b.Keep(ctx, filepath.Base(w.Box)); err != nil {
		return "", err
	}
	_, branch := ownBranch(session)
	now, err := a.bringOne(ctx, b, a.looseAt(session), filepath.Base(w.Box), w.Base, branch)
	if err != nil || now == "" {
		return w.Base, err
	}
	a.works.change(session, func(w *work) { w.Base = now })
	return now, nil
}

// putBack carries out the tool of an agent: after a yes, what changed in the
// sandbox changes in the folder.
func (a *App) putBack(session string, w work, reason string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), copyTime)
	defer cancel()
	b := a.boxOf(session)
	switch {
	case w.Place != wire.Sandbox:
		return "Your changes are on the computer already.", false
	case w.Put == "" || b == nil:
		return "This session has a repository. Commit your work there; it comes out by itself.", false
	}
	mayWrite := func() bool {
		list := a.Config().Folders
		return may(list, w) == nil && rights.Least(rights.Of(rights.Around(list, w.Folder), w.Account).Write, wire.Yes) != wire.No
	}
	if !mayWrite() {
		return "This account may not change files in this folder.", false
	}
	a.boxes.give.Lock()
	now, err := a.bringLoose(ctx, b, session)
	a.boxes.give.Unlock()
	if err != nil {
		return err.Error(), false
	}
	p := put{a: a, w: a.works.get(session), repo: a.looseAt(session)}
	if p.list, err = git.Changes(ctx, p.repo, p.w.Put, now); err != nil {
		return err.Error(), false
	}
	if len(p.list) == 0 {
		return "Nothing changed since the last time.", true
	}
	if text := p.check(ctx, b, session); text != "" {
		return text, false
	}
	back := []string{kinds.Back}
	gone := 0
	for _, c := range p.list {
		if c.New == "" {
			gone++
		}
	}
	if !a.approved(w, back, a.auto(w) && gone <= mostGone) {
		detail, err := p.say(ctx, now)
		if err != nil {
			return err.Error(), false
		}
		detail += because(reason)
		why := a.whyWaits(w, false)
		if a.auto(w) {
			why = "This removes " + count(gone) + " from a folder without git"
		}
		if _, no := a.asksOr(session, wire.Event{Tool: "Files", Text: count(len(p.list)), Detail: detail, Kinds: back, Why: why, At: time.Now().UnixMilli()}, "The user did not allow this."); no != "" {
			return no + " The changes are still in your copy.", false
		}
		var stop func() // the user could take their time
		ctx, stop = context.WithTimeout(context.Background(), copyTime)
		defer stop()
		if !mayWrite() {
			return "This account may not change files in this folder any more.", false
		}
		if text := p.check(ctx, b, session); text != "" { // while the user was reading
			return text, false
		}
	}
	if err := p.write(ctx); err != nil {
		return "Not all changes are in the folder; try again. " + err.Error(), false
	}
	a.works.change(session, func(w *work) { w.Put, w.Seen = now, nil })
	return count(len(p.list)) + " changed in the folder of the user.", true
}

func count(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprint(n, " files")
}

// put is what goes to the folder of a session.
type put struct {
	a    *App
	w    work
	repo string
	list []git.Changed
}

// check looks for what cannot be put back, and for files that changed in the
// folder too. The agent gets those as they are now, to work them in.
func (p put) check(ctx context.Context, b *box.Box, session string) string {
	folder, err := filepath.EvalSymlinks(p.w.Folder)
	if err != nil {
		return err.Error()
	}
	bad := []string{}
	not := p.a.notLoose(p.w)
	for _, c := range p.list {
		if c.New != "" && c.Mode != "100644" && c.Mode != "100755" {
			bad = append(bad, c.Path+": only files can be put back, no links and no repositories")
		} else if !plainPath(c.Path) || !p.a.fits(folder, c.Path, not) {
			bad = append(bad, c.Path+": this cannot be in the folder")
		}
	}
	if len(bad) > 0 {
		return "Nothing was put back. Take these out of your copy, or give them another name:\n" + strings.Join(bad, "\n")
	}
	seen := map[string]string{}
	for _, c := range p.list {
		is, there, err := look(folder, c.Path)
		if err != nil {
			return err.Error()
		}
		var was, will []byte
		if c.Old != "" {
			was, err = git.Blob(ctx, p.repo, c.Old)
		}
		if c.New != "" && err == nil {
			will, err = git.Blob(ctx, p.repo, c.New)
		}
		if err != nil {
			return err.Error()
		}
		same := func(b []byte, some bool) bool { return some == there && bytes.Equal(b, is) }
		if same(was, c.Old != "") || same(will, c.New != "") || p.w.Seen[c.Path] == sum(is, there) {
			continue
		}
		if c.Old == "" { // it did not go along, so its contents are not for the agent
			return "Nothing was put back. " + c.Path + ": a file with this name is in the folder already, and it is not in your copy. Use another name."
		}
		seen[c.Path] = sum(is, there)
		if there {
			to := path.Join(box.Work, ".folder", c.Path)
			if err := b.Put(ctx, path.Dir(to), path.Base(to), bytes.NewReader(is)); err != nil {
				return err.Error()
			}
			bad = append(bad, c.Path+": as it is there now, it is in "+to)
		} else {
			bad = append(bad, c.Path+": somebody removed it there")
		}
	}
	if len(bad) == 0 {
		return ""
	}
	p.a.works.change(session, func(w *work) {
		all := map[string]string{}
		for k, v := range w.Seen {
			all[k] = v
		}
		for k, v := range seen {
			all[k] = v
		}
		w.Seen = all
	})
	return "Nothing was put back, because these files changed in the folder of the user too:\n" + strings.Join(bad, "\n") + "\nWork those changes into your copy, so that nothing of the user is lost. Then put it back again."
}

func sum(b []byte, there bool) string {
	if !there {
		return "none"
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// look reads a file of the folder, if it is there.
func look(folder, rel string) (b []byte, there bool, err error) {
	at := filepath.Join(folder, filepath.FromSlash(rel))
	st, err := os.Lstat(at)
	if errors.Is(err, os.ErrNotExist) || err != nil && strings.Contains(err.Error(), "not a directory") {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, errors.New(rel + " is not a file in the folder")
	}
	b, err = os.ReadFile(at)
	return b, true, err
}

// plainPath reports whether a name means the same on every system.
func plainPath(p string) bool {
	if !filepath.IsLocal(filepath.FromSlash(p)) || strings.ContainsAny(p, `\:*?"<>|`) || strings.ContainsFunc(p, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool {
		return s == "" || protected(s) || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ")
	})
}

// fits reports whether a file is really where its path says, without a link on
// the way, and in no place that is closed to the session.
func (a *App) fits(folder, rel string, not func(string) bool) bool {
	at := filepath.Join(folder, filepath.FromSlash(rel))
	real, err := realPath(at)
	if err != nil || !strings.EqualFold(real, at) {
		return false
	}
	for dir := real; dir != folder && len(dir) > len(folder); dir = filepath.Dir(dir) {
		if not(dir) || hasGit(dir) {
			return false
		}
	}
	return true
}

// say shows a person what would change.
func (p put) say(ctx context.Context, now string) (string, error) {
	var b strings.Builder
	b.WriteString("in: " + p.w.Folder + "\n\n")
	for _, c := range p.list {
		what := "changed"
		if c.Old == "" {
			what = "new"
		} else if c.New == "" {
			what = "removed"
		}
		if c.New != "" && c.Mode == "100755" {
			what += ", a program"
		}
		b.WriteString(c.Path + " (" + what + ")\n")
	}
	diff, err := git.Diff(ctx, p.repo, p.w.Put, now)
	if err != nil {
		return "", err
	}
	if len(diff) > 100<<10 {
		diff = fmt.Sprintf("The changes themselves are too long to show here: %d KB.", len(diff)>>10)
	}
	return b.String() + "\n" + diff, nil
}

// write changes the files. Each one is whole at any moment. It cannot leave the
// folder, also not if something puts a link there meanwhile.
func (p put) write(ctx context.Context) error {
	folder, err := filepath.EvalSymlinks(p.w.Folder)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	// First what goes away, because a folder can take the place of a file.
	for _, c := range p.list {
		if c.New != "" {
			continue
		}
		at := filepath.FromSlash(c.Path)
		if err := root.Remove(at); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for dir := filepath.Dir(at); dir != "." && root.Remove(dir) == nil; dir = filepath.Dir(dir) {
		} // only if it is empty
	}
	for _, c := range p.list {
		if c.New == "" {
			continue
		}
		b, err := git.Blob(ctx, p.repo, c.New)
		if err != nil {
			return err
		}
		at, mode := filepath.FromSlash(c.Path), os.FileMode(0o644)
		if c.Mode == "100755" {
			mode = 0o755
		}
		if st, err := root.Lstat(at); err == nil && c.Mode != "100755" {
			mode = st.Mode().Perm() &^ 0o111
		}
		temp := at + ".workmate-new"
		if err := root.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		root.Remove(temp)
		if err := errors.Join(root.WriteFile(temp, b, mode|0o200), root.Rename(temp, at)); err != nil {
			root.Remove(temp)
			return err
		}
	}
	return nil
}
