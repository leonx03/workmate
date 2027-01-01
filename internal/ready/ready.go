// Package ready is the new version that was put ready on this computer. The program
// workmate-update writes it down, and the app shows a button for it. Nothing is
// fetched, and nothing in it ever comes from a page or a server. It is what a person
// built, or a release; then the list that the owner signed is proved at each look.
//
// Whoever can write in the settings can change it, as they can change the app itself.
// So this is no wall against a session that works directly on the computer.
package ready

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/store"
)

// Offer is offer.json in the settings.
type Offer struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"` // the commit that it was built from, if that is known
	At      int64  `json:"at"`                // Unix milliseconds

	App     File `json:"app"`     // the one in use, as its place; its hash is not kept
	New     File `json:"new"`     // the one that comes there
	Program File `json:"program"` // that does it

	// What a person gave for the server, as they gave it. It is carried out in Dir.
	// Files are those that it names, so that nobody changes them after this.
	Reach   string `json:"reach,omitempty"`
	Replace string `json:"replace,omitempty"`
	Back    string `json:"back,omitempty"`
	Dir     string `json:"dir"`
	Files   []File `json:"files,omitempty"`

	Computer string `json:"computer,omitempty"` // by its name or ID, if the person gave that

	// Docker says that the server in Docker on this computer is replaced too, by the image of
	// the release and without a command of a person. That image is one of Files.
	Docker bool `json:"docker,omitempty"`

	// Release is where the release.signed of it is, and nothing for what a person built.
	// Its version and what is new are only in List, which Read fills in once it is proved:
	// a copy of them here would be text that nobody signed.
	Release *File         `json:"release,omitempty"`
	List    *release.List `json:"-"`
}

// File is one with the hash that it has to have.
type File struct {
	Path string `json:"path"`
	Sum  string `json:"sum,omitempty"`
}

// ErrChanged is a file that is not what a person put ready.
var ErrChanged = errors.New("it changed after it was put ready, so nothing of it is used; put the new version ready once more")

// Path is where it is in the settings.
func Path(dir string) string { return filepath.Join(dir, "offer.json") }

// Read gives nothing if no version was put ready, and an error if it is a release that
// is not proved.
func Read(dir string) (*Offer, error) {
	x, err := read(dir)
	if err == nil && x != nil && x.Release != nil {
		err = x.prove()
	}
	if err != nil {
		return nil, err
	}
	return x, nil
}

func read(dir string) (*Offer, error) {
	b, err := readFile(Path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var x Offer
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, err
	}
	if x.ID == "" || x.App.Path == "" || x.New.Path == "" || x.New.Sum == "" || x.Program.Path == "" || x.Program.Sum == "" ||
		x.Release != nil && (x.Release.Path == "" || x.Release.Sum == "") || x.Docker && x.Release == nil {
		return nil, errors.New("offer.json is not whole")
	}
	return &x, nil
}

// Write takes the place of what was put ready before. Only this user can read it,
// because a command can have something secret in it.
func (x Offer) Write(dir string) error {
	b, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		return err
	}
	return patient(func() error { return store.WriteFile(Path(dir), b) })
}

// moment is how long a look waits for a file that something else has for itself.
var moment = 300 * time.Millisecond

// readFile tries again for a moment: on Windows a file cannot be read while another
// program has it for itself. One that is not there is not waited for.
func readFile(path string) (b []byte, err error) {
	for began := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if b, err = os.ReadFile(path); err == nil || errors.Is(err, os.ErrNotExist) || time.Since(began) > moment {
			return b, err
		}
	}
}

// patient tries again for a moment: on Windows a file cannot be replaced or taken away
// while the app reads it.
func patient(f func() error) error {
	for began := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if err := f(); err == nil || time.Since(began) > 2*time.Second {
			return err
		}
	}
}

// Drop takes away what was put ready, if which says that it is that one.
func Drop(dir string, which func(Offer) bool) error {
	if x, err := read(dir); err != nil || x == nil || !which(*x) { // also one that is refused
		return err
	}
	return patient(func() error { return os.Remove(Path(dir)) })
}

func sumOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Sum is the hash of a file.
func Sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Of gives a file with the hash that it has now.
func Of(path string) (File, error) {
	i, err := os.Stat(path)
	if err != nil {
		return File{}, err
	}
	if !i.Mode().IsRegular() || i.Size() == 0 {
		return File{}, fmt.Errorf("%s is not a program", path)
	}
	sum, err := Sum(path)
	return File{path, sum}, err
}

// Same reports whether these files still have their hash.
func Same(list ...File) error {
	for _, f := range list {
		if sum, err := Sum(f.Path); err != nil {
			return err
		} else if sum != f.Sum {
			return fmt.Errorf("%s: %w", f.Path, ErrChanged)
		}
	}
	return nil
}

// All are the files that have to be the same as when they were put ready.
func (x Offer) All() []File { return append([]File{x.New, x.Program}, x.Files...) }

var name = regexp.MustCompile(`^[0-9A-Za-z._-]{1,40}$`)

// Version is the commit of a program, in the way that the app and the server name
// themselves, or nothing if it is not known.
func Version(path, given string) string {
	if name.MatchString(given) {
		return given[:min(len(given), 7)]
	}
	if x, err := buildinfo.ReadFile(path); err == nil {
		for _, kv := range x.Settings {
			if kv.Key == "vcs.revision" && len(kv.Value) >= 7 {
				return kv.Value[:7]
			}
		}
	}
	return ""
}

// Went is what the app has to know of replace.json, in which the program says how far
// it is and how it went.
type Went struct {
	Began   int64  `json:"began"`
	Ended   int64  `json:"ended"`
	Step    string `json:"step"`
	Outcome string `json:"outcome"`
	Why     string `json:"why"`
	Offer   string `json:"offer"` // the ID of what it put there
	Code    int    `json:"code"`  // with which it ended
	Left    string `json:"left"`  // what of the old version is not back yet; then it is not over
}

// Waits is the Step of one that replaced nothing yet, Over of one that ended, Off the Code of one that somebody called off, and
// Half the Outcome if only the server was replaced before that.
const (
	Waits = "waiting"
	Over  = "over"
	Half  = "server"
	Off   = 1
)

// Last tells how the last update went, or is going. Nothing if there was none.
func Last(dir string) (x Went) {
	b, err := readFile(filepath.Join(dir, "replace.json"))
	if err != nil || json.Unmarshal(b, &x) != nil {
		return Went{}
	}
	return x
}
