package replace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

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
	x := &ready.Offer{ID: store.NewID(), At: time.Now().UnixMilli(), App: ready.File{Path: o.app}, Version: ready.Version(o.fresh, commit),
		Reach: reach, Replace: renew, Back: back, Computer: o.computer}
	if _, err := os.Stat(o.app); err != nil {
		return nil, fmt.Errorf("the app is not there: %w", err)
	}
	if x.Dir, err = os.Getwd(); err != nil {
		return nil, err
	}
	if x.New, err = ready.Of(o.fresh); err != nil {
		return nil, fmt.Errorf("the new app: %w", err)
	}
	if x.Program, err = ready.Of(self); err != nil {
		return nil, err
	}
	// The files that a command names, such as a script, may not change either. A
	// program without a path is not one of those: it is where the system has it.
	for _, w := range slices.Concat(o.reach, o.renew, o.back) {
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
		x.Files = append(x.Files, f)
	}
	return x, nil
}

// putReady writes it down, unless that version is there already.
func (o options) putReady(out io.Writer, t times) int {
	x := o.ready
	if now, err := sumOf(o.app); err == nil && now == x.New.Sum && o.serverIs(x.Version, t) {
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
	fmt.Fprintf(out, "%s is ready. The window of Workmate on this computer has a button for it now.\n", x.New.Path)
	return exitDone
}

// serverIs reports whether the server needs nothing: it is not replaced here, or it
// is that version already.
func (o options) serverIs(version string, t times) bool {
	if len(o.renew) == 0 {
		return true
	}
	r := &runner{o: o, t: t, dir: o.settings, out: io.Discard}
	r.reaches()
	s, err := r.status(context.Background())
	return err == nil && version != "" && s.Server == version
}
