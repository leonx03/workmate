package app

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// laid is what lies ready of the files of skills in one place, and for which model. That
// is a sandbox, or the folder of a session directly on the computer: a session can have an
// agent in one sandbox while it gets another.
type laid struct {
	session     string
	box         *box.Box   // nothing directly on the computer
	mu          sync.Mutex // held while the files change
	from        *newest    // tells when one of them is closed
	kind, model string
	has         []wire.Note     // the skills, without their text and files
	stays       map[string]bool // what has to go and is still there, and whether the person knows
}

func (a *App) laidOf(session string, b *box.Box) *laid {
	key := any(session)
	if b != nil {
		key = b
	}
	l, _ := a.laid.LoadOrStore(key, &laid{session: session, box: b})
	return l.(*laid)
}

// lock waits until nobody else is at the files of this session, or until ends closes: who has
// them can wait for Docker, and that can be silent for long.
func (l *laid) lock(ends <-chan struct{}) bool {
	for !l.mu.TryLock() {
		select {
		case <-ends:
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return true
}

// opens reports whether a model may still have a note of an earlier list. Of one that came
// from another server than that of now, the app hears nothing more, so that is closed.
func (a *App) opens(from *newest, n wire.Note, kind, model string) bool {
	now := from.now([]wire.Note{n})
	return from == a.heard() && len(now) == 1 && notes.May(now[0], kind, model)
}

// layFiles puts the files of these skills ready for the turn that begins, in its sandbox if
// it has one, and takes away all others. Only what differs is touched, as what runs in the
// background can use them.
func (a *App) layFiles(ctx context.Context, session string, b *box.Box, from *newest, kind, model string, skills []wire.Note) error {
	l := a.laidOf(session, b)
	if !l.lock(ctx.Done()) {
		return ctx.Err()
	}
	defer l.mu.Unlock()
	files, has := map[string]string{}, []wire.Note{}
	for _, n := range skills {
		if !a.opens(from, n, kind, model) {
			continue
		}
		files[n.Name+"/"+notes.Main] = notes.Page(n)
		for _, f := range n.Files {
			files[n.Name+"/"+f.Path] = f.Text
		}
		n.Text, n.Files = "", nil
		has = append(has, n)
	}
	var left stuck
	why := inUse
	if b != nil {
		ctx, cancel := context.WithTimeout(ctx, silence)
		defer cancel()
		if err := b.Give(ctx, files); err != nil && !b.Over() {
			log.Printf("the files of skills could not be put in a sandbox: %v", err)
			// They can be there all the same, and so can those of before.
			for _, n := range l.has {
				if !slices.ContainsFunc(has, func(x wire.Note) bool { return x.Name == n.Name }) {
					has = append(has, n)
				}
			}
			l.from, l.kind, l.model, l.has = from, kind, model, has
			return errors.New("the files of your skills could not be put in the sandbox; send this again")
		}
	} else if err := a.giveFiles(session, files); errors.Is(err, errAway) && len(files) == 0 {
		left, why = slices.Collect(maps.Keys(l.stays)), err.Error()+"." // it needs none, so it goes on
		for _, n := range l.has {
			left = append(left, n.Name)
		}
	} else if err != nil && !errors.As(err, &left) {
		return errors.New("the files of your skills could not be put ready. " + reason(err))
	}
	if len(skills) > 0 && from != a.heard() {
		a.tellFiles(session, "put the files of the skills ready", "Workmate went to another server while this message waited. They come with your next message.")
	}
	l.from, l.kind, l.model, l.has = from, kind, model, has
	is := func(name string) bool {
		return slices.ContainsFunc(has, func(n wire.Note) bool { return n.Name == name })
	}
	for _, name := range left {
		if is(name) {
			a.tellFiles(session, "put the files of the skill "+name+" ready", "They are not all as they should be. "+inUse+" Workmate tries it again with your next message.")
		}
	}
	a.leftOver(session, l, slices.DeleteFunc(left, is), why)
	return nil
}

// closeFiles takes away the files of skills that were closed to the model that they are
// there for, or removed, as far as the app has heard. What could not go the last time is
// tried once more.
func (a *App) closeFiles() {
	var all sync.WaitGroup // side by side, as a sandbox can take long to answer
	a.laid.Range(func(_, x any) bool {
		all.Go(func() { a.closeFilesOf(x.(*laid)) })
		return true
	})
	all.Wait()
}

func (a *App) closeFilesOf(l *laid) {
	if !l.lock(a.desks.quit) { // the sandbox ends with the app, and its files with it
		return
	}
	defer l.mu.Unlock()
	if l.box != nil && l.box.Over() { // its files went with it
		a.laid.Delete(l.box)
		return
	}
	names := slices.Collect(maps.Keys(l.stays))
	l.has = slices.DeleteFunc(l.has, func(n wire.Note) bool {
		open := a.opens(l.from, n, l.kind, l.model)
		if !open {
			names = append(names, n.Name)
		}
		return !open
	})
	if len(names) == 0 {
		return
	}
	var left stuck
	why := inUse
	if l.box == nil {
		if in, err := a.openFiles(l.session, false); err == nil {
			insist := patient()
			for _, name := range names {
				left.unless(name, insist(func() error { return in.RemoveAll(name) }))
			}
			in.Close()
		} else if errors.Is(err, errAway) {
			left, why = names, err.Error()+"."
		} else if !errors.Is(err, fs.ErrNotExist) {
			left, why = names, "The computer says: "+reason(err)+"."
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), silence)
		defer cancel()
		go func() {
			select {
			case <-a.desks.quit:
				cancel()
			case <-ctx.Done():
			}
		}()
		if err := l.box.Take(ctx, names); err != nil && !l.box.Over() && !a.quitting() {
			log.Printf("the files of closed skills are still in a sandbox: %v", err)
			left, why = names, "The sandbox did not do it."
		}
	}
	a.leftOver(l.session, l, left, why)
}

const inUse = "A program has one of them open, or works in their folder."

// leftOver keeps what has to go and is still there, and tells the person once.
func (a *App) leftOver(session string, l *laid, names []string, why string) {
	known := l.stays
	l.stays = map[string]bool{}
	for _, name := range names {
		if !known[name] {
			a.tellFiles(session, "take away the files of the skill "+name, "This session may not have them now, and not all of them could go. "+why+" Workmate tries it again every half minute.")
		}
		l.stays[name] = true
	}
}

// tellFiles shows in the conversation what did not work with the files of a skill.
func (a *App) tellFiles(session, what, why string) {
	id, now := store.NewID(), time.Now().UnixMilli()
	a.record(session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: what, At: now})
	a.record(session, wire.Event{Kind: wire.Result, ID: id, Text: why, At: now})
}

