package main

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/store"
)

// The first install, and taking it away again. This is what is done and in which order.
// What Windows does for it is in install_windows.go, and no other system has it.

const (
	programFile = "workmate.exe"
	// The helper for Admin never comes along with an install. An update can lay it beside the
	// installed app, and then removing takes it away.
	helperFile = "workmate-admin.exe"
	freshExt   = ".install-new" // a copy that is not in its place yet
	beforeExt  = ".install-old" // what stood there, until all of the install worked

	// Both keys are of the one user.
	appPathsKey  = `Software\Microsoft\Windows\CurrentVersion\App Paths\` + programFile
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Workmate`

	removeArg = "-remove" // the list of installed apps of Windows starts it with this
	openArg   = "-open"   // after the question: wait for who asked, and do not ask again
)

// updateExts are what workmate-update leaves beside a program, see internal/replace.
var updateExts = []string{".update-new", ".update-old", ".before"}

// system is what Windows does for an install.
type system interface {
	Menu(program string) error // puts it in the Start menu
	NoMenu() error
	Set(key string, values map[string]any) error // of the registry of this user: a string or a number
	Unset(key string) error
	Has(key string) bool
	Get(key, name string) string // a string of the registry of this user, or nothing
	Opens() string               // what its line in the Start menu opens, or nothing if there is none
	Open() bool                  // whether a Workmate of this user runs
	Admin() bool                 // whether the helper for Admin is set up, which only the app can take away
}

// place is where the program belongs on this computer.
type place struct {
	dir  string
	data string // the folder with the settings, which nothing here writes in
	sys  system
	copy func(to, from string) error
	from func(program string) time.Time // from when a build is, or zero if that is not known
}

func (p *place) program() string { return filepath.Join(p.dir, programFile) }

// holds reports whether a program stands in this place, also if a link opened it.
func (p *place) holds(self string) bool {
	return isSame(filepath.Dir(self), p.dir) || isSame(self, p.program())
}

// isSame reports whether two paths lead to the same file or folder. Windows writes one place
// in more than one way, such as with a short name (RUNNER~1), so what is there is compared
// itself. Of what is not there only the name counts, without capitals, in the nearest folder
// that is.
func isSame(one, other string) bool {
	one, other = filepath.Clean(one), filepath.Clean(other)
	a, err1 := os.Stat(one)
	b, err2 := os.Stat(other)
	switch {
	case err1 == nil && err2 == nil:
		return os.SameFile(a, b)
	case err1 == nil && errors.Is(err2, os.ErrNotExist), err2 == nil && errors.Is(err1, os.ErrNotExist):
		return false
	case strings.EqualFold(one, other):
		return true
	}
	up1, up2 := filepath.Dir(one), filepath.Dir(other)
	return up1 != one && up2 != other && strings.EqualFold(filepath.Base(one), filepath.Base(other)) && isSame(up1, up2)
}

// asks reports whether a person is asked to put the program self in its place. given is
// WORKMATE_DIR. Anything in the folder of the settings counts as settings, and so does a
// folder that cannot be read. So who used Workmate before is never asked, and neither is an
// app that an update starts: its offer is in that folder.
func (p *place) asks(self, given string) bool {
	if given != "" || p.holds(self) {
		return false
	}
	if _, err := os.Lstat(p.data); err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	list, err := os.ReadDir(p.data)
	return err == nil && len(list) == 0
}

// row is what Settings can do for who has settings already, and so never gets the question.
// It is nothing for a program in its place, and with WORKMATE_DIR.
func (p *place) row(self, given string) *app.Installs {
	if given != "" || p.holds(self) {
		return nil
	}
	return &app.Installs{From: self, Place: p.dir, There: p.there, Install: func() error {
		if err := p.free(self); err != nil {
			return err
		}
		return p.install(self)
	}}
}

// there reports whether an installed one is in the place. The list of installed apps comes
// last in an install, so one that was cut off is not there.
func (p *place) there() bool {
	_, err := os.Stat(p.program())
	return err == nil && p.sys.Has(uninstallKey)
}

