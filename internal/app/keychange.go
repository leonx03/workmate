package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/keeper/cards"
	speak "github.com/leonx03/workmate/internal/keeper/talk"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A key change goes from asking to clearing up here. The keeper does the steps and has the
// keys; the app starts it, writes down its notes, and passes on what a person says. No key is
// ever in what the app keeps, tells or logs. The names, dates and numbers of keys are: they
// are locked on disk, and go only to a device that may approve and to the window here. The
// thread that asked gets the number of a text of internal/laid, and nothing else.
//
// All of it stands behind wire.KeyChanges.

// keyChange is one of them, as it is on disk.
type keyChange struct {
	ID      string `json:"id"`
	N       int64  `json:"n"`
	State   string `json:"state"`
	At      int64  `json:"at"`    // Unix milliseconds, as all times here
	Since   int64  `json:"since"` // it is in this State
	Session string `json:"session,omitempty"`

	Card    string `json:"card,omitempty"`
	VaultID string `json:"vaultID,omitempty"`
	Vault   string `json:"vault,omitempty"` // its name, so that one that was added again is found
	Typed   bool   `json:"typed,omitempty"` // the manager key was typed, so nothing kept it

	Do   string         `json:"do,omitempty"`   // the last task of a keeper
	Live bool           `json:"live,omitempty"` // that keeper did not come to its end yet
	Step int            `json:"step,omitempty"`
	Ask  laiddown.Ask   `json:"ask,omitempty"`
	Why  speak.Reason   `json:"why,omitempty"`
	Asks []laiddown.Ask `json:"asks,omitempty"` // of all its keepers together

	End  laiddown.End `json:"end,omitempty"`  // the last one that a keeper gave
	Seen bool         `json:"seen,omitempty"` // nothing was done since that End
	Left bool         `json:"left,omitempty"` // something may be left, until a Mend ends without it
	Kept bool         `json:"kept,omitempty"` // a person said that the old key stays
	Bare bool         `json:"bare,omitempty"` // clearing up came to where it needs the manager key, and had none

	// What its notes said, because the last one goes with the names once it is over.
	Reached int  `json:"reached,omitempty"` // the furthest step that a keeper was about to do something at
	Rolled  bool `json:"rolled,omitempty"`  // the service gave the old key another value
	Back    bool `json:"back,omitempty"`    // the new key has to go, because it did not work or a person threw it away

	Unbegun bool `json:"unbegun,omitempty"` // the last try to revoke stopped before it asked the service to revoke anything

	Help keyHelp `json:"help,omitzero"` // the local model that chooses the old key, see keyhelp.go

	Tell []wire.KeyTell `json:"tell,omitempty"` // what the thread did not hear yet
	Told int            `json:"told,omitempty"` // so many questions
	Sent int            `json:"sent,omitempty"` // up to this one the server can have them, so no other gets their number
	Over bool           `json:"over,omitempty"` // it heard the end, or will
	Rest int64          `json:"rest,omitempty"` // since then only clearing up and revoking are left

	Lost   string   `json:"lost,omitempty"`   // what of it could not be read: lostList, lostNames or lostRun
	Locked []byte   `json:"locked,omitempty"` // names, see internal/seal
	names  keyNames // the same, open

	problem string
	next    time.Time // when to clear up again
	tries   int
	quiet   time.Time // the server did not take what is for the thread; not again before this
}

// keyNames is what nobody may read in a file. Of one that is over only the first two stay.
type keyNames struct {
	New  string `json:"new,omitempty"`  // the number of the new key
	Name string `json:"name,omitempty"` // the name that Workmate gave it, to find what is left

	About string      `json:"about,omitempty"` // what the thread wrote
	Hint  string      `json:"hint,omitempty"`
	Item  string      `json:"item,omitempty"`  // where the manager key is
	Which string      `json:"which,omitempty"` // the old key, as a person gave it
	Note  *speak.Note `json:"note,omitempty"`  // the last one of the keeper, unchanged
	Keys  []speak.Key `json:"keys,omitempty"`  // to choose from
}

type keyTimes struct {
	Answer time.Duration // for a person or a thread
	// Where agents may work directly, they wait no longer than this for an answer of a person.
	// The one exception is a keeper with the only copy of a new key: beside that one they wait
	// without end, until the key is safe or a person ends it.
	Near time.Duration
	// So long a yes of a person is kept while an agent still works directly here. That is often so
	// just when a question shows: what the thread hears waited for the same keeper to go. It is
	// shorter than the page holds its buttons, see keyBusy there.
	Kept  time.Duration
	Help  time.Duration // for a model that chooses; shorter than Near, so that a person can still answer
	Look  time.Duration
	Again time.Duration // between two tries to clear up; longer each time
	Tell  time.Duration // for a thread that cannot hear it now
}

var usualKeyTimes = keyTimes{Answer: time.Hour, Near: 10 * time.Minute, Kept: 10 * time.Second, Help: 8 * time.Minute, Look: time.Second, Again: time.Minute, Tell: 24 * time.Hour}

type keychanges struct {
	word  sync.Mutex // held while the word of one person is carried out; taken before mu
	mu    sync.Mutex
	path  string
	all   []keyChange
	late  bool    // all is not in the file yet
	run   *keyRun // the one keeper that is at work
	yes   *keyYes // of the person who holds word; nil if something else does
	times keyTimes
	now   func() time.Time // for tests: another clock

	shut    bool   // the file is there and cannot be read now, so nobody knows what is in it and nothing begins
	damaged []byte // what is in the file and makes no sense, so it is kept aside before it is written over

	news    chan struct{}   // look now
	anew    atomic.Bool     // there is a new line to the server, which has nothing yet
	spoke   atomic.Int64    // when a person last said something in the window here, in Unix milliseconds
	knows   atomic.Bool     // the server took how all of them are, so it is not an older one
	life    context.Context // over once the app goes: its keeper goes on alone, and nothing is written any more
	over    context.CancelFunc
	work    sync.WaitGroup
	problem string // of a start that did not begin
	telling sync.Mutex

	closed  atomic.Bool     // the server says that it is on this computer, and that no agent works directly there
	helping map[string]bool // the key changes with a thread of a model that is not cleared up yet
	dropped time.Time       // when to look again at one that was left
}

const (
	keyChangesFile = "keychanges.json"
	keyStep        = "key change" // for the update, which waits for it
	mostKeyAsks    = 5            // that wait for a yes, of the sessions in one folder
	mostAllAsks    = 20           // the same, of all together
	mostKeyLines   = 200          // that are over
	tellAgain      = 30           // looks, after the server did not take what is for a thread
)

var (
	errKeysShut    = errors.New("Workmate cannot change a key yet")
	errKeyBusy     = errors.New("Workmate is still busy with the last thing that was said about a key; wait a moment")
	errKeyTaken    = errors.New("the yes that was still waiting was taken back, so it did not count and nothing was done")
	errKeyStale    = errors.New("this key change went on in the meantime; look at it again")
	errKeyWindow   = errors.New("this needs something that can only be typed in the Workmate window of that computer")
	errKeyFirst    = errors.New("another key change has to clear up first")
	errKeyUpdate   = errors.New("Workmate is being updated; try it again after that")
	errKeyForm     = errors.New("choose the service, the vault, and one key that may make keys")
	errKeyItem     = errors.New("give the link of the item in 1Password")
	errKeyOther    = errors.New("this is not the key that was shown")
	errKeyLong     = errors.New("this is too long")
	errKeyShutList = errors.New("Workmate cannot read its list of key changes on that computer now, so nothing was done; it tries again by itself")
	errKeyWrite    = errors.New("Workmate cannot write this down on that computer, so nothing was done; its disk may be full")
)

// handLoses is keeperLoses for a key that a person made.
const handLoses = "This program has the new key that you gave. If you end it, that key does not get in the vault, and Workmate cannot revoke it: do that at the service. Workmate does nothing with the old key."

// handAlone is handLoses once the app started again: that program went on without it.
const handAlone = "This program has the new key that you gave, and can have put it in the vault meanwhile. If you end it, look in the vault. Only if the key is not there, revoke it at the service: Workmate cannot do that. Workmate does nothing with the old key."

// keyShuts is what a person hears of it on a computer where agents may work directly.
const keyShuts = "Agents that work directly on that computer wait, because a new key is not safe yet. They go on once it is, or once you end this."

// readyShuts is keyShuts once the new key is in the vault.
const readyShuts = "Agents that work directly on that computer wait as long as this program is there."

// keyLate is what a person hears as long as the file cannot be written.
const keyLate = "Workmate cannot write down how far a key change is on that computer. Its disk may be full. Workmate tries it again by itself; until then a restart of it can forget the last step."

// keyShutList is what a person hears as long as the file cannot be read at all.
const keyShutList = "Workmate cannot read its list of key changes on that computer now. Another program may have that file for a moment. Workmate tries it again by itself; until then no key change begins or goes on."

