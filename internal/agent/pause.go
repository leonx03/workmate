package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

// For an update of Workmate every agent is stopped at a safe point, between two
// steps, and goes on in the new version. First no new long work begins, then no
// new step at all. What an agent asks meanwhile gets its answer later; nothing is
// refused that would not be refused otherwise, but for that long work.

// Stages of the host, in Host.stage.
const (
	goes    int32 = iota
	gathers       // no new helper and no new work in the background
	holds         // no new step and no new turn
)

const (
	thinkTime = 2 * time.Minute  // an agent that only thinks can be stopped after this
	behindAt  = 15 * time.Second // Codex waits less than this for a command
	lookEvery = 5 * time.Second  // for what was left running
	lookTime  = 5 * time.Second
	mostTold  = 20
	leftName  = "left-" // and a name of its own: long work that the agent has no name for
)

// NotRun is the result of a step that was held until its agent stopped.
const NotRun = "This did not run. Workmate was about to be updated."

// CutNow is the result of a step that ran when a person updated at once.
const CutNow = "This was cut off, because the user updated Workmate at once. Nobody knows how far it came."

// cutText comes before what was cut off then, for the agent.
const cutText = "The user updated Workmate at once, so this was cut off while it ran. Nobody knows how far it came. Look first at what was done, and only then go on. Do not simply run it again:"

const notNow = "Not now: Workmate is about to be updated. Do this part yourself, or first something else that is yours. After the update it can be started again."

// How far a step is.
const (
	stepShown = iota // the model asked for it; also one that was refused
	stepAsked        // a person has to answer first
	stepHeld         // it waits until the update is over
	stepGoes
)

type step struct {
	id, tool, text string
	since          time.Time
	state          int
	parent         string    // the use of the tool that started the helper it is of
	helper         string    // that helper itself, as a task
	outer          string    // the use of the tool that started the outermost helper around it
	left           *remains  // what it may leave running; that counts once it has ended
	ran            time.Time // since when it runs; only known if messages can join
	moved          bool      // Send now put it in the background
	output
}

// task is something of which Claude Code itself says that it goes on.
type task struct {
	id, use    string // its own name, and that of the use of the tool
	kind, text string
	parent     string // the helper that it is of
	behind     bool   // nobody waits for it in the conversation
	since      time.Time
	output
	recent []string // the last steps of a helper, with their times
}

// later is what an agent asked while it was held: its line, that is handled once more
// then. So the rights are looked at again too.
type later struct {
	id   string
	line []byte
}

// request is a tool of Workmate that is under way, as the line that asked for it.
type request struct {
	later
	again bool            // it is carried out once more, from the start
	tool  string          // its name
	what  string          // that and its input: two with the same are as good as each other
	ask   string          // its question, that was open when another app had this: until that has its answer, it does nothing
	begin func(no *Reply) // carries it out, or only gives this answer; with the lock held. Gone once that was done
	yes   *yes            // what a person said to that question, until it asks exactly that again
	used  bool            // it used that
	over  bool            // it is not carried out, so it asks nothing
}

// yes is an answer that counts for what was shown, once.
type yes struct {
	hash string
	Said
}

// remains is what a command may have left running, without a name.
type remains struct {
	id     string
	text   string
	since  time.Time
	before map[int]bool // what ran before that; nothing if it is not known
	looked time.Time
	let    bool // a person said that it may end with the agent
}

// pausing is what a run keeps for all this. The lock of the run guards it.
type pausing struct {
	steps    map[string]*step
	tasks    map[string]*task
	later    []later
	left     *remains
	finished []string // steps since the last text; the agent writes those down some time after it tells of them
	parking  bool
	atOnce   bool                   // a person does not want to wait, so what runs is cut off
	lose     []string               // what was cut off so of an agent without a turn
	idles    int                    // tools of Workmate that wait for something else, and did nothing yet
	ended    []string               // the long work that was ended for the update
	notes    []string               // of that, what the agent still has to hear in its turn
	missed   []string               // the questions in the middle of a step that nobody answered, and that the agent still has to hear of
	lost     bool                   // the conversation says what ended with the agent
	looks    map[string]chan string // what was asked beside the work, by its name
}

// ---- What the app asks ----

// Gather lets no new long work begin. All else goes on, also what was held.
func (h *Host) Gather() { h.lift(gathers) }

// Lift ends all of this.
func (h *Host) Lift() { h.lift(goes) }

// Pause lets no new step and no new turn begin.
func (h *Host) Pause() {
	h.since.Store(time.Now().UnixNano())
	h.stage.Store(holds)
	if h.joins() {
		for _, r := range h.runs() {
			r.mu.Lock()
			r.reaches()
			r.mu.Unlock()
		}
	}
}

func (h *Host) runs() []*run {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Collect(maps.Values(h.all))
}

func (h *Host) lift(to int32) {
	h.stage.Store(to)
	var wg sync.WaitGroup
	for _, r := range h.runs() {
		wg.Go(func() { r.lifted(to) })
	}
	wg.Wait()
}

// lifted hands on what waited in a session.
func (r *run) lifted(to int32) {
	r.work.Lock() // as if the agent asked it now, one by one
	defer r.work.Unlock()
	r.mu.Lock()
	list := r.pause.later
	r.pause.later = nil
	if to == goes {
		r.pause.notes = nil // it hears that in a message
		if r.pause.left != nil {
			r.pause.left.let = false
		}
	}
	for id, q := range r.asks { // before an equal step can ask
		if q.got != nil {
			r.release(id, q)
		}
	}
	r.mu.Unlock()
	for _, x := range list {
		r.p.handle(x.line, r.emit)
	}
	r.mu.Lock()
	r.next()
	r.more()
	r.mu.Unlock()
}

