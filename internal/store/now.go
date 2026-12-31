package store

import (
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/wire"
)

// What a session does now, for the page. It comes from the steps on disk, so it
// is also there after a restart and for sessions from before.

// The row of a session goes to every page at each step, so it has to stay small.
const (
	maxSubs = 20
	maxLine = 120 // characters
	maxName = 80

	maxNames = 4 << 10 // bytes that the names of checks take, of all pull requests together
)

// doing is the turn that goes on, or the last one.
type doing struct {
	now   *wire.Now // without what show fills in; nil before the first turn
	turns int       // session.turns at the step before
	open  []opened  // steps without a result that began no subagent of the session, the newest last
	subs  []wire.Sub
	more  int    // subagents that ended and that nobody has to see any more
	batch int64  // place of the first of the subagents that run at the same time
	tells bool   // the app says of which subagent a step is
	said  string // the last answer
	kept  bool   // the list of steps was kept in it
}

// going reports whether that turn goes on.
func (d *doing) going() bool { return d.now != nil && d.now.Ended == 0 }

type opened struct {
	id, tool, text string
	parent         string // the subagent that it is of
	at, seq        int64
}

// keepNow comes after all else in apply.
func (s *session) keepNow(ev wire.Event) {
	d := &s.does
	began, was := d.turns == 0 && s.turns > 0, d.turns
	d.turns = s.turns
	switch ev.Kind {
	case wire.Got:
		if !began {
			return
		}
		s.did = *d // for a turn that turns out to bring nothing
		if cut := s.now != nil && s.now.msg.Cut != ""; cut && d.now != nil {
			d.now = &wire.Now{Since: d.now.Since}
		} else {
			*d = doing{turns: s.turns, now: &wire.Now{Since: ev.At}}
			if msg := s.now.msg; !slices.ContainsFunc(s.back, func(b givenBack) bool { return b.msg.Seq == msg.Seq }) { // else no turn began
				s.turnBegins(msg, ev.Seq, &s.did)
			}
		}
	case wire.Read:
		if began && !d.going() { // else it joined what the agent did by itself, and that goes on
			was := *d
			*d = doing{turns: s.turns, now: &wire.Now{Since: ev.At}}
			s.turnBegins(s.now.msg, ev.Seq, &was)
		}
	case wire.Text, wire.Tool:
		if ev.Tool == wire.Self {
			return
		}
		// The agent can begin a turn by itself, for example when a command in the
		// background ended. No message comes before that. A result alone still
		// belongs to the turn that ended.
		alone := s.turns == 0 && d.now != nil && d.now.Ended != 0
		if alone {
			*d = doing{now: &wire.Now{Since: ev.At}}
		}
		if ev.Kind == wire.Text {
			if d.said = ev.Text; !alone {
				return
			}
		} else if d.now == nil {
			return
		} else {
			d.begin(ev, s.stepNow())
		}
	case wire.Result:
		d.result(ev)
	case wire.Done, wire.Stopped:
		d.end(ev, was > 0)
		if s.turns > 0 { // an older app took the next message already
			*d = doing{turns: s.turns, now: &wire.Now{Since: ev.At}}
		}
	case wire.Quiet: // the row says again what it said before that turn
		if s.sum.Shown != 0 {
			*d = s.did
			d.turns = s.turns
		}
	case wire.Ask, wire.Answer, wire.Archive, wire.User:
	default:
		return
	}
	s.sum.Now = nil
	// What was put away does not have to tell each page what it did.
	if d.now != nil && !s.sum.Archived {
		s.sum.Now = d.show(s.asks)
	}
}

// stepNow is the text of the step that is busy, if exactly one is.
func (s *session) stepNow() string {
	if s.sum.List == nil || s.sum.List.Shut {
		return ""
	}
	text, n := "", 0
	for _, t := range s.sum.Tasks {
		if t.State == "busy" {
			text, n = t.Text, n+1
		}
	}
	if n != 1 {
		return ""
	}
	return text
}

// begin takes a new step. During is the step of the list that is busy, for a subagent.
func (d *doing) begin(ev wire.Event, during string) {
	d.tells = d.tells || ev.Parent != ""
	if ev.Tool != wire.Subagent || ev.Parent != "" { // one inside a subagent is a step of that
		d.drop(ev.ID)
		d.open = append(d.open, opened{ev.ID, ev.Tool, said(ev), ev.Parent, ev.At, ev.Seq})
		return
	}
	if slices.ContainsFunc(d.subs, func(x wire.Sub) bool { return x.ID == ev.ID }) {
		return
	}
	if d.running() == 0 {
		d.batch = ev.Seq
	}
	d.subs = append(d.subs, wire.Sub{ID: ev.ID, Name: short(ev.Text, maxName), State: wire.SubRunning, Since: ev.At, For: during})
}