// What of a key change could not be read at the start. What a person hears of it has no name.
const (
	lostList  = "list"  // all of it, so nobody knows which there were
	lostNames = "names" // what is locked, so this one cannot go on
	lostRun   = "run"   // all but that a keeper runs for it

	listUnread   = "Workmate could not read its list of key changes, and put that file aside. What was in it does not go on. A new key can be left at a service and in the vault, under a name that begins with workmate-. Look there, and do not remove one that something uses."
	leftUnread   = "Workmate could not open what it kept of this key change, so it does not go on. A new key can be left at the service and in the vault, under a name that begins with workmate-. Look there, and do not remove it as long as something uses it."
	rolledUnread = "Workmate could not open what it kept of this key change, so it does not go on. The service gave the old key another value. The item in the vault under a name that begins with workmate- can have the only one that works, so do not remove it."
	safeUnread   = "Workmate could not open what it kept of this key change, so it does not go on. The new key was ready. At the service and in the vault it has a name that begins with workmate-, so do not remove what has such a name."
	readyUnread  = "Workmate could not open what it kept of this key change, so it does not go on. The new key is in the vault. If the old one has to go, revoke it at the service."
)

// keyWorks says whether the new key is, after this end.
func keyWorks(end laiddown.End) bool {
	at8, _ := laiddown.StoppedAt(8)
	return slices.Contains([]laiddown.End{laiddown.StillWorks, laiddown.Revoked, laiddown.NotChecked, at8}, end)
}

var services = sync.OnceValue(cards.Services)

func byHand(card string) bool {
	return slices.ContainsFunc(services(), func(s wire.KeyService) bool { return s.Card == card && s.Hand })
}

// ---- On disk ----

func (x *keychanges) open(path string, runs []keeperRun) {
	x.path, x.times, x.now, x.news = path, usualKeyTimes, time.Now, make(chan struct{}, 1)
	x.life, x.over = context.WithCancel(context.Background())
	x.read(runs)
}

// read gets what is in the file. If another program has that now, it is tried again at each
// look: that is no damaged file, and as long as it takes nothing is written and nothing begins.
func (x *keychanges) read(runs []keeperRun) {
	x.mu.Lock()
	x.readLocked(runs)
	x.mu.Unlock()
	x.saveLate()
}

func (x *keychanges) readLocked(runs []keeperRun) {
	b, err := os.ReadFile(x.path)
	if x.shut = err != nil && !errors.Is(err, fs.ErrNotExist); err != nil {
		return
	}
	x.ring()
	if json.Unmarshal(b, &x.all) != nil {
		// A line says so until a person takes it away.
		now := x.now().UnixMilli()
		x.all = []keyChange{{ID: store.NewID(), N: 1, State: wire.KeyOver, At: now, Since: now, Left: true, Lost: lostList}}
		for _, r := range runs {
			if r.Change != "" { // it may have the only copy, so a person has to see it and can end it
				id := r.Change
				if id == someChange {
					id = store.NewID()
				}
				x.all = append(x.all, keyChange{ID: id, N: 1, State: wire.KeyAlone, At: r.At, Since: now, Live: true, Left: true, Vault: r.Vault, Lost: lostRun})
			}
		}
		x.damaged, x.late = append([]byte{}, b...), true // not nil, also if it was empty
		return
	}
	for i := range x.all {
		c := &x.all[i]
		open, err := seal.OpenWithoutPassword(c.Locked)
		if (err != nil || json.Unmarshal(open, &c.names) != nil) && c.State != wire.KeyOver {
			c.names, c.Lost = keyNames{}, cmp.Or(c.Lost, lostNames)
		}
		switch lost := c.Lost != "" && c.State != wire.KeyOver; {
		case c.Live && slices.ContainsFunc(runs, func(r keeperRun) bool { return r.isFor(c.ID) }):
			c.to(wire.KeyAlone) // also if it was lost: its keeper may have the only copy
		case lost:
			c.unread()
		case c.Live: // so it is not over
			c.broke()
		}
	}
}

// unread ends one of which nobody can open the names, once no keeper runs for it. Without its
// note nothing can be cleared up or revoked. What was seen of it before still holds.
func (c *keyChange) unread() {
	if c.State == wire.KeyAsked {
		c.Lost = "" // nothing was made, so there is nothing to look at
		c.finish(laiddown.DidNotStart, "")
		return
	}
	if c.Live && c.Do != speak.Mend {
		c.Seen = false
	}
	c.End, c.Seen = c.endNow(), true
	c.Left = c.Left || !keyWorks(c.End)
	c.finish(c.End, c.Why)
}

// putAside keeps a copy of a file that makes no sense, before it is written over. The file stays
// where it is until the new one, with the line that says so, takes its place in one go. If the
// app ends in between the next one finds it again, and by its name that is the same copy.
func (x *keychanges) putAside() error {
	if x.damaged == nil {
		return nil
	}
	sum := sha256.Sum256(x.damaged)
	return store.WriteFile(fmt.Sprintf("%s.unreadable-%x", x.path, sum[:6]), x.damaged)
}

// saveLate writes what could not be written before.
func (x *keychanges) saveLate() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.late && x.life.Err() == nil && x.saveLocked(x.all) == nil {
		x.late = false
		x.ring()
	}
}

func (x *keychanges) saveLocked(all []keyChange) error {
	if err := x.putAside(); err != nil {
		return err
	}
	for i := range all {
		c := &all[i]
		if c.State == wire.KeyOver && c.Locked != nil {
			continue // nothing of it changes any more but what the thread heard
		}
		b, err := json.Marshal(c.names)
		if err == nil {
			c.Locked, err = seal.LockWithoutPassword(b)
		}
		if err != nil {
			return err
		}
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := store.WriteFile(x.path, b); err != nil {
		return err
	}
	x.damaged = nil
	return nil
}

var errKeyLeaving = errors.New("Workmate stops")

// change alters the list, or leaves it as it was if that cannot be written down.
func (x *keychanges) change(do func(all []keyChange) ([]keyChange, error)) error {
	return x.alter(false, do)
}

// alter is change. With also it alters the list in any case, and what cannot be written down now
// is written later.
func (x *keychanges) alter(also bool, do func(all []keyChange) ([]keyChange, error)) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.life == nil || x.life.Err() != nil { // the next app may have the file
		return errKeyLeaving
	}
	if x.shut {
		return errKeyShutList
	}
	all, err := do(slices.Clone(x.all))
	if err != nil {
		return err
	}
	over := func(c keyChange) bool { return c.State == wire.KeyOver && len(c.Tell) == 0 }
	lines := 0
	for _, c := range all {
		if over(c) {
			lines++
		}
	}
	for ; lines > mostKeyLines; lines-- {
		// First what a session can make without a person. A line that says that something may be
		// left goes only by a person.
		i := slices.IndexFunc(all, func(c keyChange) bool { return over(c) && c.End == laiddown.DidNotStart })
		if i < 0 {
			i = slices.IndexFunc(all, func(c keyChange) bool { return over(c) && !c.Left })
		}
		if i < 0 {
			break
		}
		all = slices.Delete(all, i, i+1)
	}
	err = x.saveLocked(all)
	if err != nil && !also {
		return errKeyWrite // that of the system has a path in it, and this can go to another device
	}
	x.all, x.late = all, err != nil
	x.ring()
	return nil
}

func (x *keychanges) isShut() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.shut
}

func (x *keychanges) ring() {
	select {
	case x.news <- struct{}{}:
	default:
	}
}

func (x *keychanges) get(id string) (keyChange, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if i := x.at(x.all, id); i >= 0 {
		return x.all[i], true
	}
	return keyChange{}, false
}

func (x *keychanges) list() []keyChange {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.all)
}

// goesOn says that a key change is still there and can clear up after its keeper.
func (x *keychanges) goesOn(id string) bool {
	c, ok := x.get(id)
	return ok && c.State != wire.KeyOver && c.Lost == ""
}

func (*keychanges) at(all []keyChange, id string) int {
	return slices.IndexFunc(all, func(c keyChange) bool { return c.ID == id })
}

// set alters one. Its number goes up, so that no word about how it was before counts.
func (x *keychanges) set(id string, do func(c *keyChange)) error { return x.setOne(false, id, do) }

// came is set for what a keeper said or did, and for what was told. That is so, also if it
// cannot be written down now: else nobody hears that a keeper holds the only copy of a key, and
// nothing goes on after its end. What has to be on disk first, as a note, goes by set.
func (x *keychanges) came(id string, do func(c *keyChange)) error { return x.setOne(true, id, do) }

func (x *keychanges) setOne(also bool, id string, do func(c *keyChange)) error {
	return x.alter(also, func(all []keyChange) ([]keyChange, error) {
		i := x.at(all, id)
		if i < 0 {
			return nil, errKeyStale
		}
		all[i].N++
		do(&all[i])
		return all, nil
	})
}

// ---- What follows from an end ----

func (c *keyChange) to(state string) {
	if c.State != state {
		c.State, c.Since = state, time.Now().UnixMilli()
	}
	if state == wire.KeyClears || state == wire.KeyOver {
		c.Help.passes(8) // it ended before anybody had to choose
	}
	if c.Rest == 0 && (state == wire.KeyClears || state == wire.KeyRevokes) {
		c.Rest = c.Since // each try to clear up is a new Since
	}
}

