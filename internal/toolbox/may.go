package toolbox

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/wire"
)

// Session is what the server knows of who wants something, and of the turn that is at work.
type Session struct {
	ID       string
	Computer string // where it runs
	Folder   string // the name of it, as for notes, and empty without a linked folder
	Kind     string // of the account
	Account  string // its name
	Model    string // the full name
	Local    bool   // an own model, which takes fewer actions
	Sandbox  bool   // anything else counts as directly on the computer
	Private  bool
	Lets     bool // the folder lets this account and model work at all
	Knows    int  // the number of the rules that its app knows

	// Another session started it: what that one gave it then, and who leads it, as that one is now. Without a
	// Giver nobody gives it anything.
	Led   bool
	Along []wire.ToolAlong
	Giver *Session

	// From are the other sessions that began this turn or wrote in it, as they are now, and nil for one that
	// is not known.
	From []*Session
}

// Reason is why a session may not do something.
type Reason string

const (
	NotThere    Reason = "not-there"
	NotSignedIn Reason = "signed-out"
	NotSame     Reason = "same"
	NotLooked   Reason = "look"
	NotKnown    Reason = "old" // its app does not know a rule of this tool
	ForPrivate  Reason = "thread"
	NotComputer Reason = "computer"
	NotFolder   Reason = "folder"
	NotWho      Reason = "who"
	NotLet      Reason = "rights"
	NotPlace    Reason = "place"
	NotGiven    Reason = "given"
	NotChanged  Reason = "changed"
	NotOn       Reason = "off"
	NotRound    Reason = "round"   // somebody signed in again since
	NotNow      Reason = "session" // a person switched it off for this session
)

// Ask is one action that a session wants.
type Ask struct {
	Tool    string
	Action  string // by the name that the service has for it
	Sum     string // of the action as the session has it
	Session string
	Input   []byte
	Most    int // characters of the answer, if fewer than usual
	Round   int // of the sign-in, as the session has it. 0 is that nobody knows, which is fine until somebody signs in again
}

// sum is without the sign-in, because the notes of calls go by it too: what may have been done already is the
// same after another one.
func (a Ask) sum() string {
	return sumOf([]byte(strings.Join([]string{a.Tool, a.Action, a.Sum, a.Session, sumOf(a.Input)}, "\x00")))
}

// Permit lets one action go, once, with one input, for one session. Only May makes one: see
// TestOnlyMayPermits.
type Permit struct {
	box    *Box
	ask    string // the sum of what it is for
	choice Choice
	by     []string
	used   atomic.Bool
}

// May is the one check. It says what happens before this action, or every reason why it may not
// go. What a session sees, what a page shows and what a call may do all come from here.
func (b *Box) May(a Ask, s Session) (*Permit, Choice, []Reason) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, why := b.may(a, s)
	if len(why) > 0 {
		return nil, Off, why
	}
	_, by := b.given(b.tool(a.Tool), s, b.rules.Sessions[s.ID][a.Tool])
	return &Permit{box: b, ask: a.sum(), choice: c, by: by}, c, nil
}

func (b *Box) may(a Ask, s Session) (Choice, []Reason) { // with b.mu
	t := b.tool(a.Tool)
	if d := b.desks[a.Tool]; t == nil || b.broken != nil || d == nil || d.over {
		return Off, []Reason{NotThere}
	}
	x, r := b.rules.Sessions[s.ID][t.ID], t.rule(a.Action)
	why, other := b.stops(t, s, x), s.ID == "" || a.Session != s.ID // no choice for a session is for another one
	if most, _ := b.given(t, s, x); (other || most == reading && (r == nil || r.Group != Reads)) && !slices.Contains(why, NotGiven) {
		why = append(why, NotGiven)
	}
	switch {
	case r == nil || r.Fresh || r.Sum != a.Sum:
		why = append(why, NotChanged)
	case r.Use == Off || !r.Use.known():
		why = append(why, NotOn)
	}
	if a.Round != t.Round && (a.Round != 0 || t.Round > 1) { // all that somebody said yes to was for that sign-in
		why = append(why, NotRound)
	}
	if len(why) > 0 {
		return Off, why
	}
	return r.Use, nil
}

