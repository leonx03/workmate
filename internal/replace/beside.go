package replace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/ready"
)

// helperName is the program for Admin on Windows. It lies beside the app, which sets it
// up from there. What was set up is a copy where only an administrator can write, and
// that one is never touched here: the app asks for the setup again if it is too old.
const helperName = "workmate-admin.exe"

func helperOf(app string) string { return filepath.Join(filepath.Dir(app), helperName) }

// layHelper lays the helper that came with the new app beside the place of the old one.
// A version without one, or with the same one, changes nothing. It has to belong to the
// new app.
func (r *runner) layHelper() error {
	from, to := helperOf(r.o.fresh), helperOf(r.st.Place)
	sum, err := sumOf(from)
	if errors.Is(err, os.ErrNotExist) || sameFile(from, to) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%s: %w", helperName, err)
	}
	if now, err := sumOf(to); err == nil && now == sum {
		return nil
	}
	if sum, err = copyFile(to+newExt, from, 0o755); err != nil {
		return fmt.Errorf("%s could not be laid ready: %w", helperName, err)
	}
	r.st.Helper = sum
	// Windows will ask a person to trust it, so it has to be what a person put ready.
	if r.o.offer != nil && !r.o.names(sum) {
		return fmt.Errorf("%s: %w", helperName, ready.ErrChanged)
	} else if r.o.offer != nil && r.o.offer.List != nil {
		return nil // its signed list names both
	}
	// Any other app names its helper itself. One that names none goes on without it: it
	// would not set it up either.
	app, err := os.ReadFile(r.st.Place + newExt)
	if err != nil {
		return err
	} else if hashOf(app) != r.st.NewSum {
		return errors.New("the new app changed while it was laid ready")
	}
	switch err := belongs(app, sum); {
	case errors.Is(err, admin.ErrNoMark):
		os.Remove(to + newExt)
		r.st.Helper = ""
		r.say("The new app does not say which %s belongs to it, so the one beside it does not come along. A build of check/build.sh says it.", helperName)
	case err != nil:
		return err
	}
	return nil
}

// belongs says whether an app names the helper with this hash.
func belongs(app []byte, sum string) error {
	want, err := admin.Marked(app)
	if err == nil && want != sum {
		err = fmt.Errorf("the %s beside the new app does not belong to it. Put the one there that was built with it, or take it away", helperName)
	}
	return err
}

// names reports whether what was put ready has this helper: for a release its signed list
// says so.
func (o *options) names(sum string) bool {
	if l := o.offer.List; l != nil {
		f, err := l.Packed(ready.ForAdmin, ready.System)
		return err == nil && f.Unpacked.Sum == sum
	}
	return slices.ContainsFunc(o.offer.Files, func(f ready.File) bool { return f.Sum == sum })
}

// putHelper puts it in place, only once the new app works. Then nothing has to go back,
// and without it all but the setup of Admin works.
func (r *runner) putHelper() {
	if r.st.Helper == "" || r.st.App != partNew {
		return
	}
	to := helperOf(r.st.Place)
	if now, err := sumOf(to); err == nil && now == r.st.Helper {
		return // it was cut off just after this
	}
	sum, err := r.sumSoon(to + newExt)
	if err == nil && sum != r.st.Helper {
		err = errors.New("its file changed meanwhile")
	} else if err == nil {
		err = patient(r.t.InUse, func() error { return os.Rename(to+newExt, to) })
	}
	if err != nil {
		r.say("%s could not be put beside the app. Copy it there by hand: %v", helperName, err)
		return
	}
	syncDir(filepath.Dir(to))
}