// tell lays something ready for the thread.
func (c *keyChange) tell(q wire.KeyTell) {
	if c.Session == "" || c.Over {
		return
	}
	q.ID, q.Session = c.ID, c.Session
	if q.Ask != 0 {
		c.Told++
		q.N = c.Told
	} else if q.End != laiddown.AtWork {
		c.Over = true
	}
	c.Tell = append(c.Tell, q)
}

// noQuestion takes back what the thread was not told yet, because nobody needs it any more.
func (c *keyChange) noQuestion() {
	c.Ask, c.names.Keys, c.names.Hint = 0, nil, ""
	if c.Help.works() {
		c.Help.Is = wire.HelpLeft
	}
	c.noTell()
}

func (c *keyChange) noTell() {
	c.Tell = slices.DeleteFunc(slices.Clone(c.Tell), func(q wire.KeyTell) bool {
		if q.Ask != 0 && q.N > c.Sent {
			c.Told--
		}
		return q.Ask != 0
	})
}

// finish leaves the one line.
func (c *keyChange) finish(end laiddown.End, why speak.Reason) {
	c.noQuestion()
	c.End, c.Why, c.Live, c.problem = end, why, false, ""
	c.tell(wire.KeyTell{End: end})
	c.names, c.Locked = keyNames{New: c.names.New, Name: c.names.Name}, nil
	if !c.Left {
		c.names.Name = ""
	}
	c.to(wire.KeyOver)
}

// route goes on after an end that was seen.
func (c *keyChange) route() {
	c.Live = false
	c.noQuestion()
	switch {
	case keyWorks(c.End) && c.End != laiddown.Revoked && !c.Kept && c.Why != speak.OldKeyGone && c.Why != speak.OldKeyChanged:
		c.to(wire.KeyRevokes) // what is left can wait for that, and goes with it
	case c.Left:
		if !keyWorks(c.End) {
			c.tell(wire.KeyTell{End: c.End})
		}
		c.to(wire.KeyClears)
	default:
		c.finish(c.End, c.Why)
	}
}

// endNow is what surely holds, also if the last keeper did not say its end.
func (c *keyChange) endNow() laiddown.End {
	switch {
	case c.Seen:
		return c.End
	case keyWorks(c.End): // it was ready before
		return laiddown.NotChecked
	}
	return laiddown.NotReady
}

// broke goes on after a keeper that is gone and did not say its end.
func (c *keyChange) broke() {
	if c.Lost != "" {
		c.unread()
		return
	}
	c.Live = false
	switch note := c.names.Note; {
	case note == nil: // it never came to a step that changes something
		end, _ := laiddown.StoppedAt(1)
		c.finish(end, speak.Stopped)
	case c.Do == speak.Revoke && note.Step < 8: // it did not get to asking for that
		c.noQuestion()
		c.Unbegun, c.Step = true, note.Step
		c.to(wire.KeyRevokes)
	default:
		if c.Do != speak.Mend {
			c.Seen = false
		}
		c.noQuestion()
		c.Why = ""
		c.to(wire.KeyClears)
	}
}

// ended takes the End of a keeper.
func (c *keyChange) ended(do string, s speak.Say) {
	c.Live = false
	c.noted(s.Note)
	if s.Note != nil && s.Note.Back { // the new key goes, whatever was seen of it before
		c.Seen = c.Seen && !keyWorks(c.End)
	}
	c.Bare = do == speak.Mend && s.Left && s.Why == speak.NoManager
	switch {
	case do == speak.Mend && s.Left:
		// Only how it is for now. An end that was seen before stays.
		c.Left = true
		if !c.Seen || !keyWorks(c.End) {
			c.noQuestion()
			if !c.Seen {
				c.Why = s.Why
			}
			c.to(wire.KeyClears)
			return
		}
	case do == speak.Mend:
		c.Left = false
		if !c.Seen {
			c.End, c.Why, c.Seen = s.End, s.Why, true
		}
	default:
		c.End, c.Why, c.Seen, c.Left = s.End, s.Why, true, c.Left || s.Left
		if do == speak.Revoke && s.End == laiddown.NotChecked && s.Why == "" {
			c.Kept = true // by hand, and the person did not give the old key, so there is no more to ask
		}
	}
	c.route()
}

func (c *keyChange) noted(note *speak.Note) {
	if note != nil {
		c.names.Note, c.names.Name = note, note.Name
		c.names.New = cmp.Or(note.New, c.names.New)
		c.Reached, c.Rolled = max(c.Reached, note.Step), c.Rolled || note.Rolled
		c.Back = c.Back || note.Back
	}
}

// ---- What others see ----

// needs is what a yes needs of a person at the window here.
func (a *App) keyNeeds(c keyChange) (list []string) {
	v, there := a.keyVault(c)
	hand := byHand(c.Card)
	switch c.State {
	case wire.KeyWaits, wire.KeyRevokes, wire.KeyClears:
	default:
		return nil
	}
	if c.Live {
		return nil // the keeper has all of it
	}
	if !there {
		list = append(list, wire.NeedsVault)
	}
	if there && v.Word || a.Config().worksHere() {
		list = append(list, wire.NeedsPassword)
	}
	switch {
	case c.State == wire.KeyClears:
		if c.Bare {
			list = append(list, wire.NeedsManager)
		}
	case hand && c.State == wire.KeyWaits && !c.tried():
		list = append(list, wire.NeedsMade)
	case !hand && c.Typed && !(c.State == wire.KeyWaits && c.tried()):
		list = append(list, wire.NeedsManager)
	}
	return list
}

// keyMay is what the next yes can take too, and can do without. The key that may make keys was
// typed, and clearing up needs it only if the new one has to go.
func keyMay(c keyChange) []string {
	if c.Typed && !c.Live && !byHand(c.Card) && (c.State == wire.KeyClears && !c.Bare || c.State == wire.KeyWaits && c.tried()) {
		return []string{wire.NeedsManager}
	}
	return nil
}

// tried says that the new key is in the vault already, and only did not work yet. Then a
// keeper that goes on needs no more than its note.
func (c keyChange) tried() bool { return c.names.Note != nil && c.names.Note.Step >= 4 }

// safe says that the new key was seen in the vault and seen to work. From then on no keeper takes
// it away.
func (c keyChange) safe() bool { return c.Reached >= 7 }

// under says what can have the name of this key change at the service and in the vault. A keeper
// goes on with a new key also if the app is gone, so without an end that was seen nobody knows
// whether that key was ready. Then it is empty.
func (c keyChange) under() string {
	switch {
	case c.safe() || keyWorks(c.End):
		return wire.UnderNew
	case c.Lost != "" || c.Rolled:
		return ""
	case c.Back || c.Seen && c.End != laiddown.AtWork:
		return wire.UnderRest
	}
	return ""
}

func (a *App) keyVault(c keyChange) (Vault, bool) {
	if v, ok := a.vault(c.VaultID); ok {
		return v, true
	}
	all := a.Config().Vaults
	if i := slices.IndexFunc(all, func(v Vault) bool { return v.Name == c.Vault }); i >= 0 && c.Vault != "" {
		return all[i], true
	}
	return Vault{}, false
}

func (a *App) showKey(c keyChange) wire.KeyChange {
	x := wire.KeyChange{ID: c.ID, N: c.N, State: c.State, At: c.At, Since: c.Since, Session: c.Session, About: c.names.About, Hint: c.names.Hint,
		Card: c.Card, Vault: c.Vault, Step: c.Step, Ask: c.Ask, Why: c.Why, Keys: c.names.Keys, New: c.names.New, Needs: a.keyNeeds(c), May: keyMay(c), Problem: c.problem, Left: c.Left, Rolled: c.Rolled}
	if c.State == wire.KeyAsked || c.State == wire.KeyWaits {
		x.Until = c.Since + a.keys.times.Answer.Milliseconds()
	}
	if h := c.Help; h.Model != "" {
		x.Help = &wire.KeyHelp{Account: h.Account, Model: h.Model, On: h.On, Word: h.Word, Is: h.Is, Why: h.Why}
		if x.Until != 0 && c.Live && h.At != 0 && c.Step == 2 { // the keeper waits since then
			x.Until = min(x.Until, h.At+a.keys.times.Answer.Milliseconds())
		}
	}
	if c.State == wire.KeyAtWork {
		x.Keys = nil // a model looks at them
	}
	if c.State == wire.KeyRevokes || c.State == wire.KeyOver {
		x.Step, x.Unbegun = max(c.Step, c.Reached), c.Unbegun
	}
	switch {
	case c.State != wire.KeyOver: // its keeper still runs, and Loses says the rest
	case c.Lost == lostList:
		x.Unread = listUnread
	case c.Lost != "" && c.Rolled:
		x.Unread = rolledUnread
	case c.Lost != "" && c.Left && c.under() == wire.UnderNew:
		x.Unread = safeUnread
	case c.Lost != "" && c.Left:
		x.Unread = leftUnread
	case c.Lost != "":
		x.Unread = readyUnread
	}
	if (c.Seen || c.State == wire.KeyOver) && c.Lost != lostList && c.Lost != lostRun {
		x.End, x.Says = c.End, c.End.String()
	}
	if c.State == wire.KeyHolds || c.State == wire.KeyAlone {
		switch x.Loses = keeperLoses; {
		case c.Lost != "":
			x.Loses = someLoses
		case c.safe():
			x.Loses = readyLoses
		case byHand(c.Card) && c.State == wire.KeyAlone:
			x.Loses = handAlone
		case byHand(c.Card):
			x.Loses = handLoses
		case c.Rolled:
			x.Loses = rolledLoses
		}
		if a.Config().worksHere() {
			if x.Shuts = keyShuts; c.safe() {
				x.Shuts = readyShuts
			}
		}
	}
	if c.Left || c.State == wire.KeyClears {
		x.Name, x.Under = c.names.Name, c.under()
	}
	if note := c.names.Note; c.State == wire.KeyRevokes && note != nil && note.Old.Number != "" {
		old := note.Old
		x.Old = &old
	}
	return x
}