// stops is all that holds the whole tool back for a session, but for what its switch lets pass.
func (b *Box) stops(t *Tool, s Session, x *Switch) []Reason { // with b.mu
	why := []Reason{}
	no := func(bad bool, r Reason) {
		if bad {
			why = append(why, r)
		}
	}
	in := t.Open
	if !in && !t.SignedOut {
		_, err := b.unlock(t)
		in = err == nil
	}
	no(!in, NotSignedIn)
	no(t.Again, NotSame)
	no(!t.Looked, NotLooked)
	why = append(why, b.bars(t, s, x)...)
	most, _ := b.given(t, s, x)
	no(most == nothing, NotGiven)
	no(x != nil && x.Off, NotNow)
	return why
}

// bars is the part of that which goes by the session itself, and not by who gave it the tool.
func (b *Box) bars(t *Tool, s Session, x *Switch) []Reason { // with b.mu
	why := []Reason{}
	no := func(bad bool, r Reason) {
		if bad && !x.passes(t, s, r) {
			why = append(why, r)
		}
	}
	no(s.Knows < t.needs(), NotKnown)
	no(s.Private, ForPrivate)
	for _, r := range []Reason{NotComputer, NotFolder, NotWho} {
		no(t.lacks(r, s.whom()), r)
	}
	no(!s.Lets, NotLet)
	no(t.lacks(NotPlace, s.whom()), NotPlace)
	return why
}

// Offer is an action that a session may use, with all that the app needs to look for itself.
type Offer struct {
	Tool   string   `json:"tool"`
	Name   string   `json:"name"` // of the tool
	At     string   `json:"at"`   // a hash of its address
	Round  int      `json:"round"`
	Since  int      `json:"since"`
	Folder []string `json:"folders"`
	Not    []string `json:"not,omitempty"`
	As     string   `json:"as"` // the name for the agent
	Group  Group    `json:"group"`
	Use    Choice   `json:"use"`
	Action Action   `json:"action"`

	// By are the other sessions that have to have it too: who gave it along, all the way up, and who began
	// this turn. The app looks at its own half for each of them, and names them with a call.
	By []string `json:"by,omitempty"`
}

// Offers is what a session gets at the beginning of a message.
type Offers struct {
	Rules  int      `json:"rules"` // the number of the rules that the server knows
	Offers []Offer  `json:"offers"`
	Left   []string `json:"left,omitempty"` // tools that did not fit any more
}

const (
	mostActions = 40
	mostLocal   = 20 // models choose worse with more
)

