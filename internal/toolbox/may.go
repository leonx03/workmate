package toolbox

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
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
	Led      bool // another session started it, or began this turn
	Lets     bool // the folder lets this account and model work at all
}

// Reason is why a session may not do something.
type Reason string

const (
	NotThere    Reason = "not-there"
	NotSignedIn Reason = "signed-out"
	NotSame     Reason = "same"
	NotLooked   Reason = "look"
	ForPrivate  Reason = "private"
	NotComputer Reason = "computer"
	NotFolder   Reason = "folder"
	NotWho      Reason = "who"
	NotLet      Reason = "rights"
	NotPlace    Reason = "place"
	NotGiven    Reason = "given"
	NotChanged  Reason = "changed"
	NotOn       Reason = "off"
)

// Ask is one action that a session wants.
type Ask struct {
	Tool    string
	Action  string // by the name that the service has for it
	Sum     string // of the action as the session has it
	Session string
	Input   []byte
	Most    int // characters of the answer, if fewer than usual
}

func (a Ask) sum() string {
	return sumOf([]byte(strings.Join([]string{a.Tool, a.Action, a.Sum, a.Session, sumOf(a.Input)}, "\x00")))
}

// Permit lets one action go, once, with one input, for one session. Only May makes one: see
// TestOnlyMayPermits.
type Permit struct {
	box    *Box
	ask    string // the sum of what it is for
	choice Choice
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
	return &Permit{box: b, ask: a.sum(), choice: c}, c, nil
}

func (b *Box) may(a Ask, s Session) (Choice, []Reason) { // with b.mu
	t := b.tool(a.Tool)
	if d := b.desks[a.Tool]; t == nil || b.broken != nil || d == nil || d.over {
		return Off, []Reason{NotThere}
	}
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
	no(s.Private, ForPrivate)
	no(s.Computer == "" || !slices.Contains(t.Computers, s.Computer), NotComputer)
	no(!within(s.Folder, t.Folders), NotFolder)
	no(!t.has(s), NotWho)
	no(!s.Lets, NotLet)
	no(!s.Sandbox, NotPlace)
	no(s.Led || s.ID == "" || a.Session != s.ID, NotGiven)
	r := t.rule(a.Action)
	switch {
	case r == nil || r.Fresh || r.Sum != a.Sum:
		no(true, NotChanged)
	default:
		no(r.Use != Once, NotOn)
	}
	if len(why) > 0 {
		return Off, why
	}
	return r.Use, nil
}

// within says whether a folder is one of these, or in one of them.
func within(name string, folders []string) bool {
	return name != "" && slices.ContainsFunc(folders, func(f string) bool { return f != "" && (name == f || strings.HasPrefix(name, f+"/")) })
}

func (t *Tool) has(s Session) bool {
	return s.Kind != "" && s.Account != "" && s.Model != "" && slices.ContainsFunc(t.Who, func(w Who) bool {
		return w.Kind == s.Kind && w.Name == s.Account && slices.Contains(w.Models, s.Model)
	})
}

