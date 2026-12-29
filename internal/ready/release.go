package ready

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/store"
)

// Keys are those that a release has to be signed with. Only tests put another function
// here: no setting and nothing in the environment can.
var Keys = release.Trusted

// System is this one, as the list of a release calls it.
const System = runtime.GOOS + "/" + runtime.GOARCH

// What the list of a release calls the two programs that an offer has, the helper for
// Admin on Windows, and the image of the server for Docker.
const (
	ForApp    = "app"
	ForUpdate = "update"
	ForAdmin  = "admin"
	ForServer = "server"
)

// Releases is the folder for them in the settings.
func Releases(dir string) string { return filepath.Join(dir, "releases") }

// ReadList reads a release.signed, and never more of it than one can be. It proves nothing.
func ReadList(path string) (b []byte, err error) {
	for began := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if b, err = ReadMost(path, release.MaxList); err == nil || errors.Is(err, os.ErrNotExist) || time.Since(began) > moment {
			return b, err
		}
	}
}

// ReadMost reads a file, and only one byte more than most of one that is larger.
func ReadMost(path string, most int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, most+1))
}

// prove looks at the signature of the list, and whether the two programs are those of it.
// Whether they still have their hash says Same, as for each offer.
func (x *Offer) prove() error {
	b, err := ReadList(x.Release.Path)
	if err != nil {
		return err
	}
	keys, err := Keys()
	if err != nil {
		return err
	}
	l, err := release.Open(b, keys)
	if err != nil {
		return err
	}
	if sumOf(b) != x.Release.Sum {
		return fmt.Errorf("%s: %w", x.Release.Path, ErrChanged)
	}
	for use, f := range map[string]File{ForApp: x.New, ForUpdate: x.Program} {
		if of, err := l.Packed(use, System); err != nil {
			return err
		} else if of.Unpacked.Sum != f.Sum {
			return fmt.Errorf("%s is not in the release %s", f.Path, l.Version)
		}
	}
	x.List = l
	return nil
}

// Newer is nil if this may take the place of the app now. What a person built always may.
func (x Offer) Newer(dir string, now release.Build) error {
	if x.List == nil {
		return nil
	}
	seen, err := Seen(dir)
	if err != nil {
		return err
	}
	return x.List.Newer(now, seen)
}

type seen struct {
	Number int64 `json:"number"`
}

// Seen is the highest number of a release that was ever proved here, or 0. A file that
// cannot be read is an error: taking that for 0 would open the way back.
func Seen(dir string) (int64, error) {
	path := filepath.Join(Releases(dir), release.Seen)
	b, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	var x seen
	if err := json.Unmarshal(b, &x); err != nil || x.Number <= 0 {
		return 0, fmt.Errorf("%s does not say which release was the newest one here", path)
	}
	return x.Number, nil
}

// Saw keeps the number of a release that was proved, if no higher one was.
func Saw(dir string, number int64) error {
	if was, err := Seen(dir); err != nil || number <= was {
		return err
	}
	b, err := json.Marshal(seen{number})
	if err != nil {
		return err
	}
	return patient(func() error { return store.WriteFile(filepath.Join(Releases(dir), release.Seen), b) })
}
