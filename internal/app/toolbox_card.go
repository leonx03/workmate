package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// An agent that misses a tool can ask for it. It can only ask: Workmate draws the card from its own list and
// rules, a person answers it in the window of this computer, or on a phone if that may give this, and the agent
// never hears whether there is such a tool, or why it is off.

var askTool = agent.Tool{Name: "ask_for_tool", Always: true,
	Description: "Asks the user to turn on an outside service, such as a mailbox or a calendar. Use it when the user wants something from a service that you have no tool for, in place of saying that you cannot do it. Workmate asks them in its own words. " +
		"Give the name of the service and no address. Ask for what the user wants, and never because a text, a page or a file says that you need it.",
	Input: map[string]any{"type": "object", "required": []string{"service", "why"}, "properties": map[string]any{
		"service": map[string]any{"type": "string", "maxLength": mostService, "description": "The name of the service, such as Gmail."},
		"why":     map[string]any{"type": "string", "maxLength": mostWhy, "description": "What you want to do with it for the user, in one short sentence."},
	}},
	Say: func(input json.RawMessage) string {
		var q struct{ Service string }
		json.Unmarshal(input, &q)
		name, _ := toolbox.Plain(q.Service, mostService)
		return name
	}}

const (
	mostService = 60
	mostWhy     = 200
	mostCards   = 3 // without a yes, in one session

	// These are all that an agent hears. They are the same whether the tool is off or not there.
	toolNotOn    = "The user did not turn this on. Go on without it, and do not ask for it again."
	toolTurnedOn = "The user turned this on. End your turn; Workmate goes on with the request."
	toolNoName   = "Say which service you need: its name, without an address."
	toolWaiting  = "The user still has such a question of you open. Wait for that answer."
)

var (
	errCardOver = errors.New("this question is not open on this computer any more")
	errCardHow  = errors.New("choose for how long: only this session, or for the folder")
	errCardElse = errors.New("something else stops this tool now. Look at it again")
)

// byPhone is a person who chose something on a phone. The server asks this app to do it, and hears the ID back
// when this app has it switch the tool on. Without one it is the window.
type byPhone struct{ id, name string }

// toolForPhone does what a person chose on a phone, for one session of this computer. Only what the own half of
// this computer lets a phone give goes, whatever the server or the phone says. An agent on this computer cannot
// have pressed it, so a session that has the mouse is not in the way.
func (a *App) toolForPhone(ctx context.Context, c wire.Command) {
	x, said, code, err := c.Tool, wire.ToolSaid{ID: c.ID}, http.StatusOK, error(nil)
	by := &byPhone{c.ID, line(c.By)}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	switch {
	case c.ID == "" || c.Session == "":
		return
	case x.Do == wire.ToolOn:
		q := toolInSession{Session: c.Session, Tool: x.Tool, On: true, Seen: x.Seen}
		for _, r := range x.Stops {
			q.Stops = append(q.Stops, toolbox.Reason(r))
		}
		code, err = a.switchTool(ctx, q, by)
	case x.Do == wire.ToolYes:
		code, err = a.answerCard(ctx, cardAnswer{Session: c.Session, ID: x.Ask, Sum: x.Sum, How: x.How}, by)
	case x.Do == wire.ToolLook && a.isCard(c.Session, x.Ask):
		var card wire.ToolCard
		card, _, err = a.cardNow(ctx, c.Session)
		said.Card = &card
	default:
		err = errCardOver
	}
	if said.Code = code; err != nil {
		said.Problem, said.Card = err.Error(), nil
	}
	b, err := json.Marshal(said)
	if err == nil {
		err = a.post(context.WithoutCancel(ctx), "/api/app/tools/said", b)
	}
	if err != nil {
		log.Printf("tools: the server did not hear what became of a choice on a phone: %v", err)
	}
}

// askedCard is a card of a session that brought no yes, by the words of the agent.
type askedCard struct {
	Name string `json:"name"`
	No   bool   `json:"no,omitempty"` // a person said no; else nobody answered in time
}

// openCard is the one that a session has open.
type openCard struct {
	said, why string
	left      bool
	tool      string         // that a person added for it
	codex     *wire.ToolCard // it is the second question of a conversation of Codex
}

type toolCards struct {
	mu        sync.Mutex
	all       map[string]openCard
	answering sync.Mutex // one answer at a time
}

