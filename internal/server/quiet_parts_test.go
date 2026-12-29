package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Many points of the rule guard each other: what one lets through is held by the next. So each part is
// also tried by itself here, on something that is good but for that part.

func goodTurn() store.Ended {
	msg := wire.Event{Seq: 3, Kind: wire.User, ID: "m", From: "k", By: "Workmate", Fine: true, About: 5, Threads: []string{"k"}}
	return store.Ended{Msg: msg, Shown: 2, Rested: true, Steps: []wire.Event{
		{Seq: 4, Kind: wire.Got, ID: "user:3", OK: true},
		{Seq: 5, Kind: wire.Text, Text: "I look."},
		{Seq: 6, Kind: wire.Tool, ID: "a", Tool: own + "read_session"},
		{Seq: 7, Kind: wire.Result, ID: "a", OK: true},
		{Seq: 8, Kind: wire.User, From: "x", By: "Workmate"},
		{Seq: 9, Kind: wire.Tool, ID: "b", Tool: own + nothingForUser},
		{Seq: 10, Kind: wire.Result, ID: "b", OK: true},
		{Seq: 11, Kind: wire.Turned, Turn: &wire.Turn{Out: 5}},
		{Seq: 12, Kind: wire.Done, MS: 9},
	}}
}

func TestEachPartOfTheRuleOnATurn(t *testing.T) {
	if !turnQuiet(goodTurn()) {
		t.Fatal("a good one shows")
	}
	msg := func(change func(*wire.Event)) func(*store.Ended) { return func(e *store.Ended) { change(&e.Msg) } }
	step := func(i int, change func(*wire.Event)) func(*store.Ended) {
		return func(e *store.Ended) { change(&e.Steps[i]) }
	}
	put := func(ev wire.Event) func(*store.Ended) {
		return func(e *store.Ended) { e.Steps = slices.Insert(e.Steps, 2, ev) }
	}
	for name, change := range map[string]func(*store.Ended){
		"the message is not fine":          msg(func(m *wire.Event) { m.Fine = false }),
		"it is no message":                 msg(func(m *wire.Event) { m.Kind = wire.Compact }),
		"a person wrote it":                msg(func(m *wire.Event) { m.From = "" }),
		"it goes on after a cut":           msg(func(m *wire.Event) { m.Cut = "update" }),
		"it came from another place":       msg(func(m *wire.Event) { m.Via = "x" }),
		"it answers a choice":              msg(func(m *wire.Event) { m.Answers = &wire.AnswerTo{ID: "c1"} }),
		"it is sent again":                 msg(func(m *wire.Event) { m.Again = 2 }),
		"it is about nothing":              msg(func(m *wire.Event) { m.About = 0 }),
		"a wait for a limit":               msg(func(m *wire.Event) { m.Waits = 2 }),
		"checks that failed":               msg(func(m *wire.Event) { m.Faults = []wire.Fault{{}} }),
		"something under it":               msg(func(m *wire.Event) { m.Under = []wire.Ending{{}} }),
		"a file with it":                   msg(func(m *wire.Event) { m.Files = []wire.File{{}} }),
		"a step that nobody can read":      step(1, func(ev *wire.Event) { ev.Raw = []byte("{}") }),
		"a step of a subagent":             step(1, func(ev *wire.Event) { ev.Parent = "x" }),
		"a step alone":                     step(1, func(ev *wire.Event) { ev.Alone = true }),
		"a step in the background":         step(1, func(ev *wire.Event) { ev.Behind = true }),
		"it does not begin with the begin": func(e *store.Ended) { e.Steps = e.Steps[1:] },
		"a second message in it":           put(wire.Event{Kind: wire.Got, ID: "user:9", OK: true}),
		"a second end in it":               put(wire.Event{Kind: wire.Done}),
		"no end":                           func(e *store.Ended) { e.Steps = e.Steps[:len(e.Steps)-1] },
		"a text of a tool":                 step(1, func(ev *wire.Event) { ev.Tool = "x" }),
		"a text that asks":                 step(1, func(ev *wire.Event) { ev.Text = "Shall I?" }),
		"another tool of Workmate":         step(2, func(ev *wire.Event) { ev.Tool = own + "start_session" }),
		"another tool":                     step(2, func(ev *wire.Event) { ev.Tool = "Bash" }),
		"the name alone":                   step(2, func(ev *wire.Event) { ev.Tool = "read_session" }),
		"a tool of somebody else":          step(2, func(ev *wire.Event) { ev.Tool = "mcp__other__read_session" }),
		"a tool that Workmate has not":     step(2, func(ev *wire.Event) { ev.Tool = own + "Read" }),
		"a tool without a name":            step(2, func(ev *wire.Event) { ev.ID = "" }),
		"the same tool twice":              step(5, func(ev *wire.Event) { ev.ID = "a" }),
		"a tool that failed":               step(3, func(ev *wire.Event) { ev.OK = false }),
		"what came of no tool":             step(3, func(ev *wire.Event) { ev.ID = "x" }),
		"a tool that goes on":              put(wire.Event{Kind: wire.Tool, ID: "c", Tool: "Read"}),
		"nothing said so":                  step(5, func(ev *wire.Event) { ev.Tool = "Read" }),
		"a person writes in between":       step(4, func(ev *wire.Event) { ev.From, ev.By = "", "phone" }),
		"something goes on in between":     step(4, func(ev *wire.Event) { ev.Cut = "limit" }),
		"it does not say what it took":     step(7, func(ev *wire.Event) { ev.Turn = nil }),
		"it was stopped":                   step(7, func(ev *wire.Event) { ev.Turn.Halted = true }),
		"it began by itself":               step(7, func(ev *wire.Event) { ev.Turn.Own = true }),
		"another model worked too":         step(7, func(ev *wire.Event) { ev.Turn.Others = []string{"x"} }),
		"it ended with an error":           step(8, func(ev *wire.Event) { ev.Text = "The agent stopped" }),
		"it was cut off":                   step(8, func(ev *wire.Event) { ev.Cut = "limit" }),
		"a kind that is not known":         put(wire.Event{Kind: "later"}),
	} {
		e := goodTurn()
		if change(&e); turnQuiet(e) {
			t.Errorf("%s: it does not show", name)
		}
	}
}