// Offer is an action that a session may use, with all that the app needs to look for itself.
type Offer struct {
	Tool   string   `json:"tool"`
	Name   string   `json:"name"` // of the tool
	At     string   `json:"at"`   // a hash of its address
	Round  int      `json:"round"`
	Folder []string `json:"folders"`
	As     string   `json:"as"` // the name for the agent
	Use    Choice   `json:"use"`
	Action Action   `json:"action"`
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
		for _, r := range t.Actions {
			if c, why := b.may(Ask{Tool: t.ID, Action: r.Name, Sum: r.Sum, Session: s.ID}, s); len(why) == 0 {
				mine = append(mine, Offer{t.ID, t.Name, t.at(), t.Round, slices.Clone(t.Folders), as[r.Name], c, r.Action.shown()})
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

// Rules is what a person chooses for a tool.
type Rules struct {
	Seen    int      `json:"seen"` // the number of the tool as the person saw it
	Name    string   `json:"name"`
	Folders []string `json:"folders"`
	Who     []Who    `json:"who"`
	// Reads are the sums of the actions that the person marked as reading. All else is off.
	Reads []string `json:"reads"`
}

var ErrRules = errors.New("choose one folder, at least one model, and at least one action that only reads")

// Set takes over what a person chose, after a look at the list of actions as it is now.
func (b *Box) Set(id string, by By, r Rules) (View, error) {
	name := strings.Join(strings.Fields(clean(r.Name)), " ")
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return View{}, ErrName
	}
	// One folder for now. More of them, and actions that change something, need more rules.
	bad := len(r.Folders) != 1 || strings.TrimSpace(r.Folders[0]) == "" || len(r.Who) == 0 || len(r.Reads) == 0
	for _, w := range r.Who {
		bad = bad || w.Kind == "" || w.Name == "" || len(w.Models) == 0 || slices.Contains(w.Models, "")
	}
	if bad {
		return View{}, ErrRules
	}
	err := b.change(id, r.Seen, func(t *Tool) error {
		if t.SignedOut || t.Again {
			return ErrOld
		}
		for _, sum := range r.Reads {
			if !slices.ContainsFunc(t.Actions, func(x Rule) bool { return x.Sum == sum }) {
				return ErrOld // it is another list than the person saw
			}
		}
		t.Name, t.Folders, t.Who, t.Looked = name, slices.Clone(r.Folders), slices.Clone(r.Who), true
		for i := range t.Actions {
			x := &t.Actions[i]
			if x.Use, x.Fresh = Off, false; slices.Contains(r.Reads, x.Sum) {
				x.Use = Once
			}
		}
		return nil
	})
	if err != nil {
		return View{}, err
	}
	v, err := b.View(id)
	if err == nil {
		b.tell(by, &Tool{ID: id, Name: v.Name}, "changed")
	}
	return v, err
}

// Unlinked takes a computer away from all tools. What it still wanted to send is dropped by who
// asked for it. The tools stay, for the other computers.
func (b *Box) Unlinked(computer string) error {
	b.mu.Lock()
	ids := []string{}
	for _, t := range b.rules.Tools {
		if slices.Contains(t.Computers, computer) {
			ids = append(ids, t.ID)
		}
	}
	b.mu.Unlock()
	var err error
	for _, id := range ids {
		err = errors.Join(err, b.change(id, -1, func(t *Tool) error {
			t.Computers = slices.DeleteFunc(t.Computers, func(c string) bool { return c == computer })
			return nil
		}))
	}
	return err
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
	b.mu.Unlock()
	if !still || len(why) > 0 || c.Stricter(p.choice) || ctx.Err() != nil {
		broken = false
		return no("Workmate did not send this: the user changed what this session may do with " + name + ".")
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
// session and nobody knows how that ended, a person has to say yes to it once more.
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
	next, now := sentFile{Version, map[string]sent{}}, b.opt.Now()
	for k, x := range b.sent.Calls {
		if now.Sub(time.UnixMilli(x.At)) >= keepSent {
			continue
		}
		if !x.Known && x.Tool == a.Tool && x.Sum == a.Sum && x.Session == a.Session && x.Input == input {
			if !yes {
				return ErrDoubt
			}
			x.Known = true // that doubt is answered, and this call has its own
		}
		next.Calls[k] = x
	}
	next.Calls[id] = sent{a.Tool, a.Sum, input, a.Session, now.UnixMilli(), false}
	if err := b.write(sentName, next); err != nil {
		return err
	}
	b.sent = next
	return nil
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
	x, ok := b.sent.Calls[id]
	if !ok || x.Known {
		return nil
	}
	next := sentFile{Version, map[string]sent{}}
	for k, v := range b.sent.Calls {
		next.Calls[k] = v
	}
	x.Known = true
	next.Calls[id] = x
	if err := b.write(sentName, next); err != nil {
		return err
	}
	b.sent = next
	return nil
}
