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

	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// laid is what lies ready of the files of skills for one session, and for which model.
type laid struct {
	mu          sync.Mutex // held while the files change
	place       string
	from        *newest // tells when one of them is closed
	kind, model string
	has         []wire.Note     // the skills, without their text and files
	stays       map[string]bool // what has to go and is still there, and whether the person knows
}

func (a *App) laidOf(session string) *laid {
	l, _ := a.laid.LoadOrStore(session, &laid{})
	return l.(*laid)
}

// opens reports whether a model may still have a note of an earlier list.
func (k *newest) opens(n wire.Note, kind, model string) bool {
	now := k.now([]wire.Note{n})
	return len(now) == 1 && notes.May(now[0], kind, model)
}

// layFiles puts the files of these skills ready for the turn that begins, and takes away
// all others. Only what differs is touched, as what runs in the background can use them.
func (a *App) layFiles(ctx context.Context, session, place string, from *newest, kind, model string, skills []wire.Note) error {
	l := a.laidOf(session)
	l.mu.Lock()
	defer l.mu.Unlock()
	files, has := map[string]string{}, []wire.Note{}
	for _, n := range skills {
		if !from.opens(n, kind, model) {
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
	if place != wire.Direct {
		if b := a.boxOf(session); b != nil {
			ctx, cancel := context.WithTimeout(ctx, silence)
			defer cancel()
			if err := b.Give(ctx, files); err != nil && !b.Over() {
				log.Printf("the files of skills could not be put in a sandbox: %v", err)
				return errors.New("the files of your skills could not be put in the sandbox; send this again")
			}
		}
	} else if err := a.giveFiles(session, files); err != nil && !errors.As(err, &left) {
		return errors.New("the files of your skills could not be put ready. " + reason(err))
	}
	l.place, l.from, l.kind, l.model, l.has = place, from, kind, model, has
	is := func(name string) bool {
		return slices.ContainsFunc(has, func(n wire.Note) bool { return n.Name == name })
	}
	for _, name := range left {
		if is(name) {
			a.tellFiles(session, "put the files of the skill "+name+" ready", "They are not all as they should be. "+inUse+" Workmate tries it again with your next message.")
		}
	}
	a.leftOver(session, l, slices.DeleteFunc(left, is), inUse)
	return nil
}

// closeFiles takes away the files of skills that were closed to the model that they are
// there for, or removed, as far as the app has heard. What could not go the last time is
// tried once more.
func (a *App) closeFiles() {
	var all sync.WaitGroup // side by side, as a sandbox can take long to answer
	a.laid.Range(func(session, x any) bool {
		all.Go(func() { a.closeFilesOf(session.(string), x.(*laid)) })
		return true
	})
	all.Wait()
}

func (a *App) closeFilesOf(session string, l *laid) {
	l.mu.Lock()
	defer l.mu.Unlock()
	names := slices.Collect(maps.Keys(l.stays))
	l.has = slices.DeleteFunc(l.has, func(n wire.Note) bool {
		open := l.from.opens(n, l.kind, l.model)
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
	if l.place == wire.Direct {
		if in, err := a.openFiles(session); err == nil {
			insist := patient()
			for _, name := range names {
				left.unless(name, insist(func() error { return in.RemoveAll(name) }))
			}
			in.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			left, why = names, "The computer says: "+reason(err)+"."
		}
	} else if b := a.boxOf(session); b != nil {
		ctx, cancel := context.WithTimeout(context.Background(), silence)
		defer cancel()
		go func() {
			select {
			case <-a.desks.quit:
				cancel()
			case <-ctx.Done():
			}
		}()
		if err := b.Take(ctx, names); err != nil && !b.Over() && !a.quitting() {
			log.Printf("the files of closed skills are still in a sandbox: %v", err)
			left, why = names, "The sandbox did not do it."
		}
	}
	a.leftOver(session, l, left, why)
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

// openFiles opens the folder with the files of a session directly on the computer.
// Nothing that is done in there leads out of it, and a link in its place does not count.
func (a *App) openFiles(session string) (*os.Root, error) {
	dir := a.skillsAt(session, wire.Direct)
	outer, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer outer.Close()
	name := filepath.Base(dir)
	if st, err := outer.Lstat(name); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, errors.Join(fs.ErrNotExist, outer.Remove(name))
	}
	return outer.OpenRoot(name)
}

// giveFiles makes these the files of the skills of a session that works directly on the
// computer. What was approved counts, and not what is there. A file that is right stays,
// and another one takes the place of the old one at once.
func (a *App) giveFiles(session string, all map[string]string) error {
	in, err := a.openFiles(session)
	if errors.Is(err, fs.ErrNotExist) {
		if len(all) == 0 {
			return nil
		}
		if err := os.MkdirAll(a.skillsAt(session, wire.Direct), 0o700); err != nil {
			return err
		}
		in, err = a.openFiles(session)
	}
	if err != nil {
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
	l := a.laidOf(session)
	l.mu.Lock()
	defer l.mu.Unlock()
	os.RemoveAll(a.skillsAt(session, wire.Direct))
	a.laid.Delete(session)
}

// sweepFiles removes what lies there from before this start: nobody uses that any more,
// and each turn puts its own files ready.
func (a *App) sweepFiles() {
	list, _ := os.ReadDir(filepath.Dir(a.skillsAt("x", wire.Direct)))
	for _, x := range list {
		l := a.laidOf(x.Name())
		l.mu.Lock()
		if l.from == nil {
			os.RemoveAll(a.skillsAt(x.Name(), wire.Direct))
		}
		l.mu.Unlock()
	}
}