// Steps lists the long work and the steps that run. While holding it is all that
// keeps the agents from a safe point, so without any they can be parked.
func (h *Host) Steps() []wire.Step {
	list := h.runs()
	var wg sync.WaitGroup
	for _, r := range list {
		wg.Go(func() { r.lookLeft(); r.askOutput() })
	}
	wg.Wait()
	out := []wire.Step{}
	for _, r := range list {
		r.mu.Lock()
		if r.stdin != nil {
			out = append(out, r.waits()...)
		}
		r.mu.Unlock()
	}
	inorder.Sort(out, func(a, b wire.Step) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Silent is called each time that so much time went by. It gives the sessions
// whose agent has been without a sign of life for too long, and since when in Unix
// milliseconds. Nothing is stopped for that.
func (h *Host) Silent(round time.Duration) map[string]int64 {
	out := map[string]int64{}
	for _, r := range h.runs() {
		r.mu.Lock()
		goesOn := !r.begun || h.stage.Load() == holds || r.now.compact
		for _, t := range r.pause.tasks {
			goesOn = goesOn || t.kind == wire.StepHelper
		}
		if since, silent := r.gauge.round(round, goesOn); silent {
			out[r.session] = since.UnixMilli()
		}
		r.mu.Unlock()
	}
	return out
}

// Ended is one piece of work that EndWork ended.
type Ended struct {
	Session string
	Text    string // for the agent, after the update
	Later   bool   // it only ends together with the agent
}

// EndWork ends one piece of long work, or refuses a question in the middle of a
// step. It says whether that was there; nothing else is ended.
func (h *Host) EndWork(id, by string) (Ended, bool) {
	for _, r := range h.runs() {
		if x, ok := r.endWork(id, by, true); ok {
			return x, true
		}
	}
	return Ended{}, false
}

// EndIn is EndWork for one session. Without really it only looks whether that is
// there, and how it would be told.
func (h *Host) EndIn(session, id, by string, really bool) (Ended, bool) {
	if r := h.get(session); r != nil {
		return r.endWork(id, by, really)
	}
	return Ended{}, false
}

// Park stops every agent and returns when all are gone. Ended is what each session
// has to hear of its long work.
func (h *Host) Park(ended map[string][]string) { h.park(ended, false) }

// CutOff is Park for a person who does not want to wait: what runs is cut off, also
// long work. An agent with a turn hears that when it goes on. What the others lose
// is what it returns, by session.
func (h *Host) CutOff(ended map[string][]string) map[string][]string {
	lost := map[string][]string{}
	for _, r := range h.park(ended, true) {
		r.mu.Lock()
		if len(r.pause.lose) > 0 {
			lost[r.session] = r.pause.lose
		}
		r.mu.Unlock()
	}
	return lost
}

// AtWork names the sessions of which something would be cut off now. One that only
// waits for an answer is not among them.
func (h *Host) AtWork() (out []string) {
	for _, r := range h.runs() {
		r.mu.Lock()
		if r.stdin != nil && (len(r.long()) > 0 || r.begun && (len(r.asks) == 0 || len(r.going()) > 0)) {
			out = append(out, r.session)
		}
		r.mu.Unlock()
	}
	return out
}

func (h *Host) park(ended map[string][]string, atOnce bool) []*run {
	list := h.runs()
	var wg sync.WaitGroup
	for _, r := range list {
		r.mu.Lock()
		r.pause.parking, r.pause.atOnce, r.pause.ended = true, atOnce, ended[r.session]
		r.mu.Unlock()
		wg.Go(func() {
			r.stop(closed)
			<-r.gone
		})
	}
	wg.Wait()
	return list
}

// AskWithin is Ask for a question in the middle of a step that runs: a command
// that wants to reach something waits for it. The command gets the whole answer,
// because it has to hear whether a person refused it or nobody answered.
func (h *Host) AskWithin(session string, ev wire.Event) Said {
	got, _ := h.askedIn(session, "", ev, true, "")
	got.OK = got.OK && !got.Nobody
	return got
}

// Waits is told by a tool of Workmate that waits before it does anything, until it
// calls what it gets back.
func (h *Host) Waits(session string) (over func()) {
	r := h.get(session)
	if r == nil {
		return func() {}
	}
	add := func(n int) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.pause.idles += n
	}
	add(1)
	return func() { add(-1) }
}

// ---- Questions that outlive their agent ----

// Kept is a question as it is written down for an update. After that the agent does
// the same step again. The answer counts for that, once, and for nothing else.
type Kept struct {
	ID    string   `json:"id"`
	Hash  string   `json:"hash"` // of all that was shown; see Same. Without one no answer counts
	Tool  string   `json:"tool,omitempty"`
	Kinds []string `json:"kinds,omitempty"`
	Here  bool     `json:"here,omitempty"`  // only at this computer it can be approved
	Rest  bool     `json:"rest,omitempty"`  // a person can answer it for the rest of the session
	First bool     `json:"first,omitempty"` // it is one of Workmate, before a turn
	Got   *Said    `json:"got,omitempty"`   // the answer, until it is used
}

// Keeper has those questions on disk. It is called with the lock of a run held. What
// it takes away never counts again while the app runs, also if the disk fails. Then
// it could still come back with a start of the app, until Clean gives no error.
type Keeper interface {
	Keep(session string, q Kept) error // in place of the one with that ID
	Drop(session, id string) error     // who asked got the answer
	Clean(session string) error        // nothing that was taken away is on disk any more

	// Answer takes the answer to a question with this hash away, but not to one of
	// open: who asked that still waits for it. What cannot be taken off the disk is
	// not there.
	Answer(session, hash string, open []string) (got Said, there bool)
}

// Same is a name for what was shown with a question. Anything else has another one.
func Same(shown ...string) string {
	b, _ := json.Marshal(shown) // so that no text can pass for two
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// same is Same for the account of this agent.
func (r *run) same(shown ...string) string {
	return Same(append([]string{r.account.ID}, shown...)...)
}

// exactly is the input of a tool without what a model calls it. That can differ
// each time, and is no part of what happens.
func exactly(tool string, input json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil {
		return string(input)
	}
	if slices.Contains([]string{"Bash", "PowerShell", "Monitor"}, tool) {
		delete(m, "description")
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// answered takes the answer that a person gave to exactly this, if there is one.
// The caller holds the lock.
func (r *run) answered(hash string) (Said, bool) {
	if hash == "" || r.host.Keeper == nil {
		return Said{}, false
	}
	return r.host.Keeper.Answer(r.session, hash, slices.Collect(maps.Keys(r.asks)))
}

// keeps reports whether a question can outlive the agent. In the middle of a step
// that runs it cannot: nobody can do half a step again.
func (q question) keeps(h *Host) bool { return q.hash != "" && !q.within && h.Keeper != nil }

func (q question) kept(id string) Kept {
	return Kept{ID: id, Hash: q.hash, Tool: q.ev.Tool, Kinds: q.kinds, Here: q.here, Rest: q.rest, Got: q.got}
}

// keepAsks writes the questions down and names those that stay open. The caller
// holds the lock, and the agent is gone.
func (r *run) keepAsks() (list []string) {
	for _, id := range slices.Sorted(maps.Keys(r.asks)) {
		if q := r.asks[id]; !q.looks && q.keeps(r.host) && r.host.Keeper.Keep(r.session, q.kept(id)) == nil {
			list = append(list, id)
		}
	}
	return list
}

// ---- Tools of Workmate that are under way ----

// carry carries out a tool of Workmate, beside all else because it may have to wait for
// a person. What say makes of the outcome goes to the agent. One whose question is open
// already only begins once a person said yes to that; see give and starts. A subagent does not keep the
// list of steps, because it would replace that of its session.
func (r *run) carry(x later, tool string, input json.RawMessage, say func(Reply) any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.under, func(y request) bool { return y.again && y.id == x.id })
	if i < 0 {
		i, r.under = len(r.under), append(r.under, request{later: x})
	}
	y := &r.under[i]
	y.tool, y.what = tool, tool+" "+string(input)
	s := r.pause.steps[stepOf(x.line)]
	refused := tool == keepsList && s != nil && (s.outer != "" || s.helper != "")
	y.begin = func(no *Reply) {
		go func() {
			if no == nil && refused {
				no = &Reply{Text: "Only the main agent keeps the list."}
			} else if no == nil {
				got := r.host.Call(r.session, stepOf(x.line), tool, input)
				no = &got
			}
			r.mu.Lock()
			there := slices.ContainsFunc(r.under, func(y request) bool { return y.id == x.id })
			r.mu.Unlock()
			if !there { // another app has this tool now, and tells how it went
				return
			}
			says := say(*no)
			r.mu.Lock()
			defer r.mu.Unlock()
			r.under = slices.DeleteFunc(r.under, func(y request) bool { return y.id == x.id })
			r.starts()
			r.sendLocked(says)
		}()
	}
	// Its answer can have come before it was here.
	if q := r.asks[y.ask]; y.ask != "" && q.got != nil && r.host.stage.Load() != holds {
		r.release(y.ask, q)
	}
	r.starts()
}

// begins carries it out, or only gives the agent this answer.
func (x *request) begins(no *Reply) {
	begin := x.begin
	x.begin, x.over = nil, no != nil
	begin(no)
}

// starts lets the tools begin that did not yet, but not those that wait for an answer. A
// question does not say which tool it is of. So while one has a yes that it did not use, no
// other one of that name begins: it could take that yes. One that has a yes itself also
// waits for the end of one that used its own, which could ask the same again. The caller
// holds the lock.
func (r *run) starts() {
	for i := range r.under {
		x := &r.under[i]
		if x.begin != nil && x.ask == "" && !slices.ContainsFunc(r.under, func(y request) bool {
			return y.begin == nil && y.tool == x.tool && (y.yes != nil || y.used && x.yes != nil)
		}) {
			x.begins(nil)
		}
	}
}

// asker gives the tool that does nothing until this question has its answer, if there
// is one. The caller holds the lock.
func (r *run) asker(id string) *request {
	if i := slices.IndexFunc(r.under, func(x request) bool { return id != "" && x.ask == id }); i >= 0 {
		return &r.under[i]
	}
	return nil
}

// goesOn gives such a tool its answer. After a yes it is carried out from the start, so
// by the rights of now. After a no it is not, because a newer rule may not ask at all:
// then the agent hears what the tool would have said. The caller holds the lock.
func (r *run) goesOn(x *request, q question, got Said) {
	if x.ask = ""; got.OK && !got.Nobody {
		x.yes = &yes{q.hash, got}
		r.starts()
		return
	}
	no := q.no
	if got.Nobody {
		no = wire.NobodyText
	}
	x.begins(&Reply{Text: no})
}

// said takes the yes to exactly this, from the tool that goes on after it. While another one
// of the same name is under way, that could be the one that asks. Then nobody gets the yes,
// and a person is asked. The caller holds the lock.
func (r *run) said(hash string) (Said, bool) {
	i := slices.IndexFunc(r.under, func(x request) bool { return hash != "" && x.begin == nil && x.yes != nil && x.yes.hash == hash })
	if i < 0 {
		return Said{}, false
	}
	x := &r.under[i]
	for j, y := range r.under {
		if alike := j != i && y.tool == x.tool && y.begin == nil && y.ask == "" && !y.over; alike {
			return Said{}, false
		}
	}
	got := x.yes.Said
	x.yes, x.used = nil, true
	r.starts()
	return got, true
}

// redo carries out from the start what was under way when another app kept this
// session. Only a tool that did nothing yet may be among that. One that had a question open
// waits for that answer first. It is called once, before the agent is heard again, and not
// while steps are held.
func (r *run) redo() {
	r.work.Lock()
	defer r.work.Unlock()
	r.mu.Lock()
	list := slices.Clone(r.under)
	for i := range r.under {
		r.under[i].again = true
	}
	r.mu.Unlock()
	for _, x := range list {
		r.p.handle(x.line, r.emit)
	}
}

// ---- What a run keeps ----

// track follows the steps. It comes with each event, without the lock.
func (r *run) track(ev *wire.Event) {
	p := &r.pause
	switch ev.Kind {
	case wire.Tool:
		var left *remains
		r.mu.Lock()
		look := ev.Behind && r.group != nil
		r.mu.Unlock()
		if look { // before the command can begin
			left = &remains{id: leftName + strings.ToLower(rand.Text()), text: ev.Text, since: time.Now()}
			if now, ok := r.programs(); ok {
				left.before = now
			}
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if p.steps == nil {
			p.steps = map[string]*step{}
		}
		x := &step{id: ev.ID, tool: ev.Tool, text: ev.Text, outer: ev.Parent, since: time.Now(), left: left}
		if r.account.Kind == wire.OpenAI {
			x.state = stepGoes // it asks for some and not for others, and only says so after this
		}
		p.steps[ev.ID] = x
		if x.state == stepGoes {
			r.goes(x)
		}
		for _, t := range p.tasks {
			if ev.Parent != "" && t.use == ev.Parent {
				t.did(named(ev.Tool, ev.Text))
			}
		}
	case wire.Result:
		r.mu.Lock()
		defer r.mu.Unlock()
		if x := p.steps[ev.ID]; x != nil {
			if ev.Parent = x.outer; !wire.Reads(x.tool) {
				p.finished = append(p.finished, named(x.tool, x.text))
			}
			p.leaves(x)
		}
		delete(p.steps, ev.ID)
		if p.left != nil && p.left.before != nil { // now, because the next step has programs of its own
			go r.lookLeft()
		}
	case wire.Text:
		r.mu.Lock()
		defer r.mu.Unlock()
		p.finished = nil
	}
}

// leaves keeps what a step that ended may have left running. Steps can overlap, and end
// in another order than they began, so together with what another one left only those
// programs were there before that both of them found. If one of them does not know what
// it found, nobody knows. The caller holds the lock.
func (p *pausing) leaves(x *step) {
	switch {
	case x.left == nil:
	case p.left == nil || p.left.let:
		p.left = x.left
	default: // another one, so that a look that began before this does not count
		left := *p.left
		left.looked, left.before = time.Time{}, nil
		if p.left.before != nil && x.left.before != nil {
			left.before = map[int]bool{}
			for id := range p.left.before {
				if x.left.before[id] {
					left.before[id] = true
				}
			}
		}
		p.left = &left
	}
}

// mark says how far a step is. The caller holds the lock.
func (r *run) mark(id string, state int) {
	if x := r.pause.steps[id]; x != nil {
		if x.state != stepGoes && state == stepGoes {
			r.goes(x)
		}
		x.state = state
	}
}

// forget drops the steps of a turn that ended, and the helpers and commands that it
// waited for: after a stop nobody tells that those ended. Codex lets a command go on
// after it.
func (r *run) forget() {
	p := &r.pause
	p.later, p.finished = nil, nil
	maps.DeleteFunc(p.tasks, func(_ string, t *task) bool { return !t.behind })
	maps.DeleteFunc(p.steps, func(_ string, x *step) bool {
		over := r.account.Kind != wire.OpenAI || x.tool != "Command" || x.state != stepGoes
		if over {
			p.leaves(x)
		}
		return over
	})
}

// hold keeps what an agent asks until the update is over, if no step may begin
// now. Otherwise that step goes from here on.
func (r *run) hold(id, step string, line []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.host.stage.Load() != holds {
		r.mark(step, stepGoes)
		return false
	}
	r.mark(step, stepHeld)
	r.pause.later = append(r.pause.later, later{id, line})
	return true
}

// drop forgets what an agent does not ask any more. The caller holds the lock.
func (r *run) drop(id string) {
	r.pause.later = slices.DeleteFunc(r.pause.later, func(x later) bool { return x.id == id })
}

// long lists the long work. The caller holds the lock.
func (r *run) long() (out []wire.Step) {
	p := &r.pause
	add := func(id, kind, tool, text string, since, sign time.Time) {
		x := wire.Step{ID: id, Session: r.session, Kind: kind, Tool: tool, Text: text, Since: since.UnixMilli()}
		if !sign.IsZero() {
			x.Sign = sign.UnixMilli()
		}
		out = append(out, x)
	}
	uses := map[string]bool{}
	for _, t := range p.tasks {
		uses[t.use] = true
		if p.tasks[t.parent] == nil && (t.behind || t.kind == wire.StepHelper) {
			add(t.id, t.kind, "", t.text, t.since, t.sign)
		}
	}
	for _, x := range p.steps {
		switch {
		case x.tool == subagentTool && x.state == stepGoes && !uses[x.id] && !p.of(x.parent) && p.tasks[x.helper] == nil:
			add(x.id, wire.StepHelper, x.tool, x.text, x.since, time.Time{})
		case r.behind(x):
			add(x.id, wire.StepBackground, x.tool, x.text, x.since, x.sign)
		}
	}
	if p.left != nil && !p.left.let && len(out) == 0 {
		add(p.left.id, wire.StepBackground, "", "something that this may have left running: "+firstLine(p.left.text), p.left.since, time.Time{})
	}
	return out
}

// firstLine is the first line of a command, for a list.
func firstLine(text string) string {
	line, more, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if short := []rune(line); len(short) > 100 {
		line, more = string(short[:100]), "x"
	}
	if more != "" {
		line += " …"
	}
	return line
}

// behind reports whether a command of Codex goes on beside the conversation.
func (r *run) behind(x *step) bool {
	return r.account.Kind == wire.OpenAI && x.tool == "Command" && x.state == stepGoes &&
		(!r.begun || x.moved || time.Since(x.since) > behindAt)
}

// going lists the steps that run, and the questions in the middle of those. The
// other tools of Workmate ask before they change anything, so one with an open
// question did nothing yet. The caller holds the lock.
func (r *run) going() (out []wire.Step) {
	p, own, asking := &r.pause, []wire.Step{}, 0
	for _, x := range p.steps {
		if x.state != stepGoes || wire.Reads(x.tool) || x.tool == subagentTool || r.behind(x) || p.of(x.parent) || p.tasks[x.helper] != nil {
			continue
		}
		s := wire.Step{ID: x.id, Session: r.session, Kind: wire.StepRuns, Tool: x.tool, Text: x.text, Since: x.since.UnixMilli()}
		if strings.HasPrefix(x.tool, ownTools) {
			own = append(own, s)
		} else {
			out = append(out, s)
		}
	}
	for id, q := range r.asks {
		if q.within {
			out = append(out, wire.Step{ID: id, Session: r.session, Kind: wire.StepQuestion, Text: q.text, Since: q.at.UnixMilli()})
		} else if q.done != nil || q.alone {
			asking++
		}
	}
	if len(own) > asking+p.idles {
		out = append(out, own...)
	}
	return out
}

// of reports whether a use of a tool started a helper that is still there.
func (p *pausing) of(use string) bool {
	return use != "" && (p.steps[use] != nil || slices.ContainsFunc(slices.Collect(maps.Values(p.tasks)), func(t *task) bool { return t.use == use }))
}

// waits is what keeps this agent from a safe point. The caller holds the lock.
func (r *run) waits() []wire.Step {
	out := append(r.long(), r.going()...)
	if !r.begun || r.host.stage.Load() != holds {
		return out
	}
	alone := func(kind string) []wire.Step {
		return append(out, wire.Step{ID: kind + "-" + r.session, Session: r.session, Kind: kind, Since: r.began.UnixMilli()})
	}
	switch {
	case r.halted:
		return alone(wire.StepTidying)
	case r.now.compact || r.gauge.packs():
		return alone(wire.StepSummary)
	case len(out) > 0 || len(r.asks) > 0 || len(r.pause.later) > 0:
		return out
	case time.Since(time.Unix(0, r.host.since.Load())) < cmp.Or(r.host.Thinks, thinkTime):
		return alone(wire.StepWriting)
	}
	return out
}

func (r *run) endWork(id, by string, really bool) (x Ended, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := &r.pause
	x.Session = r.session
	defer func() {
		if ok && really && x.Text != "" && !x.Later && r.begun {
			r.p.note(x.Text)
		}
	}()
	if r.stdin == nil || id == "" {
		return x, false
	}
	told := func(what, text string) { x.Text = what + ": " + cut(text, 300) + " (ended by " + by + ")" }
	if q, open := r.asks[id]; open && q.within {
		if !really {
			return x, true
		}
		delete(r.asks, id)
		r.asksChanged()
		q.done <- Said{}
		r.host.Emit(r.session, wire.Event{Kind: wire.Answer, ID: id, By: by, At: time.Now().UnixMilli()})
		return x, true
	}
	if p.left != nil && id == p.left.id {
		if p.left.let {
			return x, false
		}
		p.left.let, x.Later = really, true
		told("What this may have left running", p.left.text)
		return x, true
	}
	for _, t := range p.tasks {
		if c, ok := r.p.(*claude); ok && (t.id == id || t.use == id) {
			what := "A command"
			if t.kind == wire.StepHelper {
				what = "A helper"
			}
			told(what, t.text)
			return x, !really || c.control(map[string]any{"subtype": "stop_task", "task_id": t.id}) == nil
		}
	}
	if c, ok := r.p.(*codex); ok && p.steps[id] != nil && r.behind(p.steps[id]) {
		told("A command", p.steps[id].text)
		return x, !really || c.endCommand(id) == nil
	}
	return x, false
}

// next begins the first message that waits. The caller holds the lock.
func (r *run) next() {
	if r.begun || len(r.queue) == 0 || r.stdin == nil || r.host.stage.Load() == holds {
		return
	}
	next, no := r.queue[0], Refused{}
	if err := r.begin(&next); errors.As(err, &no) {
		r.givesBack(no.Tell)
		return
	} else if err != nil {
		go r.stop(err.Error())
		return
	}
	r.now, r.begun, r.queue = next, true, r.queue[1:]
	r.gives(next)
	if r.idle != nil {
		r.idle.Stop()
	}
	r.measure(r.now)
	r.p.begin(r.now) // if this fails, the agent is gone and read says so
	r.now.images = nil
}

// givesBack gives back all that waits, because the first of it may not begin. It comes again in
// the same order, and then who sent the first one hears why. If tell does that already, the first
// one stays away. The agent rests meanwhile. The caller holds the lock, and no turn is at work.
// Dropped is called with that lock: what comes later finds the agent at rest, and may not begin
// before the app knows that it has to wait for these.
func (r *run) givesBack(tell func()) {
	back := []string{}
	if tell != nil {
		r.queue = r.queue[1:]
	}
	for _, t := range r.queue {
		if t.id != "" {
			back = append(back, t.id)
		}
	}
	r.queue, r.turns = nil, 0
	r.restLater()
	if r.host.Dropped != nil && len(back) > 0 && !r.host.closing.Load() {
		r.host.Dropped(r.session, back)
	}
	go func() {
		if tell != nil && !r.host.closing.Load() {
			tell()
		}
		r.host.Trim(mostIdle)
	}()
}

// itself is told that the agent begins to answer, whatever kind of agent it is. Without a message
// that is a turn of its own, because something in the background ended.
func (r *run) itself() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.begun || r.stdin == nil {
		return
	}
	r.now = turn{model: r.now.model, effort: r.now.effort, room: r.now.room}
	// What waits for an update is counted already, and begins after this turn.
	r.turns, r.begun, r.began = r.turns+1, true, time.Now()
	r.again = nil // no message belongs to this turn
	if r.idle != nil {
		r.idle.Stop()
	}
	r.measure(r.now)
}

// keeps reports whether an agent without a turn has to stay, because it left
// something running, or an update waits for its answer.
func (r *run) keeps() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pause.looks) > 0 || len(r.long()) > 0
}

// loses tells in the conversation which long work ends with the agent, once. After
// an update the session hears that in another way. The caller holds the lock.
func (r *run) loses(why string) {
	if r.pause.lost || r.pause.parking {
		return
	}
	list := []string{}
	for _, x := range r.long() {
		list = append(list, cut(strings.Join(strings.Fields(x.Text), " "), 300))
	}
	if len(list) == 0 {
		return
	}
	r.pause.lost = true
	id, now := newAsk(), time.Now().UnixMilli()
	r.host.Emit(r.session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: "end what still ran in the background: " + cut(strings.Join(list, ", "), 300), Detail: listed(list), At: now})
	r.host.Emit(r.session, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: why, At: now})
}

