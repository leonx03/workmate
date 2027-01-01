// Package release is what a release of Workmate says about itself, and the proof that
// it was signed with a key of Workmate. It fetches, unpacks and starts nothing.
//
// The file release.signed is one line and then JSON:
//
//	workmate release 1 <name of the key> <signature in base64>
//	{"repo": "leonx03/workmate", "version": "2026.12.28", ...}
//
// Apps that people have go on reading this form. A new one gets a file of its own.
package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

// Looks says whether the app looks for releases by itself.
const Looks = false

// Repo is the only repository whose releases count.
const Repo = "leonx03/workmate"

// MaxList is the largest release.signed, in bytes. Nobody has to read more of one.
const MaxList = 256 << 10

// words are signed with the list, so no other signature of the key fits here.
const words = "workmate release 1"

// address is where the newest release is. A test build gets another one:
// -ldflags "-X github.com/leonx03/workmate/internal/release.address=..."
var address = "https://github.com/" + Repo + "/releases/latest/download/release.signed"

// Address is where the newest release.signed is.
func Address() (string, error) { return check(address) }

// check lets only a server of a test on this computer be without https.
func check(at string) (string, error) {
	u, err := url.Parse(at)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1") {
		return "", errors.New("the address for releases in this build is not right")
	}
	return at, nil
}

// List is what is signed.
type List struct {
	Repo    string    `json:"repo"`
	Version string    `json:"version"` // its day, such as 2026.12.28, and 2026.12.28.2 for a second one
	Number  int64     `json:"number"`  // see Number
	Commit  string    `json:"commit"`
	Time    time.Time `json:"time"` // of the commit
	News    []News    `json:"news,omitempty"`
	Files   []File    `json:"files"`
}

// News is what one release brought, the newest first. It is text, never HTML.
type News struct {
	Version string   `json:"version"`
	New     []string `json:"new,omitempty"`
	Fixed   []string `json:"fixed,omitempty"`
}

// File is one of the files of a release.
type File struct {
	Name   string `json:"name"`   // without a folder
	For    string `json:"for"`    // such as app, update or server
	System string `json:"system"` // such as windows/amd64
	Content
	Unpacked *Content `json:"unpacked,omitempty"` // only of a packed one
}

// Content is what a file has to be.
type Content struct {
	Size int64  `json:"size"`
	Sum  string `json:"sum"` // SHA-256 in hex
}