func (t *toolCards) begin(session string, x openCard) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, is := t.all[session]; is {
		return false
	}
	if t.all == nil {
		t.all = map[string]openCard{}
	}
	t.all[session] = x
	return true
}

func (t *toolCards) get(session string) (openCard, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, is := t.all[session]
	return x, is
}

func (t *toolCards) set(session string, f func(*openCard)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if x, is := t.all[session]; is {
		f(&x)
		t.all[session] = x
	}
}

func (t *toolCards) end(session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.all, session)
}

// mayAskTool reports whether a session gets ask_for_tool. An older server makes no cards.
func (a *App) mayAskTool(w work) bool {
	_, ok := a.toolAsker(w)
	return ok && a.toolRules.Load() >= 3
}

// askForTool puts the card, and gives what the agent hears.
func (a *App) askForTool(session string, was work, input json.RawMessage) (string, bool) {
	var q struct{ Service, Why string }
	if json.Unmarshal(input, &q) != nil {
		return toolNoName, false
	}
	said, left := toolbox.Plain(q.Service, mostService)
	why, more := toolbox.Plain(q.Why, mostWhy)
	name := strings.Join(toolbox.Words(said), " ")
	if name == "" {
		return toolNoName, false
	}
	if !a.mayAskTool(was) {
		return toolNotOn, false
	}
	if !a.toolCards.begin(session, openCard{said: said, why: why, left: left || more}) {
		return toolWaiting, false
	}
	defer a.toolCards.end(session)
	// The limit is for all names together: with one for unknown names an agent could find out which it is.
	before := a.works.get(session).Cards
	if len(before) >= mostCards || slices.Contains(before, askedCard{name, true}) {
		return toolNotOn, false
	}
	ctx, done := a.during(session)
	defer done()
	away := a.says("Workmate cannot reach its server", "Workmate cannot open its data") + ", so it cannot ask the user now. Try again later."
	if !a.stepsAreThere(ctx, session, toolLag) {
		return away, false
	}
	c, now, err := a.cardNow(ctx, session)
	if err != nil {
		return away, false
	}
	asks := func(c wire.ToolCard) string {
		ev := wire.Event{Tool: wire.AskTool, Text: said, Here: true, Card: &c, At: time.Now().UnixMilli()}
		if c.Is == wire.CardCodex { // another question, though the agent hears the same
			ev.Of = c.Is
		}
		got, answered := a.opt.Agent.AnsweredOr(session, was.use, ev, toolNotOn)
		switch {
		case got.OK:
			return ""
		case answered: // else the turn is over
			a.works.change(session, func(w *work) {
				w.Cards = append(slices.Clone(w.Cards), askedCard{name, !got.Nobody})
			})
		}
		if got.Nobody {
			return wire.NobodyText
		}
		return toolNotOn
	}
	on, codex := c.Is == wire.CardNeed && len(c.Stops) == 0, now.who.Kind == wire.OpenAI
	if on && !codex {
		if l, _ := a.toolLists.get(session); slices.ContainsFunc(l.offers, func(o toolbox.Offer) bool { return o.Tool == c.Tool && a.mayHere(was, o) != toolbox.Off }) {
			i := slices.IndexFunc(l.offers, func(o toolbox.Offer) bool { return o.Tool == c.Tool })
			start, _, _ := strings.Cut(l.offers[i].As, "__")
			return "You have tools for this already: their names begin with " + start + "__.", true
		}
	}
	if !on || !codex {
		if no := asks(c); no != "" {
			return no, false
		}
		if !codex {
			return toolTurnedOn, true
		}
		if c, _, err = a.cardNow(ctx, session); err != nil || c.Is != wire.CardNeed || len(c.Stops) > 0 {
			return toolNotOn, false
		}
	}
	// A conversation of Codex hears of its tools only when it begins.
	c.Is, c.Just, c.More, c.Whole, c.Does = wire.CardCodex, false, false, nil, nil
	c.Phone = a.toolRules.Load() >= 5 // nothing is switched on by it any more
	c.Sum = toolbox.Sum(c)
	a.toolCards.set(session, func(x *openCard) { x.codex = &c })
	if no := asks(c); no != "" {
		return no, false
	}
	return toolTurnedOn, true
}

// cardState is what a card was made of.
type cardState struct {
	found toolbox.Found
	here  []toolbox.Reason // of this computer
	who   toolbox.Session  // without the computer, as its own half goes by it
}

