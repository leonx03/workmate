package replace

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/store"
)

// A release is put ready from its files: release.signed, and beside it those that it
// names. Nothing is fetched here.

// errStays is an own build that is ready and newer than the release.
var errStays = errors.New("what was put ready before is newer")

// built reads what Go wrote in a program. Only a test has another function here.
var built = buildinfo.ReadFile

// build is the app in use. Its file has the time of its commit and not the name of its
// release, so the app that runs gives that. One that does not, such as an older one,
// counts as an own build: then a release has to be of a later commit.
func (o *options) build() (release.Build, error) {
	if o.running != "" {
		return release.Of(o.running, nil), nil
	}
	info, err := built(o.app)
	if err != nil {
		return release.Build{}, fmt.Errorf("the app in use does not say from when it is: %w", err)
	}
	return release.Of("", info), nil
}

// newer looks once more whether a release is newer than the app in use, just before an
// update begins. That is after a repair, before which that release can be in place.
func (o *options) newer() error {
	if o.offer == nil || o.offer.List == nil {
		return nil
	}
	now, err := o.build()
	if err != nil {
		return err
	}
	return o.offer.Newer(o.settings, now)
}

// names are what the two programs are called in the folder of a release.
func names() (app, update string) {
	if runtime.GOOS == "windows" {
		return "workmate.exe", "workmate-update.exe"
	}
	return "workmate", "workmate-update"
}

// takes proves a release and puts its programs in the offer. What was proved is what
// is used: the list and each file are read once, looked at in memory, and written from
// there to the settings, under names that no list can choose.
func (o *options) takes(x *ready.Offer) error {
	b, err := ready.ReadList(o.release)
	if err != nil {
		return err
	}
	keys, err := ready.Keys()
	if err != nil {
		return err
	}
	l, err := release.Open(b, keys)
	if err != nil {
		return err
	}
	x.List, x.Version = l, l.Commit[:7]
	now, err := o.build()
	if err != nil {
		return err
	}
	if err := x.Newer(o.settings, now); err != nil {
		return err
	}
	if o.ownIsNewer(l) {
		return errStays
	}
	var image release.File
	if o.docker { // nothing is written for a server that cannot be replaced
		if o.dock, err = o.inDocker(); err != nil {
			return err
		}
		if image, err = l.Packed(ready.ForServer, o.dock.system); err != nil {
			return err
		}
	}
	to := filepath.Join(ready.Releases(o.settings), l.Version)
	app, update := names()
	for _, one := range []struct {
		use, name string
		to        *ready.File
	}{{ready.ForApp, app, &x.New}, {ready.ForUpdate, update, &x.Program}} {
		f, err := l.Packed(one.use, ready.System)
		if err != nil {
			return err
		}
		program, err := unpacked(filepath.Join(filepath.Dir(o.release), f.Name), f)
		if err != nil {
			return err
		}
		if *one.to, err = lays(filepath.Join(to, one.name), program); err != nil {
			return err
		}
	}
	// The helper for Admin is only for Windows, and a release from before it has none.
	if f, err := l.Packed(ready.ForAdmin, ready.System); err == nil {
		helper, err := unpacked(filepath.Join(filepath.Dir(o.release), f.Name), f)
		if err != nil {
			return err
		}
		laid, err := lays(filepath.Join(to, helperName), helper)
		if err != nil {
			return err
		}
		x.Files = append(x.Files, laid)
	}
	if o.docker {
		pack, err := packedAt(filepath.Join(filepath.Dir(o.release), image.Name), image)
		if err != nil {
			return err
		}
		file, err := opened(image.Name, pack, image)
		if err != nil {
			return err
		}
		if _, err := means(file, o.dock.Image+":"+l.Version); err != nil {
			return err
		}
		laid, err := lays(filepath.Join(to, imageName), pack) // packed, as Docker keeps it unpacked
		if err != nil {
			return err
		}
		x.Files = append(x.Files, laid)
	}
	list, err := lays(filepath.Join(to, release.Signed), b)
	if err != nil {
		return err
	}
	x.Release = &list
	return ready.Saw(o.settings, l.Number)
}

// unpacked gives what is in a packed file of a list that was proved. Neither the file nor
// what comes out of it can be larger than the list says.
func unpacked(path string, f release.File) ([]byte, error) {
	b, err := packedAt(path, f)
	if err != nil {
		return nil, err
	}
	return opened(path, b, f)
}

func packedAt(path string, f release.File) ([]byte, error) {
	b, err := ready.ReadMost(path, f.Size)
	if err != nil {
		return nil, err
	}
	if !isThat(b, f.Content) {
		return nil, fmt.Errorf("%s is not the file of the release", path)
	}
	return b, nil
}

func opened(path string, pack []byte, f release.File) ([]byte, error) {
	b, err := packed.OpenTo(pack, f.Unpacked.Size)
	if err != nil || !isThat(b, *f.Unpacked) {
		return nil, fmt.Errorf("what is in %s is not what the release says", path)
	}
	return b, nil
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func isThat(b []byte, c release.Content) bool { return int64(len(b)) == c.Size && hashOf(b) == c.Sum }

// lays writes a file whole or not at all. One that is there already stays, because it can
// be the program that runs now, which Windows lets nobody replace.
func lays(path string, b []byte) (ready.File, error) {
	f := ready.File{Path: path, Sum: hashOf(b)}
	if ready.Same(f) != nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return f, err
		}
		if err := store.WriteFile(path, b); err != nil {
			return f, err
		}
	}
	return f, os.Chmod(path, 0o700)
}

// ownIsNewer reports whether a person put a build of their own ready for this app that is
// of a later commit than the release, and that is still as it was.
func (o *options) ownIsNewer(l *release.List) bool {
	x, err := ready.Read(o.settings)
	if err != nil || x == nil || x.List != nil || !sameFile(x.App.Path, o.app) || ready.Same(x.All()...) != nil {
		return false
	}
	info, err := built(x.New.Path)
	return err == nil && release.Of("", info).Time.After(l.Time)
}

// onlyThis takes away the releases of before. It removes only what this program put
// there, and what does not go now goes the next time.
func (o *options) onlyThis(version string) {
	all, _ := os.ReadDir(ready.Releases(o.settings))
	app, update := names()
	for _, d := range all {
		if _, err := release.Number(d.Name()); err != nil || !d.IsDir() || d.Name() == version {
			continue
		}
		dir := filepath.Join(ready.Releases(o.settings), d.Name())
		left, _ := filepath.Glob(filepath.Join(dir, ".new-*")) // of a write that was cut off
		for _, name := range append(left, filepath.Join(dir, app), filepath.Join(dir, update), filepath.Join(dir, helperName), filepath.Join(dir, imageName), filepath.Join(dir, release.Signed)) {
			os.Remove(name)
		}
		os.Remove(dir)
	}
}