var (
	versionForm = regexp.MustCompile(`^(\d{4}\.\d\d\.\d\d)(?:\.([2-9]|[1-9]\d))?$`)
	commitForm  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sumForm     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	fileName    = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,99}$`)
	// device is what Windows takes for a device, whatever comes behind the first dot.
	device = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)
)

// Signed is the name of the file with the list, and Seen that of the one with the highest
// number that was ever proved. Both are in the folder for releases in the settings, as is
// a folder with the name of the version.
const (
	Signed = "release.signed"
	Seen   = "seen.json"
)

// taken are names that no file of a release can have.
func taken(low string) bool {
	return device.MatchString(low) || low == Signed || low == Seen || versionForm.MatchString(low)
}

// Number makes a number of the name of a release: 2026122801 for 2026.12.28, and
// 2026122802 for 2026.12.28.2. A later release always has a higher one.
func Number(version string) (int64, error) {
	m := versionForm.FindStringSubmatch(version)
	if m == nil {
		return 0, fmt.Errorf("%q is not the name of a release", version)
	}
	day, err := time.Parse("2006.01.02", m[1])
	if err != nil {
		return 0, fmt.Errorf("%q is not the name of a release", version)
	}
	nth := int64(1)
	if m[2] != "" {
		fmt.Sscan(m[2], &nth)
	}
	return int64(day.Year()*10000+int(day.Month())*100+day.Day())*100 + nth, nil
}

// right looks at the repository first, and then at the form of all else.
func (l *List) right() error {
	if l.Repo != Repo {
		return errors.New("the list is of another repository")
	}
	wrong := func(what string) error { return fmt.Errorf("the form of the list is not right: %s", what) }
	if n, err := Number(l.Version); err != nil || n != l.Number {
		return wrong("its version and number")
	}
	if !commitForm.MatchString(l.Commit) || l.Time.IsZero() {
		return wrong("its commit")
	}
	for _, x := range l.News {
		if _, err := Number(x.Version); err != nil {
			return wrong("what is new")
		}
	}
	if len(l.Files) == 0 {
		return wrong("it has no files")
	}
	seen := map[string]bool{}
	for _, f := range l.Files {
		// Windows takes capitals for the same, and leaves out a dot at the end.
		low := strings.ToLower(f.Name)
		if !fileName.MatchString(f.Name) || strings.HasSuffix(f.Name, ".") || taken(low) || seen[low] {
			return wrong(fmt.Sprintf("the file name %q", f.Name))
		}
		seen[low] = true
		if f.For == "" || f.System == "" || !f.right() || f.Unpacked != nil && !f.Unpacked.right() {
			return wrong("the file " + f.Name)
		}
	}
	return nil
}

func (c Content) right() bool { return c.Size > 0 && sumForm.MatchString(c.Sum) }

func message(body []byte) []byte { return append([]byte(words+"\n"), body...) }

// Unsigned is the message that a key signs for a list: the words on a line, and then the
// JSON as it stands in release.signed. It refuses a list that Open would refuse. The workflow
// release signs it with openssl, so that the computer with the key runs nothing of ours.
func Unsigned(l List) ([]byte, error) {
	if err := l.right(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	return message(body), nil
}

// Sign makes release.signed. It refuses a list that Open would refuse.
func Sign(l List, name string, key ed25519.PrivateKey) ([]byte, error) {
	if !keyName.MatchString(name) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("that is not a key to sign with")
	}
	m, err := Unsigned(l)
	if err != nil {
		return nil, err
	}
	b := fmt.Appendf(nil, "%s %s %s\n%s", words, name, base64.StdEncoding.EncodeToString(ed25519.Sign(key, m)), m[len(words)+1:])
	if len(b) > MaxList {
		return nil, errLarge
	}
	return b, nil
}

var (
	errLarge  = errors.New("the list of the release is too large")
	errSigned = errors.New("the release is not signed with a key of Workmate")
)

// Open gives the list only if one of these keys signed it. It looks at the size, the
// signature, the repository and the form, in that order, and says nothing of what is
// in the list before the signature is right. Whether it is newer says Newer.
func Open(b []byte, keys Keys) (*List, error) {
	if len(keys) == 0 {
		return nil, ErrNoKey
	}
	if len(b) > MaxList {
		return nil, errLarge
	}
	line, body, _ := bytes.Cut(b, []byte("\n"))
	rest, ok := strings.CutPrefix(string(line), words+" ")
	name, text, _ := strings.Cut(rest, " ")
	sig, err := base64.StdEncoding.DecodeString(text)
	// Base64 can write the same bytes in more than one way, and only one counts.
	if !ok || err != nil || base64.StdEncoding.EncodeToString(sig) != text ||
		len(keys[name]) != ed25519.PublicKeySize || !ed25519.Verify(keys[name], message(body), sig) {
		return nil, errSigned
	}
	var l List
	if err := json.Unmarshal(body, &l); err != nil {
		return nil, fmt.Errorf("the form of the list is not right: %w", err)
	}
	if err := l.right(); err != nil {
		return nil, err
	}
	return &l, nil
}

// Packed is the packed file for this use, such as app or update, on this system.
func (l *List) Packed(use, system string) (File, error) {
	for _, f := range l.Files {
		if f.For == use && f.System == system && f.Unpacked != nil {
			return f, nil
		}
	}
	return File{}, fmt.Errorf("the release has no packed %s for %s", use, system)
}

// Build is what a release is compared with.
type Build struct {
	Number int64     // of its release, or 0 for an own build
	Time   time.Time // of its commit, or zero if that is not known
}

// Of tells which build it is, from the name of its release and what Go wrote in the
// program, as debug.ReadBuildInfo and buildinfo.ReadFile give it. That has only the time:
// with -trimpath Go does not write down the name, so the app that runs has to give it.
// Without a name a release counts as an own build, and its time decides.
func Of(name string, info *debug.BuildInfo) (b Build) {
	b.Number, _ = Number(name)
	if info != nil {
		for _, kv := range info.Settings {
			if kv.Key == "vcs.time" {
				b.Time, _ = time.Parse(time.RFC3339, kv.Value)
			}
		}
	}
	return b
}

var (
	// ErrOld is a release that brings nothing newer.
	ErrOld = errors.New("the release is not newer")
	// ErrNoTime is an own build of which nobody can say what is newer.
	ErrNoTime = errors.New("this build does not know from when it is, so no release can be compared with it")
)

// Newer is nil if the release may take the place of the build now. Seen is the highest
// number that was ever proved here, or 0. That one itself may be looked at again, and
// only what is lower is refused.
func (l *List) Newer(now Build, seen int64) error {
	switch {
	case l.Number < seen, now.Number > 0 && l.Number <= now.Number:
		return ErrOld
	case now.Number > 0:
		return nil
	case now.Time.IsZero():
		return ErrNoTime
	case !l.Time.After(now.Time):
		return ErrOld
	}
	return nil
}
