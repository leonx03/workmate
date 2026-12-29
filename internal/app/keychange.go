package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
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

	Tell []wire.KeyTell `json:"tell,omitempty"` // what the thread did not hear yet
	Told int            `json:"told,omitempty"` // so many questions
	Over bool           `json:"over,omitempty"` // it heard the end, or will
	Rest int64          `json:"rest,omitempty"` // since then only clearing up and revoking are left

	Locked []byte   `json:"locked,omitempty"` // names, see internal/seal
	names  keyNames // the same, open

	problem string
	next    time.Time // when to clear up again
	tries   int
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
	Near   time.Duration // where agents may work directly, they wait no longer than this for an answer of a person
	Look   time.Duration
	Again  time.Duration // between two tries to clear up; longer each time
	Tell   time.Duration // for a thread that cannot hear it now
}

var usualKeyTimes = keyTimes{Answer: time.Hour, Near: 10 * time.Minute, Look: time.Second, Again: time.Minute, Tell: 24 * time.Hour}

type keychanges struct {
	word  sync.Mutex // held while the word of one person is carried out; taken before mu
	mu    sync.Mutex
	path  string
	all   []keyChange
	run   *keyRun // the one keeper that is at work
	times keyTimes

	news    chan struct{}   // look now
	anew    atomic.Bool     // there is a new line to the server, which has nothing yet
	life    context.Context // over once the app goes: its keeper goes on alone, and nothing is written any more
	over    context.CancelFunc
	work    sync.WaitGroup
	problem string // of a start that did not begin
	telling sync.Mutex
}

const (
	keyChangesFile = "keychanges.json"
	keyStep        = "key change" // for the update, which waits for it
	mostKeyAsks    = 5            // that wait for a yes
	mostKeyLines   = 200          // that are over
)

var (
	errKeysShut  = errors.New("Workmate cannot change a key yet")
	errKeyBusy   = errors.New("Workmate is still busy with the last thing that was said about a key; wait a moment")
	errKeyStale  = errors.New("this key change went on in the meantime; look at it again")
	errKeyWindow = errors.New("this needs something that can only be typed in the Workmate window of that computer")
	errKeyFirst  = errors.New("another key change has to clear up first")
	errKeyUpdate = errors.New("Workmate is being updated; try it again after that")
	errKeyForm   = errors.New("choose the service, the vault, and one key that may make keys")
	errKeyItem   = errors.New("give the link of the item in 1Password")
	errKeyOther  = errors.New("this is not the key that was shown")
	errKeyLong   = errors.New("this is too long")
)

// handLoses is keeperLoses for a key that a person made.
const handLoses = "This program has the new key that you gave. If you end it, that key does not get in the vault, and Workmate cannot revoke it: do that at the service. The old key still works."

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
	x.path, x.times, x.news = path, usualKeyTimes, make(chan struct{}, 1)
	x.life, x.over = context.WithCancel(context.Background())
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &x.all) != nil {
		return
	}
	for i := range x.all {
		c := &x.all[i]
		open, err := seal.OpenWithoutPassword(c.Locked)
		if (err != nil || json.Unmarshal(open, &c.names) != nil) && c.State != wire.KeyOver {
			// Without its note nothing can be cleared up.
			c.End, c.Seen, c.Left = laiddown.NotReady, true, c.Do != ""
			c.finish(c.End, c.Why)
			continue
		}
		if !c.Live {
			continue // of one that is over too
		}
		if slices.ContainsFunc(runs, func(r keeperRun) bool { return r.Change == c.ID }) {
			c.to(wire.KeyAlone)
		} else {
			c.broke()
		}
	}
}

func (x *keychanges) saveLocked(all []keyChange) error {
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
	return store.WriteFile(x.path, b)
}

var errKeyLeaving = errors.New("Workmate stops")

// change alters the list, or leaves it as it was if that cannot be written down.
func (x *keychanges) change(do func(all []keyChange) ([]keyChange, error)) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.life == nil || x.life.Err() != nil { // the next app may have the file
		return errKeyLeaving
	}
	all, err := do(slices.Clone(x.all))
	over := func(c keyChange) bool { return c.State == wire.KeyOver && len(c.Tell) == 0 }
	lines := 0
	for _, c := range all {
		if over(c) {
			lines++
		}
	}
	for ; lines > mostKeyLines; lines-- {
		i := slices.IndexFunc(all, over)
		all = slices.Delete(all, i, i+1)
	}
	if err == nil {
		err = x.saveLocked(all)
	}
	if err != nil {
		return err
	}
	x.all = all
	x.ring()
	return nil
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

