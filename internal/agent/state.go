package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// The state of a session can be packed, so that another app goes on with it while its
// agent runs on. It holds what was said and done, and how far everything is. It never
// holds a key or a right: who unpacks it decides those from its own settings.
//
// Each field of what a run keeps is in here, is made again, or is empty when the session
// is quiet. TestEveryFieldHasAPlace knows which, and fails on a field that it does not know.

// parcel is the packed state of a session. It belongs to one place in what the agent
// said and got: who goes on with it reads on from there. What this app read further than
// that was not handled, so it has to be read again.
type parcel struct {
	read int64 // bytes of what the agent said, up to where that was handled
	sent int64 // bytes that the agent got, all of them taken
	data []byte
}

const (
	mostState = 16 << 20 // of a parcel
	stateMark = "workmate-session"
)

// format has the number of the parcels that an app makes. It reads those and the ones
// of the number before it, once before turns such a one into its own.
type format struct {
	own    int
	before func(map[string]json.RawMessage) error
}

var states = format{own: 1}

type state struct {
	Read, Sent int64

	Session, Folder string
	Account, Kind   string // only its ID
	Notes           string
	Tools           []string          // their names
	Sums            map[string]string // of those that can change, by name
	Model           string
	Only            bool // an older app did not know this: then its next message gets a new agent where that counts
	Size            int
	Temp            string `json:",omitempty"` // without it the agent has the ordinary folder for temporary files, as each one of an older app
	Asks            map[string]askState
	Stale           bool
	Leaves          string `json:",omitempty"`
	Turns           int
	Begun           bool
	Queue           []turnState // only summaries that Workmate wants itself: messages come from the server again
	Now             turnState
	Context         wire.Context
	Told, Low       int
	Over, Anew      bool
	Began           time.Time
	Halts           int
	Under           []lineState
	Beside          int64 // of the host

	Joined []waitingState `json:",omitempty"` // only what the agent has: the server sends the others again

	Pause  pauseState
	Gauge  gaugeState
	Claude *claudeState // only the one of its kind is there
	Codex  *codexState
}

type turnState struct {
	ID, Text, Model, Effort string
	Room                    wire.Room
	Compact, Own            bool
	Since, Said             time.Time
	With                    []string `json:",omitempty"`
}

type waitingState struct {
	Turn       turnState
	Images     []string `json:",omitempty"`
	Name, Call string
	Now, Stop  bool
}

type askState struct {
	Rest, Here bool
	Tool       bool   // one of Workmate waits for it, and only begins after the answer
	Raw        []byte // as it came, so not as JSON in JSON
	Kinds      []string
	Act        *Action
	Hash, Name string
	No         string // what its tool says after a no
	Got        *Said
	Ev         wire.Event
	Step, Text string
	At         time.Time
	Helper     bool `json:",omitempty"`
}

type lineState struct {
	ID   string
	Line []byte
	Ask  string // of a tool: its question, that is open
}

type outputState struct {
	Sign  time.Time
	Tail  string
	Known bool
	Size  int
	Asked string
	At    time.Time
	Mute  bool
}

type stepState struct {
	Tool, Text            string
	Since                 time.Time
	State                 int
	Parent, Helper, Outer string
	Left                  *leftState
	Output                outputState
	Ran                   time.Time `json:",omitzero"`
	Moved                 bool      `json:",omitempty"`
}

type taskState struct {
	Use, Kind, Text, Parent string
	Behind                  bool
	Since                   time.Time
	Output                  outputState
	Recent                  []string
}

type leftState struct {
	ID, Text string
	Since    time.Time
	Before   map[int]bool
	Looked   time.Time
	Let      bool
}

type pauseState struct {
	Steps                   map[string]stepState
	Tasks                   map[string]taskState
	Later                   []lineState
	Left                    *leftState
	Finished, Notes, Missed []string
}

type toolState struct {
	At    time.Time
	Asked int64
	Name  string
}

type gaugeState struct {
	Turn         wire.Turn
	On, Awake    bool
	Asks         int
	Since, Began time.Time
	Tools        map[string]toolState
	Line         time.Time
	Wrote        bool
	Quiet        time.Duration
}

type claudeState struct {
	Model, Effort, Conversation, Brief string
	Used                               *tally
	Each                               map[string]tally
	Greeted, Manual, Unsized           bool
	Asked                              time.Time
	At                                 map[string]string
	Shown, Shells                      map[string]bool
	Behind                             bool
	Sent                               string
	Tells, Began, First                bool
	Older, Now, Over                   bool   `json:",omitempty"`
	Problem                            string `json:",omitempty"`
}