// KeyState is all that there is, for the window here and for the server.
func (a *App) keyState() wire.KeyState {
	x := wire.KeyState{Changes: []wire.KeyChange{}, Vaults: []wire.KeyVault{}, Services: services(), Spoke: a.keys.spoke.Load()}
	for _, c := range a.keys.list() {
		x.Changes = append(x.Changes, a.showKey(c))
	}
	cfg := a.Config()
	if x.Helpers = a.helpers(); len(x.Helpers) > 0 {
		x.Closed = !cfg.worksHere()
	}
	for _, v := range cfg.Vaults {
		x.Vaults = append(x.Vaults, wire.KeyVault{ID: v.ID, Name: v.Name, Reads: v.Reads, Word: v.Word || cfg.worksHere()})
	}
	a.keys.mu.Lock()
	switch x.Problem = a.keys.problem; {
	case a.keys.shut:
		x.Late = keyShutList
	case a.keys.late:
		x.Late = keyLate
	}
	a.keys.mu.Unlock()
	return x
}

// hasKeys says whether a key can be changed here at all: only with a keeper and a vault.
func (a *App) hasKeys() bool {
	return wire.KeyChangesOpen() && a.hasKeeper() && len(a.Config().Vaults) > 0
}

// ---- The thread that asks ----

var keyTool = agent.Tool{Name: "change_key", Description: "Asks for a new key at a service in the place of one that is in use, such as an API key. Workmate makes it, puts it in the password manager of the user and tries it, and the user says whether the old one is revoked. You never get a key, and you cannot choose the service, the vault or what is revoked: the user does. do ask: with text you say which key it is about, at which service, and why. do hint: with text you help the user with a question that you got about it. do stop: you do not need it any more. You get a message when it began, when there is a question that you can help with, and when it ended, so end your turn instead of waiting.",
	Input: input([]string{"do"}, map[string]any{
		"do":   map[string]any{"type": "string", "enum": []string{"ask", "hint", "stop"}},
		"text": text("For ask and hint, at most 1,000 characters. The user reads it. Never put a key or a password in it."),
	})}

// keyTools is for who leads others, where a key can be changed and the server knows of it.
func (a *App) keyTools(role string) []agent.Tool {
	if role == "" || !a.hasKeys() || !a.keys.knows.Load() {
		return nil
	}
	return []agent.Tool{keyTool}
}

// Each answer is the same whatever goes on, so a thread learns nothing by asking.
const (
	keyAskedText = "The user is asked. You get a message when it began, and when it ended. End your turn instead of waiting."
	keyHintText  = "The user gets this, if the question is still open."
	keyStopText  = "It stops, if it can still stop. You get a message with how it ended."
	keyOpenText  = "You asked for a key change already, and it did not end yet."
)

func (a *App) threadKey(session string, in json.RawMessage) (string, bool) {
	if !a.hasKeys() {
		return "unknown tool", false
	}
	var q struct{ Do, Text string }
	if json.Unmarshal(in, &q) != nil {
		return "unreadable input", false
	}
	do := map[string]string{"ask": wire.AskKey, "hint": wire.HintKey, "stop": wire.StopKey}[q.Do]
	if do == "" {
		return "do can only be ask, hint or stop", false
	}
	q.Text = strings.TrimSpace(q.Text)
	if utf8.RuneCountInString(q.Text) > wire.MostHint {
		return "The text can have at most 1,000 characters, so nothing was done with it.", false
	}
	if _, err := a.askAsSupervisor(wire.SupervisorAsk{Session: session, Do: do, Text: q.Text}); err != nil {
		if err.Error() == "there is no such session under this one" { // so an older one says it
			return "The server is older than Workmate on this computer and cannot change a key yet, so nothing began. Tell the user to update the server.", false
		}
		return err.Error(), false
	}
	x := &a.keys
	mine := func(c keyChange) bool { return c.Session == session && !c.Over }
	switch do {
	case wire.AskKey:
		err := x.change(func(all []keyChange) ([]keyChange, error) {
			folder := func(id string) string { return a.works.get(id).Folder }
			wait, here := 0, 0
			for _, c := range all {
				if mine(c) {
					return nil, errors.New(keyOpenText)
				}
				if c.State == wire.KeyAsked {
					wait++
					if c.Session != "" && folder(c.Session) == folder(session) {
						here++
					}
				}
			}
			if here >= mostKeyAsks || wait >= mostAllAsks {
				return nil, errors.New(laiddown.DidNotStart.String())
			}
			now := time.Now().UnixMilli()
			return append(all, keyChange{ID: store.NewID(), N: 1, State: wire.KeyAsked, At: now, Since: now, Session: session, names: keyNames{About: q.Text}}), nil
		})
		if err != nil && err.Error() != keyOpenText { // why is not for the thread
			return laiddown.DidNotStart.String(), false
		} else if err != nil {
			return keyOpenText, false
		}
		return keyAskedText, true
	case wire.HintKey:
		for _, c := range x.list() {
			if mine(c) && c.State == wire.KeyWaits && c.Ask.ForThread() && c.names.Hint == "" {
				x.set(c.ID, func(c *keyChange) {
					c.N-- // it changes nothing of what a person saw
					c.names.Hint = q.Text
				})
			}
		}
		return keyHintText, true
	}
	for _, c := range x.list() {
		if mine(c) {
			go a.stopKey(c.ID) // it can wait for a word of a person
		}
	}
	return keyStopText, true
}

// ---- The word of a person ----

// keyTyped is what only the window here takes. It is in no file and in no answer.
type keyTyped struct {
	here     bool
	yes      *keyYes // a person says it now, so it waits a moment for an agent at work
	password string
	manager  string // the key that may make keys
	made     string // the new key, where a person makes them
	old      string // the old key, there, to see that it goes
}

var onePasswordID = regexp.MustCompile(`^[a-z0-9]{26}$`)

// itemOf reads where an item is: as the keeper takes it, or in the link that 1Password gives.
func itemOf(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	vault, item, ok := strings.Cut(text, "/")
	if u, err := url.Parse(text); err == nil && u.Scheme == "https" {
		vault, item, ok = u.Query().Get("v"), u.Query().Get("i"), true
	}
	if !ok || !onePasswordID.MatchString(vault) || !onePasswordID.MatchString(item) {
		return "", errKeyItem // and not the text, which can be a key that somebody pasted there
	}
	return vault + "/" + item, nil
}

// passedKey takes a word that came through the server.
func (a *App) passedKey(q wire.KeyWord) {
	if err := a.keyWord(q, keyTyped{}); err != nil {
		if q.ID == "" || a.keys.says(q.ID, err) != nil {
			a.keys.mu.Lock()
			a.keys.problem = err.Error()
			a.keys.mu.Unlock()
		}
		a.keys.ring()
	}
}

// says keeps why the last word was not done, in memory only.
func (x *keychanges) says(id string, err error) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	i := x.at(x.all, id)
	if i < 0 {
		return errKeyStale
	}
	x.all[i].problem = err.Error()
	return nil
}