func TestEachPartOfTheRuleOnAReport(t *testing.T) {
	me := wire.Session{ID: "b", Role: wire.Coordinator}
	thread := func() wire.Session {
		return wire.Session{ID: "k", State: wire.Idle, Asker: "b", Ended: 9, Tasks: []wire.Task{{State: "todo"}, {State: "busy"}, {State: "done"}},
			PRs: []wire.PR{{State: wire.Draft}, {State: wire.Review, Checks: wire.ChecksRunning}, {State: wire.Approved, Checks: wire.ChecksPassed, Merge: wire.MergeReady}, {State: wire.Merged}}}
	}
	if !threadFine(me, thread()) {
		t.Fatal("a good thread is not fine")
	}
	for name, change := range map[string]func(*wire.Session){
		"private":                       func(x *wire.Session) { x.Own = true },
		"at work":                       func(x *wire.Session) { x.State = wire.Running },
		"failed":                        func(x *wire.Session) { x.State = wire.Failed },
		"it never ended":                func(x *wire.Session) { x.Ended = 0 },
		"somebody else asked last":      func(x *wire.Session) { x.Asker = "" },
		"it is only looked at":          func(x *wire.Session) { x.Aside = true },
		"a person wrote":                func(x *wire.Session) { x.Wrote = true },
		"at a limit":                    func(x *wire.Session) { x.Limit = &wire.AtLimit{} },
		"cut off":                       func(x *wire.Session) { x.Cut = true },
		"it waits for an update":        func(x *wire.Session) { x.Parked = true },
		"it makes a summary":            func(x *wire.Session) { x.Compacting = true },
		"stopped":                       func(x *wire.Session) { x.Halter = "phone" },
		"a message that was not done":   func(x *wire.Session) { x.Undone = []wire.Undone{{}} },
		"a task that is stuck":          func(x *wire.Session) { x.Tasks[0].State = "stuck" },
		"a pull request that is closed": func(x *wire.Session) { x.PRs[0].State = wire.Closed },
		"checks that failed":            func(x *wire.Session) { x.PRs[1].Checks = wire.ChecksFailed },
		"a conflict":                    func(x *wire.Session) { x.PRs[2].Merge = "conflict" },
	} {
		x := thread()
		if change(&x); threadFine(me, x) {
			t.Errorf("a thread, %s: it is fine", name)
		}
	}

	r := func() ending { return ending{supervisor: "b", about: 4, upto: 9, work: thread(), said: "All is well."} }
	if !saysFine(me, r(), wire.Event{}) {
		t.Fatal("a good report is not fine")
	}
	for name, change := range map[string]func(*ending, *wire.Session, *wire.Event){
		"to no coordinator":        func(_ *ending, me *wire.Session, _ *wire.Event) { me.Role = wire.Lead },
		"it waits":                 func(r *ending, _ *wire.Session, _ *wire.Event) { r.wait = 3 },
		"about nothing":            func(r *ending, _ *wire.Session, _ *wire.Event) { r.about = 0 },
		"deleted":                  func(r *ending, _ *wire.Session, _ *wire.Event) { r.gone = true },
		"with a reason":            func(r *ending, _ *wire.Session, _ *wire.Event) { r.why = "stopped" },
		"with a reply":             func(r *ending, _ *wire.Session, _ *wire.Event) { r.turns = []turnSaid{} },
		"with something left out":  func(r *ending, _ *wire.Session, _ *wire.Event) { r.left = []leftStep{{}} },
		"with something under it":  func(_ *ending, _ *wire.Session, ev *wire.Event) { ev.Under = []wire.Ending{{}} },
		"with checks that failed":  func(_ *ending, _ *wire.Session, ev *wire.Event) { ev.Faults = []wire.Fault{{}} },
		"with a message about it ": func(r *ending, _ *wire.Session, _ *wire.Event) { r.work.Ended = 0 },
	} {
		me, r, ev := me, r(), wire.Event{}
		if change(&r, &me, &ev); saysFine(me, r, ev) {
			t.Errorf("a report, %s: it is fine", name)
		}
	}
}

