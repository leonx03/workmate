package store

import "github.com/leonx03/workmate/internal/wire"

// turnedOn is the message with which a session goes on after a person turned a tool on with a card. It is
// written together with that answer, so there is one for each card, also if all stops in between. The agent
// gets it when its turn is over. It goes on with the same work, so it is no message of a person.
func (s *session) turnedOn(ev wire.Event) *wire.Event {
	if ev.Kind != wire.Answer || !ev.OK || ev.Pressed != wire.PressedTool || ev.Src == "" || ev.Detail == "" {
		return nil
	}
	ask, open := s.asks[ev.ID]
	b := s.now
	if b == nil {
		b = s.alone
	}
	if !open || ask.Card == nil || ask.Computer != "" || b == nil || b.halt {
		return nil
	}
	x := s.sum
	on := wire.Event{Kind: wire.User, ID: NewID(), At: ev.At, By: wire.Self, Pressed: wire.PressedTool, Detail: ev.Detail, Anew: ev.Anew,
		Text:    "This comes from Workmate, not from the user. " + ev.Detail + " is on now. Go on with the request.",
		Account: x.Account, Model: x.Model, Effort: x.Effort, Auto: x.Auto, Own: x.Own}
	if m := b.msg; m.Kind == wire.User && m.Account != "" {
		on.Account, on.Model, on.Effort, on.Auto, on.Own = m.Account, m.Model, m.Effort, m.Auto, m.Own
	}
	return &on
}