// codexState has nothing of the job. Its key and its files were only for the start, and
// what counts after that is in the state itself.
type codexState struct {
	N            int
	Calls        map[string]string
	Thread, Turn string
	Edits        map[string]string
	Paths        map[string][]string
	Totals       map[string]int
	Last         wire.Context
	Prefix       string
	Shown, Ends  map[string]bool
	Woken        bool
	Own          string
	Asides       []asideState // that have their answer
	Open         string       `json:",omitempty"`
	Cutting      int          `json:",omitempty"`
	Names, Older bool         `json:",omitempty"`
}

type asideState struct {
	ID, Question, Call, Thread, Turn, Text string
	Over                                   bool
}

// ---- When ----

// Why a session is not quiet.
const (
	notTool    = "a tool of Workmate runs"
	notLook    = "something is looked at after a yes"
	notSent    = "the agent did not take all of a message yet"
	notKind    = "sessions with this agent cannot be handed on"
	notBox     = "it works in a sandbox"
	notThere   = "its agent ends"
	notReady   = "its agent starts"
	notHeld    = "a message is being made ready"
	notHalted  = "its turn is being stopped"
	notSummary = "a summary is being made"
	notGiven   = "what was asked is being given again"
	notBeside  = "something is asked beside the work"
	notWithin  = "a question is open in the middle of a step"
	notBack    = "a message is being taken back"
	notNamed   = "a message waits that nobody could send again"
	notAlike   = "more than one tool of Workmate waits, and it is not known which one asks"
	notWords   = "after a no to a tool of Workmate, that has more to do than say so"
)

// quiet says what of Workmate itself is under way for a session, or nothing if another
// app can go on with it from here. What the agent does, and a question that is open, does
// not matter. The caller holds the lock and work, so this is at the end of a line.
func (r *run) quiet() string {
	var starts, sums, asks bool // what only this kind of agent knows
	switch c := r.p.(type) {
	case *claude:
		sums = c.summary != nil || c.end != nil || c.guess || c.failed != ""
	case *codex:
		// Until it named its conversation, the first message waits here.
		starts, sums = c.thread == "" || c.waiting != nil, c.summary != nil
		asks = slices.ContainsFunc(c.asides, func(x *aside) bool { return !x.over || x.thread == "" && x.call != "" })
	default:
		return notKind
	}
	switch {
	case r.box != nil:
		return notBox
	case r.deaf || r.stdin == nil || r.ending.Load() || r.ended != "" || r.host.closing.Load(),
		r.pause.parking || r.pause.atOnce || r.pause.lost || len(r.pause.lose)+len(r.pause.ended) > 0:
		return notThere
	case r.feed.fresh.Load() || starts:
		return notReady
	case r.held > 0:
		return notHeld
	case r.halted:
		return notHalted
	case r.begun && r.now.compact || sums || r.gauge.packs():
		return notSummary
	case r.given.busy(): // later the server sees what is missing, and sends it with a message
		return notGiven
	case len(r.pause.looks) > 0 || asks:
		return notBeside
	case slices.ContainsFunc(r.queue, func(t turn) bool { return t.id == "" && !t.own }):
		return notNamed
	case r.waiter(func(x *waiting) bool { return len(x.back) > 0 }) != nil:
		return notBack
	}
	asking, words, free := 0, true, []request{} // free: they began here, or do that without an answer
	for id, q := range r.asks {
		switch {
		case q.looks:
			return notLook
		case q.within:
			return notWithin
		case r.asker(id) != nil: // that tool did not begin here
		case q.alone:
			return notTool
		case q.done != nil:
			asking++
			words = words && q.no != ""
		}
	}
	// A tool that waits for a person or for something else did nothing yet. One that goes
	// on after a yes can do it any moment, unless all of them ask something now.
	said := false
	for _, x := range r.under {
		if x.ask == "" {
			free, said = append(free, x), said || x.yes != nil
		}
	}
	switch {
	case len(free) > asking+r.pause.idles || said && len(free) > asking:
		return notTool
	case !words:
		return notWords
	case asking > len(free): // a question without a tool could not be answered in the next app
		return notAlike
	case asking > 0 && slices.ContainsFunc(free, func(x request) bool { return x.what != free[0].what }):
		return notAlike
	}
	if _, all := r.feed.rests(); !all {
		return notSent
	}
	return ""
}

