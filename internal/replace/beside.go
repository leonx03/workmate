package replace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/leonx03/workmate/internal/ready"
)

// helperName is the program for Admin on Windows. It lies beside the app, which sets it
// up from there. What was set up is a copy where only an administrator can write, and
// that one is never touched here: the app asks for the setup again if it is too old.
const helperName = "workmate-admin.exe"

func helperOf(app string) string { return filepath.Join(filepath.Dir(app), helperName) }

// layHelper lays the helper that came with the new app beside the place of the old one.
// A version without one, or with the same one, changes nothing.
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
	}
	return nil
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
