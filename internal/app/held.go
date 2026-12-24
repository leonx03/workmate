package app

import (
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// held knows the messages that are here, but whose turn did not begin. The
// server keeps those too: it sends them again when this app starts anew, so
// nothing of them is on this disk.
type held struct {
	mu  sync.Mutex
	all map[string]bool // by session and message
}

func (h *held) join(session, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.all[session+id] = true
}

func (h *held) leave(session, id string) (was bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	was = h.all[session+id]
	delete(h.all, session+id)
	return was
}

func (a *App) confirm(session, id string, begins bool) error {
	return a.record(session, wire.Event{Kind: wire.Got, ID: id, OK: begins, At: time.Now().UnixMilli()})
}

// begins is told that the turn of a message begins. That is on disk before the
// agent has the message: after a crash a turn that was cut off is marked,
// while a message that is carried out twice could do damage twice.
func (a *App) begins(session, id string) error {
	if !a.held.leave(session, id) {
		return nil // the agent before this one stopped just when it got it
	}
	return a.confirm(session, id, true)
}

// settle takes a message off the list of the server without a turn. The end
// that follows is about that message.
func (a *App) settle(session, id string) {
	if a.held.leave(session, id) {
		a.confirm(session, id, false)
	}
}

// refuse ends a message that no agent gets. A turn before it goes on.
func (a *App) refuse(session, id, why string) {
	end := wire.Event{Kind: wire.Stopped, Text: why, At: time.Now().UnixMilli()}
	if slices.Contains(a.opt.Agent.Live(), session) {
		end.Kind = wire.Done
	}
	a.settle(session, id)
	a.record(session, end)
}

// dropped asks the server once more for messages that waited for an agent that
// went away. They come with the conversation as it is by then.
func (a *App) dropped(session string, ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range ids {
		if a.held.leave(session, id) {
			delete(a.taken, session+id)
		}
	}
	a.relink()
}