// For gives what a session may use now, and the names of tools that did not fit any more. A tool
// is there with all its actions or not at all, in the order in which they were added.
func (b *Box) For(s Session) (out []Offer, left []string) {
	out, left = []Offer{}, []string{}
	most := mostActions
	if s.Local {
		most = mostLocal
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.rules.Tools {
		as, mine := t.names(), []Offer{}
		_, by := b.given(t, s, b.rules.Sessions[s.ID][t.ID])
		for _, r := range t.Actions {
			if c, why := b.may(Ask{Tool: t.ID, Action: r.Name, Sum: r.Sum, Session: s.ID, Round: t.Round}, s); len(why) == 0 {
				mine = append(mine, Offer{t.ID, t.Name, t.at(), t.Round, t.Since, slices.Clone(t.Folders), slices.Clone(t.Not), as[r.Name], r.Group, c, r.Action.shown(), by})
			}
		}
		if len(out)+len(mine) > most {
			left = append(left, t.Name)
			continue
		}
		out = append(out, mine...)
	}
	return out, left
}

// Rules is what a person chooses for a tool, all of it.
type Rules struct {
	Seen      int      `json:"seen"`  // the number of the tool as the person saw it
	Knows     int      `json:"knows"` // the number of the rules that the page knows
	Name      string   `json:"name"`
	Computers []string `json:"computers"`
	Direct    []string `json:"direct"`
	Folders   []string `json:"folders"`
	Not       []string `json:"not"`
	Who       []Who    `json:"who"`
	// Actions are the choices by the sum of each action that the page showed. What is not in it
	// stays as it was, so also off if it is new.
	Actions map[string]Choice `json:"actions"`
}

var (
	ErrRules  = errors.New("Workmate does not know such a choice for a tool")
	ErrOldApp = errors.New("Workmate on this computer is too old to change this tool. Update it there")
	ErrDirect = errors.New("a tool is only switched on directly on a computer in the Workmate window of that computer")
)

// valid looks at it without the tool that it is for.
func (r *Rules) valid() error {
	r.Name = strings.Join(strings.Fields(clean(r.Name)), " ")
	if r.Name == "" || utf8.RuneCountInString(r.Name) > 60 {
		return ErrName
	}
	if r.Knows < 2 { // it would take away what it does not show, or call it reading
		return ErrOldApp
	}
	bad := slices.ContainsFunc(slices.Concat(r.Computers, r.Direct), func(c string) bool { return c == "" }) ||
		slices.ContainsFunc(slices.Concat(r.Folders, r.Not), func(f string) bool { return strings.TrimSpace(f) == "" }) ||
		slices.ContainsFunc(r.Folders, func(f string) bool { return slices.Contains(r.Not, f) })
	for _, w := range r.Who {
		bad = bad || w.Kind == "" || w.Name == "" || slices.Contains(w.Models, "")
	}
	for _, c := range r.Actions {
		bad = bad || !c.known()
	}
	if bad {
		return ErrRules
	}
	r.Who = slices.DeleteFunc(slices.Clone(r.Who), func(w Who) bool { return len(w.Models) == 0 })
	return nil
}

// Set takes over what a person chose, after a look at the list of actions as it is now.
func (b *Box) Set(id string, by By, r Rules) (View, error) {
	if err := r.valid(); err != nil {
		return View{}, err
	}
	return b.changedBy(id, by, r.Seen, func(t *Tool) (string, error) {
		for sum := range r.Actions {
			if !slices.ContainsFunc(t.Actions, func(x Rule) bool { return x.Sum == sum }) {
				return "", ErrOld // it is another list than the person saw
			}
		}
		// The first time a person looks at all of them, and before that at the service itself.
		if !t.Looked && (t.SignedOut || slices.ContainsFunc(t.Actions, func(x Rule) bool { _, is := r.Actions[x.Sum]; return !is })) {
			return "", ErrOld
		}
		for _, c := range r.Direct {
			if c != by.ID && !slices.Contains(t.Direct, c) {
				return "", ErrDirect
			}
		}
		direct := slices.DeleteFunc(list(r.Direct), func(c string) bool { return !slices.Contains(r.Computers, c) })
		what := []string{}
		sets := func(name string, other bool) {
			if other {
				what = append(what, name)
			}
		}
		sets("the name", t.Name != r.Name)
		sets("computers", !slices.Equal(t.Computers, r.Computers))
		sets("directly on a computer", !slices.Equal(t.Direct, direct))
		sets("folders", !slices.Equal(t.Folders, r.Folders) || !slices.Equal(t.Not, r.Not))
		sets("accounts and models", !slices.EqualFunc(t.Who, r.Who, func(a, b Who) bool { return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Models, b.Models) }))
		t.Name, t.Looked, t.Computers, t.Direct, t.Folders, t.Not, t.Who = r.Name, true, list(r.Computers), direct, list(r.Folders), list(r.Not), r.Who
		other := false
		for i := range t.Actions {
			x := &t.Actions[i]
			if c, is := r.Actions[x.Sum]; is {
				other = other || x.Use != c || x.Fresh
				x.Use, x.Fresh, x.Was = c, false, nil
			}
		}
		sets("what it may do", other)
		return changedWhat(what), nil
	})
}

// changedWhat says it for the list of changes, and nothing if nothing did.
func changedWhat(what []string) string {
	if len(what) == 0 {
		return ""
	}
	return "changed " + strings.Join(what, ", ")
}

