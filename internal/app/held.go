package app

import (
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// held knows the messages that are here, but whose turn did not begin. The
// server keeps those too: it sends them again when this app starts anew, so
// nothing of them is on this disk.
type held struct {
	mu  sync.Mutex
	all map[string]func(*work) // by session and message: what its turn changes in the session, if that is known
	on  map[string]bool        // of those, the ones with which a turn goes on that was stopped

	joins map[string]bool // of those, the ones that may join a turn
	given map[string]bool // of those, the ones that an agent has, or gets now
	stops map[string]bool // of those, the ones that a person stopped, by name

	news  map[string]func(first *string) string // of those, what comes before the message when its turn begins; see App.news
	still map[string]func(first *string) error  // of those, whether the skills in the message may still go to its model; directly on the computer it then puts the files of its skills ready
}

func (h *held) join(session, id string, on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.all[session+id] = nil
	if on {
		if h.on == nil {
			h.on = map[string]bool{}
		}
		h.on[session+id] = true
	}
}

// anew reports whether a message is here that begins something else than the turn
// before it.
func (h *held) anew(session, id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, is := h.all[session+id]
	return is && !h.on[session+id]
}

// changes keeps what the turn of a message changes in its session. An agent at
// work goes by the account and model in there, so that waits for the turn.
func (h *held) changes(session, id string, turn func(*work)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, is := h.all[session+id]; is {
		h.all[session+id] = turn
	}
}

// tells keeps what gives the news that comes before a message.
func (h *held) tells(session, id string, news func(*string) string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, is := h.all[session+id]; is && news != nil {
		if h.news == nil {
			h.news = map[string]func(*string) string{}
		}
		h.news[session+id] = news
	}
}

// checks keeps what looks at the skills in a message once more.
func (h *held) checks(session, id string, still func(*string) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, is := h.all[session+id]; is {
		if h.still == nil {
			h.still = map[string]func(*string) error{}
		}
		h.still[session+id] = still
	}
}

func (h *held) newsOf(session, id string) (news func(*string) string, still func(*string) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.news[session+id], h.still[session+id]
}

func (h *held) get(session, id string) func(*work) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.all[session+id]
}

func (h *held) leave(session, id string) (was bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, was = h.all[session+id]
	delete(h.all, session+id)
	delete(h.on, session+id)
	delete(h.news, session+id)
	delete(h.still, session+id)
	delete(h.joins, session+id)
	delete(h.given, session+id)
	delete(h.stops, session+id)
	return was
}

func (a *App) confirm(session, id string, begins bool) error {
	return a.record(session, wire.Event{Kind: wire.Got, ID: id, OK: begins, At: time.Now().UnixMilli()})
}

// begins is told that the turn of a message begins. That is on disk before the
// agent has the message: after a crash a turn that was cut off is marked,
// while a message that is carried out twice could do damage twice.
//
// From here on the session goes by the account and model of this message. The
// rules can have changed while it waited, so they are looked at once more, and so is
// whether its model may have the skills in it. The files of its skills take the place of
// those of the turn before; in a sandbox the message waits for that. What the conversation still has to hear of
// its notes is worked out only now too: a message that waits can be taken back or lost.
func (a *App) begins(session, id string, first *string) (before string, err error) {
	turn := a.held.get(session, id)
	news, still := a.held.newsOf(session, id)
	if turn != nil {
		w := a.works.get(session)
		turn(&w)
		list := a.rules(w)
		if err := may(list, w); err != nil {
			return "", agent.Refused{Why: err}
		} else if strict(list, w) && !w.only {
			return "", errAnew
		}
	}
	if still != nil {
		if err := still(first); errors.As(err, &errRemoved{}) { // without the skill it would come again as plain text
			a.works.remains(session, id)
			return "", agent.Refused{Why: err, Tell: func() { a.refuse(session, id, err.Error()) }}
		} else if err != nil {
			return "", agent.Refused{Why: err}
		}
	}
	if a.held.anew(session, id) { // an answer was for the turn before
		if err := a.forgetAsked(session); err != nil {
			return "", err
		}
	}
	if was, again := a.works.begins(&a.held, session, id); again {
		return "", agent.Refused{Why: errComesAgain}
	} else if !was {
		// The agent before this one stopped just when it got it.
		if x, is := a.hears.Load(session); is && x.(hearing).id == id {
			return x.(hearing).again(first)
		}
		return "", nil
	}
	if err := a.confirm(session, id, true); err != nil {
		return "", err
	}
	if turn != nil {
		a.works.change(session, turn)
	}
	a.hears.Delete(session)
	if news != nil {
		before = news(first)
	}
	return before, nil
}

// settle takes a message off the list of the server without a turn. The end
// that follows is about that message.
func (a *App) settle(session, id string) {
	if a.held.leave(session, id) {
		a.confirm(session, id, false)
	}
}

// refuse ends a message that no agent gets. A turn before it goes on, and so does what runs in
// the background: with a Stopped the server would count that as gone.
func (a *App) refuse(session, id, why string) {
	if slices.Contains(append(a.opt.Agent.Live(), a.opt.Agent.AtWork()...), session) {
		a.endsBeside(session, id, why)
		return
	}
	a.settle(session, id)
	a.record(session, wire.Event{Kind: wire.Stopped, Text: why, At: time.Now().UnixMilli()})
}

// endsBeside does that beside what goes on. It names the questions that are open there: this end is not
// theirs.
func (a *App) endsBeside(session, id, why string) {
	a.opt.Agent.Open(session, func(asks []string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for id, q := range a.asks {
			if q.session == session {
				asks = append(asks, id)
			}
		}
		slices.Sort(asks)
		a.settle(session, id)
		a.record(session, wire.Event{Kind: wire.Done, Text: why, Asks: asks, At: time.Now().UnixMilli()})
	})
}

// comesAnew reports whether messages of a session were given back on this line, so that all that
// is newer waits for the next one. The caller holds the lock.
func (a *App) comesAnew(session string) bool {
	on := a.gave[session]
	return on != nil && on == a.line
}

// returns gives back what is still being made ready. The caller holds the lock.
func (a *App) returns(session string) {
	for _, id := range a.works.sendsBack(&a.held, session) {
		delete(a.taken, session+id)
	}
}

// dropped asks the server once more for messages that waited for an agent that
// went away. They come with the conversation as it is by then. While an update holds
// all, the server sends nothing, so that waits until all goes on: without a link nobody
// could write to a session here, or ask this app to close.
//
// What came after them may not go first. So what is still being made ready goes back too, and
// what comes on this line from now on is left with the server: all of it comes on the next line,
// in the order in which it was sent.
func (a *App) dropped(session string, ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gave == nil {
		a.gave = map[string]*downlink{}
	}
	a.gave[session] = a.line
	a.returns(session)
	for _, id := range ids {
		if a.held.leave(session, id) {
			delete(a.taken, session+id)
		}
	}
	if !a.update.asksLater() {
		a.relink()
	}
}