func TestEachPartOfTheRuleOnAStepOfWork(t *testing.T) {
	me, plain, lead := wire.Session{ID: "b", Role: wire.Coordinator}, wire.Session{ID: "k"}, wire.Session{ID: "k", Role: wire.Lead}
	task := wire.Event{Kind: wire.User, From: "b", Text: "Go on?"}
	with := func(ev wire.Event, change func(*wire.Event)) wire.Event { change(&ev); return ev }
	land := func(x wire.Land) wire.Event { return wire.Event{Kind: wire.Landing, Landing: &x} }
	for name, c := range map[string]struct {
		x    wire.Session
		ev   wire.Event
		want bool
	}{
		"its task":                       {plain, task, true},
		"a task of another session":      {plain, with(task, func(ev *wire.Event) { ev.From = "z" }), false},
		"a message of a person":          {plain, with(task, func(ev *wire.Event) { ev.From = "" }), false},
		"a report to a lead":             {lead, wire.Event{Kind: wire.User, From: "z", By: "Workmate", About: 5}, true},
		"a report to who leads nobody":   {plain, wire.Event{Kind: wire.User, From: "z", By: "Workmate", About: 5}, false},
		"a person at a lead":             {lead, wire.Event{Kind: wire.User, By: "phone"}, false},
		"what goes on after a cut":       {plain, with(task, func(ev *wire.Event) { ev.Cut = "limit" }), false},
		"a reply":                        {plain, with(task, func(ev *wire.Event) { ev.Via = "b" }), false},
		"an answer to a choice":          {plain, with(task, func(ev *wire.Event) { ev.Answers = &wire.AnswerTo{ID: "c1"} }), false},
		"a private message":              {plain, with(task, func(ev *wire.Event) { ev.Own = true }), false},
		"it begins":                      {plain, wire.Event{Kind: wire.Got, ID: "user:3", OK: true}, true},
		"it waits on the computer":       {plain, wire.Event{Kind: wire.Got, ID: wire.Has + "user:3"}, true},
		"a message that did not arrive":  {plain, wire.Event{Kind: wire.Got, ID: "user:3"}, false},
		"a text":                         {plain, wire.Event{Kind: wire.Text, Text: "Done."}, true},
		"a text that asks":               {plain, wire.Event{Kind: wire.Text, Text: "Which one？"}, false},
		"a yes":                          {plain, wire.Event{Kind: wire.Answer, OK: true}, true},
		"a no":                           {plain, wire.Event{Kind: wire.Answer}, false},
		"an end":                         {plain, wire.Event{Kind: wire.Done, MS: 3}, true},
		"an end with an error":           {plain, wire.Event{Kind: wire.Done, Text: "It broke"}, false},
		"an end at a limit":              {plain, wire.Event{Kind: wire.Done, Cut: "limit"}, false},
		"what it took":                   {plain, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, true},
		"nothing of what it took":        {plain, wire.Event{Kind: wire.Turned}, false},
		"what it took until a stop":      {plain, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, false},
		"another model":                  {plain, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Others: []string{"x"}}}, false},
		"a summary":                      {plain, wire.Event{Kind: wire.Compacted, OK: true}, true},
		"a summary that failed":          {plain, wire.Event{Kind: wire.Compacted}, false},
		"a merge that waits":             {plain, land(wire.Land{State: wire.LandWaits}), true},
		"a merge":                        {plain, land(wire.Land{State: wire.LandMerged}), true},
		"a merge with a word":            {plain, land(wire.Land{State: wire.LandMerged, Why: "x"}), false},
		"a merge that nobody is sure of": {plain, land(wire.Land{State: wire.LandMerged, Unsure: true}), false},
		"a merge with a fault":           {plain, land(wire.Land{State: wire.LandWaits, Fault: true}), false},
		"a merge that did not happen":    {plain, land(wire.Land{State: wire.LandEnded}), false},
		"a merge that was called off":    {plain, land(wire.Land{State: wire.LandCancelled}), false},
		"no merge":                       {plain, wire.Event{Kind: wire.Landing}, false},
		"a tool":                         {plain, wire.Event{Kind: wire.Tool}, true},
		"what nobody can read":           {plain, wire.Event{Kind: wire.Tool, Raw: []byte("{}")}, false},
		"a stop":                         {plain, wire.Event{Kind: wire.Stopped}, false},
		"a file":                         {plain, wire.Event{Kind: wire.Shared}, false},
		"a kind that is not known":       {plain, wire.Event{Kind: "later"}, false},
	} {
		if got := stepFine(me, c.x, c.ev); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestEachPartOfTheRuleOnMerges(t *testing.T) {
	me, good, kid := wire.Session{ID: "b", Role: wire.Coordinator}, wire.Land{State: wire.LandMerged}, wire.Session{ID: "k"}
	private := kid
	private.Own = true
	for name, c := range map[string]struct {
		me    wire.Session
		ended []wire.Land
		have  []wire.Session
		ev    wire.Event
		want  bool
	}{
		"both merged":     {me, []wire.Land{good, good}, []wire.Session{kid}, wire.Event{}, true},
		"of a lead":       {wire.Session{ID: "b", Role: wire.Lead}, []wire.Land{good}, nil, wire.Event{}, false},
		"none":            {me, nil, nil, wire.Event{}, false},
		"with a fault":    {me, []wire.Land{good}, nil, wire.Event{Faults: []wire.Fault{{}}}, false},
		"one not merged":  {me, []wire.Land{good, {State: wire.LandEnded}}, nil, wire.Event{}, false},
		"one with a word": {me, []wire.Land{good, {State: wire.LandMerged, Why: "x"}}, nil, wire.Event{}, false},
		"one not sure":    {me, []wire.Land{good, {State: wire.LandMerged, Unsure: true}}, nil, wire.Event{}, false},
		"one at fault":    {me, []wire.Land{good, {State: wire.LandMerged, Fault: true}}, nil, wire.Event{}, false},
		"one with checks": {me, []wire.Land{good, {State: wire.LandMerged, Failed: []string{"x"}}}, nil, wire.Event{}, false},
		"of private work": {me, []wire.Land{good}, []wire.Session{kid, private}, wire.Event{}, false},
	} {
		if got := landsFine(c.me, c.ended, c.have, c.ev); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// What the server knows beside the steps: of which turn the coordinator said it, about whom it is, and
// whether the end before it needed a person.
func TestEachPartOfTheRuleOfTheServer(t *testing.T) {
	c := newCalm(t)
	turn := func(change func(*store.Ended, *proposal, *readyAt)) *wire.Event {
		e, said, seen := goodTurn(), proposal{turn: 4}, readyAt{end: 2}
		e.Msg.From, e.Msg.Threads = c.kid, []string{c.kid}
		if change != nil {
			change(&e, &said, &seen)
		}
		c.s.mu.Lock()
		c.s.nothing, c.s.ready = map[string]proposal{c.boss: said}, map[string]readyAt{c.boss: seen}
		c.s.mu.Unlock()
		return c.s.hides(c.session(c.boss))(e)
	}
	for name, x := range map[string]struct {
		change func(*store.Ended, *proposal, *readyAt)
		shows  bool
		ready  bool
	}{
		"a good one":                                         {},
		"it said that of another turn":                       {func(_ *store.Ended, p *proposal, _ *readyAt) { p.turn = 3 }, true, false},
		"it said that of no turn":                            {func(_ *store.Ended, p *proposal, _ *readyAt) { p.turn = 0 }, true, false},
		"it asks something in why":                           {func(_ *store.Ended, p *proposal, _ *readyAt) { p.asks = true }, true, false},
		"from a session that is not there":                   {func(e *store.Ended, _ *proposal, _ *readyAt) { e.Msg.From = "x" }, true, false},
		"about a session that is not there":                  {func(e *store.Ended, _ *proposal, _ *readyAt) { e.Msg.Threads = append(e.Msg.Threads, "x") }, true, false},
		"the end before it needed a person":                  {func(_ *store.Ended, _ *proposal, r *readyAt) { r.ready = true }, false, true},
		"nobody could see the end before it":                 {func(e *store.Ended, _ *proposal, _ *readyAt) { e.Rested = false }, false, true},
		"it is not known what the end before was":            {func(_ *store.Ended, _ *proposal, r *readyAt) { r.end = 1 }, true, false},
		"nor if the one that does not show says that it did": {func(e *store.Ended, _ *proposal, r *readyAt) { r.end, e.Hidden, e.Ready = 1, true, true }, true, false},
		"and it says too that nobody was needed":             {func(e *store.Ended, _ *proposal, r *readyAt) { r.end, r.ready, e.Hidden = 1, true, true }, false, false},
	} {
		ev := turn(x.change)
		if (ev == nil) != x.shows || ev != nil && (ev.Quiet.Ready != x.ready || ev.Quiet.First != 4 || ev.Quiet.Last != 12) {
			t.Errorf("%s: %+v", name, ev)
		}
	}
	if strings.Contains(strings.Join(calmTools, " "), "start") {
		t.Error("starting work brings something")
	}
}

// fine says how the server marked the last report that the coordinator got.
func (c *calm) fine() bool {
	c.t.Helper()
	evs := c.steps(c.boss)
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == wire.User && evs[i].About != 0 {
			return evs[i].Fine
		}
	}
	c.t.Fatal("no report")
	return false
}

// goesOn gives the thread more work, once the coordinator answered what it heard.
func (c *calm) goesOn() {
	c.t.Helper()
	c.takes(c.boss)
	c.happen(c.boss, well("It goes on.")...)
	if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.User, ID: store.NewID(), From: c.boss, By: wire.Coordinator, Text: "go on", Account: "c", Model: "m"}); err != nil {
		c.t.Fatal(err)
	}
	c.takes(c.kid)
}