// stuck names the skills with something that could not be replaced or removed.
type stuck []string

func (s stuck) Error() string { return "in use: " + strings.Join(s, ", ") }

func (s *stuck) unless(file string, err error) {
	if name, _, _ := strings.Cut(file, "/"); err != nil && !slices.Contains(*s, name) {
		*s = append(*s, name)
	}
}

// patient gives what tries something again for a moment, all together no longer than that:
// on Windows a program that only looks at a file, such as a scanner, holds it as well.
func patient() (insist func(func() error) error) {
	late := time.Now().Add(300 * time.Millisecond)
	return func(do func() error) error {
		err := do()
		for ; err != nil && time.Now().Before(late); err = do() {
			time.Sleep(20 * time.Millisecond)
		}
		return err
	}
}

var (
	errAway = errors.New("The folder in which Workmate keeps the files of skills leads to another place, and Workmate touches nothing there")
	errName = errors.New("This session has no plain name")
)

// openSkills opens the folder of the app with the files of all sessions, and first makes it
// if it has to be there. All that is done with those files begins here. The folder of the
// app itself can be reached through a link, but this one in it has to be a real folder.
func (a *App) openSkills(made bool) (*os.Root, error) {
	home, err := os.OpenRoot(a.opt.Dir)
	if err != nil {
		return nil, err
	}
	defer home.Close()
	return openReal(home, "skills", made)
}