func (d *doing) result(ev wire.Event) {
	d.drop(ev.ID)
	i := slices.IndexFunc(d.subs, func(x wire.Sub) bool { return x.ID == ev.ID && x.State == wire.SubRunning })
	if i < 0 {
		return
	}
	x := &d.subs[i]
	x.State, x.Ended, x.Said = wire.SubDone, ev.At, short(strings.TrimLeft(ev.Text, "#*->` \r\n\t"), maxLine)
	if !ev.OK {
		x.State = wire.SubFailed
	}
	// What it still had open ended with it. An older app does not say of whom a
	// step is, so there all that began under these subagents ends with the last.
	last := !d.tells && d.running() == 0
	d.open = slices.DeleteFunc(d.open, func(o opened) bool { return o.parent == ev.ID || last && o.seq > d.batch })
	d.trim()
}

// end is that of a turn, or of a message that never had one.
func (d *doing) end(ev wire.Event, turn bool) {
	if d.now == nil {
		d.now = &wire.Now{Since: ev.At}
	}
	now := *d.now
	if d.now = &now; turn || now.Ended == 0 {
		now.Ended = ev.At
	}
	if now.Text = short(ev.Text, maxLine); now.Text == "" {
		now.Text = short(d.said, maxLine)
	}
	d.open, d.said = nil, ""
	for i := range d.subs {
		if x := &d.subs[i]; x.State == wire.SubRunning {
			x.State, x.Ended = wire.SubStopped, ev.At
		}
	}
	d.trim()
}

func (d *doing) drop(id string) {
	d.open = slices.DeleteFunc(d.open, func(o opened) bool { return o.id == id })
}

func (d *doing) running() (n int) {
	for _, x := range d.subs {
		if x.State == wire.SubRunning {
			n++
		}
	}
	return n
}

// trim forgets who ended so long ago that it can never show again.
func (d *doing) trim() {
	over := len(d.subs) - d.running() - maxSubs
	if over <= 0 {
		return
	}
	d.more += over
	d.subs = slices.DeleteFunc(d.subs, func(x wire.Sub) bool {
		if x.State == wire.SubRunning || over == 0 {
			return false
		}
		over--
		return true
	})
}

// show makes a new one each time, because the row before it can still be on its
// way to a page.
func (d *doing) show(asks map[string]wire.Event) *wire.Now {
	now := *d.now
	// The newest step of each, and before that its newest question. What is of no
	// subagent at work counts as of the session itself, so a question always shows.
	steps, questions := map[string]opened{}, map[string]opened{}
	put := func(to map[string]opened, o opened) {
		if !slices.ContainsFunc(d.subs, func(x wire.Sub) bool { return x.ID == o.parent && x.State == wire.SubRunning }) {
			o.parent = ""
		}
		if o.seq >= to[o.parent].seq {
			to[o.parent] = o
		}
	}
	for _, o := range d.open {
		put(steps, o)
	}
	for _, a := range asks {
		put(questions, opened{a.ID, a.Tool, said(a), a.Parent, a.At, a.Seq})
	}
	does := func(of string) (o opened, asks bool) {
		if o, asks = questions[of]; !asks {
			o = steps[of]
		}
		return o, asks
	}
	if o, _ := does(""); o.at != 0 { // else it keeps what it said at the end
		now.Tool, now.Text, now.From = o.tool, o.text, o.at
	}
	// All that run come first, then the newest of the others.
	var ended []wire.Sub
	for _, x := range d.subs {
		if x.State == wire.SubRunning {
			o, asks := does(x.ID)
			if x.Tool, x.Text, x.From = o.tool, short(o.text, maxName), o.at; asks {
				x.State = wire.SubAsking
			}
			now.Subs = append(now.Subs, x)
		} else {
			ended = append(ended, x)
		}
	}
	slices.Reverse(ended)
	now.Subs = append(now.Subs, ended...)
	if len(now.Subs) > maxSubs {
		now.Subs = now.Subs[:maxSubs:maxSubs]
	}
	now.More = d.more + len(d.subs) - len(now.Subs)
	return &now
}

// said is what a step works on. For a command that is what the agent says it is
// for, as on the page.
func said(ev wire.Event) string {
	if ev.Tool == "Bash" || ev.Tool == "PowerShell" {
		if _, why, ok := strings.Cut(ev.Detail, "\ndescription: "); ok {
			if why, _, _ = strings.Cut(why, "\n"); why != "" {
				return short(why, maxLine)
			}
		}
	}
	return short(ev.Text, maxLine)
}

// short makes one line of at most max characters, and not many more bytes than
// that on its way to a page: a character can take six of them.
func short(text string, max int) string {
	if most := 40 * max; len(text) > most { // the rest can never show
		text = text[:most]
	}
	text = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(text, ""), func(r rune) bool {
		return unicode.IsSpace(r) || !unicode.IsPrint(r)
	}), " ")
	n, size, cut := 0, 0, 0 // cut is where there is still room for the sign that it goes on
	for i, r := range text {
		if n++; n <= max && size <= max*5/4-len("…") {
			cut = i
		}
		if size += inJSON(r); n > max || size > max*5/4 {
			return strings.TrimRight(text[:cut], " ") + "…"
		}
	}
	return text
}