// Unlinked takes a computer away from all tools. What it still wanted to send is dropped by who
// asked for it. The tools stay, for the other computers.
func (b *Box) Unlinked(computer string) error {
	return b.changeAll(func(_ string, x *Switch) *Switch {
		if !x.Off && x.For.Computer == computer {
			return nil
		}
		return x
	}, func(t *Tool) bool {
		if !slices.Contains(t.Computers, computer) && !slices.Contains(t.Direct, computer) {
			return false
		}
		not := func(c string) bool { return c == computer }
		t.Computers, t.Direct = slices.DeleteFunc(t.Computers, not), slices.DeleteFunc(t.Direct, not)
		return true
	})
}

// changeAll changes the tools for which f says yes, with one write, and the choices for
// sessions with each. A page that shows them as they were has to look again.
func (b *Box) changeAll(each func(tool string, x *Switch) *Switch, f func(*Tool) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil {
		return b.broken
	}
	next, any := slices.Clone(b.rules.Tools), false
	for i := range next {
		if t := next[i].clone(); f(t) {
			t.Seq++
			next[i], any = t, true
		}
	}
	all, other := b.switches(func(_, tool string, x *Switch) *Switch { return each(tool, x) })
	if !any && !other {
		return nil
	}
	return b.keepAll(next, all)
}

// FolderChoice is a choice for one folder and what is in it, of one tool.
type FolderChoice struct {
	Tool, Name, Folder string
	On                 bool
}

// Folders gives the choices of all tools for folders.
func (b *Box) Folders() (out []FolderChoice) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.rules.Tools {
		out = append(out, t.choices()...)
	}
	return out
}

func (t *Tool) choices() (out []FolderChoice) {
	for _, f := range t.Folders {
		if !slices.Contains(t.Not, f) {
			out = append(out, FolderChoice{t.ID, t.Name, f, true})
		}
	}
	for _, f := range t.Not {
		out = append(out, FolderChoice{t.ID, t.Name, f, false})
	}
	return out
}

// Lost is a choice that a folder brought to a name where the tool had one for the same place already. That one
// counts, and this is kept for when the name is put back.
type Lost struct {
	Tool string `json:"tool"`
	Rest string `json:"rest"` // behind the name
	On   bool   `json:"on,omitempty"`
	New  bool   `json:"new,omitempty"`  // what the other choice was then
	Kept bool   `json:"kept,omitempty"` // it still stands under the old name too, for another computer
}

// Renaming is a folder of one computer that gets another name.
type Renaming struct {
	From, To string
	Computer string
	Waits    []string // the tools that wait in it from now on, so a yes for one session ends
	Others   bool     // another computer can still have the old name
	Stays    func(FolderChoice) bool
	Back     []Lost // what it lost by the one that this puts back
}

// Loses gives the choices that do not go along, because there is one under the new name.
func (b *Box) Loses(from, to string, others bool) (out []Lost) {
	all := b.Folders()
	for _, c := range all {
		rest, in := inName(from, c.Folder)
		if i := slices.IndexFunc(all, func(x FolderChoice) bool { return x.Tool == c.Tool && x.Folder == to+rest }); in && i >= 0 {
			out = append(out, Lost{c.Tool, rest, c.On, all[i].On, others})
		}
	}
	return out
}

