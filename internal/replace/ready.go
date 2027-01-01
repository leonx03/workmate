package replace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/store"
)

// A person, or their own build script, puts a version ready with -ready. That only
// writes down what it is and how it comes there. The window of the app then has a
// button, which starts this program with -go.

var errNotReady = errors.New("this version is not ready any more, or another one was put ready since; look once more")

// offers makes what is written down, with the hash of each file in it.
func (o *options) offers(commit, reach, renew, back string) (*ready.Offer, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return nil, err
	}
	x := &ready.Offer{ID: store.NewID(), At: time.Now().UnixMilli(), App: ready.File{Path: o.app},
		Reach: reach, Replace: renew, Back: back, Computer: o.computer, Docker: o.docker}
	if _, err := os.Stat(o.app); err != nil {
		return nil, fmt.Errorf("the app is not there: %w", err)
	}
	if x.Dir, err = os.Getwd(); err != nil {
		return nil, err
	}
	if o.release == "" { // else both come out of the release; see takes
		x.Version = ready.Version(o.fresh, commit)
		if x.New, err = ready.Of(o.fresh); err != nil {
			return nil, fmt.Errorf("the new app: %w", err)
		}
		if x.Program, err = ready.Of(self); err != nil {
			return nil, err
		}
	}
	// The files that a command names, such as a script, may not change either. A program
	// without a path is not one of those: it is where the system has it.
	files := slices.Concat(o.reach, o.renew, o.back)
	if o.release == "" {
		files = append(files, helperOf(o.fresh)) // it comes along
	}
	for _, w := range files {
		if !filepath.IsAbs(w) {
			w = filepath.Join(x.Dir, w)
		}
		if slices.ContainsFunc(x.Files, func(f ready.File) bool { return f.Path == w }) {
			continue
		}
		if i, err := os.Stat(w); err != nil || !i.Mode().IsRegular() || i.Size() == 0 {
			continue
		}
		f, err := ready.Of(w)
		if err != nil {
			return nil, err
		}
		if o.release == "" && w == helperOf(o.fresh) { // else the button would only fail
			app, err := os.ReadFile(o.fresh)
			if err != nil {
				return nil, err
			} else if err := belongs(app, f.Sum); err != nil && !errors.Is(err, admin.ErrNoMark) {
				return nil, err
			}
		}
		x.Files = append(x.Files, f)
	}
	return x, nil
}

// putReady writes it down, unless that version is there already, or the server says
// that an update cannot begin with these words. Then the window would have a button that
// only fails. What was put ready before stays in that case.
func (o options) putReady(out io.Writer, t times) int {
	x, what := o.ready, ""
	if o.release != "" {
		if err := o.takes(x); errors.Is(err, errStays) {
			fmt.Fprintln(out, "What was put ready before is newer than this release, so that stays.")
			return exitDone
		} else if err != nil {
			fmt.Fprintf(out, "Nothing was put ready: %v.\n", err)
			return exitCannot
		}
		what = "Workmate " + x.List.Version
	}
	now, err := sumOf(o.app)
	there := err == nil && now == x.New.Sum
	if !there || len(o.renew) > 0 || o.docker { // else there is nothing to ask for
		r := &runner{o: o, t: t, dir: o.settings, out: io.Discard, st: state{Docker: o.dock}}
		r.reaches()
		if err := r.knowsSoon(context.Background()); err != nil {
			fmt.Fprintf(out, "Nothing was put ready, because an update could not begin: %v.\n", err)
			if old, err := ready.Read(o.settings); err == nil && old != nil {
				fmt.Fprintln(out, "What was put ready before was not touched.")
			}
			return exitCannot
		}
		there = there && x.Version != "" && r.st.OldServer == x.Version
	}
	if there {
		// What was ready before is older than what the person has now.
		if err := ready.Drop(o.settings, func(ready.Offer) bool { return true }); err != nil {
			fmt.Fprintln(out, err)
			return exitCannot
		}
		fmt.Fprintln(out, "This version is there already, so there is nothing to put ready.")
		return exitDone
	}
	if err := x.Write(o.settings); err != nil {
		fmt.Fprintln(out, err)
		return exitCannot
	}
	if x.List != nil {
		o.onlyThis(x.List.Version)
	}
	fmt.Fprintf(out, "%s is ready. The window of Workmate on this computer has a button for it now.\n", cmp.Or(what, x.New.Path))
	return exitDone
}

// knowsSoon is knows for an app that can be away for a moment: it links anew to tell the
// server of the version that was put ready before. The time for that begins with the first
// answer that it is away, so a server that is slow to answer does not use it up.
func (r *runner) knowsSoon(ctx context.Context) error {
	for away := (time.Time{}); ; pause(ctx, r.t.Look) {
		err := r.knows(ctx)
		if err == nil || !errors.Is(err, errNotLinked) || !away.IsZero() && time.Since(away) > r.t.Relink {
			return err
		} else if away.IsZero() {
			away = time.Now()
		}
	}
}