// openFiles does that for the files of one session. A link in the place of its folder goes,
// as what works in the session can put one there. Nothing that is done in there leads out.
func (a *App) openFiles(session string, made bool) (*os.Root, error) {
	if !isName(session) {
		return nil, errName
	}
	all, err := a.openSkills(made)
	if err != nil {
		return nil, err
	}
	defer all.Close()
	in, err := openReal(all, session, made)
	if errors.Is(err, errAway) {
		if err := all.Remove(session); err != nil {
			return nil, err
		}
		in, err = openReal(all, session, made)
	}
	return in, err
}

// isName reports whether this is the name of one folder, on every kind of computer.
func isName(s string) bool {
	return filepath.IsLocal(s) && s != "." && !strings.ContainsAny(s, `/\:`)
}

// openReal opens a folder in another one, and not what a link in its place leads to.
func openReal(outer *os.Root, name string, made bool) (*os.Root, error) {
	if made {
		if err := outer.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	is, err := outer.Lstat(name)
	if err != nil {
		return nil, err
	} else if !is.IsDir() {
		return nil, errAway
	}
	in, err := outer.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if now, err := in.Stat("."); err != nil || !os.SameFile(is, now) { // it changed just now
		in.Close()
		return nil, errAway
	}
	return in, nil
}

// giveFiles makes these the files of the skills of a session that works directly on the
// computer. What was approved counts, and not what is there. A file that is right stays,
// and another one takes the place of the old one at once.
func (a *App) giveFiles(session string, all map[string]string) error {
	in, err := a.openFiles(session, len(all) > 0)
	if len(all) == 0 && errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer in.Close()
	dirs := map[string]bool{".": true}
	for file := range all {
		for d := path.Dir(file); !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	old := []string{}
	if err := fs.WalkDir(in.FS(), ".", func(at string, x fs.DirEntry, err error) error {
		if _, is := all[at]; err != nil || x.IsDir() && dirs[at] || x.Type().IsRegular() && is {
			return err
		}
		if old = append(old, at); x.IsDir() {
			return fs.SkipDir
		}
		return nil
	}); err != nil {
		return err
	}
	var left stuck
	insist := patient()
	for _, at := range old {
		left.unless(at, insist(func() error { return in.RemoveAll(at) }))
	}
	const fresh = ".new" // no skill has this name
	for _, file := range slices.Sorted(maps.Keys(all)) {
		if b, err := in.ReadFile(file); err == nil && string(b) == all[file] {
			continue
		}
		if err := errors.Join(in.MkdirAll(path.Dir(file), 0o700), in.WriteFile(fresh, []byte(all[file]), 0o700)); err != nil {
			return err
		}
		if err := insist(func() error { return in.Rename(fresh, file) }); err != nil {
			in.Remove(fresh)
			left.unless(file, err)
		}
	}
	if len(left) > 0 {
		return left
	}
	return nil
}

// dropFiles removes the files of the skills of a session that is gone.
func (a *App) dropFiles(session string) {
	l := a.laidOf(session, nil)
	l.mu.Lock()
	defer l.mu.Unlock()
	if all, err := a.openSkills(false); err == nil {
		if isName(session) {
			all.RemoveAll(session)
		}
		all.Close()
	}
	a.laid.Delete(session)
}

// sweepFiles removes what lies there from before this start: nobody uses that any more,
// and each turn puts its own files ready.
func (a *App) sweepFiles() {
	all, err := a.openSkills(false)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("the files of skills from before this start stay: %v", err)
		}
		return
	}
	defer all.Close()
	list, _ := fs.ReadDir(all.FS(), ".")
	for _, x := range list {
		l := a.laidOf(x.Name(), nil)
		l.mu.Lock()
		if l.from == nil {
			all.RemoveAll(x.Name())
		}
		l.mu.Unlock()
	}
}