// letGo stops hearing the agent of a session, and packs its state once the session is
// quiet. It waits so long for that. If it takes longer, why says what is in the way, and
// all goes on here. After it this app has no part in the session any more: the agent runs
// on, and the messages that waited are given back.
func (r *run) letGo(wait time.Duration) (p parcel, why string) {
	r.work.Lock()
	defer r.work.Unlock()
	h := r.host
	for end := time.Now().Add(wait); ; {
		h.mu.Lock() // so that no message finds it halfway
		r.mu.Lock()
		if h.all[r.session] != r {
			why = notThere
		} else if why = r.quiet(); why == "" {
			break
		}
		r.mu.Unlock()
		h.mu.Unlock()
		if !time.Now().Before(end) {
			return parcel{}, why
		}
		// Most of it only ends with what the agent says, such as a summary, and an agent
		// that nobody hears may not take a message. So only for the rest nothing is heard.
		if hears := why != notTool && why != notLook; hears {
			r.work.Unlock()
			time.Sleep(5 * time.Millisecond)
			r.work.Lock()
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
	p, back, err := r.pack()
	if err == nil { // what this version cannot read itself, stays here
		_, err = states.open(p)
	}
	if err == nil {
		r.deaf, r.stdin = true, nil // without closing it
		if r.idle != nil {
			r.idle.Stop()
		}
		delete(h.all, r.session)
		r.under, r.joined = nil, nil // the next app has those, so nothing of them is told here
		r.dropAsks()
	}
	r.mu.Unlock()
	h.mu.Unlock()
	if err != nil {
		return parcel{}, err.Error()
	}
	if len(back) > 0 && h.Dropped != nil {
		h.Dropped(r.session, back)
	}
	return p, ""
}

// ---- Packing ----

var errPrivatePack = errors.New("a private thread is not handed on")

// pack gives the state of a session that is quiet, and the messages that are not in it
// because they wait for their turn. The caller holds the locks.
func (r *run) pack() (p parcel, back []string, err error) {
	if r.host.Private { // nothing of it is ever written down
		return p, nil, errPrivatePack
	}
	sent, _ := r.feed.rests()
	s := state{Read: r.heard, Sent: sent, Session: r.session, Folder: r.folder, Account: r.account.ID, Kind: r.account.Kind, Notes: r.notes, Anew: r.anew,
		Model: r.model, Only: r.only, Size: r.size, Temp: r.temp, Asks: map[string]askState{}, Stale: r.stale, Leaves: r.leaves, Begun: r.begun, Now: packTurn(r.now),
		Context: r.context, Told: r.told, Low: r.low, Over: r.over, Began: r.began, Halts: r.halts, Beside: r.host.beside.Load()}
	for _, t := range r.tools {
		s.Tools = append(s.Tools, t.Name)
		if t.Sum != "" {
			if s.Sums == nil {
				s.Sums = map[string]string{}
			}
			s.Sums[t.Name] = t.Sum
		}
	}
	for _, x := range r.joined {
		if x.has {
			s.Joined = append(s.Joined, waitingState{packTurn(x.turn), x.images, x.name, x.call, x.now, x.stop})
		} else {
			back = append(back, x.id)
		}
	}
	for _, t := range r.queue {
		if t.own {
			s.Queue = append(s.Queue, packTurn(t))
		} else {
			back = append(back, t.id)
		}
	}
	// Counted here, because r.turns also has the messages that are given back.
	if s.Turns = len(s.Queue); r.begun {
		s.Turns++
	}
	for id, q := range r.asks {
		// Tool also if that one did not begin here, because it still waits for this answer.
		s.Asks[id] = askState{Rest: q.rest, Here: q.here, Tool: q.done != nil || q.alone, Raw: q.raw, Kinds: q.kinds, Act: q.act, Hash: q.hash, Name: q.name, No: q.no, Got: q.got, Ev: q.ev, Step: q.step, Text: q.text, At: q.at, Helper: q.helper}
	}
	// Which tool asks what is only known if they are all the same, and then it does not
	// matter; see quiet. What waits for something else asks nothing.
	open := slices.DeleteFunc(slices.Sorted(maps.Keys(r.asks)), func(id string) bool { return r.asks[id].done == nil || r.asker(id) != nil })
	for _, x := range r.under {
		if x.ask == "" && len(open) > 0 {
			x.ask, open = open[0], open[1:]
		}
		s.Under = append(s.Under, lineState{x.id, x.line, x.ask})
	}
	s.Pause, s.Gauge = r.pause.pack(), r.gauge.pack()
	switch c := r.p.(type) {
	case *claude:
		s.Claude = &claudeState{Model: c.model, Effort: c.effort, Conversation: c.conversation, Brief: c.brief, Used: c.used, Each: c.each, Greeted: c.greeted, Manual: c.manual, Unsized: c.unsized,
			Asked: c.asked, At: c.at, Shown: c.shown, Shells: c.shells, Behind: c.behind, Sent: c.sent, Tells: c.tells, Began: c.began, First: c.first,
			Older: c.older, Now: c.now, Over: c.over, Problem: c.problem}
	case *codex:
		s.Codex = &codexState{N: c.n, Calls: c.calls, Thread: c.thread, Turn: c.turn, Edits: c.edits, Paths: c.paths, Totals: c.totals, Last: c.last, Prefix: c.prefix,
			Shown: c.shown, Ends: c.ends, Woken: c.woken, Own: c.own, Open: c.open, Cutting: c.cutting, Names: c.names, Older: c.older}
		for _, x := range c.asides {
			s.Codex.Asides = append(s.Codex.Asides, asideState{x.id, x.question, x.call, x.thread, x.turn, x.text, x.over})
		}
	}
	data, err := states.seal(s)
	return parcel{s.Read, s.Sent, data}, back, err
}

func packTurn(t turn) turnState {
	return turnState{ID: t.id, Text: t.text, Model: t.model, Effort: t.effort, Room: t.room, Compact: t.compact, Own: t.own, Since: t.since, Said: t.said, With: t.with}
}

func (t turnState) turn() turn {
	return turn{id: t.ID, text: t.Text, model: t.Model, effort: t.Effort, room: t.Room, compact: t.Compact, own: t.Own, since: t.Since, said: t.Said, with: t.With}
}

func packOutput(o output) outputState {
	return outputState{o.sign, o.tail, o.known, o.size, o.asked, o.at, o.mute}
}

func (o outputState) output() output {
	return output{o.Sign, o.Tail, o.Known, o.Size, o.Asked, o.At, o.Mute}
}

func (x *remains) pack() *leftState {
	if x == nil {
		return nil
	}
	return &leftState{x.id, x.text, x.since, x.before, x.looked, x.let}
}

func (x *leftState) remains() *remains {
	if x == nil {
		return nil
	}
	return &remains{x.ID, x.Text, x.Since, x.Before, x.Looked, x.Let}
}

func (p *pausing) pack() pauseState {
	s := pauseState{Finished: p.finished, Notes: p.notes, Missed: p.missed}
	if p.steps != nil {
		s.Steps = map[string]stepState{}
	}
	for id, x := range p.steps {
		s.Steps[id] = stepState{x.tool, x.text, x.since, x.state, x.parent, x.helper, x.outer, x.left.pack(), packOutput(x.output), x.ran, x.moved}
	}
	if p.tasks != nil {
		s.Tasks = map[string]taskState{}
	}
	for id, t := range p.tasks {
		s.Tasks[id] = taskState{t.use, t.kind, t.text, t.parent, t.behind, t.since, packOutput(t.output), t.recent}
	}
	for _, x := range p.later {
		s.Later = append(s.Later, lineState{ID: x.id, Line: x.line})
	}
	s.Left = p.left.pack()
	return s
}

func (s pauseState) pausing() pausing {
	p := pausing{finished: s.Finished, notes: s.Notes, missed: s.Missed}
	if s.Steps != nil {
		p.steps = map[string]*step{}
	}
	for id, x := range s.Steps {
		p.steps[id] = &step{id, x.Tool, x.Text, x.Since, x.State, x.Parent, x.Helper, x.Outer, x.Left.remains(), x.Ran, x.Moved, x.Output.output()}
	}
	if s.Tasks != nil {
		p.tasks = map[string]*task{}
	}
	for id, t := range s.Tasks {
		p.tasks[id] = &task{id, t.Use, t.Kind, t.Text, t.Parent, t.Behind, t.Since, t.Output.output(), t.Recent}
	}
	for _, x := range s.Later {
		p.later = append(p.later, later{x.ID, x.Line})
	}
	p.left = s.Left.remains()
	return p
}

func (g *gauge) pack() gaugeState {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := gaugeState{Turn: g.t, On: g.on, Awake: g.awake, Asks: g.asks, Since: g.since, Began: g.began, Line: g.line, Wrote: g.wrote, Quiet: g.quiet}
	if g.tools != nil {
		s.Tools = map[string]toolState{}
	}
	for id, x := range g.tools {
		s.Tools[id] = toolState{x.at, x.asked, x.name}
	}
	return s
}

// unpack fills a gauge that is new.
func (g *gauge) unpack(s gaugeState) {
	g.t, g.on, g.awake, g.asks, g.since, g.began, g.line, g.wrote, g.quiet = s.Turn, s.On, s.Awake, s.Asks, s.Since, s.Began, s.Line, s.Wrote, s.Quiet
	if s.Tools != nil {
		g.tools = map[string]running{}
	}
	for id, x := range s.Tools {
		g.tools[id] = running{x.At, x.Asked, x.Name}
	}
}

// seal writes a state down behind one line: the mark, the number and the hash of the
// rest. So the number is known before anything is read that another version wrote.
func (n format) seal(s state) ([]byte, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	b = append([]byte(fmt.Sprintf("%s %d %s\n", stateMark, n.own, hex.EncodeToString(sum[:]))), b...)
	if len(b) > mostState {
		return nil, fmt.Errorf("its state is too large, with %d MB", len(b)>>20)
	}
	return b, nil
}

// ---- Unpacking ----

var errParcel = errors.New("the state of this session is broken")

func (n format) open(p parcel) (s state, err error) {
	if len(p.data) > mostState {
		return s, errors.New("the state of this session is too large")
	}
	head, body, _ := bytes.Cut(p.data, []byte("\n"))
	var mark, sum string
	var is int
	if _, err := fmt.Sscanf(string(head), "%s %d %s", &mark, &is, &sum); err != nil || mark != stateMark {
		return s, errParcel
	}
	if is != n.own && (n.before == nil || is != n.own-1) {
		return s, fmt.Errorf("the state of this session has number %d, and this version of Workmate reads %d", is, n.own)
	}
	if got := sha256.Sum256(body); hex.EncodeToString(got[:]) != sum {
		return s, errParcel
	}
	if is != n.own {
		var m map[string]json.RawMessage
		if json.Unmarshal(body, &m) != nil {
			return s, errParcel
		}
		if err := n.before(m); err != nil {
			return s, err
		}
		if body, err = json.Marshal(m); err != nil {
			return s, err
		}
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields() // of a field that was forgotten here, nobody would hear
	if err := d.Decode(&s); err != nil {
		return state{}, fmt.Errorf("%w: %w", errParcel, err)
	}
	turns := len(s.Queue)
	if s.Begun {
		turns++
	}
	if s.Session == "" || s.Folder == "" || !s.whole() || s.Turns != turns || s.Asks == nil || s.Gauge.On && s.Gauge.Tools == nil {
		return state{}, errParcel
	}
	if s.Read != p.read || s.Sent != p.sent {
		return state{}, errors.New("the state of this session is of another moment")
	}
	return s, nil
}

// whole says that what only the kind of its agent has is there, and nothing of another kind.
func (s state) whole() bool {
	if c := s.Codex; s.Kind == wire.OpenAI {
		return s.Claude == nil && c != nil && c.Thread != "" && c.Calls != nil && c.Edits != nil && c.Paths != nil && c.Totals != nil && c.Shown != nil
	}
	return s.Claude != nil && s.Codex == nil
}

// unpack makes the session of a parcel again, or changes nothing at all. What the agent
// says comes from the place that the parcel names. The accounts are those of now, and
// more are the tools of this session on top of those that every session has. It does
// nothing yet: that begins with goOn.
func (h *Host) unpack(p parcel, accounts []Account, more []Tool, agent process) (*run, error) {
	s, err := states.open(p)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(accounts, func(a Account) bool { return a.ID == s.Account && a.Kind == s.Kind })
	if at < 0 {
		return nil, errors.New("the account of this session is gone")
	}
	r := &run{host: h, session: s.Session, folder: s.Folder, account: accounts[at], notes: s.Notes, anew: s.Anew, model: s.Model, only: s.Only, size: s.Size, temp: s.Temp, group: agent,
		asks: map[string]question{}, stale: s.Stale, leaves: s.Leaves, turns: s.Turns, begun: s.Begun, now: s.Now.turn(), context: s.Context, told: s.Told, low: s.Low, over: s.Over,
		began: s.Began, halts: s.Halts, heard: s.Read, pause: s.Pause.pausing(), gone: make(chan struct{})}
	r.feed = &feed{to: agent, in: s.Sent, out: s.Sent}
	r.stdin = r.feed
	r.gauge.unpack(s.Gauge)
	if c := s.Claude; c != nil {
		r.p = &claude{r: r, model: c.Model, effort: c.Effort, conversation: c.Conversation, brief: c.Brief, used: c.Used, each: c.Each, greeted: c.Greeted, manual: c.Manual, unsized: c.Unsized,
			asked: c.Asked, at: c.At, shown: c.Shown, shells: c.Shells, behind: c.Behind, sent: c.Sent, tells: c.Tells, began: c.Began, first: c.First,
			older: c.Older, now: c.Now, over: c.Over, problem: c.Problem}
	} else {
		c := s.Codex
		x := &codex{r: r, n: c.N, calls: c.Calls, thread: c.Thread, turn: c.Turn, edits: c.Edits, paths: c.Paths, totals: c.Totals, last: c.Last, prefix: c.Prefix,
			shown: c.Shown, ends: c.Ends, woken: c.Woken, own: c.Own, open: c.Open, cutting: c.Cutting, names: c.Names, older: c.Older}
		for _, a := range c.Asides {
			x.asides = append(x.asides, &aside{a.ID, a.Question, a.Call, a.Thread, a.Turn, a.Text, a.Over})
		}
		r.p = x
	}
	all := slices.Concat(h.Tools, more)
	for _, name := range s.Tools {
		t := Tool{Name: name, Sum: s.Sums[name]} // the agent knows it, also if this version does not
		if i := slices.IndexFunc(all, func(t Tool) bool { return t.Name == name }); i >= 0 {
			t = all[i]
		}
		r.tools = append(r.tools, t)
	}
	for _, x := range s.Joined {
		t := x.Turn.turn()
		t.images, t.joins = x.Images, true
		r.joined = append(r.joined, &waiting{turn: t, name: x.Name, has: true, now: x.Now, stop: x.Stop, call: x.Call})
	}
	for _, t := range s.Queue {
		r.queue = append(r.queue, t.turn())
	}
	for _, x := range s.Under {
		r.under = append(r.under, request{later: later{x.ID, x.Line}, ask: x.Ask})
	}
	for id, a := range s.Asks {
		q := question{rest: a.Rest, raw: a.Raw, kinds: a.Kinds, here: a.Here, alone: a.Tool, act: a.Act, hash: a.Hash, no: a.No, got: a.Got, ev: a.Ev, name: a.Name, step: a.Step, text: a.Text, at: a.At, helper: a.Helper}
		if a.Act != nil {
			if q.after, q.act = r.after(*a.Act); q.after == nil {
				// Something had to be looked at after a yes. If that cannot be done any
				// more, a yes is not enough.
				q.after, q.act = func() ([]string, bool) { return nil, false }, a.Act
			}
		}
		r.asks[id] = q
	}
	for x := h.beside.Load(); x < s.Beside && !h.beside.CompareAndSwap(x, s.Beside); x = h.beside.Load() {
	}
	return r, nil
}

// goOn takes a session over that unpack made, and hears its agent from there. First what
// waited goes on: the tools of Workmate that asked nothing from the start, and the steps
// that were held by the rights of now. A tool that asked something waits for the answer.
// It is called once, and not while steps are held.
func (h *Host) goOn(r *run) error {
	h.mu.Lock()
	if h.all[r.session] != nil {
		h.mu.Unlock()
		return errors.New("this session has an agent already")
	}
	if h.all == nil {
		h.all = map[string]*run{}
	}
	h.all[r.session] = r
	h.mu.Unlock()
	var name string
	switch c := r.p.(type) {
	case *claude:
		name = c.conversation
	case *codex:
		name = c.thread
	}
	if name != "" {
		h.talks.Store(r.session, talk{r.account.ID, name})
	}
	r.redo()
	r.lifted(gathers) // not goes, because what the agent still has to hear stays
	r.mu.Lock()
	if r.turns == 0 { // without restLater: the time goes on, and Codex was asked already what still runs
		r.idle = time.AfterFunc(keepIdle-time.Since(r.began), r.rested)
	}
	r.mu.Unlock()
	go r.read(r.group)
	return nil
}