// keyWord does what a person says. A word about something that went on since counts for
// nothing.
func (a *App) keyWord(q wire.KeyWord, typed keyTyped) (err error) {
	x := &a.keys
	if !wire.KeyChangesOpen() {
		return errKeysShut
	}
	if !a.hasKeeper() {
		return errNoKeeper
	}
	if x.isShut() {
		return errKeyShutList
	}
	yes := x.holdWord(q)
	for end := time.Now().Add(backAgain); yes == nil; yes = x.holdWord(q) {
		if q.ID == "" || !slices.Contains([]string{wire.KeyKeep, wire.KeyRefuse, wire.KeyStop}, q.Do) {
			return errKeyBusy
		}
		if err := x.takeBack(q, false); err != errKeyNoWait {
			return err
		}
		if time.Now().After(end) {
			return errKeyBusy
		}
		time.Sleep(backLook)
	}
	defer func() {
		if x.letWord(); err != nil && yes.taken() {
			err = errKeyTaken
		}
	}()
	typed.yes = yes
	if q.ID == "" {
		if q.Do != wire.KeyStart {
			return errKeyStale
		}
		return a.startKey(nil, q, typed)
	}
	c, ok := x.get(q.ID)
	if !ok || c.N != q.N && q.Do != wire.KeyStop { // to stop is good at any step
		return errKeyStale
	}
	in := func(states ...string) bool { return slices.Contains(states, c.State) }
	switch {
	case q.Do == wire.KeyStart && in(wire.KeyAsked):
		return a.startKey(&c, q, typed)
	case q.Do == wire.KeyRefuse && in(wire.KeyAsked):
		return x.set(c.ID, func(c *keyChange) { c.finish(laiddown.DidNotStart, "") })
	case q.Do == wire.KeyForget && in(wire.KeyOver):
		return x.change(func(all []keyChange) ([]keyChange, error) {
			return slices.DeleteFunc(all, func(y keyChange) bool { return y.ID == c.ID }), nil
		})
	case q.Do == wire.KeyStop && in(wire.KeyAsked, wire.KeyAtWork, wire.KeyWaits):
		return a.stopNow(c)
	case q.Do == wire.KeyDrop && in(wire.KeyHolds):
		return a.sayToKeeper(c, speak.Order{Do: speak.Drop})
	case q.Do == wire.KeyDrop && in(wire.KeyAlone):
		return a.endAlone(c)
	case q.Do == wire.KeyAgain && in(wire.KeyHolds), q.Do == wire.KeyAgain && in(wire.KeyWaits) && c.Live && mayAgain(c):
		return a.sayToKeeper(c, speak.Order{Do: speak.Again})
	case q.Do == wire.KeyPick && in(wire.KeyWaits) && choosing(c):
		if !slices.ContainsFunc(c.names.Keys, func(k speak.Key) bool { return k.Number == q.Number && !k.Own }) {
			return errKeyOther
		}
		if c.Live {
			return a.sayToKeeper(c, speak.Order{Do: speak.Pick, Number: q.Number})
		}
		c.picked(false)
		return a.goOnKey(c, q.Number, typed)
	case q.Do == wire.KeyMyself && in(wire.KeyAtWork, wire.KeyWaits) && c.Help.works():
		a.handOver(c.ID, "")
		return nil
	case q.Do == wire.KeyAgain && in(wire.KeyWaits) && mayAgain(c):
		return a.goOnKey(c, c.names.Which, typed)
	case q.Do == wire.KeyClear && in(wire.KeyClears):
		return a.beginKeeper(c, typed, speak.Mend)
	case q.Do == wire.KeyLeave && in(wire.KeyClears):
		return x.set(c.ID, func(c *keyChange) {
			c.Left = true
			c.finish(c.endNow(), c.Why)
		})
	case q.Do == wire.KeyKeep && in(wire.KeyRevokes):
		return x.set(c.ID, (*keyChange).keepsOld)
	case q.Do == wire.KeyRevoke && in(wire.KeyRevokes):
		return a.revokeKey(c, q, typed)
	}
	return errKeyStale
}

// keyYes is the word of a person while it is carried out. One that starts a keeper can take long
// before that keeper is there, and until then it can be taken back.
type keyYes struct {
	id     string
	starts bool            // it is one of those
	ctx    context.Context // over once it is taken back
	back   context.CancelFunc
}

func (y *keyYes) gone() <-chan struct{} {
	if y == nil {
		return nil
	}
	return y.ctx.Done()
}

func (y *keyYes) taken() bool { return y != nil && y.ctx.Err() != nil }

// A word that takes back looks again after backLook if it meets one that is over in a moment, and
// no longer than backAgain.
const (
	backLook  = 10 * time.Millisecond
	backAgain = 2 * time.Second
)

// errKeyNoWait is for nobody to read: no yes waits that can be taken back.
var errKeyNoWait = errors.New("no yes waits")

// holdWord takes word for a person, or gives nothing if it is held. Who finds it held finds in the
// same moment whose word that is.
func (x *keychanges) holdWord(q wire.KeyWord) *keyYes {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.word.TryLock() {
		return nil
	}
	x.yes = &keyYes{id: q.ID, starts: slices.Contains([]string{wire.KeyStart, wire.KeyPick, wire.KeyAgain, wire.KeyClear, wire.KeyRevoke}, q.Do)}
	x.yes.ctx, x.yes.back = context.WithCancel(context.Background())
	return x.yes
}

func (x *keychanges) letWord() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.yes = nil
	x.word.Unlock()
}

// takeBack does a word that takes back the yes that waits for the same key change. It needs no
// word: the yes holds that. All of it is in one go with the list, as is the look of beginKeeper
// before its keeper starts. So either no keeper starts, or this finds one and takes nothing back.
// If it cannot be written down the yes ends all the same, and the question stays.
func (x *keychanges) takeBack(q wire.KeyWord, thread bool) error {
	only := false // the yes ends, and nothing else changes
	err := x.change(func(all []keyChange) ([]keyChange, error) {
		i := x.at(all, q.ID)
		switch {
		case i < 0:
			return nil, errKeyStale
		case x.yes != nil && x.yes.starts && x.yes.id != q.ID:
			return nil, errKeyBusy
		case x.yes == nil || !x.yes.starts:
			return nil, errKeyNoWait
		}
		c := &all[i]
		switch {
		case q.Do == wire.KeyStop && c.Live: // its keeper has to hear it
			return nil, errKeyNoWait
		case q.Do != wire.KeyStop && c.N != q.N:
			return nil, errKeyStale
		case (q.Do == wire.KeyRefuse || q.Do == wire.KeyStop) && c.State == wire.KeyAsked:
			c.finish(laiddown.DidNotStart, "")
		case q.Do == wire.KeyStop && c.State == wire.KeyWaits:
			c.giveUp(speak.Stopped)
		case q.Do == wire.KeyKeep && c.State == wire.KeyRevokes:
			c.keepsOld()
		case q.Do == wire.KeyStop && !thread && (c.State == wire.KeyRevokes || c.State == wire.KeyClears):
			only = true
		default:
			return nil, errKeyStale
		}
		x.yes.back()
		if only {
			return nil, errKeyNoWait
		}
		c.N++
		return all, nil
	})
	if only {
		return nil
	}
	return err
}

// keepsOld ends the question about revoking.
func (c *keyChange) keepsOld() {
	c.Kept = true
	c.route()
}

// choosing says that the question is which key.
func choosing(c keyChange) bool { return len(c.names.Keys) > 0 }

func mayAgain(c keyChange) bool { return !choosing(c) || c.Why == speak.NoKeyFits }

// picked keeps who chose the old key.
func (c *keyChange) picked(helper bool) {
	if c.Help.Model == "" {
		return
	}
	if c.Help.Is = wire.HelpLeft; helper {
		c.Help.Is = wire.HelpChose
	}
}

// startKey begins one after the yes of a person: c is the one that a thread asked for.
func (a *App) startKey(c *keyChange, q wire.KeyWord, typed keyTyped) error {
	item, err := itemOf(q.Item)
	if err != nil {
		return err
	}
	known := slices.ContainsFunc(services(), func(s wire.KeyService) bool { return s.Card == q.Card })
	hand := byHand(q.Card)
	v, ok := a.vault(q.Vault)
	switch {
	case !known || !ok:
		return errKeyForm
	case len(q.Which) > 200:
		return errKeyLong
	case !typed.here && (hand || item == "" || v.Word || a.Config().worksHere()):
		return errKeyWindow
	case hand && (typed.made == "" || item != "" || typed.manager != ""), !hand && (typed.made != "" || (item == "") == (typed.manager == "")):
		return errKeyForm
	}
	help, err := a.helperOf(q.Help, q.Card)
	if err != nil {
		return err
	}
	for _, other := range a.keys.list() {
		if other.State == wire.KeyAlone || other.State == wire.KeyClears {
			return errKeyFirst
		}
	}
	now := time.Now().UnixMilli()
	next := keyChange{ID: store.NewID(), At: now, Since: now, State: wire.KeyAsked}
	if c != nil {
		next = *c
	}
	next.Card, next.VaultID, next.Vault, next.Typed = q.Card, v.ID, v.Name, typed.manager != ""
	next.names.Item, next.names.Which, next.Help = item, strings.TrimSpace(q.Which), help
	return a.beginKeeper(next, typed, speak.Change)
}

// goOnKey starts a new keeper for a question that waited longer than the one before stayed.
func (a *App) goOnKey(c keyChange, which string, typed keyTyped) error {
	if c.tried() {
		return a.beginKeeper(c, typed, speak.Mend)
	}
	c.names.Which = which
	if c.Left {
		return a.beginKeeper(c, typed, speak.Mend, speak.Change)
	}
	return a.beginKeeper(c, typed, speak.Change)
}

// revokeKey is the only way to a Revoke. It takes the old key as the person saw it, and the
// keeper compares that with the service once more.
func (a *App) revokeKey(c keyChange, q wire.KeyWord, typed keyTyped) error {
	note, hand := c.names.Note, byHand(c.Card)
	item, err := itemOf(q.Item)
	switch {
	case err != nil:
		return err
	case note == nil:
		return errKeyStale
	case hand && q.Yes != nil, !hand && (q.Yes == nil || *q.Yes != note.Old || note.Old.Number == ""):
		return errKeyOther
	case hand && item != "" && typed.old != "":
		return errKeyForm
	}
	if hand {
		c.names.Item = item // of the old key, for this once
	}
	if c.Left {
		return a.beginKeeper(c, typed, speak.Mend, speak.Revoke)
	}
	return a.beginKeeper(c, typed, speak.Revoke)
}

