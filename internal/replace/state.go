package replace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// state is replace.json in the settings: how far it is, and afterwards how it went.
// It holds no command, because a person can have put something secret in one.
type state struct {
	Began   int64  `json:"began"` // Unix milliseconds
	Ended   int64  `json:"ended,omitempty"`
	Step    string `json:"step"`              // one of the steps below
	Outcome string `json:"outcome,omitempty"` // one of the outcomes below, once Step is over
	Why     string `json:"why,omitempty"`     // it went back, or did not begin
	Left    string `json:"left,omitempty"`    // what could not be put back yet
	Code    int    `json:"code,omitempty"`    // with which it ended
	Offer   string `json:"offer,omitempty"`   // the ID of what a person had put ready; see internal/ready

	// What was touched, and how far that is. Empty if it was not.
	App    string `json:"app,omitempty"`
	Server string `json:"server,omitempty"`

	// The versions, as each of them calls itself.
	OldApp    string `json:"oldApp,omitempty"`
	NewApp    string `json:"newApp,omitempty"`
	OldServer string `json:"oldServer,omitempty"`
	NewServer string `json:"newServer,omitempty"`

	Alone      bool     `json:"alone,omitempty"`      // the app is its own server
	Place      string   `json:"place,omitempty"`      // of the app
	OldSum     string   `json:"oldSum,omitempty"`     // of its file
	NewSum     string   `json:"newSum,omitempty"`     // of the one that comes there
	Helper     string   `json:"helper,omitempty"`     // the hash of the one that comes beside it; see beside.go
	Computer   string   `json:"computer,omitempty"`   // as the server calls it
	ComputerID string   `json:"computerID,omitempty"` // if the server says so
	Runs       []string `json:"runs,omitempty"`       // the starts of apps from before the new one

	// Of the settings that can be put back, by name: as the old app left them, and as
	// the new one did. Failed is only there once it is sure that they may go back.
	Kept    map[string]string `json:"kept,omitempty"`
	History int64             `json:"history,omitempty"` // the size of setup.jsonl then
	Failed  map[string]string `json:"failed,omitempty"`
	Judged  bool              `json:"judged,omitempty"` // whether they may go back was looked at

	// Docker is the server in Docker that this program replaces by itself, and nothing if a
	// command of a person does it. With it a next start needs no words for the server.
	Docker *dock `json:"docker,omitempty"`
}

// Written is what is in replace.json, for who has to know all paths that are kept.
type Written = state

// Steps. Each is written down before it begins.
const (
	stepWait   = "waiting"   // nothing was replaced
	stepServer = "server"    // the server is being replaced
	stepApp    = "app"       // the app is
	stepBack   = "goingBack" // the old version comes back
	stepOver   = "over"
)

// Outcomes.
const (
	outcomeNew     = "replaced"
	outcomeBack    = "back"    // the old version is there again
	outcomeServer  = "server"  // only the server was replaced, and not the app
	outcomeNothing = "nothing" // nothing was replaced
)

const (
	partBegun = "begun"
	partNew   = "new"
	partOld   = "old"
)

// settings are the files in the settings folder that go back with the old app. They do
// so only if the new one never linked, and only if surely no right was taken away since;
// see sameRights. The others hold work or tell what is so now, and an older copy of those
// would take something away or bring it back:
//
//   - vpn.conf: the way out of the sandboxes. If it changed, a person did that.
//   - outbox.jsonl: steps of sessions that the server does not have yet.
//   - work.json: what each session has open. An answer is taken off it when it is
//     used, so an older one would let a yes count twice. It would also lose copies,
//     commits, questions and answers that came later.
//   - servers.json: which servers with own models run now.
//   - files.json: which files with notes were compared. Older, it takes what Workmate
//     wrote for a change by a person.
//   - setup.jsonl: the history of the rights, which only grows.
//   - server: all conversations, of an app that is its own server.
var settings = []string{"config.json"}

// noRight are the settings in config.json that surely give nobody a right: what the
// computer is called, and which image of the sandbox was there last. All others can be
// one that a person took away while the new app was there: use from sessions, the
// desktop, how agents work, the accounts and what their models see, the folders, the
// VPN, the server. One that this version does not know counts as such too.
var noRight = []string{"name", "made"}

func readSettings(b []byte) (x map[string]any, ok bool) {
	return x, json.Unmarshal(b, &x) == nil && x != nil
}

// sameRights reports whether it is sure that nothing but those differs. The history of
// the rights is not enough for that: not each switch is in there.
func sameRights(kept, now []byte) bool {
	a, ok := readSettings(kept)
	b, sure := readSettings(now)
	for _, name := range noRight {
		delete(a, name)
		delete(b, name)
	}
	return ok && sure && reflect.DeepEqual(a, b)
}

// Beside the app are two files of this program, as long as an update goes on: the new
// version, and a copy of the old one. The version from before the last update that
// worked stays there for a person, who can give it as the new one.
const (
	newExt  = ".update-new"
	oldExt  = ".update-old"
	keptExt = ".before"
)

func (r *runner) file() string { return filepath.Join(r.dir, "replace.json") }