// Renamed gives the choices for a folder, and for those in it, its new name, but for those that stay. A
// choice that is under the new name already stays as it is. Done twice it is the same as once.
func (b *Box) Renamed(r Renaming) error {
	return b.changeAll(func(tool string, x *Switch) *Switch {
		rest, in := inName(r.From, x.For.Folder)
		switch {
		case !in || r.From == r.To:
			return x
		case !x.Off && x.For.Computer == r.Computer && slices.Contains(r.Waits, tool):
			return nil
		}
		y := *x
		y.For.Folder = r.To + rest
		return &y
	}, func(t *Tool) bool {
		was, on, not := t.choices(), []string{}, []string{}
		has := func(f string) bool { return slices.Contains(on, f) || slices.Contains(not, f) }
		put := func(f string, yes bool) {
			if yes {
				on = append(on, f)
			} else {
				not = append(not, f)
			}
		}
		for _, c := range was {
			rest, in := inName(r.From, c.Folder)
			if in && !r.Stays(c) {
				if there := slices.ContainsFunc(was, func(x FolderChoice) bool { return x.Folder == r.To+rest }); !there {
					c.Folder = r.To + rest
				} else if !r.Others {
					continue
				}
			}
			put(c.Folder, c.On)
		}
		for _, l := range r.Back {
			if l.Tool != t.ID || has(r.To+l.Rest) {
				continue
			}
			// What somebody took away since under the name that it had, does not come back by this.
			same := slices.ContainsFunc(was, func(x FolderChoice) bool { return x.Folder == r.From+l.Rest && x.On == l.New })
			put(r.To+l.Rest, l.On && same)
		}
		if slices.Equal(on, t.Folders) && slices.Equal(not, t.Not) {
			return false
		}
		t.Folders, t.Not = on, not
		return true
	})
}

// ---- A call ----

// How a call ended.
const (
	Done    = "done"    // the service answered
	NotSent = "unsent"  // it surely did not get it
	NotDone = "refused" // it surely did not do it
	Unsure  = "unsure"  // nobody knows
)

// Result is how a call ended, in words for the agent. What the service said is marked as such.
type Result struct {
	Text    string `json:"text"`
	Picture []byte `json:"picture,omitempty"` // PNG or JPEG, as it came
	OK      bool   `json:"ok"`
	End     string `json:"end"`
}

const nobodyKnows = "Nobody knows whether it was carried out. Look at how things are there before you try again."

// Call carries out one action, with a permit for exactly that. Just before it is sent, now says
// how the session is at that moment, and the check is done once more.
func (b *Box) Call(ctx context.Context, p *Permit, a Ask, now func() (Session, bool)) Result {
	no := func(why string) Result { return Result{Text: why, End: NotSent} }
	if p == nil || p.box != b || p.ask != a.sum() || !p.used.CompareAndSwap(false, true) {
		return no("Workmate did not send this: there was no permission for exactly this.")
	}
	input, err := fields(a.Input)
	if err != nil {
		return no("Workmate did not send this: " + err.Error() + ".")
	}
	t, err := b.find(a.Tool)
	if err != nil {
		return no("Workmate did not send this: " + err.Error() + ".")
	}
	name := clean(t.Name)
	lost := func(err error) Result { return no(name + " did not get this: " + err.Error() + ". Try again later.") }
	if !b.work() {
		return lost(ErrAway)
	}
	defer b.works.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(b.life, cancel)()
	first, stop := context.WithTimeout(ctx, connectTakes)
	defer stop()
	b.mu.Lock()
	d := b.desks[a.Tool]
	b.mu.Unlock()
	if d == nil {
		return lost(ErrNoTool)
	}
	for _, c := range []chan struct{}{d.calls, b.all} {
		if err := take(first, c); err != nil {
			return no(name + " did not get this: too much goes on at once. Try again later.")
		}
		defer func() { <-c }()
	}
	l, err := b.ready(first, a.Tool)
	if err != nil {
		return lost(err)
	}
	free, ok := b.lease(a.Tool, l, cancel)
	if !ok {
		return lost(ErrNoTool)
	}
	broken := true
	defer func() { free(broken) }()
	s, still := now()
	b.mu.Lock()
	c, why := b.may(a, s)
	var by []string
	if len(why) == 0 {
		_, by = b.given(b.tool(a.Tool), s, b.rules.Sessions[s.ID][a.Tool])
	}
	b.mu.Unlock()
	if !still || len(why) > 0 || c.Stricter(p.choice) || ctx.Err() != nil {
		broken = false
		return no("Workmate did not send this: the user changed what this session may do with " + name + ".")
	}
	if !slices.Equal(by, p.by) { // the computer looked at its half for others than these
		broken = false
		return no("Workmate did not send this: another session leads this one now, or wrote in this turn. Try again.")
	}
	ctx, end := context.WithTimeout(ctx, callTakes)
	defer end()
	res, how, err := l.call(ctx, a.Action, input)
	b.mu.Lock()
	in, _ := b.unlock(t)
	if errors.Is(err, ErrSignIn) {
		d.stale = true
	}
	b.mu.Unlock()
	broken = how == unsent || how == unknown || errors.Is(err, ErrSignIn)
	var its *said
	switch {
	case how == unsent:
		return lost(err)
	case how == refused && errors.Is(err, ErrSignIn):
		return Result{Text: name + " did not do this: it did not take the sign-in. Workmate renews that, so you can try once more.", End: NotDone}
	case how == refused:
		return Result{Text: name + " did not do this: " + err.Error() + ".", End: NotDone}
	case errors.As(err, &its):
		return Result{Text: outside(name, its.text, "", a.Most, in.values()), End: Done}
	case how == over:
		return answer(name, res, a.Most, in.values())
	}
	return Result{Text: "Workmate did not get an answer from " + name + ": " + err.Error() + ". " + nobodyKnows, End: Unsure}
}