// ---- Stopping at a safe point ----

// parked tells how a turn stopped for the update. A step that began just before is
// cut off as after a crash, unless a person wanted that. The caller holds the lock,
// and the agent is gone.
func (r *run) parked(spent *wire.Turn) {
	if !r.pause.atOnce && len(r.going()) > 0 {
		r.tell(wire.Event{Kind: wire.Turned, Turn: spent})
		r.tell(wire.Event{Kind: wire.Stopped, Text: "Workmate was updated just when a step began", Cut: wire.CutOpen})
		return
	}
	steps := slices.SortedFunc(maps.Values(r.pause.steps), func(a, b *step) int { return a.since.Compare(b.since) })
	not, off := []string{}, []string{}
	if r.pause.atOnce {
		off = r.cutOff()
	}
	for _, x := range steps {
		text := NotRun
		if r.pause.atOnce && r.ran(x) {
			text = CutNow
		} else if !r.pause.atOnce || x.outer == "" { // a helper that was cut off is named as a whole
			not = append(not, named(x.tool, x.text))
		}
		r.tell(wire.Event{Kind: wire.Result, ID: x.id, Text: text, Parent: x.outer})
	}
	var parts []string
	part := func(head string, list []string) {
		if len(list) > 0 {
			parts = append(parts, head+"\n"+listed(list))
		}
	}
	part(cutText, off)
	part("These steps have a result, also if the conversation does not show it:", r.pause.finished)
	part("These steps did not run, whatever the conversation says about them. Do them now if they are still needed:", not)
	part(wire.EndedText, r.pause.ended)
	r.tell(wire.Event{Kind: wire.Turned, Turn: spent})
	r.tell(wire.Event{Kind: wire.Stopped, Text: "Workmate is being updated", Cut: wire.CutUpdate, Detail: strings.Join(parts, "\n\n"), Asks: r.keepAsks()})
}

