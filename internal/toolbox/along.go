package toolbox

import (
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// A session that another one started has only the tools that this one gave along, and a turn that another
// session began has no more than that one has. What they have is looked at anew each time, all the way up, so
// who gives never has less than who got it.

// FromGiving is the number of the rules from which an app knows of this. One of before has none of it.
const FromGiving = 6

// much is how much of a tool somebody has, by who gave it. It is ordered.
type much int

const (
	nothing much = iota
	reading      // only the actions that read
	whole
)

// given is the one place that says what a session has of a tool by who gave it, and by whom: every session
// that has to have it too, in a fixed order. What a person turned on for just this session needs nobody else.
func (b *Box) given(t *Tool, s Session, x *Switch) (most much, by []string) { // with b.mu
	if !s.Led && len(s.From) == 0 || x.passes(t, s, NotGiven) {
		return whole, nil
	}
	if s.Knows < FromGiving {
		return nothing, nil
	}
	most = whole
	needs := func(g *Session) {
		if g == nil { // gone, or nobody knows who it is
			most = nothing
			return
		}
		its, above := b.has(t, *g)
		most, by = min(most, its), append(append(by, g.ID), above...)
	}
	if s.Led {
		i := slices.IndexFunc(s.Along, func(a wire.ToolAlong) bool { return a.Tool == t.ID })
		if i < 0 {
			return nothing, nil
		} else if s.Along[i].Reads {
			most = reading
		}
		needs(s.Giver)
	}
	for _, g := range s.From {
		needs(g)
	}
	slices.Sort(by)
	return most, slices.Compact(by)
}

// has is what a session has for others: its own rules count, and so does that a person turned the tool off
// there. What they turned on for only that session does not go along.
func (b *Box) has(t *Tool, s Session) (much, []string) { // with b.mu
	if b.justOff(t, s) != nil || len(b.bars(t, s, nil)) > 0 {
		return nothing, nil
	}
	return b.given(t, s, nil)
}

// justOff is the choice of a person for one session, if that takes the tool away.
func (b *Box) justOff(t *Tool, s Session) *Switch { // with b.mu
	if x := b.rules.Sessions[s.ID][t.ID]; x != nil && x.Off {
		return x
	}
	return nil
}

// Gives says what of this a session can give along now. All else is left, by the name that the agent used for
// it, and never with the reason: that would tell which tools there are.
func (b *Box) Gives(s Session, want []wire.ToolGive) (out []wire.ToolAlong, left []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, w := range want {
		t := b.tool(w.Tool)
		if t == nil || len(b.why(t, s, b.justOff(t, s))) > 0 {
			left = append(left, w.Name)
			continue
		}
		most, _ := b.given(t, s, b.justOff(t, s))
		a := wire.ToolAlong{Tool: t.ID, Reads: w.Reads || most == reading}
		if i := slices.IndexFunc(out, func(x wire.ToolAlong) bool { return x.Tool == a.Tool }); i >= 0 {
			out[i].Reads = out[i].Reads || a.Reads
			continue
		}
		out = append(out, a)
	}
	return out, left
}

// Given says for a page whether a session was given a tool when it began, and whether it has only what reads.
func (b *Box) Given(id string, s Session) (along, reads bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if t == nil {
		return false, false
	}
	most, _ := b.given(t, s, b.rules.Sessions[s.ID][id])
	return s.Led && slices.ContainsFunc(s.Along, func(a wire.ToolAlong) bool { return a.Tool == id }), most == reading
}

// By gives the sessions that have to have the tool too: see Offer.
func (p *Permit) By() []string { return slices.Clone(p.by) }

// LetsGive is what this computer allows of an action for a session that gives it to another one, or whose words
// that one has. What a person said yes to for only this session does not go along.
func (h Half) LetsGive(o Offer, s Session) Choice {
	if h.Sessions[s.ID][o.Tool].Off {
		return Off
	}
	h.Sessions = nil
	return h.Lets(o, s)
}