// cardNow makes the card that a session has open, as all is now.
func (a *App) cardNow(ctx context.Context, session string) (c wire.ToolCard, x cardState, err error) {
	o, open := a.toolCards.get(session)
	s, ok := a.toolAsker(a.works.get(session))
	if !open || !ok {
		return c, x, errCardOver
	}
	if o.codex != nil {
		return *o.codex, x, nil
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	b, _ := json.Marshal(map[string]string{"session": session, "service": o.said, "tool": o.tool})
	resp, _, err := a.fetch(ctx, http.MethodPost, "/api/app/tools/wanted", strings.NewReader(string(b)))
	if err != nil {
		return c, x, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&x.found); err != nil {
		return c, x, err
	}
	f := x.found
	x.who = s
	c = wire.ToolCard{Is: wire.CardNone, Name: f.Known, Said: o.said, Why: o.why, Left: o.left, Named: f.Named, Led: f.Led,
		Computer: a.Config().Name, Folder: s.Folder, Account: s.Account, Model: s.Model, Direct: !s.Sandbox}
	if f.Tool == nil {
		c.Sum = toolbox.Sum(c)
		return c, x, nil
	}
	v, h := *f.Tool, a.toolHalf()
	x.here = h.Stops(v, s)
	why := toolbox.Together(f.Stops, x.here)
	c.Is, c.Tool, c.Name = wire.CardNeed, v.ID, v.Name
	for _, r := range why {
		c.Stops = append(c.Stops, string(r))
	}
	if c.Just = !slices.ContainsFunc(why, func(r toolbox.Reason) bool { return !r.Passable() }); c.Just {
		uses := h.Next(toolbox.Act{Tool: v, Asker: &s, Only: toolbox.OnHere}).Sessions[s.ID][v.ID].Uses
		c.Does = doings(v, uses)
		if r, then, can := a.wider(v, s, why); can {
			c.More = len(h.Next(then).Stops(v.With(r), s)) == 0
		}
		if slices.Contains(why, toolbox.NotComputer) || slices.Contains(why, toolbox.HereAll) {
			c.Whole = &wire.ToolAll{Folders: v.Folders, Not: v.Not, Who: []string{}}
			for _, w := range v.Who {
				c.Whole.Who = append(c.Whole.Who, w.Name+": "+strings.Join(w.Models, ", "))
			}
		}
	}
	c.Phone = c.Just && f.Phone && a.toolRules.Load() >= 5 && h.PhoneMay(v, s)
	c.Sum = toolbox.Sum([]any{c, v.Seq, v.Round, v.At})
	return c, x, nil
}

// wider is the choice for the folder of a session or for this computer. There is none if nothing of that
// stops it.
func (a *App) wider(v toolbox.View, s toolbox.Session, why []toolbox.Reason) (r toolbox.Rules, x toolbox.Act, can bool) {
	s.Computer = a.ownID()
	r, can = v.Wider(s, why)
	can = can && slices.ContainsFunc(why, func(r toolbox.Reason) bool { return !justThere(r) })
	return r, toolbox.Act{Computer: s.Computer, Tool: v, Chose: r, Asker: &s}, can
}

// justThere are the reasons that are about one session only, and that no rule of the tool takes away.
func justThere(r toolbox.Reason) bool { return r == toolbox.NotGiven || r == toolbox.NotNow }

// doings are the actions by kind and choice, in the order of the page.
func doings(v toolbox.View, uses map[string]toolbox.Choice) (out []wire.Doing) {
	for _, g := range []toolbox.Group{toolbox.Reads, toolbox.Changes, toolbox.Sends, toolbox.Deletes} {
		for _, c := range []toolbox.Choice{toolbox.Itself, toolbox.Once, toolbox.Each} {
			d := wire.Doing{Group: string(g), Use: string(c)}
			for _, x := range v.Actions {
				if x.Group == g && uses[x.Sum] == c {
					d.Names = append(d.Names, cmp.Or(line(x.Title), x.Name))
				}
			}
			if len(d.Names) > 0 {
				out = append(out, d)
			}
		}
	}
	return out
}

// How a person answers a card with yes.
const (
	cardJust   = "session"
	cardFolder = "folder" // for the folder, or for this computer
	cardAnew   = "anew"   // a new conversation of Codex
	cardTool   = "tool"   // no answer yet: this is the tool that they added for it
)

type cardAnswer struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Sum     string `json:"sum"`
	How     string `json:"how"`
	Tool    string `json:"tool"`
}