func (*keychanges) at(all []keyChange, id string) int {
	return slices.IndexFunc(all, func(c keyChange) bool { return c.ID == id })
}

// set alters one. Its number goes up, so that no word about how it was before counts.
func (x *keychanges) set(id string, do func(c *keyChange)) error {
	return x.change(func(all []keyChange) ([]keyChange, error) {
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
	c.Tell = slices.DeleteFunc(slices.Clone(c.Tell), func(q wire.KeyTell) bool {
		if q.Ask != 0 {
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
	c.Live = false
	switch note := c.names.Note; {
	case note == nil: // it never came to a step that changes something
		end, _ := laiddown.StoppedAt(1)
		c.finish(end, speak.Stopped)
	case c.Do == speak.Revoke && note.Step < 8: // it did not get to asking for that
		c.noQuestion()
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

// tried says that the new key is in the vault already, and only did not work yet. Then a
// keeper that goes on needs no more than its note.
func (c keyChange) tried() bool { return c.names.Note != nil && c.names.Note.Step >= 4 }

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
		Card: c.Card, Vault: c.Vault, Step: c.Step, Ask: c.Ask, Why: c.Why, Keys: c.names.Keys, New: c.names.New, Needs: a.keyNeeds(c), Problem: c.problem, Left: c.Left}
	if c.State == wire.KeyAsked || c.State == wire.KeyWaits {
		x.Until = c.Since + a.keys.times.Answer.Milliseconds()
	}
	if c.Seen || c.State == wire.KeyOver {
		x.End, x.Says = c.End, c.End.String()
	}
	if c.State == wire.KeyHolds || c.State == wire.KeyAlone {
		if x.Loses = keeperLoses; byHand(c.Card) {
			x.Loses = handLoses
		}
	}
	if c.Left || c.State == wire.KeyClears {
		x.Name = c.names.Name
	}
	if note := c.names.Note; c.State == wire.KeyRevokes && note != nil && note.Old.Number != "" {
		old := note.Old
		x.Old = &old
	}
	return x
}

// KeyState is all that there is, for the window here and for the server.
func (a *App) keyState() wire.KeyState {
	x := wire.KeyState{Changes: []wire.KeyChange{}, Vaults: []wire.KeyVault{}, Services: services()}
	for _, c := range a.keys.list() {
		x.Changes = append(x.Changes, a.showKey(c))
	}
	cfg := a.Config()
	for _, v := range cfg.Vaults {
		x.Vaults = append(x.Vaults, wire.KeyVault{ID: v.ID, Name: v.Name, Reads: v.Reads, Word: v.Word || cfg.worksHere()})
	}
	a.keys.mu.Lock()
	x.Problem = a.keys.problem
	a.keys.mu.Unlock()
	return x
}

func (a *App) hasKeys() bool { return wire.KeyChangesOpen() && a.hasKeeper() }

// ---- The thread that asks ----

var keyTool = agent.Tool{Name: "change_key", Description: "Asks for a new key at a service in the place of one that is in use, such as an API key. Workmate makes it, puts it in the password manager of the user and tries it, and the user says whether the old one is revoked. You never get a key, and you cannot choose the service, the vault or what is revoked: the user does. do ask: with text you say which key it is about, at which service, and why. do hint: with text you help the user with a question that you got about it. do stop: you do not need it any more. You get a message when it began, when there is a question that you can help with, and when it ended, so end your turn instead of waiting.",
	Input: input([]string{"do"}, map[string]any{
		"do":   map[string]any{"type": "string", "enum": []string{"ask", "hint", "stop"}},
		"text": text("For ask and hint, at most 1,000 characters. The user reads it. Never put a key or a password in it."),
	})}

// keyTools is for who leads others, once the door is open.
func (a *App) keyTools(role string) []agent.Tool {
	if role == "" || !a.hasKeys() {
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
			wait := 0
			for _, c := range all {
				if mine(c) {
					return nil, errors.New(keyOpenText)
				}
				if c.State == wire.KeyAsked {
					wait++
				}
			}
			if wait >= mostKeyAsks {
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
func (a *App) keyWord(q wire.KeyWord, typed keyTyped) error {
	x := &a.keys
	if !wire.KeyChangesOpen() {
		return errKeysShut
	}
	if !a.hasKeeper() {
		return errNoKeeper
	}
	if !x.word.TryLock() {
		return errKeyBusy
	}
	defer x.word.Unlock()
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
		return a.goOnKey(c, q.Number, typed)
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
		return x.set(c.ID, func(c *keyChange) {
			c.Kept = true
			c.route()
		})
	case q.Do == wire.KeyRevoke && in(wire.KeyRevokes):
		return a.revokeKey(c, q, typed)
	}
	return errKeyStale
}

// choosing says that the question is which key.
func choosing(c keyChange) bool { return len(c.names.Keys) > 0 }

func mayAgain(c keyChange) bool { return !choosing(c) || c.Ask == laiddown.NoKeyFits }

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
	next.names.Item, next.names.Which = item, strings.TrimSpace(q.Which)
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

// stopKey is for the thread that asked. It stops no clearing up and no revoking.
func (a *App) stopKey(id string) {
	a.keys.word.Lock()
	defer a.keys.word.Unlock()
	if c, ok := a.keys.get(id); ok && slices.Contains([]string{wire.KeyAsked, wire.KeyAtWork, wire.KeyWaits}, c.State) && (!c.Live || c.Do == speak.Change) {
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
	return a.keys.set(id, func(c *keyChange) {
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
	})
}

// endAlone ends the keeper of an earlier start, after the person read what is lost.
func (a *App) endAlone(c keyChange) error {
	for _, r := range a.vaults.keepers.running() {
		if r.Change == c.ID {
			if err := a.EndKeeper(r.ID); err != nil && err != errKeeperGone {
				return err
			}
		}
	}
	return a.keys.set(c.ID, func(c *keyChange) { c.broke() })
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

	free  func() // lets agents work directly here again; nothing if they may
	close func()
}

type keyOrder struct {
	speak.Order
	n    int64 // the key change as the person saw it
	went chan error
}

// sayToKeeper passes a word to the keeper that waits for it.
func (a *App) sayToKeeper(c keyChange, o speak.Order) error {
	a.keys.mu.Lock()
	r := a.keys.run
	a.keys.mu.Unlock()
	if r == nil || r.id != c.ID {
		return errKeyStale
	}
	w := keyOrder{o, c.N, make(chan error, 1)}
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
	token, err := a.openVault(v, typed.password)
	if err != nil {
		return err
	}
	r := &keyRun{id: c.ID, token: token, typed: typed, words: make(chan keyOrder), done: make(chan struct{})}
	var undo []func()
	r.close = sync.OnceFunc(func() {
		for _, f := range slices.Backward(undo) {
			f()
		}
	})
	undo = append(undo, func() { clear(token) })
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
	if r.free, err = a.aside(ctx); err != nil {
		return err
	}
	undo = append(undo, r.letWork)
	err = x.change(func(all []keyChange) ([]keyChange, error) {
		i := x.at(all, c.ID)
		if i < 0 {
			all, i = append(all, c), len(all)
		} else if all[i].N != c.N {
			return nil, errKeyStale
		}
		n, first := all[i].N+1, all[i].State == wire.KeyAsked
		all[i], x.problem = c, ""
		all[i].N, all[i].problem, all[i].VaultID = n, "", v.ID
		if first {
			all[i].At = time.Now().UnixMilli()
			all[i].tell(wire.KeyTell{End: laiddown.AtWork})
		}
		all[i].starts(tasks[0])
		x.run = r
		return all, nil
	})
	if err != nil {
		return err
	}
	good = true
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
	c.Do, c.Live = do, true
	if do == speak.Change { // a new keeper makes a new name, and this one is over
		c.names.Note, c.names.New, c.names.Name = nil, "", ""
		c.Seen, c.End, c.Step, c.Why, c.Rest = false, laiddown.AtWork, 1, "", 0
	}
	c.to(wire.KeyAtWork)
}

func (r *keyRun) letWork() {
	if r.free != nil {
		r.free()
		r.free = nil
	}
}

// doTasks lets one keeper after the other do its task, for as long as the one before allows.
func (a *App) doTasks(r *keyRun, tasks []string) {
	x := &a.keys
	for i := 0; i < len(tasks); i++ {
		do := tasks[i]
		if a.vaults.keepers.free() != nil { // the last one did not go
			x.set(r.id, func(c *keyChange) { c.broke() })
			return
		}
		if i > 0 && x.set(r.id, func(c *keyChange) { c.starts(do) }) != nil {
			return
		}
		c, ok := x.get(r.id)
		if !ok {
			return
		}
		end, how := a.oneKeeper(r, c, do)
		more := i+1 < len(tasks)
		switch how {
		case keeperLeft: // the app goes, and its keeper goes on
			return
		case keeperStays:
			x.set(r.id, func(c *keyChange) {
				c.noQuestion()
				c.to(wire.KeyAlone)
			})
			return
		case keeperParted: // the question stays, without a keeper
			return
		case keeperEnded:
			back := end.Note != nil && end.Note.Back
			if more && do == speak.Mend && (tasks[i+1] == speak.Change && !end.Left || tasks[i+1] == speak.Revoke && !back) {
				if x.set(r.id, func(c *keyChange) { // and what comes next is what the person asked for
					c.Left = end.Left
					c.noted(end.Note)
				}) != nil {
					return
				}
				continue
			}
			err := x.set(r.id, func(c *keyChange) { c.ended(do, end) })
			if err == nil {
				a.journal.write("a key change came to rest: " + strings.ReplaceAll(end.End.String(), "\n", ", "))
			}
			return
		case keeperBroke:
			if x.set(r.id, func(c *keyChange) { c.broke() }) != nil {
				return
			}
			// All that is needed to clear up is still here, so that comes at once.
			if c, _ := x.get(r.id); do == speak.Mend || c.State != wire.KeyClears {
				return
			}
			tasks, i = []string{speak.Mend}, -1
			if x.set(r.id, func(c *keyChange) { c.starts(speak.Mend) }) != nil {
				return
			}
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
// the only copy of a key.
func (a *App) oneKeeper(r *keyRun, c keyChange, do string) (end speak.Say, how int) {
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
				x.set(r.id, func(c *keyChange) {
					if c.Step = s.Step; !parting {
						c.to(wire.KeyAtWork)
					}
				})
			case speak.About:
				open = nil
				o := speak.Order{Do: speak.Go, To: s.N}
				if s.Note == nil || x.set(r.id, func(c *keyChange) {
					c.Step = s.Step
					c.noted(s.Note)
					if !parting {
						c.to(wire.KeyAtWork)
					}
				}) != nil {
					o = speak.Order{Do: speak.Stop}
				}
				say.Encode(o)
			case speak.Keys, speak.Ask:
				if !a.asksKey(r.id, s, parting) {
					say.Encode(speak.Order{Do: speak.Stop})
					continue
				}
				open, since = &s, time.Now()
			case speak.Refused:
				if !begun { // the task itself. It is not in what it waits for, so it can end
					p.end()
					return end, ends(keeperBroke)
				}
			case speak.End:
				how := ends(keeperEnded)
				if parting && slices.Contains(early, s.End) {
					x.set(r.id, func(c *keyChange) {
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
			if open == nil || time.Since(since) < x.times.Near {
				continue
			}
			// Who works directly here waited long enough. The keeper with the only copy stays; any
			// other goes if agents may do that, and an answer starts a new one.
			switch {
			case open.Holds || !a.Config().worksHere():
				r.letWork()
			case open.Say == speak.Ask && open.Step == 6: // the key is in the vault, and the note is enough to go on
				p.end()
				if how = ends(keeperParted); how != keeperParted {
					return end, how
				}
				x.set(r.id, func(c *keyChange) { c.Live = false })
				return end, how
			default:
				parting = do == speak.Change
				say.Encode(speak.Order{Do: speak.Stop})
				open = nil
			}
		}
	}
}

// keep writes down which keeper runs, before it gets its task.
func (x *keychanges) keep(a *App, c keyChange, p proc) error {
	return a.vaults.keepers.add(keeperRun{ID: store.NewID(), Proc: p, Vault: c.Vault, Change: c.ID, At: time.Now().UnixMilli()})
}

// asksKey shows a question of the keeper. It is false if nobody may answer it: over all its
// keepers together a key change has no third one. What holds the only copy always waits.
func (a *App) asksKey(id string, s speak.Say, parting bool) bool {
	good := true
	err := a.keys.set(id, func(c *keyChange) {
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
		return say.Encode(w.Order)
	}
	s := *open
	if c, ok := a.keys.get(r.id); s == nil || !ok || c.N != w.n {
		return errKeyStale
	}
	if r.free == nil { // agents could work directly here since
		ctx, cancel := context.WithTimeout(a.keys.life, keeperTime)
		defer cancel()
		free, err := a.aside(ctx)
		if err != nil {
			return err
		}
		r.free = free
	}
	w.To = s.N
	if err := say.Encode(w.Order); err != nil {
		return errKeeperGone
	}
	*open = nil
	return a.keys.set(r.id, func(c *keyChange) {
		c.noQuestion()
		c.to(wire.KeyAtWork)
	})
}

// ---- What goes on by itself ----

// watchKeys ends what nobody answered, clears up, and tells the server and the threads.
func (a *App) watchKeys(ctx context.Context) {
	x := &a.keys
	defer x.leave()
	a.besideAlone(ctx)
	tick := time.NewTicker(x.times.Look)
	defer tick.Stop()
	var sent []byte // vaults change too, so it looks each time
	for {
		select {
		case <-ctx.Done():
			return
		case <-x.news:
		case <-tick.C:
		}
		a.lookAtKeys()
		if a.LinkState() != Linked {
			sent = nil // the server forgets it with the line
			continue
		}
		if x.anew.Swap(false) {
			sent = nil
		}
		if b, _ := json.Marshal(a.keyState()); !bytes.Equal(b, sent) {
			if sent = b; a.post(ctx, "/api/app/keychanges", b) != nil {
				sent = nil
			}
		}
		a.tellThreads(ctx)
	}
}

// leave lets the keeper go on alone: it hears that the app is gone, and the next one finds it.
func (x *keychanges) leave() {
	x.mu.Lock() // so that nothing is being written
	x.over()
	x.mu.Unlock()
	x.work.Wait()
}

// besideAlone keeps agents from working directly here while a keeper of before is still busy,
// for as long as they would wait for a question.
func (a *App) besideAlone(ctx context.Context) {
	alone := func() bool {
		return slices.ContainsFunc(a.keys.list(), func(c keyChange) bool { return c.State == wire.KeyAlone })
	}
	if !alone() || !a.Config().worksHere() || !a.vaults.turn.TryLock() {
		return
	}
	free, err := a.aside(ctx)
	if err != nil { // one was faster
		a.vaults.turn.Unlock()
		return
	}
	a.keys.work.Go(func() {
		defer a.vaults.turn.Unlock()
		defer free()
		late := time.After(a.keys.times.Near)
		for alone() {
			select {
			case <-late:
				return
			case <-a.keys.life.Done():
				return
			case <-time.After(a.keys.times.Look):
			}
		}
	})
}

func (a *App) lookAtKeys() {
	x, now := &a.keys, time.Now()
	for _, c := range x.list() {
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
			if !slices.ContainsFunc(a.vaults.keepers.running(), func(r keeperRun) bool { return r.Change == c.ID }) {
				x.set(c.ID, func(c *keyChange) { c.broke() })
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
		for _, q := range c.Tell {
			b, _ := json.Marshal(q)
			err := a.post(ctx, "/api/app/keychanges/tell", b)
			var status badStatus
			never := errors.As(err, &status) && status == http.StatusGone
			if err != nil && !never && time.Now().UnixMilli()-c.Since < x.times.Tell.Milliseconds() {
				break
			}
			x.set(c.ID, func(c *keyChange) {
				c.N--
				c.Tell = slices.DeleteFunc(slices.Clone(c.Tell), func(y wire.KeyTell) bool { return y == q })
			})
		}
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
		case a.guarded(): // a session sees the screen now
			http.Error(w, a.guardedText("look at it on another device"), http.StatusForbidden)
		default:
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(a.keyState())
		}
	})
	mux.HandleFunc("POST /app/keychanges", func(w http.ResponseWriter, r *http.Request) {
		if !wire.KeyChangesOpen() {
			http.Error(w, errKeysShut.Error(), http.StatusForbidden)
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
		fail(w, a.keyWord(q.KeyWord, keyTyped{here: true, password: q.Password, manager: trim(q.Manager), made: trim(q.Made), old: trim(q.Old)}))
	})
	// The server has the same for other devices. The window goes only by the way above, where
	// nothing leaves this computer and a session that uses the desktop is seen.
	mux.HandleFunc("/api/keychanges", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the window asks its own computer: /app/keychanges", http.StatusForbidden)
	})
}
