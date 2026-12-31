package server

import (
	"cmp"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// The diagnosis of a session is made from its own steps when somebody asks for
// it. Nothing is kept twice, and it costs nothing while nobody looks. What
// comes out holds no text of the conversation.

const (
	reportTurns = 100                // at most, in one report
	fleetFor    = 7 * 24 * time.Hour // how far the overview looks back
)

// diagnosis collects the turns of one session.
type diagnosis struct {
	open  []*wire.Diagnosis // messages that have no end yet, in order
	each  func(*wire.Diagnosis)
	took  map[string]bool // messages the computer took
	ids   map[*wire.Diagnosis]string
	names map[string]string // tools that are at work
	asks  map[string]bool
	last  wire.Event // the last message
	full  *wire.Context
	talk  string // the conversation of the agent
	short func(at *wire.Diagnosis, x wire.Shortened)
	was   *wire.Diagnosis // the turn of the last summary, until it is known what went back
	late  bool            // that did not go at once
}

func newDiagnosis(each func(*wire.Diagnosis)) *diagnosis {
	return &diagnosis{each: each, short: func(*wire.Diagnosis, wire.Shortened) {}, took: map[string]bool{}, ids: map[*wire.Diagnosis]string{}, names: map[string]string{}, asks: map[string]bool{}}
}

func (d *diagnosis) add(ev wire.Event) {
	var now *wire.Diagnosis
	if len(d.open) > 0 {
		now = d.open[0]
	}
	switch ev.Kind {
	case wire.User, wire.Compact:
		if ev.Kind == wire.User {
			d.last = ev
		}
		x := &wire.Diagnosis{Seq: ev.Seq, At: ev.At, Account: d.last.Account, Model: d.last.Model, Effort: d.last.Effort, End: wire.EndWorking}
		d.ids[x] = store.CommandID(ev)
		d.open = append(d.open, x)
	case wire.Got:
		d.took[ev.ID] = true
		d.late = true
	case wire.Agent:
		if ev.ID != d.talk { // a new conversation begins with it all
			d.back(wire.Shortened{Not: 1})
		}
		d.talk = ev.ID
	case wire.GaveBack:
		if d.late = d.late || !ev.OK; ev.OK {
			d.back(wire.Shortened{AtOnce: count(!d.late), Late: count(d.late), Chars: utf8.RuneCountInString(ev.Text)})
		}
	case wire.Read: // it joined the turn that goes on, and has no end of its own
		if i := slices.IndexFunc(d.open, func(x *wire.Diagnosis) bool { return d.ids[x] == ev.ID }); i > 0 {
			delete(d.ids, d.open[i])
			d.open = slices.Delete(d.open, i, i+1)
		}
	case wire.TakeBack: // no agent got it
		if i := slices.IndexFunc(d.open, func(x *wire.Diagnosis) bool { return d.ids[x] == ev.ID }); i >= 0 && ev.OK {
			delete(d.ids, d.open[i])
			d.open = slices.Delete(d.open, i, i+1)
		}
	case wire.Tool:
		d.names[ev.ID] = ev.Tool
	case wire.Result:
		name, ok := d.names[ev.ID]
		delete(d.names, ev.ID)
		if ok && now != nil {
			now.Tools = use(now.Tools, wire.ToolUse{Name: name, N: 1, Bad: count(!ev.OK), MS: ev.MS, Max: ev.MS})
		}
	case wire.Ask:
		d.asks[ev.ID] = true
	case wire.Answer:
		if d.asks[ev.ID] && !ev.OK && !ev.Nobody && ev.By != "cancelled" && now != nil {
			now.Refused++
		}
		delete(d.asks, ev.ID)
	case wire.Measured:
		d.full = ev.Context
	case wire.Compacted:
		if !ev.OK || ev.By == "Workmate" { // only the row of a conversation that began anew
			return
		}
		d.back(wire.Shortened{Not: 1})
		if d.was, d.late = now, false; now == nil {
			d.was = &wire.Diagnosis{At: ev.At, Account: d.last.Account, Model: d.last.Model}
		} else {
			now.Compacted++
		}
	case wire.Turned:
		if ev.Turn == nil {
			return
		}
		if ev.Turn.Own { // nobody sent a message for this one
			d.each(&wire.Diagnosis{Seq: ev.Seq, At: ev.At, Account: d.last.Account, Model: d.last.Model, Effort: d.last.Effort, End: wire.EndOK, Turn: ev.Turn, MS: working(ev.Turn), Compacted: 1, Context: d.full})
		} else if now != nil {
			now.Turn = ev.Turn
		}
	case wire.Done, wire.Stopped:
		if now == nil {
			return
		}
		now.MS, now.End = ev.MS, wire.EndOK
		if now.MS == 0 && now.Turn != nil {
			now.MS = working(now.Turn)
		}
		if now.Turn != nil && now.Turn.Halted {
			now.End = wire.EndHalted
		} else if ev.Cut != wire.CutUpdate && (ev.Kind == wire.Stopped || ev.Text != "") {
			now.End, now.Why = wire.EndBad, why(ev, now.Turn != nil)
		}
		// When the agent stops, so do the messages that it already had.
		n := 1
		for ev.Kind == wire.Stopped && ev.Cut != wire.CutUpdate && now.Turn != nil && n < len(d.open) && d.took[d.ids[d.open[n]]] {
			d.open[n].End, d.open[n].Why = now.End, now.Why
			n++
		}
		for _, x := range d.open[:n] {
			d.close(x)
		}
		d.open = d.open[n:]
	}
}

func (d *diagnosis) close(x *wire.Diagnosis) {
	if x.End != wire.EndWorking {
		x.Context = d.full
	}
	delete(d.took, d.ids[x])
	delete(d.ids, x)
	inorder.Sort(x.Tools, func(a, b wire.ToolUse) int { return cmp.Compare(b.MS, a.MS) })
	d.each(x)
}

// back says what went back after the last summary, if that is not known yet.
func (d *diagnosis) back(x wire.Shortened) {
	if d.was != nil {
		x.Times = 1
		d.short(d.was, x)
		d.was = nil
	}
}

// finish hands over what has no end yet.
func (d *diagnosis) finish() {
	d.back(wire.Shortened{Not: 1})
	for _, x := range d.open {
		d.close(x)
	}
}

func count(yes bool) int {
	if yes {
		return 1
	}
	return 0
}

func working(t *wire.Turn) int64 { return t.Start + t.Model + t.Tools + t.Compact }

func use(list []wire.ToolUse, x wire.ToolUse) []wire.ToolUse {
	i := slices.IndexFunc(list, func(y wire.ToolUse) bool { return y.Name == x.Name })
	if i < 0 {
		return append(list, x)
	}
	y := &list[i]
	y.N, y.Bad, y.MS, y.Max = y.N+x.N, y.Bad+x.Bad, y.MS+x.MS, max(y.Max, x.Max)
	return list
}

var whys = []struct {
	why  string
	says *regexp.Regexp
}{
	{wire.WhyMemory, regexp.MustCompile(`^This computer was almost out of memory`)},
	{wire.WhyRestart, regexp.MustCompile(`(?i)workmate (restarted|stopped)|another agent goes on`)},
	{wire.WhyFull, regexp.MustCompile(`(?i)too long|context (window|length|limit)|exceeds? .*context`)},
	{wire.WhyOther, regexp.MustCompile(`(?i)disk quota`)},
	{wire.WhyLimit, regexp.MustCompile(`(?i)(usage|session|weekly|spend\w*|rate|hour) limit|limit reached|(hit|reached) your .*(limit|cap)\b|\b429\b|quota|credit balance|out of (\w+ )?credits`)},
	{wire.WhySignIn, regexp.MustCompile(`(?i)not logged in|/login|authenticat|unauthori|\b401\b|sign(ed)? in`)},
	{wire.WhyBusy, regexp.MustCompile(`(?i)overloaded|too busy|at capacity|\b(502|503|529)\b`)},
	{wire.WhyNetwork, regexp.MustCompile(`(?i)connection|connect to|network|timed? ?out|ECONN|ENOTFOUND|EAI_AGAIN|no such host|stream disconnected`)},
}

// why puts what went wrong in one of a few words. The text itself can hold
// something of the conversation, so it stays out of the diagnosis.
func why(ev wire.Event, began bool) string {
	for _, x := range whys {
		if x.says.MatchString(ev.Text) {
			return x.why
		}
	}
	switch {
	case ev.Kind != wire.Stopped:
		return wire.WhyOther
	case !began:
		return wire.WhyStart
	}
	return wire.WhyCrash
}

// sum adds up turns.
func sum(all *wire.Turn, t *wire.Turn) {
	for _, x := range []struct {
		to   *int64
		more int64
	}{{&all.Prep, t.Prep}, {&all.Queue, t.Queue}, {&all.Start, t.Start}, {&all.Model, t.Model}, {&all.Tools, t.Tools}, {&all.Asked, t.Asked}, {&all.Compact, t.Compact}, {&all.RetryWait, t.RetryWait}} {
		*x.to += x.more
	}
	all.Memory, all.Silent = max(all.Memory, t.Memory), max(all.Silent, t.Silent)
	for _, x := range []struct {
		to   *int
		more int
	}{{&all.In, t.In}, {&all.Cached, t.Cached}, {&all.Out, t.Out}, {&all.Calls, t.Calls}, {&all.Retries, t.Retries}, {&all.Asks, t.Asks}, {&all.Allowed, t.Allowed}, {&all.Denied, t.Denied}} {
		*x.to += x.more
	}
}

func shortens(all *wire.Shortened, x wire.Shortened) {
	all.Times, all.AtOnce, all.Late, all.Not, all.Chars = all.Times+x.Times, all.AtOnce+x.AtOnce, all.Late+x.Late, all.Not+x.Not, all.Chars+x.Chars
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request, _ caller) {
	out := wire.Report{Turns: []wire.Diagnosis{}, Tools: []wire.ToolUse{}}
	d := newDiagnosis(func(x *wire.Diagnosis) {
		out.Count++
		out.Bad += count(x.End == wire.EndBad)
		if x.Turn != nil {
			sum(&out.Total, x.Turn)
		}
		for _, t := range x.Tools {
			out.Tools = use(out.Tools, t)
		}
		if out.Turns = append(out.Turns, *x); len(out.Turns) > 2*reportTurns {
			out.Turns = slices.Delete(out.Turns, 0, reportTurns)
		}
	})
	d.short = func(_ *wire.Diagnosis, x wire.Shortened) { shortens(&out.Shortened, x) }
	if err := s.store.Walk(r.PathValue("id"), d.add); err != nil {
		fail(w, err)
		return
	}
	d.finish()
	out.Turns = out.Turns[max(0, len(out.Turns)-reportTurns):]
	slices.Reverse(out.Turns)
	inorder.Sort(out.Tools, func(a, b wire.ToolUse) int { return cmp.Compare(b.MS, a.MS) })
	reply(w, out)
}

// fleet compares the models over the last days.
func (s *Server) fleet(w http.ResponseWriter, r *http.Request, _ caller) {
	type key struct{ computer, account, model string }
	type group struct {
		wire.Fleet
		took, first []int64
	}
	all, since := map[key]*group{}, time.Now().Add(-fleetFor).UnixMilli()
	for _, ses := range s.store.List() {
		if ses.Updated < since {
			break // the last used come first
		}
		if r.Context().Err() != nil {
			return
		}
		seen := map[*group]bool{}
		d := newDiagnosis(func(x *wire.Diagnosis) {
			if x.At < since || x.End == wire.EndWorking {
				return
			}
			k := key{ses.Computer, x.Account, x.Model}
			g := all[k]
			if g == nil {
				g = &group{Fleet: wire.Fleet{Computer: k.computer, Account: k.account, Model: k.model, Whys: map[string]int{}}}
				all[k] = g
			}
			if !seen[g] {
				seen[g] = true
				g.Sessions++
			}
			if x.Turn != nil {
				sum(&g.Total, x.Turn)
			}
			if x.Turn != nil && x.Turn.Own {
				return // its tokens count, but nobody waited for it
			}
			g.Turns++
			if x.End == wire.EndBad {
				g.Whys[x.Why]++
			}
			if x.End == wire.EndOK {
				g.took = append(g.took, x.MS)
				if x.Turn != nil && x.Turn.First > 0 {
					g.first = append(g.first, x.Turn.First)
				}
			}
		})
		lost := map[key]wire.Shortened{}
		d.short = func(at *wire.Diagnosis, x wire.Shortened) {
			if at.At >= since {
				k := key{ses.Computer, at.Account, at.Model}
				n := lost[k]
				shortens(&n, x)
				lost[k] = n
			}
		}
		if s.store.Walk(ses.ID, d.add) == nil { // else it was deleted just now
			d.finish()
		}
		for k, x := range lost {
			if g := all[k]; g != nil { // no row for a model without a turn that ended
				shortens(&g.Shortened, x)
			}
		}
	}
	out := []wire.Fleet{}
	for _, g := range all {
		g.Median, g.Slow, g.First = nth(g.took, 50), nth(g.took, 90), nth(g.first, 50)
		out = append(out, g.Fleet)
	}
	inorder.Sort(out, func(a, b wire.Fleet) int {
		return cmp.Or(cmp.Compare(b.Turns, a.Turns), cmp.Compare(a.Computer+a.Account+a.Model, b.Computer+b.Account+b.Model))
	})
	// Only how many: a start that waits for its folder is no session yet.
	w.Header().Set("X-Workmate-Arrivals", strconv.Itoa(len(s.arrivals.list())))
	if n := s.keys.atWork(); n > 0 { // and never more of a key change than this
		w.Header().Set("X-Workmate-Key-Changes", strconv.Itoa(n))
	}
	reply(w, out)
}

// nth is the value that so many percent do not go above.
func nth(list []int64, percent int) int64 {
	if len(list) == 0 {
		return 0
	}
	slices.Sort(list)
	return list[(len(list)*percent+99)/100-1]
}