// cutOff names all that runs when it is cut off. The caller holds the lock.
func (r *run) cutOff() (out []string) {
	list := append(r.long(), r.going()...)
	inorder.SortStable(list, func(a, b wire.Step) int { return cmp.Compare(a.Since, b.Since) })
	for _, x := range list {
		switch x.Kind {
		case wire.StepQuestion: // of a step that is in the list itself
		case wire.StepHelper:
			out = append(out, named("A helper", x.Text))
		case wire.StepBackground:
			out = append(out, named("In the background", x.Text))
		default:
			out = append(out, named(x.Tool, x.Text))
		}
	}
	return out
}

// ran reports whether a step may have done something. What only reads did not, and a
// tool of Workmate that still asks did not either. The caller holds the lock.
func (r *run) ran(x *step) bool {
	if x.state != stepGoes || wire.Reads(x.tool) {
		return false
	}
	return !strings.HasPrefix(x.tool, ownTools) || slices.ContainsFunc(r.going(), func(y wire.Step) bool { return y.ID == x.id })
}

func listed(list []string) string {
	more := len(list) - mostTold
	if more > 0 {
		list = list[more:]
	}
	out := "- " + strings.Join(list, "\n- ")
	if more > 0 {
		out = fmt.Sprintf("(%d earlier ones are left out)\n", more) + out
	}
	return out
}