// stopKey is for the thread that asked. It stops no clearing up and no revoking. A yes that waits,
// often for this very thread, ends before its keeper starts.
func (a *App) stopKey(id string) {
	x := &a.keys
	for !x.word.TryLock() {
		x.takeBack(wire.KeyWord{ID: id, Do: wire.KeyStop}, true)
		time.Sleep(backLook)
	}
	defer x.word.Unlock()
	if c, ok := x.get(id); ok && slices.Contains([]string{wire.KeyAsked, wire.KeyAtWork, wire.KeyWaits}, c.State) && (!c.Live || c.Do == speak.Change) {
		a.stopNow(c)
	}
}

func (a *App) stopNow(c keyChange) error {
	switch {
	case c.State == wire.KeyAsked:
		return a.keys.set(c.ID, func(c *keyChange) { c.finish(laiddown.DidNotStart, "") })
	case c.Live:
		return a.sayToKeeper(c, speak.Order{Do: speak.Stop})
	}
	return a.giveUp(c.ID, speak.Stopped)
}

// giveUp ends a question that waits without a keeper.
func (a *App) giveUp(id string, why speak.Reason) error {
	return a.keys.set(id, func(c *keyChange) { c.giveUp(why) })
}

func (c *keyChange) giveUp(why speak.Reason) {
	if c.State != wire.KeyWaits || c.Live {
		return
	}
	if c.tried() {
		c.noQuestion()
		c.Seen, c.Why = false, ""
		c.to(wire.KeyClears)
		return
	}
	end, _ := laiddown.StoppedAt(max(c.Step, 1))
	c.End, c.Why, c.Seen = end, why, true
	c.route()
}

// endAlone ends the keeper of an earlier start, after the person read what is lost.
func (a *App) endAlone(c keyChange) error {
	for _, r := range a.vaults.keepers.running() {
		if r.isFor(c.ID) {
			if err := a.EndKeeper(r.ID); err != nil && err != errKeeperGone {
				return err
			}
		}
	}
	return a.keys.came(c.ID, func(c *keyChange) { c.broke() })
}

// ---- The keeper ----

// keyRun is what the app holds while a keeper is at work.
type keyRun struct {
	id      string
	program string
	token   []byte
	typed   keyTyped
	words   chan keyOrder
	done    chan struct{}

	word  bool // the sign-in was opened with the password
	close func()

	// Only doTasks and what it calls have these.
	stopped bool // somebody stopped it, so no other keeper starts for this yes
	revokes bool // its keeper was told to ask the service to revoke, so a stop is too late
}

type keyOrder struct {
	speak.Order
	n      int64 // the key change as the person saw it
	went   chan error
	helper bool // it is of the model that chooses
}

// sayToKeeper passes a word to the keeper that waits for it.
func (a *App) sayToKeeper(c keyChange, o speak.Order) error {
	return a.tellKeeper(c, keyOrder{Order: o})
}

func (a *App) tellKeeper(c keyChange, w keyOrder) error {
	a.keys.mu.Lock()
	r := a.keys.run
	a.keys.mu.Unlock()
	if r == nil || r.id != c.ID {
		return errKeyStale
	}
	w.n, w.went = c.N, make(chan error, 1)
	select {
	case r.words <- w:
	case <-r.done:
		return errKeyStale
	}
	select {
	case err := <-w.went:
		return err
	case <-r.done:
		return errKeyStale
	}
}

// beginKeeper gets all that is needed for these tasks, writes down that they begin, and goes
// on beside. Without all of it nothing changes. Only who holds word calls it.
func (a *App) beginKeeper(c keyChange, typed keyTyped, tasks ...string) error {
	x := &a.keys
	x.mu.Lock()
	before := x.run
	x.mu.Unlock()
	if before != nil {
		if y, _ := x.get(before.id); y.Live {
			return errKeeperHas
		}
		select { // it only puts away its things
		case <-before.done:
		case <-typed.yes.gone():
			return errKeyTaken
		case <-time.After(5 * time.Second):
			return errVaultBusy
		}
	}
	v, ok := a.keyVault(c)
	if !ok {
		return errVaultGone
	}
	needs := a.keyNeeds(c)
	if !typed.here && (slices.Contains(needs, wire.NeedsPassword) || slices.Contains(needs, wire.NeedsMade) || slices.Contains(needs, wire.NeedsManager)) {
		return errKeyWindow
	}
	if slices.Contains(needs, wire.NeedsMade) && typed.made == "" {
		return errors.New("give the new key once more: nothing kept it")
	}
	if slices.Contains(needs, wire.NeedsManager) && typed.manager == "" {
		return errors.New("give the key that may make keys once more: nothing kept it")
	}
	// Only to say at once that the password is wrong. What follows can take long, and beside an
	// agent that works directly nothing stays open.
	token, err := a.openVault(v, typed.password)
	clear(token)
	if err != nil {
		return err
	}
	r := &keyRun{id: c.ID, typed: typed, word: typed.password != "", words: make(chan keyOrder), done: make(chan struct{})}
	var undo []func()
	r.close = sync.OnceFunc(func() {
		for _, f := range slices.Backward(undo) {
			f()
		}
	})
	good := false
	defer func() {
		if !good {
			r.close()
		}
	}()
	if !a.vaults.turn.TryLock() {
		return errVaultBusy
	}
	undo = append(undo, a.vaults.turn.Unlock)
	if err := a.vaults.keepers.free(); err != nil {
		return err
	}
	// An update waits until this rests, and as long as one goes on nothing begins.
	if a.update.held() {
		return errKeyUpdate
	}
	short, cancel := context.WithTimeout(x.life, time.Second)
	err = a.update.enter(short, keyStep)
	cancel()
	undo = append(undo, func() { a.update.leave(keyStep) })
	if err != nil {
		return errKeyUpdate
	}
	a.vaults.does("changing")
	undo = append(undo, func() { a.vaults.does("") })
	ctx, cancel := context.WithTimeout(x.life, fetchTime+keeperTime)
	defer cancel()
	if typed.yes != nil {
		defer context.AfterFunc(typed.yes.ctx, cancel)()
	}
	get := a.keeperFile
	if a.vaults.run != nil {
		get = a.vaults.run
	}
	program, letGo, err := get(ctx)
	if err != nil {
		return err
	}
	undo = append(undo, letGo)
	r.program = program
	free, err := a.aside(ctx)
	// word is held all this time, so no other yes comes in between, and change below looks whether
	// it is still the same question. Who takes this yes back ends ctx, see takeBack.
	for end := time.Now().Add(x.times.Kept); err == errAtWork && typed.yes != nil && ctx.Err() == nil && time.Now().Before(end); {
		pause(ctx, gateLook)
		free, err = a.aside(ctx)
	}
	if err != nil {
		return err
	}
	undo = append(undo, free)
	if typed.yes.taken() {
		return errKeyTaken
	}
	// The vault can be another one by now, or gone.
	if v, ok = a.vault(v.ID); !ok {
		return errVaultGone
	}
	if r.token, err = a.openVault(v, typed.password); err != nil {
		return err
	}
	undo = append(undo, func() { clear(r.token) })
	err = x.change(func(all []keyChange) ([]keyChange, error) {
		if typed.yes.taken() { // the last look: from here on a stop goes to the keeper
			return nil, errKeyTaken
		}
		i := x.at(all, c.ID)
		if i < 0 {
			all, i = append(all, c), len(all)
		} else if all[i].N != c.N {
			return nil, errKeyStale
		}
		// These can have changed since the person said this, without a new N.
		c.Tell, c.Told, c.Sent, c.Over = all[i].Tell, all[i].Told, all[i].Sent, all[i].Over
		n, first := all[i].N+1, all[i].State == wire.KeyAsked
		all[i], x.problem = c, ""
		all[i].N, all[i].problem, all[i].VaultID = n, "", v.ID
		if first {
			all[i].At = time.Now().UnixMilli()
			all[i].tell(wire.KeyTell{End: laiddown.AtWork})
		}
		all[i].starts(tasks[0])
		return all, nil
	})
	if err != nil {
		return err
	}
	good = true
	x.mu.Lock()
	x.run = r // only now: nothing would take it away again after a list that could not be written
	x.mu.Unlock()
	x.work.Go(func() {
		defer func() {
			r.close()
			x.mu.Lock()
			x.run = nil
			x.mu.Unlock()
			close(r.done)
		}()
		a.doTasks(r, tasks)
	})
	return nil
}

func (c *keyChange) starts(do string) {
	c.noQuestion()
	c.Do, c.Live, c.Unbegun = do, true, false
	if do == speak.Change { // a new keeper makes a new name, and this one is over
		c.names.Note, c.names.New, c.names.Name = nil, "", ""
		c.Seen, c.End, c.Step, c.Why, c.Rest = false, laiddown.AtWork, 1, "", 0
		c.Reached, c.Rolled, c.Back = 0, false, false
	}
	c.to(wire.KeyAtWork)
}

// forget lets go of what was typed and of the sign-in, once the last keeper has them.
func (r *keyRun) forget() {
	clear(r.token)
	r.typed = keyTyped{}
}

// mayStart looks once more before each keeper: none lives, and the password was given if agents
// may work directly here by now. That none does is what beginKeeper took, until this is over.
func (a *App) mayStart(r *keyRun) bool {
	return a.vaults.keepers.free() == nil && (r.word || !a.Config().worksHere())
}