func (r *runner) load() error {
	b, err := os.ReadFile(r.file())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &r.st); err != nil {
		return err
	}
	if r.st.Docker != nil {
		r.st.Docker.docker = theDocker()
	}
	return nil
}

// passed is for tests, which cut it off at each of these points.
var passed = func(point string) {}

// save tries again, because on Windows it fails while the app reads how far it is.
func (r *runner) save() error {
	b, err := json.MarshalIndent(r.st, "", "  ")
	if err == nil {
		err = patient(r.t.InUse, func() error { return store.WriteFile(r.file(), b) })
	}
	if err == nil {
		passed("wrote " + r.st.Step)
	}
	return err
}

// mine reports whether an update is that of the computer that it is about. An older
// server gives only the name.
func (s *state) mine(x server.UpdateState) bool {
	return x.Computer == s.Computer && (x.ComputerID == "" || s.ComputerID == "" || x.ComputerID == s.ComputerID)
}

// ours reports the same of an app that is linked.
func (s *state) ours(a server.UpdateApp) bool {
	return a.Name == s.Computer && (a.ID == "" || s.ComputerID == "" || a.ID == s.ComputerID)
}

// know keeps which starts of its app were there before.
func (s *state) know(x server.UpdateState) {
	for _, a := range x.Apps {
		if !s.ours(a) {
			continue
		}
		if s.OldApp == "" {
			s.OldApp = a.Version
		}
		if a.Run != "" && !slices.Contains(s.Runs, a.Run) {
			s.Runs = append(s.Runs, a.Run)
		}
	}
	if !s.mine(x) {
		return
	}
	if x.Run != "" && !slices.Contains(s.Runs, x.Run) {
		s.Runs = append(s.Runs, x.Run)
	}
}

func (s *state) learn(x server.UpdateState) {
	for _, a := range x.Apps {
		if s.ours(a) && !slices.Contains(s.Runs, a.Run) {
			s.NewApp = a.Version
		}
	}
}

func readState(text string) (x server.UpdateState, err error) {
	i := strings.Index(text, "{") // a program in between can say something first
	if i < 0 || json.NewDecoder(strings.NewReader(text[i:])).Decode(&x) != nil || x.Server == "" {
		return server.UpdateState{}, errSilent
	}
	return x, nil
}

// ---- The app on disk ----

func sumOf(path string) (string, error) { return ready.Sum(path) }

// sumSoon waits for a file that something else has for itself, as swap does: going back
// may not end at a virus scanner that reads the app just then.
func (r *runner) sumSoon(path string) (sum string, err error) {
	patient(r.t.InUse, func() error {
		if sum, err = sumOf(path); errors.Is(err, os.ErrNotExist) {
			return nil // waiting brings nothing
		}
		return err
	})
	return sum, err
}

// lay puts the new app and a copy of the old one beside the place of the app. From
// there each comes in place in one step, which needs no room on the disk. The version
// that was kept is not touched: the new one can be exactly that.
func (r *runner) lay(fresh string) (err error) {
	defer func() {
		if err != nil {
			r.tidy()
		}
	}()
	i, err := os.Stat(r.st.Place)
	if err != nil {
		return fmt.Errorf("the app is not there: %w", err)
	}
	for _, x := range []struct {
		from, ext string
		sum       *string
	}{{r.st.Place, oldExt, &r.st.OldSum}, {fresh, newExt, &r.st.NewSum}} {
		if *x.sum, err = copyFile(r.st.Place+x.ext, x.from, i.Mode().Perm()|0o100); err != nil {
			return fmt.Errorf("the app could not be laid ready: %w", err)
		}
	}
	return nil
}

// room is where a copy is written to; a test makes it a disk that is full.
var room = func(f *os.File) io.Writer { return f }

func is(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// copyFile gives the hash of what is on disk after it.
func copyFile(to, from string, mode os.FileMode) (string, error) {
	if sameFile(to, from) { // it would be emptied before it is read
		return "", fmt.Errorf("%s would be copied over itself", from)
	}
	in, err := os.Open(from)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if i, err := in.Stat(); err != nil {
		return "", err
	} else if !i.Mode().IsRegular() || i.Size() == 0 {
		return "", fmt.Errorf("%s is not a program", from)
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(room(out), h), in)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(to, mode) // of a file that was there already, or with a umask
	}
	if err != nil {
		return "", err
	}
	want := hex.EncodeToString(h.Sum(nil))
	if got, err := sumOf(to); err != nil {
		return "", err
	} else if got != want {
		return "", errors.New("the disk gives back something else than was written")
	}
	return want, nil
}

// swap puts a file at the place of the app in one step, so that there is never none.
// On Windows something else can hold the old one for a moment, such as a virus scanner.
func (r *runner) swap(from, sum string) error {
	if got, err := r.sumSoon(from); err != nil {
		return err
	} else if got != sum {
		return errors.New("its file changed meanwhile")
	}
	return patient(r.t.InUse, func() error {
		err := os.Rename(from, r.st.Place)
		if err == nil {
			syncDir(filepath.Dir(r.st.Place))
			passed("swapped")
		}
		return err
	})
}