// free says in a sentence what of a person an install would take the place of, or nothing.
// Who used Workmate before can have a build of their own, with entries that they made: those
// go on working. And a build that is newer, or may be, is not written over.
func (p *place) free(self string) error {
	for _, x := range []struct{ what, leads, own string }{
		{"the Start menu", p.sys.Opens(), p.program()},
		{"App Paths of Windows", p.sys.Get(appPathsKey, ""), p.program()},
		{"the list of installed apps", p.sys.Get(uninstallKey, "InstallLocation"), p.dir},
	} {
		x.leads = strings.Trim(x.leads, `"`)
		if x.leads != "" && !isSame(x.leads, x.own) {
			return fmt.Errorf("%s has a Workmate already, which leads to %s. That stays as it is, so nothing was installed. Take that entry away first if you want this one", x.what, x.leads)
		}
	}
	at := p.program()
	if _, err := os.Stat(at); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	a, err1 := ready.Sum(self)
	b, err2 := ready.Sum(at)
	if err1 == nil && err2 == nil && a == b {
		return nil
	}
	mine, other := p.from(self), p.from(at)
	switch {
	case mine.IsZero() || other.IsZero():
		return errors.New("another Workmate stands in " + p.dir + " already, and nobody can tell which one is newer, so nothing was installed. Delete that one first if you do not need it")
	case other.After(mine):
		return errors.New("a newer Workmate stands in " + p.dir + " already, so nothing was installed. Quit this one in its tray and open that one")
	}
	return nil
}

// builtFrom gives the time of the commit that a program was built from, as an update
// compares them too.
func builtFrom(program string) time.Time {
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		return time.Time{}
	}
	return release.Of("", info).Time
}

// install puts the program self in its place, with its entries in Windows. It is whole or
// not there: what fails halfway is taken back, and after a cut the next try begins anew. An
// error is a sentence for a person.
//
// It takes only the program that the person chose to open. What else lies in that folder,
// a web page can have put there, also with the name of the helper that gets the rights of an
// administrator.
func (p *place) install(self string) (err error) {
	at := p.program()
	// Windows lets a program that runs be renamed, so without this it would be replaced.
	if f, err := os.OpenFile(at, os.O_RDWR, 0); err == nil {
		f.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return p.says(err, nil)
	}
	_, err = os.Stat(p.dir)
	made := errors.Is(err, os.ErrNotExist)
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return p.says(err, nil)
	}
	listed, moved, entered := p.sys.Has(uninstallKey), false, false
	defer func() {
		if err == nil {
			return
		}
		var left error
		if entered && !listed { // else the entries are those of what stands there again
			left = p.leave()
		}
		if moved {
			left = errors.Join(left, gone(at))
			if _, err := os.Stat(at + beforeExt); err == nil {
				left = errors.Join(left, store.Replace(at+beforeExt, at))
			}
		}
		left = errors.Join(left, gone(at+freshExt))
		if made {
			os.Remove(p.dir)
		}
		err = p.says(err, left)
	}()
	if err := p.copy(at+freshExt, self); err != nil {
		return err
	}
	if err := gone(at + beforeExt); err != nil { // of a try that was cut off
		return err
	}
	if err := store.Replace(at, at+beforeExt); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	moved = true
	if err := store.Replace(at+freshExt, at); err != nil {
		return err
	}
	entered = true
	if err := p.enter(); errors.Is(err, errMenu) {
		return err
	} else if err != nil {
		return fmt.Errorf("%w: %w", errEntry, err)
	}
	os.Remove(at + beforeExt) // if it stays, removing takes it
	return nil
}

// enter makes what Windows has of an installed program. No version is in it: an update
// replaces only the file, and after that a version here would be a wrong one.
func (p *place) enter() error {
	at := p.program()
	if err := p.sys.Menu(at); err != nil {
		return fmt.Errorf("%w: %w", errMenu, err)
	}
	return inTurn(func() error { return p.sys.Set(appPathsKey, map[string]any{"": at, "Path": p.dir}) }, p.list)
}

// list puts it in the list of installed apps. That comes last, so what is in it is whole.
func (p *place) list() error {
	at := p.program()
	return p.sys.Set(uninstallKey, map[string]any{
		"DisplayName": "Workmate", "DisplayIcon": at, "InstallLocation": p.dir,
		"UninstallString": `"` + at + `" ` + removeArg, "NoModify": 1, "NoRepair": 1,
	})
}

// leave takes away what enter made.
func (p *place) leave() error {
	return inTurn(p.sys.NoMenu, p.unset(appPathsKey), p.unset(uninstallKey))
}