// A report is about all work since the one before it, and not about more. If that is too much to read, it
// is not fine, wherever in it the thing is that counts.
func TestWhatAReportIsAbout(t *testing.T) {
	long, ask := make([]wire.Event, maxFineSteps+10), wire.Event{Kind: wire.Text, Text: "Shall I paint it?"}
	for i := range long {
		long[i] = wire.Event{Kind: wire.Text, Text: "On."}
	}
	for name, x := range map[string]struct {
		play func(*calm)
		want bool
	}{
		"a question that it heard already": {func(c *calm) {
			c.happen(c.kid, append([]wire.Event{ask}, well("I painted it.")...)...)
			if c.fine() {
				c.t.Error("a report with a question is fine")
			}
			c.goesOn()
			c.happen(c.kid, well("I painted it.")...)
		}, true},
		"a question at the begin of very long work": {func(c *calm) {
			c.happen(c.kid, slices.Concat([]wire.Event{ask}, long, well("I painted it."))...)
		}, false},
		"a question at the end of very long work after the first": {func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.goesOn()
			c.happen(c.kid, slices.Concat(long, []wire.Event{ask}, well("I painted it."))...)
		}, false},
		"work after a reply": {func(c *calm) {
			c.must("phone", "POST", "/api/sessions/"+c.kid+"/messages", map[string]any{"text": "blue, please", "via": c.boss})
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.kid)
			c.happen(c.kid, well("I painted it blue.")...)
			c.goesOn()
			c.happen(c.kid, well("I went on.")...)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			if x.play(c); c.fine() != x.want {
				t.Errorf("fine is %v", !x.want)
			}
		})
	}
	// The work went on while the report was made.
	c := newCalm(t)
	if _, err := c.s.store.Append(c.kid, well("I painted it.")...); err != nil { // the server did not hear of it yet
		t.Fatal(err)
	}
	now := c.session(c.kid)
	r := ending{supervisor: c.boss, upto: now.Ended, work: now}
	for _, ev := range c.steps(c.kid) {
		if ev.Kind == wire.User {
			r.about = ev.Seq
		}
	}
	me := c.session(c.boss)
	if !c.s.reportFine(me, r, wire.Event{}) {
		t.Error("a good report is not fine")
	}
	if r.work.Ended--; c.s.reportFine(me, r, wire.Event{}) {
		t.Error("a report about an older end is fine")
	}
}