// inJSON is how many bytes a character that can be printed takes there.
func inJSON(r rune) int {
	switch r {
	case '<', '>', '&':
		return 6
	case '"', '\\':
		return 2
	}
	return utf8.RuneLen(r)
}

// fitting gives pull requests of which the names of the checks take at most
// maxNames bytes together. The others only count. Each gets as much as the next, and
// what needs attention comes first in each.
func fitting(list []wire.PR) []wire.PR {
	left, out := maxNames, slices.Clone(list)
	for i := range out {
		out[i].Runs = nil
	}
	for n, more := 0, true; more; n++ {
		more = false
		for i, p := range list {
			if n >= len(p.Runs) || len(out[i].Runs) < n {
				continue
			}
			size := len(`{"name":"","state":""},`) + len(p.Runs[n].State)
			for _, r := range p.Runs[n].Name {
				size += inJSON(r)
			}
			if size <= left {
				left -= size
				out[i].Runs = append(out[i].Runs, p.Runs[n])
				more = true
			}
		}
	}
	for i, p := range list {
		out[i].More += len(p.Runs) - len(out[i].Runs)
	}
	return out
}

// timed gives each task its times, by comparing with the list before it.
func timed(old, list []wire.Task, at int64) []wire.Task {
	old, list = slices.Clone(old), slices.Clone(list)
	for i := range list {
		t := &list[i]
		t.Since, t.MS = at, 0
		j := slices.IndexFunc(old, func(o wire.Task) bool { return o.Text == t.Text })
		if j < 0 {
			continue
		}
		was := old[j]
		old = slices.Delete(old, j, j+1) // two can have the same text
		if t.MS = was.MS; was.State == t.State {
			t.Since = was.Since
		} else if was.State == "busy" {
			t.MS += max(at-was.Since, 0)
		}
	}
	return list
}

// ---- The list of steps ----

// shutList is a list that a message made one line: which one, and the place of the step with it.
type shutList struct{ id, at int64 }

// keepsList decides which list this is. It is the one of before if that was kept in this turn too, or
// if they have a text in common. It goes by the steps alone, so it says the same when it reads them again.
func (s *session) keepsList(ev wire.Event) {
	list, old, d := s.sum.List, s.sum.Tasks, &s.does
	s.sum.Tasks, s.listed = timed(old, ev.Tasks, ev.At), ev.Seq
	if len(ev.Tasks) == 0 {
		s.sum.Tasks, s.sum.List = nil, nil
		return
	}
	going := d.going()
	same := list != nil && (going && d.kept || slices.ContainsFunc(ev.Tasks, func(t wire.Task) bool {
		return slices.ContainsFunc(old, func(o wire.Task) bool { return o.Text == t.Text })
	}))
	d.kept = d.kept || going
	if !same {
		s.sum.List = &wire.List{ID: ev.Seq}
		return
	}
	maps.DeleteFunc(s.closed, func(_ int64, x shutList) bool { return x.id == list.ID })
	s.sum.List = &wire.List{ID: list.ID}
}

// turnBegins makes the list one line if this message, with which a turn begins at a place, is one of a
// person or of another session. Was is the turn before it. That of a lead that is not finished stays: it
// is the goal that it works on.
func (s *session) turnBegins(msg wire.Event, at int64, was *doing) {
	list := s.sum.List
	if list == nil {
		return
	}
	if !was.going() && s.listed > s.ended { // it is of this turn: the app tells of both on two ways
		s.does.kept = true
		return
	}
	if list.Shut || msg.Kind != wire.User || msg.Cut != "" || msg.By == wire.Self || msg.ByWorkmate() ||
		s.sum.Role == wire.Lead && slices.ContainsFunc(s.sum.Tasks, func(t wire.Task) bool { return t.State != "done" }) {
		return
	}
	s.sum.List = &wire.List{ID: list.ID, Shut: true}
	if s.closed == nil {
		s.closed = map[int64]shutList{}
	}
	s.closed[msg.Seq], s.closed[at] = shutList{list.ID, s.listed}, shutList{list.ID, s.listed}
}

// Closes gives the list that a message made one line, as it was then, by the place of that message or
// of the step with which its turn began. It gives nothing if there is none, or if that list went on.
func (s *Store) Closes(id string, seq int64) (*wire.ShutList, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	x, is := ses.closed[seq]
	if !is || ses.gone {
		return nil, nil
	}
	f, err := os.Open(ses.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	evs, err := ses.read(f, nil, x.at-1, x.at)
	if err != nil || len(evs) == 0 {
		return nil, err
	}
	list := evs[0].Tasks
	for i := range list { // what an app says of these does not count
		list[i].Since, list[i].MS = 0, 0
	}
	return &wire.ShutList{ID: x.id, Tasks: list}, nil
}