// ---- The notes of calls ----

var (
	ErrTwice  = errors.New("this call was there already, so it is not carried out again")
	ErrDoubt  = errors.New("the same was sent before, and nobody knows whether it was carried out")
	ErrVoided = errors.New("this call came too late, so it is not carried out")
)

// Note writes a call down before it is sent, by the ID that the app made. The same ID never goes
// twice, also after a restart. If the same action with the same input was sent before in this
// session and nobody knows how that ended, a person has to say yes to it once more. That doubt
// stays until this call really went: see Ended.
func (b *Box) Note(id string, a Ask, yes bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil {
		return b.broken
	}
	if b.voids[id] {
		return ErrVoided
	}
	if _, ok := b.sent.Calls[id]; ok {
		return ErrTwice
	}
	input := sumOf(a.Input)
	if m, err := fields(a.Input); err == nil { // the same, in whatever order it was written
		input = sumOf(written(m))
	}
	now := b.opt.Now()
	x := sent{a.Tool, a.Sum, input, a.Session, now.UnixMilli(), false}
	next := sentFile{Version, map[string]sent{}}
	for k, y := range b.sent.Calls {
		if now.Sub(time.UnixMilli(y.At)) >= keepSent {
			continue
		}
		if !y.Known && y.same(x) && !yes {
			return ErrDoubt
		}
		next.Calls[k] = y
	}
	next.Calls[id] = x
	if err := b.write(sentName, next); err != nil {
		return err
	}
	b.sent, b.going[id] = next, true
	return nil
}

// same says whether two calls would do the same for the same session.
func (x sent) same(y sent) bool {
	return x.Tool == y.Tool && x.Sum == y.Sum && x.Session == y.Session && x.Input == y.Input
}

// Ended takes over how a call went. One that surely was not carried out leaves no doubt of its own,
// and takes none away. One that went answers the doubt about the same call before it, because a
// person said yes to that. A call that still goes on keeps its own.
func (b *Box) Ended(id, end string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.going, id)
	return b.know(func(k string, x sent) bool {
		if end == NotSent || end == NotDone {
			return k == id
		}
		return k != id && !b.going[k] && x.same(b.sent.Calls[id])
	})
}

// Noted says whether a call was written down. One that was not is refused if it still comes, so
// whoever asks knows for sure that it is not carried out.
func (b *Box) Noted(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.sent.Calls[id]; ok {
		return true
	}
	if len(b.voids) > 10000 {
		clear(b.voids)
	}
	b.voids[id] = true
	return false
}

// Told takes the doubt away from a call: the app has its outcome.
func (b *Box) Told(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.know(func(k string, _ sent) bool { return k == id })
}

// know writes that there is no doubt about these calls any more.
func (b *Box) know(which func(id string, x sent) bool) error { // with b.mu
	next, any := sentFile{Version, map[string]sent{}}, false
	for k, x := range b.sent.Calls {
		if !x.Known && which(k, x) {
			x.Known, any = true, true
		}
		next.Calls[k] = x
	}
	if !any {
		return nil
	}
	if err := b.write(sentName, next); err != nil {
		return err
	}
	b.sent = next
	return nil
}