// Only a coordinator that nobody leads, and that waits for no work, can be ready at an end before the last.
func TestReadyAtTheEndThatShows(t *testing.T) {
	x := wire.Session{ID: "b", Role: wire.Coordinator, State: wire.Idle, Ended: 9, Shown: 5, Ready: true}
	if n := need(x, 0, hush{}, false, false); n == nil || *n != (wire.Need{Kind: wire.NeedReady, Seq: 5}) {
		t.Errorf("%+v", n)
	}
	if n := need(x, 0, hush{}, false, true); n != nil {
		t.Errorf("it waits for work: %+v", n)
	}
	led := x
	led.Asker = "a"
	if n := need(led, 0, hush{}, false, false); n != nil {
		t.Errorf("somebody leads it: %+v", n)
	}
	if x.Ready = false; need(x, 0, hush{}, false, false) != nil {
		t.Error("nobody needed to look before it")
	}
}

// Once an end needed a person, the server keeps that until the next end that shows.
func TestThatAnEndNeededSomebodyStays(t *testing.T) {
	c := newCalm(t)
	saw := func(x wire.Session) readyAt {
		c.s.mu.Lock()
		defer c.s.mu.Unlock()
		c.s.sawReady(x)
		return c.s.ready["x"]
	}
	x := wire.Session{ID: "x", Role: wire.Coordinator, State: wire.Idle, Ended: 5}
	if got := saw(x); got != (readyAt{end: 5}) {
		t.Errorf("%+v", got)
	}
	x.Need = &wire.Need{Kind: wire.NeedReady, Seq: 5}
	if got := saw(x); got != (readyAt{5, true}) {
		t.Errorf("%+v", got)
	}
	x.Need = nil // it waits for work now
	if got := saw(x); got != (readyAt{5, true}) {
		t.Errorf("%+v", got)
	}
	x.Ended = 9
	if got := saw(x); got != (readyAt{end: 9}) {
		t.Errorf("%+v", got)
	}
}