func (p *place) unset(key string) func() error {
	return func() error { return p.sys.Unset(key) }
}

// inTurn goes on as long as nothing fails.
func inTurn(all ...func() error) error {
	for _, f := range all {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

var (
	errMenu  = errors.New("the Start menu cannot be written")
	errEntry = errors.New("Windows does not let Workmate make its entries")
)

// says puts in one sentence why nothing was installed. left is what could not be taken back.
func (p *place) says(err, left error) error {
	text := ""
	switch {
	case store.Full(err):
		text = "the disk is full, so nothing was installed. Make room and try again"
	case errors.Is(err, errMenu):
		text = "the Start menu of Windows cannot be written, so nothing was installed"
	case errors.Is(err, errEntry):
		text = "Windows does not let Workmate make its entries, so nothing was installed"
	case inUse(err):
		text = "nothing was installed, because the Workmate in " + p.dir + " is in use. Quit it in its tray and try again"
	case errors.Is(err, os.ErrPermission):
		text = "Workmate may not write in " + p.dir + ", so nothing was installed"
	default:
		text = "nothing was installed: " + err.Error()
	}
	if left != nil {
		text += ". A part could not be taken away again: " + left.Error()
	}
	return errors.New(text)
}

// inUse reports whether another program has the file. These are the numbers of Windows for
// sharing and for a lock; on another system they mean something else and do not come here.
func inUse(err error) bool {
	var no syscall.Errno
	return errors.As(err, &no) && (no == 32 || no == 33)
}

// gone takes a file away, also if it is not there.
func gone(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// mayLeave says in a sentence why this program cannot be removed now, or nothing.
func (p *place) mayLeave(self string) error {
	went := ready.Last(p.data)
	switch {
	case !p.holds(self):
		return errors.New("This Workmate was not installed on this computer, so there is nothing to remove.")
	case p.sys.Open():
		return errors.New("Workmate is still open. Quit it in its tray, and then remove it again.")
	case went.Step != "" && went.Step != ready.Over:
		return errors.New("An update of Workmate is not over yet. Open Workmate, wait until it is, and then remove it again.")
	case p.sys.Admin():
		return errors.New("The helper for Admin is still on this computer, and only Workmate can take it off. Open Workmate, choose \"Remove the helper\" in Settings, and then remove Workmate again.")
	}
	return nil
}

// stays says where all that is not the program is, before anything is removed.
func (p *place) stays() string {
	return "Remove Workmate from this computer?\n\nOnly the program goes. Your settings, sign-ins, sessions and files stay in " + p.data + "."
}

// remove takes the program and its entries away, and nothing else. shift takes away the
// program that runs, which Windows does not let anybody delete.
func (p *place) remove(shift func(string) error) error {
	err := inTurn(p.sys.NoMenu, p.unset(appPathsKey), func() error {
		for _, name := range []string{programFile, helperFile} {
			for _, ext := range slices.Concat(updateExts, []string{freshExt, beforeExt}) {
				if err := gone(filepath.Join(p.dir, name+ext)); err != nil {
					return err
				}
			}
		}
		return gone(filepath.Join(p.dir, helperFile))
	}, p.unset(uninstallKey), func() error {
		err := shift(p.program())
		if err != nil {
			err = errors.Join(err, p.list()) // so that a person can try again from there
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("Not all of Workmate could be removed: %w. Try it once more. Your settings, sign-ins, sessions and files are still in %s.", err, p.data)
	}
	os.Remove(p.dir) // only if nothing else is in it
	return nil
}

// copyWhole copies a program, and is only right once all of it is on the disk. The mark that
// a browser puts on a download does not come along: the person chose to open it already.
func copyWhole(to, from string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

var held []io.Closer // open as long as this program runs

// opens starts a program that waits until this one has ended, because there is never more
// than one. It hears that by its input, which closes with this program.
func opens(program string) error {
	c := exec.Command(program, openArg)
	c.Dir = filepath.Dir(program)
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	held = append(held, in)
	return nil
}

// waits is the other side of that. It does not wait for ever: a program that hangs gets
// its window shown by the one that starts.
func waits(in io.Reader, most time.Duration) {
	over := make(chan struct{})
	go func() { io.Copy(io.Discard, in); close(over) }()
	select {
	case <-over:
	case <-time.After(most):
	}
}