// doTasks does what a person said yes to at once: for clearing up before a change or before
// revoking, one keeper after the other. After one that did not say its end no other starts
// here. That goes through beginKeeper again, with the password if agents may work directly.
func (a *App) doTasks(r *keyRun, tasks []string) {
	x := &a.keys
	for i := 0; i < len(tasks); i++ {
		do := tasks[i]
		if !a.mayStart(r) {
			x.came(r.id, func(c *keyChange) { c.broke() })
			return
		}
		if i > 0 && x.came(r.id, func(c *keyChange) { c.starts(do) }) != nil {
			return
		}
		c, ok := x.get(r.id)
		if !ok {
			return
		}
		more := i+1 < len(tasks)
		end, how := a.oneKeeper(r, c, do, !more)
		switch how {
		case keeperLeft: // the app goes, and its keeper goes on
			return
		case keeperStays:
			x.came(r.id, func(c *keyChange) {
				c.noQuestion()
				c.to(wire.KeyAlone)
			})
			return
		case keeperParted: // the question stays, without a keeper
			return
		case keeperEnded:
			back := end.Note != nil && end.Note.Back
			if more && !r.stopped && do == speak.Mend && (tasks[i+1] == speak.Change && !end.Left || tasks[i+1] == speak.Revoke && !back) {
				if x.came(r.id, func(c *keyChange) { // and what comes next is what the person asked for
					c.Left = end.Left
					c.noted(end.Note)
				}) != nil {
					return
				}
				continue
			}
			err := x.came(r.id, func(c *keyChange) { c.ended(do, end) })
			if err == nil {
				a.journal.write("a key change came to rest: " + strings.ReplaceAll(end.End.String(), "\n", ", "))
			}
			return
		case keeperBroke:
			x.came(r.id, func(c *keyChange) { c.broke() })
			return
		}
	}
}

// taskFor makes the order for one keeper. Of the names it has only what the keeper gave or a
// person chose, and nothing that a thread wrote.
func (a *App) taskFor(r *keyRun, c keyChange, do string) (speak.Task, bool) {
	v, ok := a.keyVault(c)
	t := speak.Task{Do: do, Card: c.Card, Vault: speak.Vault{Kind: v.Kind, Name: v.Name, Reads: v.Reads, Token: speak.NewSecret(string(r.token))}}
	hand := byHand(c.Card)
	if !hand {
		if t.Manager.Item = c.names.Item; r.typed.manager != "" {
			t.Manager = speak.Source{Typed: speak.NewSecret(r.typed.manager)}
		}
	}
	switch do {
	case speak.Change:
		t.Which = c.names.Which
		if hand {
			t.Which, t.Made = "", speak.NewSecret(r.typed.made)
		}
	case speak.Mend:
		t.Note = c.names.Note
	case speak.Revoke:
		t.Note = c.names.Note
		if !hand {
			old := c.names.Note.Old // revokeKey has seen that the person said yes to exactly this one
			t.Yes = &old
		} else if t.Old.Item = c.names.Item; r.typed.old != "" {
			t.Old = speak.Source{Typed: speak.NewSecret(r.typed.old)}
		}
	}
	return t, ok
}

// How a keeper came to its end.
const (
	keeperEnded  = iota // it said so
	keeperBroke         // it is gone, and did not say so
	keeperParted        // the app let it go, and the question stays open
	keeperLeft          // it is still there, and the app goes
	keeperStays         // it is still there, and says nothing any more
)

// early are the ends before there is a new key. A question from there can stay open without its
// keeper.
var early = []laiddown.End{laiddown.NotChecked + 1, laiddown.NotChecked + 2, laiddown.NotChecked + 3}

// oneKeeper starts a keeper and talks with it until its end. It never ends one that may have
// the only copy of a key. After the last one the app has nothing more of what it was given.
func (a *App) oneKeeper(r *keyRun, c keyChange, do string, last bool) (end speak.Say, how int) {
	x := &a.keys
	task, ok := a.taskFor(r, c, do)
	if !ok {
		return end, keeperBroke
	}
	cmd := exec.Command(r.program)
	onlyFor(cmd, r.program)
	in, err := cmd.StdinPipe()
	if err != nil {
		return end, keeperBroke
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return end, keeperBroke
	}
	p := proc{PID: cmd.Process.Pid, Born: born(cmd.Process.Pid)}
	says, gone := make(chan speak.Say), make(chan struct{})
	over := make(chan struct{})
	defer close(over)
	go func() {
		defer close(gone)
		defer cmd.Wait()
		defer close(says)
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 4<<20)
		for lines.Scan() {
			var s speak.Say
			if json.Unmarshal(lines.Bytes(), &s) != nil {
				continue // what the app does not know is no answer to anything
			}
			select {
			case says <- s:
			case <-over: // nobody listens any more, and it may not stand still for that
				io.Copy(io.Discard, out)
				return
			}
		}
	}()
	defer in.Close()
	// ends waits until it is really gone: before that nothing else may touch the same key.
	ends := func(how int) int {
		in.Close()
		late := time.After(10 * time.Second)
		for {
			select {
			case <-gone:
				return how
			case _, more := <-says:
				if !more {
					says = nil
				}
			case <-late:
				if how == keeperEnded {
					return how // and beginKeeper sees that it is still there
				}
				return keeperStays
			}
		}
	}
	if x.keep(a, c, p) != nil {
		return end, ends(keeperBroke) // it has no task, and ends because its input does
	}
	say := json.NewEncoder(in)
	say.Encode(speak.Order{Do: speak.Start, Task: &task})
	if task = (speak.Task{}); last {
		r.forget()
	}
	var open *speak.Say // what waits for a person
	var since time.Time // of that
	parting, begun := false, false
	tick := time.NewTicker(x.times.Look)
	defer tick.Stop()
	for {
		select {
		case <-x.life.Done():
			return end, keeperLeft
		case s, more := <-says:
			if !more {
				says = nil
				return end, ends(keeperBroke)
			}
			begun = begun || s.Say != speak.Refused
			switch s.Say {
			case speak.Step:
				open = nil
				x.came(r.id, func(c *keyChange) {
					c.Help.passes(s.Step)
					if c.Step = s.Step; !parting {
						c.to(wire.KeyAtWork)
					}
				})
			case speak.About:
				open = nil
				o := speak.Order{Do: speak.Go, To: s.N}
				if s.Note == nil || x.set(r.id, func(c *keyChange) {
					c.Step = s.Step
					c.Help.passes(s.Step)
					c.noted(s.Note)
					if !parting {
						c.to(wire.KeyAtWork)
					}
				}) != nil {
					o = speak.Order{Do: speak.Stop}
				}
				// Where a person revokes, a question follows that a stop can still end.
				r.revokes = r.revokes || o.Do == speak.Go && do == speak.Revoke && s.Step == 8 && !byHand(c.Card)
				say.Encode(o)
			case speak.Keys, speak.Ask:
				if do == speak.Change && !parting && a.helpBegins(r.id, s) {
					open, since = &s, x.now()
					continue
				}
				if !a.asksKey(r.id, s, parting) {
					say.Encode(speak.Order{Do: speak.Stop})
					continue
				}
				open, since = &s, x.now()
			case speak.Refused:
				if !begun { // the task itself. It is not in what it waits for, so it can end
					p.end()
					return end, ends(keeperBroke)
				}
			case speak.End:
				how := ends(keeperEnded)
				if parting && slices.Contains(early, s.End) {
					x.came(r.id, func(c *keyChange) {
						c.Live, c.Left = false, c.Left || s.Left
						if c.names.Note = s.Note; !s.Left {
							c.names.Note = nil
						}
					})
					return s, keeperParted
				}
				return s, how
			}
		case w := <-r.words:
			w.went <- a.passToKeeper(r, w, &open, say)
		case <-tick.C:
			// The keeper with the only copy stays, however long that takes, and nobody works
			// directly here beside it. Any other goes if agents wait long enough for it, and an
			// answer starts a new one.
			if open == nil || open.Holds || x.now().Sub(since) < x.times.Near || !a.Config().worksHere() {
				continue
			}
			switch {
			case open.Say == speak.Ask && open.Step == 6: // the key is in the vault, and the note is enough to go on
				p.end()
				if how = ends(keeperParted); how != keeperParted {
					return end, how
				}
				x.came(r.id, func(c *keyChange) { c.Live = false })
				return end, how
			default:
				a.handOver(r.id, helpSlow) // the question stays, and without a keeper a model cannot answer it
				parting = do == speak.Change
				say.Encode(speak.Order{Do: speak.Stop})
				open = nil
			}
		}
	}
}

// keep writes down which keeper runs, before it gets its task.
func (x *keychanges) keep(a *App, c keyChange, p proc) error {
	return a.vaults.keepers.add(keeperRun{ID: store.NewID(), Proc: p, Vault: c.Vault, Change: c.ID, Hand: byHand(c.Card), At: time.Now().UnixMilli()})
}