func patient(d time.Duration, f func() error) error {
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		if err := f(); err == nil || time.Since(began) > d {
			return err
		}
	}
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

func (r *runner) isNew() bool {
	sum, err := r.sumSoon(r.st.Place)
	return err == nil && sum == r.st.NewSum
}

// tidy takes away what only this start needed. Only once the new app works, the old
// one takes the place of the version that was kept before.
func (r *runner) tidy() {
	if r.st.Place != "" {
		os.Remove(r.st.Place + newExt)
		os.Remove(helperOf(r.st.Place) + newExt)
		old := r.st.Place + oldExt
		if sum, err := sumOf(old); err == nil && r.st.App == partNew && sum == r.st.OldSum {
			if err := patient(r.t.InUse, func() error { return os.Rename(old, r.st.Place+keptExt) }); err != nil {
				r.say("The version from before this one stays in %s: %v", old, err)
			}
		} else {
			os.Remove(old)
		}
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "config.json")); err == nil && is(r.before(), "config.json") {
		if _, ok := readSettings(b); !ok {
			r.say("The settings cannot be read any more. Those of the old app are in %s.", r.before())
			return
		}
	}
	for _, name := range settings {
		os.Remove(filepath.Join(r.before(), name)) // there is a key in it
	}
	os.Remove(r.before())
}

// ---- The settings ----

func (r *runner) before() string { return filepath.Join(r.dir, "before") }

// keepSettings copies them once the old app is closed, because it can still change
// them until then.
func (r *runner) keepSettings() error {
	if err := os.MkdirAll(r.before(), 0o700); err != nil {
		return err
	}
	kept := map[string]string{}
	for _, name := range settings {
		b, err := os.ReadFile(filepath.Join(r.dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := store.WriteFile(filepath.Join(r.before(), name), b); err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		kept[name] = hex.EncodeToString(sum[:])
	}
	r.st.Kept, r.st.History = kept, r.history()
	return r.save()
}

func (r *runner) history() int64 {
	i, err := os.Stat(filepath.Join(r.dir, "setup.jsonl"))
	if err != nil {
		return 0
	}
	return i.Size()
}

// neverLinked reports whether it is sure that no app linked since the old one closed.
// The server ends the update when one does, and has that on disk first.
func (r *runner) neverLinked() bool {
	if !r.alone() {
		x, err := r.status(context.Background())
		return err == nil && r.st.mine(x) && x.Phase == wire.UpdateReady
	}
	var x struct{ Phase, Computer string }
	b, err := os.ReadFile(filepath.Join(r.dir, "server", "update.json"))
	return err == nil && json.Unmarshal(b, &x) == nil && x.Computer == r.st.ComputerID && x.Phase == wire.UpdateReady
}

// oldApp puts the old app back, and the settings if they may.
func (r *runner) oldApp() error {
	sum, err := r.sumSoon(r.st.Place)
	if err != nil {
		return err
	}
	if sum != r.st.OldSum && sum != r.st.NewSum {
		r.say("Another version of the app was put there meanwhile, so that one stays.")
		return nil
	}
	if sum == r.st.NewSum {
		if err := r.endApp(); err != nil {
			return err
		}
		r.judge()
		r.say("Putting the old app back.")
		if err := r.swap(r.st.Place+oldExt, r.st.OldSum); err != nil {
			return err
		}
	}
	r.settingsBack()
	return nil
}

// judge writes down whether the settings may go back, and how the new app left them.
// If in doubt they stay: an older version can open them, and drops what it does not
// know. They also stay if a person can have changed a right meanwhile, or what was
// taken away would be given again.
func (r *runner) judge() {
	if r.st.Judged {
		return
	}
	r.st.Judged = true
	if len(r.st.Kept) == 0 || r.history() != r.st.History || !r.neverLinked() {
		return
	}
	failed := map[string]string{}
	for name := range r.st.Kept {
		kept, err := os.ReadFile(filepath.Join(r.before(), name))
		now, err2 := os.ReadFile(filepath.Join(r.dir, name))
		if err != nil || err2 != nil || !sameRights(kept, now) {
			r.say("The settings differ in more than a name, so they stay as they are now.")
			return
		}
		sum := sha256.Sum256(now)
		failed[name] = hex.EncodeToString(sum[:])
	}
	r.st.Failed = failed
	if r.save() != nil {
		r.st.Failed = nil // else a next start could put them over newer ones
	}
}

// settingsBack puts back each file that nobody changed since the new app was ended.
func (r *runner) settingsBack() {
	if len(r.st.Failed) == 0 || !r.closed() {
		return
	}
	for name, failed := range r.st.Failed {
		to, from := filepath.Join(r.dir, name), filepath.Join(r.before(), name)
		if now, err := sumOf(to); err != nil || now != failed || now == r.st.Kept[name] {
			continue
		}
		if was, err := sumOf(from); err != nil || was != r.st.Kept[name] {
			continue
		}
		if err := patient(r.t.InUse, func() error { return os.Rename(from, to) }); err != nil {
			r.say("The settings in %s stay as the new version left them: %v", name, err)
		}
	}
	syncDir(r.dir)
}