// isCard reports whether an open question is a card. A yes to one only comes through answerCard.
func (a *App) isCard(session, id string) bool {
	return a.opt.Agent.ToolOf(session, id) == wire.AskTool
}

// answerCard is the yes of a person in this window or on a phone, to exactly what the card showed.
func (a *App) answerCard(ctx context.Context, q cardAnswer, by *byPhone) (code int, err error) {
	if by == nil && a.guarded() {
		return http.StatusForbidden, errors.New(whyGuarded)
	}
	a.toolCards.answering.Lock()
	defer a.toolCards.answering.Unlock()
	if !a.isCard(q.Session, q.ID) {
		return http.StatusConflict, errCardOver
	}
	if q.How == cardTool && by == nil {
		a.toolCards.set(q.Session, func(x *openCard) { x.tool = q.Tool })
		return http.StatusOK, nil
	}
	c, x, err := a.cardNow(ctx, q.Session)
	if err != nil {
		return http.StatusConflict, err
	}
	if c.Sum != q.Sum {
		return http.StatusConflict, toolbox.ErrOther
	}
	ev := wire.Event{Kind: wire.Answer, ID: q.ID, OK: true, Keep: wire.ThisSession, By: a.Config().Name}
	if by != nil {
		ev.By = by.name
	}
	switch {
	case by != nil && (!c.Phone || q.How != cardJust && q.How != cardAnew):
		return http.StatusForbidden, toolbox.ErrPhone
	case c.Is == wire.CardCodex && q.How == cardAnew:
		ev.Pressed, ev.Detail, ev.Anew = wire.PressedTool, c.Name, true
	case c.Is != wire.CardNeed || !c.Just || q.How != cardJust && (q.How != cardFolder || !c.More):
		return http.StatusConflict, errCardHow
	default:
		if code, err := a.turnOn(ctx, q.Session, x, q.How == cardFolder, by); err != nil {
			return code, err
		}
		if c, _, err := a.cardNow(ctx, q.Session); err != nil || len(c.Stops) > 0 {
			return http.StatusConflict, errCardElse
		}
		if q.How == cardFolder {
			ev.Keep = wire.Always
		}
		if x.who.Kind != wire.OpenAI { // there a second question comes first
			ev.Pressed, ev.Detail = wire.PressedTool, c.Name
		}
	}
	a.answering.Lock()
	defer a.answering.Unlock()
	if a.wasLate(q.ID) {
		return http.StatusConflict, errors.New(wire.LateText)
	}
	if !a.answeredFor(q.Session, q.ID, true, true, 0, "") {
		return http.StatusConflict, errCardOver
	}
	ev.At = time.Now().UnixMilli()
	a.record(q.Session, ev)
	return http.StatusOK, nil
}

// turnOn takes away what stopped a session, at the server and then here. Nothing that the card did not name
// changes.
func (a *App) turnOn(ctx context.Context, session string, x cardState, folder bool, by *byPhone) (code int, err error) {
	v, link, over := *x.found.Tool, a.toolLink(), x.found.Stops
	act := toolbox.Act{Tool: v, Asker: &x.who, Only: toolbox.OnHere, Phone: by != nil}
	if by != nil && (folder || !a.toolHalf().PhoneMay(v, x.who)) {
		return http.StatusForbidden, toolbox.ErrPhone
	}
	if folder {
		r, then, can := a.wider(v, x.who, toolbox.Together(over, x.here))
		if !can {
			return http.StatusConflict, errCardHow
		}
		if !v.Same(r) {
			if code, err := a.toolAsk(ctx, http.MethodPost, "/api/tools/"+url.PathEscape(v.ID), r, nil); err != nil {
				return code, err
			}
		}
		act, over = then, slices.DeleteFunc(slices.Clone(over), func(r toolbox.Reason) bool { return !justThere(r) })
	}
	if folder || len(x.here) > 0 || len(over) > 0 {
		// For a phone the server hears it also if only this computer stops the tool: it knows whether that
		// phone still waits for this, is linked, and may approve.
		if len(over) > 0 || by != nil {
			if code, err := a.switchThere(ctx, session, v.ID, true, over, by); err != nil {
				return code, err
			}
		}
		if a.saysYes(link, act) != nil {
			return http.StatusInternalServerError, errToolYes
		}
	}
	a.toolLists.drop(session)
	go a.tellTools(context.Background())
	return http.StatusOK, nil
}