// asksKey shows a question of the keeper. It is false if nobody may answer it: over all its
// keepers together a key change has no third one. What holds the only copy always waits.
func (a *App) asksKey(id string, s speak.Say, parting bool) bool {
	good := true
	err := a.keys.came(id, func(c *keyChange) {
		if s.Ask != 0 && laiddown.MayAsk(c.Asks, s.Ask) != nil {
			if s.Ask = 0; !s.Holds {
				good = false
			}
		}
		if parting && !s.Holds {
			good = false
		}
		if !good {
			c.N--
			return
		}
		if c.Step = s.Step; s.Ask != 0 {
			c.Asks = append(slices.Clone(c.Asks), s.Ask)
		}
		c.Ask, c.Why, c.names.Keys, c.names.Hint = s.Ask, s.Why, s.Keys, ""
		if s.Holds {
			c.to(wire.KeyHolds)
			return
		}
		c.to(wire.KeyWaits)
		if s.Ask.ForThread() {
			c.tell(wire.KeyTell{Ask: s.Ask})
		}
	})
	return good && err == nil || s.Holds
}

// passToKeeper gives the word of a person to the keeper.
func (a *App) passToKeeper(r *keyRun, w keyOrder, open **speak.Say, say *json.Encoder) error {
	if w.Do == speak.Stop {
		if r.revokes {
			return errKeyStale
		}
		r.stopped = true
		return say.Encode(w.Order)
	}
	s := *open
	if c, ok := a.keys.get(r.id); s == nil || !ok || c.N != w.n {
		return errKeyStale
	}
	w.To = s.N
	if err := say.Encode(w.Order); err != nil {
		return errKeeperGone
	}
	*open = nil
	return a.keys.came(r.id, func(c *keyChange) {
		if c.noQuestion(); w.Do == speak.Pick {
			c.picked(w.helper)
		}
		c.to(wire.KeyAtWork)
	})
}

// ---- What goes on by itself ----

// watchKeys ends what nobody answered, clears up, and tells the server and the threads.
func (a *App) watchKeys(ctx context.Context) {
	x := &a.keys
	defer x.leave()
	tick := time.NewTicker(x.times.Look)
	defer tick.Stop()
	var sent []byte // vaults change too, so it looks each time
	older := false  // the server does not know of this, and that stays so as long as the line
	for {
		select {
		case <-ctx.Done():
			return
		case <-x.news:
		case <-tick.C:
		}
		a.lookAtKeys()
		if a.LinkState() != Linked {
			x.knows.Store(false)
			x.closed.Store(false)
			sent, older = nil, false // the server forgets it with the line
			continue
		}
		if x.anew.Swap(false) {
			sent, older = nil, false
		}
		if older {
			continue
		}
		if b, _ := json.Marshal(a.keyState()); !bytes.Equal(b, sent) {
			sent = b
			err := a.tellKeys(ctx, b)
			if err != nil {
				var status badStatus
				errors.As(err, &status)
				sent, older = nil, status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusForbidden
			}
			x.knows.Store(err == nil || x.knows.Load() && !older)
		}
		if !older {
			a.tellThreads(ctx)
		}
	}
}

// leave lets the keeper go on alone: it hears that the app is gone, and the next one finds it.
func (x *keychanges) leave() {
	x.saveLate()
	x.mu.Lock() // so that nothing is being written
	x.over()
	x.mu.Unlock()
	x.work.Wait()
}

func (a *App) lookAtKeys() {
	x, now := &a.keys, a.keys.now()
	if x.isShut() {
		x.read(a.vaults.keepers.running())
	}
	x.saveLate()
	for _, c := range x.list() {
		a.lookAtHelp(c)
		over := func(since int64) bool { return now.UnixMilli()-since >= x.times.Answer.Milliseconds() }
		late := over(c.Since)
		switch {
		case c.State == wire.KeyAsked && late:
			x.set(c.ID, func(c *keyChange) {
				if c.State == wire.KeyAsked {
					c.finish(laiddown.DidNotStart, speak.NoAnswer)
				}
			})
		case c.State == wire.KeyWaits && !c.Live && late:
			a.giveUp(c.ID, speak.NoAnswer)
		case (c.State == wire.KeyRevokes || c.State == wire.KeyClears) && over(c.Rest) && c.Session != "" && !c.Over:
			// What is open stays for the person, but the thread gets its one end now.
			x.set(c.ID, func(c *keyChange) {
				c.N--
				c.tell(wire.KeyTell{End: c.endNow()})
			})
		case c.State == wire.KeyAlone:
			if !slices.ContainsFunc(a.vaults.keepers.running(), func(r keeperRun) bool { return r.isFor(c.ID) }) {
				x.came(c.ID, func(c *keyChange) { c.broke() })
			}
		case c.State == wire.KeyClears && !c.Live && now.After(c.next) && len(a.keyNeeds(c)) == 0:
			if !x.word.TryLock() {
				continue
			}
			x.work.Go(func() { // it can have to fetch the keeper first
				defer x.word.Unlock()
				c, ok := x.get(c.ID)
				if !ok || c.State != wire.KeyClears {
					return
				}
				c.tries++
				c.next = now.Add(x.times.Again << min(c.tries-1, 6))
				if err := a.beginKeeper(c, keyTyped{}, speak.Mend); err != nil && x.life.Err() == nil {
					x.later(c)
					x.says(c.ID, err)
				}
			})
		}
	}
}

// later remembers when to clear up again.
func (x *keychanges) later(c keyChange) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if i := x.at(x.all, c.ID); i >= 0 {
		x.all[i].tries, x.all[i].next = c.tries, c.next
	}
}

// tellThreads passes on what is ready for them, in order.
func (a *App) tellThreads(ctx context.Context) {
	x := &a.keys
	x.telling.Lock()
	defer x.telling.Unlock()
	for _, c := range x.list() {
		if x.now().Before(c.quiet) {
			continue
		}
		for _, q := range c.Tell {
			if q.Ask != 0 && !x.sends(c.ID, q) {
				break // it was taken back just now
			}
			b, _ := json.Marshal(q)
			err := a.post(ctx, "/api/app/keychanges/tell", b)
			var status badStatus
			never := errors.As(err, &status) && status == http.StatusGone
			if err != nil && !never && time.Now().UnixMilli()-c.Since < x.times.Tell.Milliseconds() {
				if status != 0 { // it will not be different at the next look
					x.waits(c.ID, x.now().Add(tellAgain*x.times.Look))
				}
				break
			}
			x.came(c.ID, func(c *keyChange) {
				c.N--
				c.Tell = slices.DeleteFunc(slices.Clone(c.Tell), func(y wire.KeyTell) bool { return y == q })
			})
		}
	}
}

// sends writes down that the server gets a question now, and says whether it is still open. From
// then on its number is taken, whatever comes of that.
func (x *keychanges) sends(id string, q wire.KeyTell) (open bool) {
	if c, _ := x.get(id); c.Sent >= q.N {
		return slices.Contains(c.Tell, q)
	}
	err := x.came(id, func(c *keyChange) {
		c.N--
		if open = slices.Contains(c.Tell, q); open {
			c.Sent = q.N
		}
	})
	return open && err == nil
}

func (x *keychanges) waits(id string, until time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if i := x.at(x.all, id); i >= 0 {
		x.all[i].quiet = until
	}
}

// ---- The window ----

// keyRoutes are the requests of the window here. Only these can have a key or a password in
// them, and they go to the keeper and nowhere else.
func (a *App) keyRoutes(mux *http.ServeMux, fail func(http.ResponseWriter, error)) {
	mux.HandleFunc("GET /app/keychanges", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !wire.KeyChangesOpen():
			http.Error(w, errKeysShut.Error(), http.StatusForbidden)
		case !a.hasKeeper():
			http.Error(w, errNoKeeper.Error(), http.StatusForbidden)
		case a.guarded(): // a session sees the screen now
			http.Error(w, a.guardedText("look at it on another device"), http.StatusForbidden)
		default:
			w.Header().Set("Cache-Control", "no-store")
			x := a.keyState()
			if len(x.Helpers) > 0 {
				x.Word = a.helpWord()
			}
			json.NewEncoder(w).Encode(x)
		}
	})
	mux.HandleFunc("POST /app/keychanges", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !wire.KeyChangesOpen():
			http.Error(w, errKeysShut.Error(), http.StatusForbidden)
			return
		case !a.hasKeeper():
			http.Error(w, errNoKeeper.Error(), http.StatusForbidden)
			return
		}
		var q struct {
			wire.KeyWord
			Password string
			Manager  string // the key that may make keys
			Made     string // the new key, where a person makes it
			Old      string // the old one, there
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		defer clear(b)
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err != nil || d.Decode(&q) != nil { // the error could show a part of a key
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		trim := strings.TrimSpace
		if err = a.keyWord(q.KeyWord, keyTyped{here: true, password: q.Password, manager: trim(q.Manager), made: trim(q.Made), old: trim(q.Old)}); err == nil {
			a.keys.spoke.Store(time.Now().UnixMilli())
			a.keys.ring()
		}
		fail(w, err)
	})
	// The server has the same for other devices. The window goes only by the way above, where
	// nothing leaves this computer and a session that uses the desktop is seen.
	mux.HandleFunc("/api/keychanges", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the window asks its own computer: /app/keychanges", http.StatusForbidden)
	})
}