func named(tool, text string) string {
	tool = strings.TrimPrefix(tool, ownTools)
	if text = strings.Join(strings.Fields(text), " "); text == "" {
		return tool
	}
	return tool + ": " + cut(text, 300)
}

// ---- What a command left running ----

// lookAll is lookLeft for each of these, without a lock.
func lookAll(list []*run) {
	var wg sync.WaitGroup
	for _, r := range list {
		wg.Go(r.lookLeft)
	}
	wg.Wait()
}

// lookLeft looks whether what a command may have left running is still there. That
// command has ended, so without a new program nothing of it runs, whatever else goes on.
func (r *run) lookLeft() {
	r.mu.Lock()
	x := r.pause.left
	look := x != nil && x.before != nil && r.stdin != nil && time.Since(x.looked) > cmp.Or(r.host.Looks, lookEvery)
	if look {
		x.looked = time.Now()
	}
	r.mu.Unlock()
	if !look {
		return
	}
	now, ok := r.programs()
	if !ok {
		return
	}
	for id := range now {
		if !x.before[id] {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pause.left == x {
		r.pause.left = nil
	}
}

// inside lists the programs in a sandbox, but not itself.
const inside = `: workmate-left; for p in /proc/[0-9]*; do c=$(tr '\0' ' ' <"$p/cmdline") 2>/dev/null; case "$c" in ''|*workmate-left*) ;; *) echo "${p#/proc/}";; esac; done`

// programs lists all that the agent started and that still runs, by number.
func (r *run) programs() (map[int]bool, bool) {
	if r.box == nil {
		return r.group.programs()
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookTime)
	defer cancel()
	c, err := r.box.Agent(ctx, "/", nil, "sh", "-c", inside)
	if err != nil {
		return nil, false
	}
	b, err := c.Output()
	if err != nil {
		return nil, false
	}
	out := map[int]bool{}
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil {
			out[n] = true
		}
	}
	return out, len(out) > 0
}

// ---- Claude Code ----

const ownTools = "mcp__workmate__"

// keepsList is the tool of Workmate for the list of steps of a session.
const keepsList = "keep_tasks"

// starts reports whether a tool begins long work.
func starts(tool string, input json.RawMessage) bool {
	var in struct {
		Behind bool `json:"run_in_background"`
	}
	json.Unmarshal(input, &in)
	return in.Behind || slices.Contains([]string{subagentTool, "Monitor", "Workflow"}, tool)
}

// hook is asked before each tool. It keeps where a command will run, and lets the
// tool go on to the question whether it may, unless there is an update.
func (c *claude) hook(l line, emit func(wire.Event)) {
	if l.Request.Hook == afterSummary {
		c.shortened(l)
		return
	}
	r, id := c.r, l.Request.ToolID
	var in struct {
		Dir   string          `json:"cwd"`
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
		Agent string          `json:"agent_id"`
	}
	if l.Request.Hook == where && json.Unmarshal(l.Request.Input, &in) == nil && id != "" {
		if r.box == nil && slices.Contains([]string{"Bash", "PowerShell", "Monitor"}, in.Tool) && filepath.IsAbs(in.Dir) {
			if c.at == nil || len(c.at) > 200 { // of commands that had no question
				c.at = map[string]string{}
			}
			c.at[id] = in.Dir
		}
		if in.Tool != "" {
			c.show(id, in.Tool, in.Input, r.outer(in.Agent, ""), emit)
			r.of(id, in.Agent)
		}
	}
	out, says := map[string]any{}, map[string]any{"hookEventName": "PreToolUse"}
	if r.host.stage.Load() == gathers && starts(in.Tool, in.Input) {
		says["permissionDecision"], says["permissionDecisionReason"] = "deny", notNow
	} else if r.hold(l.RequestID, id, l.raw) {
		return
	}
	if in.Agent == "" { // else a helper would hear it
		if text := r.news(); text != "" {
			says["additionalContext"] = text
		}
	}
	if len(says) > 1 {
		out["hookSpecificOutput"] = says
	}
	r.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": l.RequestID, "response": out}})
}

// taskLine is what Claude Code says about something that goes on.
type taskLine struct {
	ID     string `json:"task_id"`
	Use    string `json:"tool_use_id"`
	Kind   string `json:"task_type"`
	Text   string `json:"description"`
	Parent string `json:"parent_task_id"`
	Behind bool   `json:"is_backgrounded"`
	Status string `json:"status"`
	Patch  struct {
		Status string `json:"status"`
		Behind bool   `json:"is_backgrounded"`
	} `json:"patch"`
	Tasks []taskLine `json:"tasks"`
}

// of keeps which helper a step belongs to.
func (r *run) of(id, helper string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x := r.pause.steps[id]; x != nil && helper != "" {
		x.helper = helper
	}
}

// outer finds the step that began a helper, or the outermost one around it. The
// helper is known by its own name, or by the use of the tool that started it.
func (r *run) outer(helper, use string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := &r.pause
	t := p.tasks[helper]
	for _, x := range p.tasks {
		if t == nil && use != "" && x.use == use {
			t = x
		}
	}
	for n := 0; t != nil && n < 20; n++ { // what the agent says could go round
		use, t = t.use, p.tasks[t.parent]
	}
	if x := p.steps[use]; x != nil && x.outer != "" {
		return x.outer
	}
	return use
}

// tasks follows what goes on beside the conversation.
func (c *claude) tasks(subtype string, raw []byte, emit func(wire.Event)) {
	if !strings.HasPrefix(subtype, "task_") && subtype != "background_tasks_changed" {
		return
	}
	var l taskLine
	json.Unmarshal(raw, &l)
	r := c.r
	var over []string // steps of a helper that ended
	good := cmp.Or(l.Status, l.Patch.Status) == "completed"
	defer func() { // without the lock
		for _, id := range over {
			delete(c.shells, id)
			emit(wire.Event{Kind: wire.Result, ID: id, OK: good, Text: "The helper that did this has ended. It did not say how this step went."})
		}
	}()
	r.mu.Lock()
	defer r.mu.Unlock()
	p, now := &r.pause, time.Now()
	add := func(x taskLine, behind bool) {
		t := p.tasks[x.ID]
		if t == nil {
			t = &task{id: x.ID, kind: wire.StepBackground, text: x.Text, since: now, output: output{sign: now}}
			if strings.HasSuffix(x.Kind, "_agent") {
				t.kind = wire.StepHelper
			}
			if p.tasks == nil {
				p.tasks = map[string]*task{}
			}
			p.tasks[x.ID] = t
		}
		t.use, t.parent = cmp.Or(x.Use, t.use), cmp.Or(x.Parent, t.parent)
		if s := p.steps[t.use]; s != nil && s.text != "" && t.kind != wire.StepHelper {
			t.text = s.text // the command says more than what the model calls it
		}
		t.behind = behind // that it is still on the list is no sign of life
	}
	switch subtype {
	case "task_started":
		add(l, l.Behind)
	case "task_progress":
		if t := p.tasks[l.ID]; t != nil {
			t.sign = now
		}
	case "task_updated", "task_notification":
		if slices.Contains([]string{"completed", "failed", "killed", "stopped"}, cmp.Or(l.Status, l.Patch.Status)) {
			over = p.gone(l.ID)
		} else if t := p.tasks[l.ID]; t != nil {
			t.behind, t.sign = t.behind || l.Patch.Behind, now
		}
	case "background_tasks_changed": // all of them, each time
		is := map[string]bool{}
		for _, x := range l.Tasks {
			is[x.ID] = true
			add(x, true)
		}
		for id, t := range p.tasks {
			if t.behind && !is[id] {
				over = append(over, p.gone(id)...)
			}
		}
	}
}

// gone forgets a task, and lists the steps of a helper that have no result. Claude
// Code does not send those of a helper inside a helper, so they count as ended.
func (p *pausing) gone(id string) (over []string) {
	t := p.tasks[id]
	if t == nil {
		return nil
	}
	delete(p.tasks, id)
	for _, x := range p.steps {
		if x.helper == id || t.use != "" && x.parent == t.use {
			over = append(over, x.id)
		}
	}
	return over
}

// ---- Codex ----

// endCommand ends a command that goes on beside the conversation. Codex has
// another name for it there, so it is asked first.
func (c *codex) endCommand(item string) error {
	if c.ends == nil {
		c.ends = map[string]bool{}
	}
	c.ends[item] = true
	return c.call(listCommands, map[string]any{"threadId": c.thread})
}

// askCommands asks which commands still go on, if there are any after the turn: of
// one that ended with a turn that was stopped, nobody tells that. The caller holds
// the lock.
func (c *codex) askCommands() {
	if c.thread != "" && len(c.r.pause.steps) > 0 {
		c.call(listCommands, map[string]any{"threadId": c.thread})
	}
}

// onlyThose forgets the commands that do not go on any more. The caller holds the lock.
func (c *codex) onlyThose(list []codexCommand) {
	if c.r.begun { // the list does not have those that a turn waits for
		return
	}
	maps.DeleteFunc(c.r.pause.steps, func(id string, x *step) bool {
		over := x.tool == "Command" && !slices.ContainsFunc(list, func(y codexCommand) bool { return y.Item == id })
		if over {
			c.r.pause.leaves(x)
		}
		return over
	})
}

const listCommands = "thread/backgroundTerminals/list"

// endThose ends the commands that were asked. The caller holds the lock.
func (c *codex) endThose(list []codexCommand) {
	for _, x := range list {
		if c.ends[x.Item] {
			c.call("thread/backgroundTerminals/terminate", map[string]any{"threadId": c.thread, "processId": x.Process})
		}
	}
	clear(c.ends)
}

type codexCommand struct {
	Item    string `json:"itemId"`
	Process string `json:"processId"`
}