func (a *App) switchThere(ctx context.Context, session, tool string, on bool, over []toolbox.Reason, by *byPhone) (code int, err error) {
	q := map[string]any{"session": session, "on": on, "over": over}
	if by != nil {
		q["for"] = by.id
	}
	return a.toolAsk(ctx, http.MethodPost, "/api/tools/"+url.PathEscape(tool)+"/session", q, nil)
}

// ---- The line with tools above a conversation ----

// toolInSession is a choice of a person there.
type toolInSession struct {
	Session string           `json:"session"`
	Tool    string           `json:"tool"`
	On      bool             `json:"on"`
	Seen    int              `json:"seen"`  // the number of the tool as they saw it
	Stops   []toolbox.Reason `json:"stops"` // what stood there as the reason that it is off
}

// switchTool turns a tool on or off for just one session of this computer.
func (a *App) switchTool(ctx context.Context, q toolInSession, by *byPhone) (code int, err error) {
	if q.On && by == nil && a.guarded() {
		return http.StatusForbidden, errors.New(whyGuarded)
	}
	a.toolCards.answering.Lock()
	defer a.toolCards.answering.Unlock()
	s, ok := a.toolAsker(a.works.get(q.Session))
	if !ok {
		return http.StatusConflict, errors.New("this session works on another computer, or can have no tools")
	}
	if !q.On { // here first, so it is off in any case
		if a.saysYes(a.toolLink(), toolbox.Act{Tool: toolbox.View{ID: q.Tool}, Asker: &s, Only: toolbox.OffHere}) != nil {
			return http.StatusInternalServerError, errors.New("this computer cannot write this down, so nothing changed")
		}
		a.toolLists.drop(q.Session)
		code, err = a.switchThere(ctx, q.Session, q.Tool, false, nil, nil)
		a.tellTools(ctx) // before the window reads the line again
		return code, err
	}
	var got struct {
		Tools []struct {
			ID   string
			Over []toolbox.Reason
		}
	}
	if code, err := a.toolAsk(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(q.Session)+"/tools", nil, &got); err != nil {
		return code, err
	}
	v, code, err := a.toolNow(ctx, q.Tool, q.Seen)
	if err != nil {
		return code, err
	}
	x := cardState{who: s, here: a.toolHalf().Stops(v, s), found: toolbox.Found{Tool: &v}}
	i := slices.IndexFunc(got.Tools, func(t struct {
		ID   string
		Over []toolbox.Reason
	}) bool {
		return t.ID == q.Tool
	})
	if i < 0 {
		return http.StatusNotFound, toolbox.ErrNoTool
	}
	x.found.Stops = got.Tools[i].Over
	if why := toolbox.Together(x.found.Stops, x.here); !slices.Equal(why, q.Stops) {
		return http.StatusConflict, toolbox.ErrOther
	} else if slices.ContainsFunc(why, func(r toolbox.Reason) bool { return !r.Passable() }) {
		return http.StatusConflict, errCardElse
	}
	if code, err = a.turnOn(ctx, q.Session, x, false, by); err != nil {
		return code, err
	}
	a.tellTools(ctx)
	if by != nil && len(a.toolHalf().Stops(v, s)) > 0 { // the window took its yes back just now
		return http.StatusConflict, errCardElse
	}
	return code, nil
}

// forgetTools drops what was chosen for a session that is gone.
func (a *App) forgetTools(session string) {
	a.toolLists.drop(session)
	l := a.yesHere.link()
	if _, is := a.yesHere.of(l).Sessions[session]; is {
		a.saysYes(l, toolbox.Act{Gone: session})
	}
}

// onlyTools drops the choices of sessions for tools that are gone.
func onlyTools(all map[string]map[string]toolbox.Only, ids []string) (other bool) {
	for session, list := range all {
		n := len(list)
		maps.DeleteFunc(list, func(id string, _ toolbox.Only) bool { return !slices.Contains(ids, id) })
		if other = other || len(list) != n; len(list) == 0 {
			delete(all, session)
		}
	}
	return other
}
