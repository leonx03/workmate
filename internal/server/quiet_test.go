package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// calm is a coordinator at rest, with one thread at work.
type calm struct {
	*quiet
	kid  string
	tool int
}

func newCalm(t *testing.T) *calm {
	t.Helper()
	c := &calm{quiet: newQuiet(t)}
	c.l.hello.Accounts = append(c.l.hello.Accounts, wire.Account{ID: "o", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "m"}}})
	for _, f := range c.l.hello.Rights {
		f.Who["o"] = wire.Rule{Use: wire.Yes, Push: wire.Yes}
	}
	c.kid = c.begin(c.boss, "", "/w", "c")
	c.happen(c.boss, well("It is at work.")...)
	return c
}

// well is the end of a turn that went well.
func well(text string) []wire.Event {
	return []wire.Event{{Kind: wire.Text, Text: text}, {Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, {Kind: wire.Done, MS: 9}}
}

// uses is the use of a tool that went well.
func (c *calm) uses(tool, about string) []wire.Event {
	c.tool++
	id := fmt.Sprintf("tool%d", c.tool)
	return []wire.Event{{Kind: wire.Tool, ID: id, Tool: tool, Text: about}, {Kind: wire.Result, ID: id, OK: true, Text: "what came of it"}}
}

const own = "mcp__workmate__"

// proposes says that the turn that goes on has nothing for the user, as the app passes that on.
func (c *calm) proposes() {
	c.t.Helper()
	if code, text := c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "nothing", Why: "its checks run"}); code != http.StatusOK {
		c.t.Fatal(code, text)
	}
	c.happen(c.boss, c.uses(own+nothingForUser, "")...)
}

// finds is a turn of the coordinator that brings nothing, with more in it.
func (c *calm) finds(more ...wire.Event) {
	c.t.Helper()
	c.takes(c.boss)
	c.happen(c.boss, c.uses(own+"read_session", "")...)
	if len(more) > 0 {
		c.happen(c.boss, more...)
	}
	c.proposes()
	c.happen(c.boss, well("Its checks run, so there is nothing for you to do.")...)
}

func (c *calm) steps(id string) []wire.Event {
	c.t.Helper()
	evs, err := c.s.store.Events(id, 0, 0, 5000)
	if err != nil {
		c.t.Fatal(err)
	}
	return evs
}

// hidden reports whether the last turn that ended does not show, and holds that step to its form.
func (c *calm) hidden() bool {
	c.t.Helper()
	evs := c.steps(c.boss)
	i := len(evs) - 1
	for ; evs[i].Kind != wire.Done && evs[i].Kind != wire.Stopped; i-- {
	}
	if i+1 == len(evs) || evs[i+1].Kind != wire.Quiet {
		return false
	}
	q := evs[i+1].Quiet
	if q == nil || q.Last != evs[i].Seq || evs[q.First-1].Kind != wire.Got || !evs[q.First-1].OK {
		c.t.Errorf("%+v", q)
	}
	return true
}

// ofPage is what a page gets of the coordinator.
func (c *calm) ofPage() (evs []wire.Event, raw string) {
	c.t.Helper()
	code, raw := c.do("phone", "GET", "/api/sessions/"+c.boss+"/events?own=1", nil)
	var got struct{ Events []wire.Event }
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil {
		c.t.Fatal(code, raw)
	}
	return got.Events, raw
}

func TestATurnThatBringsNothing(t *testing.T) {
	c := newCalm(t)
	before := c.session(c.boss)
	c.happen(c.kid, well("I painted it.")...)
	c.finds(slices.Concat(c.uses(own+"show_sessions", ""), c.uses(own+"show_folders", ""), c.uses(own+"message_session", ""), c.uses(own+"tell_step", ""), c.uses(own+"look_back", ""), c.uses(own+"keep_state", ""),
		c.uses("Read", "a.md"), c.uses("Grep", "x"), c.uses("Glob", "*"), c.uses("workmate", "read_session"),
		[]wire.Event{{Kind: wire.KeptState, Text: "what waits?"}, {Kind: wire.Measured}, {Kind: wire.Agent, ID: "talk"}, {Kind: wire.Branch, Text: "b"}})...)
	if !c.hidden() {
		t.Fatal("it shows")
	}
	last := c.steps(c.boss)
	if ev := last[len(last)-1]; !slices.Equal(ev.Threads, []string{c.kid}) {
		t.Errorf("%+v %+v", ev, ev.Quiet)
	}
	x := c.session(c.boss)
	if x.State != wire.Idle || x.Shown != before.Ended || x.Ended <= before.Ended || x.Now == nil || x.Now.Text != "It is at work." {
		t.Errorf("%+v %+v", x, x.Now)
	}
	evs, raw := c.ofPage()
	if ev := evs[len(evs)-1]; ev.Kind != wire.Quiet || ev.Quiet == nil || strings.Contains(raw, `"fine"`) {
		t.Errorf("a page gets %s", raw)
	}
	// The one after it shows, and says so in the row.
	c.write(c.boss, "and now?")
	c.takes(c.boss)
	c.happen(c.boss, well("Nothing yet.")...)
	if x := c.session(c.boss); c.hidden() || x.Shown != 0 || x.Now.Text != "Nothing yet." {
		t.Errorf("%+v %+v", x, x.Now)
	}
}

// An app from before has neither of the two tools, and knows nothing of an answer that nobody gave.
// Then each turn shows and nothing is left to choose, and what a thread asks is answered as ever.
func TestAnOlderAppUnderANewerServer(t *testing.T) {
	c := newCalm(t)
	c.l.hello.Nobody, c.l.hello.Keeps, c.l.hello.Tools = false, false, 0
	c.happen(c.kid, well("I painted it.")...)
	c.takes(c.boss)
	c.happen(c.boss, c.uses(own+"read_session", "")...)
	c.happen(c.boss, well("Its checks run.")...)
	if x := c.session(c.boss); c.hidden() || x.Shown != 0 || x.Now == nil || x.Now.Text != "Its checks run." {
		t.Errorf("%+v %+v", x, x.Now)
	}

	c.write(c.kid, "and the door?")
	c.takes(c.kid)
	waits := func(want string) {
		t.Helper()
		code, raw := c.do("phone", "GET", "/api/sessions/"+c.boss+"/waiting", nil)
		var got struct{ Asks []waitingAsk }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil || names(got.Asks) != want {
			t.Errorf("%d %s", code, raw)
		}
	}
	waits("")
	for _, ok := range []bool{true, false} {
		ask := c.asks(c.kid, "git push")
		waits(c.kid + " " + ask + " " + c.kid)
		answers(c.l)
		if code, text := c.do("phone", "POST", "/api/sessions/"+c.kid+"/answer", map[string]any{"id": ask, "ok": ok}); code != http.StatusNoContent {
			t.Fatal(code, text)
		}
		if got := answers(c.l); len(got) != 1 || got[0].Type != wire.Answer || got[0].Session != c.kid || got[0].ID != ask || got[0].OK != ok || got[0].Nobody {
			t.Errorf("the app gets %+v", got)
		}
		waits("")
	}
	for _, ev := range c.steps(c.boss) {
		if ev.Kind == wire.LeftChoice || ev.Kind == wire.Quiet {
			t.Errorf("%+v", ev)
		}
	}
}

// From a turn that is hidden, each of these breaks one thing, and then it shows.
func TestWhatAlwaysShows(t *testing.T) {
	asked := func(ev wire.Event) func(*calm) { // in the turn of the coordinator
		return func(c *calm) { c.happen(c.kid, well("I painted it.")...); c.finds(ev) }
	}
	did := func(evs ...wire.Event) func(*calm) { // in the work of the thread
		return func(c *calm) { c.happen(c.kid, append(evs, well("I painted it.")...)...); c.finds() }
	}
	ended := func(evs ...wire.Event) func(*calm) { // how that ended
		return func(c *calm) { c.happen(c.kid, evs...); c.finds() }
	}
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	fault := func(p wire.PR) func(*calm) {
		return func(c *calm) {
			p.Repo, p.Number, p.Title = "me/shop", 4, "x"
			c.happen(c.kid, wire.Event{Kind: wire.PRs, PRs: []wire.PR{p}})
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		}
	}
	for name, play := range map[string]func(*calm){
		// 1. The tool.
		"1 without the tool": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.happen(c.boss, well("There is nothing.")...)
		},
		"1 only the step of the tool, and the server never heard it": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.happen(c.boss, append(c.uses(own+nothingForUser, ""), well("There is nothing.")...)...)
		},
		"1 only the server heard it": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "nothing", Why: "x"})
			c.happen(c.boss, well("There is nothing.")...)
		},
		"1 the server refused it": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "nothing"})
			c.happen(c.boss, append(c.uses(own+nothingForUser, ""), well("There is nothing.")...)...)
		},
		"1 said in the turn before": func(c *calm) {
			two := c.begin(c.boss, "", "/w", "c")
			c.happen(c.kid, well("I painted it.")...)
			c.finds(wire.Event{Kind: wire.Shared, Text: "x"}) // the app may not say that
			c.happen(two, well("I did it.")...)
			c.takes(c.boss)
			c.happen(c.boss, append(c.uses(own+nothingForUser, ""), well("There is nothing.")...)...)
		},
		"1 the reason asks something": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "nothing", Why: "is it?"})
			c.happen(c.boss, append(c.uses(own+nothingForUser, ""), well("There is nothing.")...)...)
		},
		"1 a new start of the server in the middle": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.starts()
			c.happen(c.boss, well("There is nothing.")...)
		},
		// 2. The message, of a thread.
		"2 a message that is not marked":    report(func(ev *wire.Event) { ev.Fine = false }),
		"2 a message about failed checks":   report(func(ev *wire.Event) { ev.Faults = []wire.Fault{{Repo: "a/b", Number: 1}} }),
		"2 with an end that a lead missed":  report(func(ev *wire.Event) { ev.Under = []wire.Ending{{Session: "x", Seq: 1}} }),
		"2 a wait for a limit":              report(func(ev *wire.Event) { ev.Waits = 5 }),
		"2 no report and no merge":          report(func(ev *wire.Event) { ev.About = 0 }),
		"2 about a session that is gone":    report(func(ev *wire.Event) { ev.Threads = append(ev.Threads, "gone") }),
		"2 from a session that is gone":     report(func(ev *wire.Event) { ev.From = "gone" }),
		"2 the answer to a choice":          report(func(ev *wire.Event) { ev.Answers = &wire.AnswerTo{ID: "c1"} }),
		"2 it asks something":               ended(well("Shall I paint it?")...),
		"2 it asks something, full width":   ended(well("塗りますか？")...),
		"2 it asks something, in Arabic":    ended(well("هل أبدأ؟")...),
		"2 it asked something before that":  did(wire.Event{Kind: wire.Text, Text: "Is it red?"}),
		"2 it went wrong":                   ended(wire.Event{Kind: wire.Text, Text: "x"}, turned, wire.Event{Kind: wire.Done, Text: "it broke"}),
		"2 it was stopped":                  ended(wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Stopped, Text: "the agent went away"}),
		"2 it was cut off":                  ended(wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: cutShort}),
		"2 a person halted it":              ended(wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done}),
		"2 the app does not say how":        ended(wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done}),
		"2 a step that a person refused":    did(wire.Event{Kind: wire.Ask, ID: "a", Tool: "Bash", Text: "rm"}, wire.Event{Kind: wire.Answer, ID: "a", By: "phone"}),
		"2 another model worked beside it":  did(wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Others: []string{"x"}}}),
		"2 a step that nobody knows":        did(wire.Event{Kind: "of a newer app"}),
		"2 the checks failed":               fault(wire.PR{State: wire.Review, Commit: "c1", Checks: wire.ChecksFailed}),
		"2 the checks failed, an older app": fault(wire.PR{State: wire.Review, Checks: wire.ChecksFailed}),
		"2 checks in a state of later":      fault(wire.PR{State: wire.Review, Checks: "odd"}),
		"2 a conflict":                      fault(wire.PR{State: wire.Review, Commit: "c1", Merge: wire.MergeConflicts}),
		"2 a reviewer wants changes":        fault(wire.PR{State: wire.Changes}),
		"2 closed without a merge":          fault(wire.PR{State: wire.Closed}),
		"2 the checks failed, and passed after that": func(c *calm) {
			c.checks(c.kid, wire.ChecksFailed)
			c.checks(c.kid, wire.ChecksPassed)
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"2 the checks failed, and that pull request is not in the list any more": func(c *calm) {
			c.checks(c.kid, wire.ChecksFailed)
			c.happen(c.kid, wire.Event{Kind: wire.PRs})
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"2 a question that was taken back": did(wire.Event{Kind: wire.Ask, ID: "a", Tool: "Bash", Text: "rm"}, wire.Event{Kind: wire.Answer, ID: "a", By: "cancelled"}),
		"2 a push that a rule refused":     did(wire.Event{Kind: wire.Tool, ID: "p", Tool: own + "push"}, wire.Event{Kind: wire.Result, ID: "p", Text: "no"}),
		"2 any report of a lead": func(c *calm) {
			c.kid = c.begin(c.boss, wire.Lead, "/w", "c")
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"2 a step was left out": func(c *calm) {
			ask := c.asks(c.kid, "rm x")
			c.later(tenMinutes)
			if !c.s.store.WasLeft(c.kid, ask) {
				c.t.Fatal("it waits")
			}
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"2 it is deleted before its report": func(c *calm) {
			if _, err := c.s.store.Append(c.kid, well("I painted it.")...); err != nil { // the server stopped just then
				c.t.Fatal(err)
			}
			if code, text := c.do("phone", "DELETE", "/api/sessions/"+c.kid, nil); code != http.StatusNoContent {
				c.t.Fatal(code, text)
			}
			c.finds()
		},
		"2 a person stopped it": func(c *calm) {
			c.must("phone", "POST", "/api/sessions/"+c.kid+"/stop", nil)
			c.happen(c.kid, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done})
			c.finds()
		},
		"2 a person replied in it, and which words are the answer is not certain": func(c *calm) {
			c.replies(c.boss, c.kid, "make it red")
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.kid)
			c.happen(c.kid, append([]wire.Event{{Kind: wire.Text, Text: "x", Alone: true}}, well("It is red.")...)...)
			c.finds()
		},
		"2 the answer to a reply asks something": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
			c.replies(c.boss, c.kid, "make it red")
			c.takes(c.kid)
			c.happen(c.kid, well("Which red?")...)
			c.finds()
		},
		"2 a person wrote in it": func(c *calm) {
			c.write(c.kid, "make it red")
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.kid)
			c.happen(c.kid, well("It is red.")...)
			if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.User, ID: store.NewID(), From: c.boss, By: wire.Coordinator, Text: "go on", Account: "c", Model: "m"}); err != nil {
				c.t.Fatal(err)
			}
			c.takes(c.kid)
			c.happen(c.kid, well("I went on.")...)
			c.finds()
		},
		"2 it is on a local model": func(c *calm) {
			c.kid, _, _ = c.s.store.Create(wire.Session{Parent: c.boss, Title: "x", Computer: c.pc, Place: wire.Direct, Folder: "/w", Account: "o", Model: "m", Own: true}, "go", "me")
			c.takes(c.kid)
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"2 it goes to a local model before the turn ends": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "go on", Account: "o", Model: "m", Own: true}); err != nil {
				c.t.Fatal(err)
			}
			c.finds()
		},
		"2 a lead with a task that is stuck": func(c *calm) {
			c.kid = c.begin(c.boss, wire.Lead, "/w", "c")
			if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "x", State: "stuck"}}}); err != nil {
				c.t.Fatal(err)
			}
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		// 3. Only that message, and no person.
		"3 a message of a person": func(c *calm) {
			c.write(c.boss, "how is it going")
			c.finds()
		},
		"3 a person writes in the middle": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.write(c.boss, "wait")
			c.finishes()
		},
		"3 a message of a person joined it": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.write(c.boss, "and the door?")
			name := store.CommandID(c.s.store.Pending(c.boss)[0])
			c.happen(c.boss, wire.Event{Kind: wire.Given, ID: name}, wire.Event{Kind: wire.Read, ID: name})
			c.finishes()
		},
		"3 a message of a person waits": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.write(c.boss, "wait")
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: store.CommandID(c.s.store.Pending(c.boss)[0]), OK: true})
			c.finishes()
		},
		"3 a summary that a person wants waits": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			if _, err := c.s.store.Append(c.boss, wire.Event{Kind: wire.Compact, ID: store.NewID()}); err != nil {
				c.t.Fatal(err)
			}
			c.finishes()
		},
		"3 it goes on after a cut": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.happen(c.boss, wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: cutShort})
			c.must("phone", "POST", "/api/sessions/"+c.boss+"/go-on", nil)
			c.finds()
		},
		"3 it begins by itself": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
			c.happen(c.boss, c.uses(own+"read_session", "")...)
			c.proposes()
			c.happen(c.boss, well("There is nothing.")...)
		},
		"3 a part of it began by itself": asked(wire.Event{Kind: wire.Text, Text: "x", Alone: true}),
		"3 it finishes two messages": func(c *calm) {
			two := c.begin(c.boss, "", "/w", "c")
			c.happen(c.kid, well("I painted it.")...)
			c.happen(two, well("I did it.")...)
			c.finds() // takes both at once, as an older app does
		},
		"3 no app said that it began": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: store.CommandID(c.s.store.Pending(c.boss)[0])})
			c.finishes()
		},
		// 4. It ended well.
		"4 it went wrong": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.happen(c.boss, turned, wire.Event{Kind: wire.Done, Text: "it broke"})
		},
		"4 the agent went away": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.happen(c.boss, turned, wire.Event{Kind: wire.Stopped, Text: "gone"})
		},
		"4 a person stopped it": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.must("phone", "POST", "/api/sessions/"+c.boss+"/stop", nil)
			c.happen(c.boss, well("x")...)
		},
		"4 the app says that it was stopped": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.happen(c.boss, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done})
		},
		"4 the app does not say how": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.happen(c.boss, wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done})
		},
		"4 the turn before it went wrong": func(c *calm) {
			c.write(c.boss, "go on")
			c.takes(c.boss)
			c.happen(c.boss, turned, wire.Event{Kind: wire.Done, Text: "it broke"})
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		// 5. What can be in it.
		"5 a question":                    asked(wire.Event{Kind: wire.Ask, ID: "a", Tool: "Read", Text: "x"}),
		"5 a summary":                     asked(wire.Event{Kind: wire.Compacted, OK: true, Text: "x"}),
		"5 a pull request":                asked(wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "a/b", Number: 1}}}),
		"5 another model":                 asked(wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Others: []string{"x"}}}),
		"5 a step of later":               asked(wire.Event{Kind: "of a newer app"}),
		"5 it left a choice":              stores(wire.Event{Kind: wire.LeftChoice, Choice: &wire.Choice{ID: "c1", Question: "x", Options: []string{"a", "b"}}}),
		"5 a choice closed":               stores(wire.Event{Kind: wire.LeftChoice, Choice: &wire.Choice{ID: "c1", How: wire.ChoiceTaken}}),
		"5 a shared file":                 stores(wire.Event{Kind: wire.Shared, Text: "x"}),
		"5 a decision":                    stores(wire.Event{Kind: wire.Decided, Decision: &wire.Decision{ID: "d1"}}),
		"5 a thread asks":                 stores(wire.Event{Kind: wire.Asked, Asked: &wire.AskMark{Session: "x", ID: "a"}}),
		"5 a reply ended":                 stores(wire.Event{Kind: wire.Told, Told: &wire.ReplyMark{Session: "x", Seq: 1}}),
		"5 a merge":                       stores(wire.Event{Kind: wire.Landing, Landing: &wire.Land{ID: "l", State: wire.LandMerged}}),
		"5 a line that could not be read": stores(wire.Event{Kind: wire.Lost}),
		"5 a failed step": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			list := c.uses("Read", "x")
			list[1].OK = false
			c.finds(list...)
		},
		"5 a step without an end": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.finds(c.uses("Read", "x")[0])
		},
		"5 an end without a step": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.finds(c.uses("Read", "x")[1])
		},
		// 6. The tools.
		"6 a command":              uses("Bash", "ls"),
		"6 a command on Windows":   uses("PowerShell", "ls"),
		"6 a command of Codex":     uses("Command", "ls"),
		"6 a subagent":             uses(wire.Subagent, "x"),
		"6 a change":               uses("Edit", "x"),
		"6 the web":                uses("WebFetch", "x"),
		"6 a tool of nobody":       uses("", "x"),
		"6 a tool of another one":  uses("mcp__other__read_session", "x"),
		"6 a name with more to it": uses("Reading", "x"),
		"6 the name without whose": uses("read_session", "x"),
		"6 a new session":          uses(own+"start_session", "x"),
		"6 a stop":                 uses(own+"stop_session", "x"),
		"6 putting away":           uses(own+"archive_session", "x"),
		"6 a merge":                uses(own+"merge_pull_request", "x"),
		"6 a decision":             uses(own+"keep_decision", "x"),
		"6 a choice":               uses(own+leaveChoice, "x"),
		"6 a file":                 uses(own+"shared_files", "x"),
		"6 the desktop":            uses(wire.DeskUse, "x"),
		"6 a choice with Codex":    uses("workmate", leaveChoice),
		"6 a step of a subagent": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			list := c.uses("Read", "x")
			list[0].Parent, list[1].Parent = "p", "p"
			c.finds(list...)
		},
		"6 something in the background": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			list := c.uses("Read", "x")
			list[0].Behind = true
			c.finds(list...)
		},
		// 7. The words.
		"7 it asks something":             asked(wire.Event{Kind: wire.Text, Text: "Shall I go on? I wait."}),
		"7 it asks something, full width": asked(wire.Event{Kind: wire.Text, Text: "続けますか？"}),
		"7 it asks something, in Arabic":  asked(wire.Event{Kind: wire.Text, Text: "هل أكمل؟"}),
		"7 a text of Workmate":            asked(wire.Event{Kind: wire.Text, Tool: wire.Self, Text: "x"}),
		// More steps than are read.
		"a turn that is too long": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			list := []wire.Event{}
			for range store.MostQuiet / 2 {
				list = append(list, c.uses("Read", "x")...)
			}
			c.finds(list...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			play(c)
			if c.hidden() {
				t.Error("it does not show")
			}
			if x := c.session(c.boss); x.Shown != 0 {
				t.Errorf("the row says that it does not show: %+v", x)
			}
		})
	}
}

func uses(tool, about string) func(*calm) {
	return func(c *calm) { c.happen(c.kid, well("I painted it.")...); c.finds(c.uses(tool, about)...) }
}

// stores puts a step of the server itself in the turn.
func stores(ev wire.Event) func(*calm) {
	return func(c *calm) {
		c.t.Helper()
		c.happen(c.kid, well("I painted it.")...)
		c.takes(c.boss)
		if _, err := c.s.store.Append(c.boss, ev); err != nil {
			c.t.Fatal(err)
		}
		c.finishes()
	}
}

// finishes is the rest of finds, for a turn that began.
func (c *calm) finishes() {
	c.t.Helper()
	c.proposes()
	c.happen(c.boss, well("There is nothing for you.")...)
}

// report changes the message that begins the turn, as if the server had written it like that.
func report(change func(*wire.Event)) func(*calm) {
	return func(c *calm) {
		c.t.Helper()
		c.happen(c.kid, well("I painted it.")...)
		path := filepath.Join(c.s.opt.Dir, "sessions", c.boss+".jsonl")
		b, err := os.ReadFile(path)
		if err != nil {
			c.t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		var ev wire.Event
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &ev); err != nil || !ev.Fine {
			c.t.Fatal(err, lines[len(lines)-1])
		}
		change(&ev)
		b, _ = json.Marshal(ev)
		lines[len(lines)-1] = string(b)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			c.t.Fatal(err)
		}
		c.again()
		c.finds()
	}
}

// What went wrong in a session under a lead is not in the steps of that lead. The turn on its report shows.
func TestWhatWentWrongUnderALeadShows(t *testing.T) {
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	pr := func(p wire.PR) func(*calm, string) {
		return func(c *calm, id string) {
			p.Repo, p.Number, p.Title, p.Commit = "me/shop", 4, "x", "c1"
			c.happen(id, append([]wire.Event{{Kind: wire.PRs, PRs: []wire.PR{p}}}, well("I did it.")...)...)
		}
	}
	for name, play := range map[string]func(c *calm, id string){
		"nothing":      func(c *calm, id string) { c.happen(id, well("I did it.")...) },
		"it broke":     func(c *calm, id string) { c.happen(id, turned, wire.Event{Kind: wire.Done, Text: "it broke"}) },
		"it went away": func(c *calm, id string) { c.happen(id, wire.Event{Kind: wire.Stopped, Text: "the agent went away"}) },
		"a person stopped it": func(c *calm, id string) {
			c.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
			c.happen(id, turned, wire.Event{Kind: wire.Done})
		},
		"a person refused a step": func(c *calm, id string) {
			c.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": c.asks(id, "rm x"), "ok": false})
			c.happen(id, well("I did the rest.")...)
		},
		"it asked something":     func(c *calm, id string) { c.happen(id, well("Shall I throw the old data away?")...) },
		"its checks failed":      pr(wire.PR{State: wire.Review, Checks: wire.ChecksFailed}),
		"it has a conflict":      pr(wire.PR{State: wire.Review, Merge: wire.MergeConflicts}),
		"its request was closed": pr(wire.PR{State: wire.Closed}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			lead := c.begin(c.boss, wire.Lead, "/w", "c")
			under := c.begin(lead, "", "/w", "c")
			c.happen(lead, well("I started it.")...)
			play(c, under)
			for range 5 { // it hears that, and maybe of the pull request too
				if len(c.s.store.Pending(lead)) > 0 {
					c.takes(lead)
					c.happen(lead, well("All steps are over.")...)
				}
			}
			if busy(c.session(lead)) || busy(c.session(under)) || len(c.s.store.Pending(c.boss)) != 1 {
				t.Fatalf("the coordinator got %+v", c.s.store.Pending(c.boss))
			}
			if c.finds(); c.hidden() {
				t.Error("it is hidden")
			}
		})
	}
}

// What the tests above change does nothing by itself: without the one thing that they break, it is hidden.
func TestWhatBreaksNothing(t *testing.T) {
	for name, play := range map[string]func(*calm){
		"the message as it was": report(func(*wire.Event) {}),
		"a step of the server":  stores(wire.Event{Kind: wire.KeptState, Text: "x"}),
		"a tool in the list":    uses("Read", "x"),
		"a pull request": func(c *calm) {
			c.happen(c.kid, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 4, State: wire.Review, Commit: "c1", Checks: wire.ChecksRunning}}})
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"a thread with a step that is stuck": func(c *calm) {
			if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "x", State: "stuck"}}}); err != nil {
				c.t.Fatal(err)
			}
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"a step that a person approved": func(c *calm) {
			c.must("phone", "POST", "/api/sessions/"+c.kid+"/answer", map[string]any{"id": c.asks(c.kid, "ls"), "ok": true})
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
		},
		"a reply that the user sees the answer to": func(c *calm) {
			c.replies(c.boss, c.kid, "make it red")
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.kid)
			c.happen(c.kid, well("It is red.")...)
			c.finds()
		},
		"a second piece of work": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.finds()
			if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.User, ID: store.NewID(), From: c.boss, By: wire.Coordinator, Text: "go on", Account: "c", Model: "m"}); err != nil {
				c.t.Fatal(err)
			}
			c.takes(c.kid)
			c.happen(c.kid, well("I went on.")...)
			c.finds()
		},
		"more behind the end, in one go": func(c *calm) {
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.proposes()
			c.happen(c.boss, append(well("There is nothing for you."), wire.Event{Kind: wire.Branch, Text: "b"})...)
		},
		"a report that comes in the middle": func(c *calm) {
			two := c.begin(c.boss, "", "/w", "c")
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			c.happen(two, well("I did it.")...)
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: wire.Has + store.CommandID(c.s.store.Pending(c.boss)[0])})
			c.finishes()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			if play(c); !c.hidden() {
				t.Error("it shows")
			}
		})
	}
}

// starts is a new start of the server. What it only knew is gone.
func (c *calm) starts() {
	c.s.mu.Lock()
	c.s.nothing = nil
	c.s.mu.Unlock()
	c.again()
}

// Merges that all happened can bring nothing, and all else about a merge shows.
func TestAMergeThatBringsNothing(t *testing.T) {
	for name, x := range map[string]struct {
		state, why string
		change     func(*wire.Land)
		own, want  bool
	}{
		"merged":                       {state: wire.LandMerged, want: true},
		"merged, but into another one": {state: wire.LandMerged, why: "but into another branch"},
		"not merged":                   {state: wire.LandEnded, why: "its checks failed"},
		"not merged, and nobody knows": {state: wire.LandEnded},
		"perhaps merged":               {state: wire.LandEnded, change: func(x *wire.Land) { x.Unsure = true }},
		"its checks failed":            {state: wire.LandEnded, change: func(x *wire.Land) { x.Fault = true }},
		"merged, with a fault":         {state: wire.LandMerged, change: func(x *wire.Land) { x.Fault = true }},
		"merged, with a failed check":  {state: wire.LandMerged, change: func(x *wire.Land) { x.Failed = []string{"test"} }},
		"of a thread on a local model": {state: wire.LandMerged, own: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			c.checks(c.kid, wire.ChecksRunning)
			c.happen(c.kid, well("I made it.")...)
			c.takes(c.boss)
			land := c.waits(c.boss, 3)
			c.happen(c.boss, well("It goes in once its checks are green.")...)
			if x.own {
				if _, err := c.s.store.Append(c.kid, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "x", Account: "o", Model: "m", Own: true}); err != nil {
					t.Fatal(err)
				}
				c.takes(c.kid)
				c.happen(c.kid, well("x")...)
			}
			if x.change != nil {
				x.change(&land)
			}
			c.over(c.boss, land, x.state, x.why)
			if lands, _ := c.told(c.boss); len(lands) != 1 {
				t.Fatalf("%+v", lands)
			}
			if c.finds(); c.hidden() != x.want {
				t.Errorf("hidden: %v", !x.want)
			}
		})
	}
	// Two at once, of which one was not merged.
	c := newCalm(t)
	c.takes(c.boss)
	me := c.session(c.boss)
	yes, no := landing(3), landing(4)
	yes.State, no.State = wire.LandMerged, wire.LandEnded
	perhaps := yes
	perhaps.Unsure = true
	if !c.s.landEvent(me, []wire.Land{yes}).Fine || c.s.landEvent(me, []wire.Land{yes, no}).Fine || c.s.landEvent(me, []wire.Land{perhaps}).Fine || c.s.landEvent(c.session(c.kid), []wire.Land{yes}).Fine {
		t.Error("two merges, or one of a session that is no coordinator")
	}
}

// needs gives what each row of the coordinator said since the last time that it needs, without the same
// thing twice, and empty for nothing.
func (c *calm) needs() (list []string) {
	for _, x := range c.rows(c.boss) {
		text := ""
		if x.Need != nil {
			text = fmt.Sprintf("%s %d", x.Need.Kind, x.Need.Seq)
		}
		if len(list) == 0 || list[len(list)-1] != text {
			list = append(list, text)
		}
	}
	return list
}

func (c *calm) needsNow() string {
	for _, x := range c.s.state().Sessions {
		if x.ID == c.boss && x.Need != nil {
			return fmt.Sprintf("%s %d", x.Need.Kind, x.Need.Seq)
		}
	}
	return ""
}

func (c *calm) expects(what string, want ...string) {
	c.t.Helper()
	if got := c.needs(); !slices.Equal(got, want) || c.needsNow() != want[len(want)-1] {
		c.t.Errorf("%s: it needs %q, and now %q, not %q", what, got, c.needsNow(), want)
	}
}

func TestWhatDoesNotShowNeedsNobody(t *testing.T) {
	// The answer to the user ended while work was out. Once that is over, the answer is ready, and not the
	// turn that does not show. It stays so after a second one, and after a new start of the server.
	c := newCalm(t)
	two := c.begin(c.boss, "", "/w", "c")
	c.expects("with work out", "")
	at := fmt.Sprintf("ready %d", c.session(c.boss).Ended)
	for _, x := range []struct{ kid, needs string }{{c.kid, ""}, {two, at}} {
		c.happen(x.kid, well("I painted it.")...)
		if c.finds(); !c.hidden() {
			t.Fatal("it shows")
		}
		if got := c.needsNow(); got != x.needs {
			t.Errorf("after a hidden turn it needs %q, not %q", got, x.needs)
		}
	}
	c.expects("the last work ended", "", at)
	c.starts()
	if got := c.needsNow(); got != at {
		t.Errorf("after a new start of the server: %q", got)
	}

	// It shows: then it is ready, at its own end.
	c = newCalm(t)
	c.needs()
	c.happen(c.kid, well("I painted it.")...)
	c.takes(c.boss)
	c.happen(c.boss, well("It is painted.")...)
	c.expects("a turn that shows", "", fmt.Sprintf("ready %d", c.session(c.boss).Ended))

	// The report waited behind the answer to the user. That answer nobody saw yet, so it still asks for them.
	c = newCalm(t)
	c.write(c.boss, "how is it")
	c.takes(c.boss)
	c.happen(c.kid, well("I painted it.")...)
	c.needs()
	c.happen(c.boss, well("It goes well.")...)
	at = fmt.Sprintf("ready %d", c.session(c.boss).Last)
	two = c.begin(c.boss, "", "/w", "c")
	for _, kid := range []string{"", two} { // the second hidden turn takes nothing away
		if kid != "" {
			c.happen(kid, well("I did it.")...)
		}
		if c.finds(); !c.hidden() {
			t.Fatal("it shows")
		}
	}
	c.expects("an answer before it", "", at)
	c.starts()
	if got := c.needsNow(); got != at {
		t.Errorf("after a new start of the server: %q", got)
	}
}

// What needed a person before a turn that does not show, needs one after it at the same step.
func TestANeedStaysThroughAHiddenTurn(t *testing.T) {
	// The work of the thread cannot be told, so nothing is out for the coordinator and it is ready.
	deaf := func(c *calm, is bool) {
		c.s.mu.Lock()
		defer c.s.mu.Unlock()
		r := c.l.hello.Rights[0].Who["c"]
		if r.Use = wire.Yes; is {
			r.Use = wire.No
		}
		c.l.hello.Rights[0].Who["c"] = r
	}
	c := newCalm(t)
	deaf(c, true)
	c.happen(c.kid, well("I painted it.")...)
	c.s.pushRow(c.boss)
	want := fmt.Sprintf("ready %d", c.session(c.boss).Ended)
	if got := c.needsNow(); got != want {
		t.Fatalf("before: %q", got)
	}
	deaf(c, false)
	c.s.report(c.kid)
	c.finds()
	if got := c.needsNow(); !c.hidden() || got != want {
		t.Errorf("hidden %v, and it needs %q, not %q", c.hidden(), got, want)
	}

	// A choice that waits.
	c = newCalm(t)
	c.takes(c.boss)
	c.write(c.boss, "x")
	c.takes(c.boss)
	if code, text := c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "choice", Question: "Which one?", Options: []string{"a", "b"}}); code != http.StatusOK {
		t.Fatal(code, text)
	}
	at := fmt.Sprintf("ready %d", c.session(c.boss).Chosen)
	c.happen(c.boss, well("I left a choice.")...)
	c.needs()
	if got := c.needsNow(); got != at {
		t.Fatalf("a choice: %q", got)
	}
	c.happen(c.kid, well("I painted it.")...)
	c.finds()
	if got := c.needsNow(); !c.hidden() || got != at {
		t.Errorf("a choice, after a hidden turn: %q, not %q", got, at)
	}
}

// A turn with the list in it shows, also if the coordinator finds that it has nothing for the user.
func TestATurnWithTheListShows(t *testing.T) {
	c := newCalm(t)
	c.happen(c.kid, well("I painted it.")...)
	c.takes(c.boss)
	if _, err := c.s.store.Append(c.boss, wire.Event{Kind: wire.Showed}); err != nil {
		t.Fatal(err)
	}
	c.proposes()
	c.happen(c.boss, well("Nothing for you.")...)
	if c.hidden() {
		t.Error("the step is in a hidden turn")
	}

	c = newCalm(t)
	c.write(c.boss, "how are things?")
	c.takes(c.boss)
	if code, text := c.asksList(c.boss); code != http.StatusOK {
		t.Fatal(code, text)
	}
	c.happen(c.boss, c.uses(own+showWaiting, "")...)
	c.proposes()
	c.happen(c.boss, well("Nothing for you.")...)
	if evs, _ := c.ofPage(); c.hidden() || !slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Showed }) {
		t.Error("the user does not see it")
	}
	// Who looks back does not find that it was used either: what came of it is a step of its own.
	got, err := c.s.supervised(c.session(c.boss), c.l, wire.SupervisorAsk{Session: c.boss, Do: "back", From: 1})
	if err != nil || strings.Contains(got.Text, showWaiting) || !strings.Contains(got.Text, "how are things?") {
		t.Errorf("%v %s", err, got.Text)
	}
}

// Only the server says that a turn does not show.
func TestNobodyElseHidesATurn(t *testing.T) {
	c := newCalm(t)
	c.write(c.boss, "how is it")
	c.takes(c.boss)
	q := &wire.QuietTurn{First: 1, Last: c.session(c.boss).Last + 1}
	c.happen(c.boss, wire.Event{Kind: wire.Text, Text: "badly", Fine: true, Quiet: q}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Fine: true, Quiet: q},
		wire.Event{Kind: wire.Quiet, Quiet: q}, wire.Event{Kind: wire.User, Text: "x", From: c.kid, Fine: true})
	for _, ev := range c.steps(c.boss) {
		if ev.Fine || ev.Quiet != nil || ev.Kind == wire.Quiet || ev.Text == "x" {
			t.Errorf("the app wrote %+v", ev)
		}
	}
	for path, body := range map[string]map[string]any{
		"/messages": {"text": "hello", "fine": true, "from": c.kid, "about": 3, "quiet": q, "kind": wire.Quiet},
		"/quiet":    {"first": 1, "last": 2},
	} {
		c.do("phone", "POST", "/api/sessions/"+c.boss+path, body)
		c.do("pc", "POST", "/api/sessions/"+c.boss+path, body)
	}
	c.do("phone", "POST", "/api/sessions", map[string]any{"computer": c.pc, "folder": "/w", "account": "c", "model": "m", "text": "x", "role": wire.Coordinator, "shown": 5, "fine": true})
	for _, x := range c.s.store.List() {
		for _, ev := range c.steps(x.ID) {
			if ev.Fine || ev.Quiet != nil || ev.Kind == wire.Quiet {
				t.Errorf("a person or an app wrote %+v", ev)
			}
		}
		if x.Shown != 0 {
			t.Errorf("%+v", x)
		}
	}

	// The tool: only a coordinator, only at work, and with a short reason.
	nothing := wire.SupervisorAsk{Session: c.boss, Do: "nothing", Why: "x"}
	long := nothing
	long.Why = strings.Repeat("é", maxNothing)
	if code, text := c.do("pc", "POST", "/api/app/lead", long); code != http.StatusOK {
		t.Error(code, text)
	}
	lead := c.begin(c.boss, wire.Lead, "/w", "c")
	for name, q := range map[string]wire.SupervisorAsk{"a lead": {Session: lead, Do: "nothing", Why: "x"}, "an ordinary one": {Session: c.kid, Do: "nothing", Why: "x"}, "without a reason": {Session: c.boss, Do: "nothing", Why: " \n"},
		"a long reason": {Session: c.boss, Do: "nothing", Why: long.Why + "e"}, "none": {Session: "x", Do: "nothing", Why: "x"}} {
		if code, _ := c.do("pc", "POST", "/api/app/lead", q); code == http.StatusOK {
			t.Errorf("%s may say it", name)
		}
	}
	if code, _ := c.do("phone", "POST", "/api/app/lead", nothing); code == http.StatusOK {
		t.Error("a phone may say it")
	}
}

// If the server stops just before the step, the turn shows. What was hidden stays that, whoever reads it.
func TestAHiddenTurnAfterARestart(t *testing.T) {
	c := newCalm(t)
	c.happen(c.kid, well("I painted it.")...)
	c.finds()
	was, evs := c.session(c.boss), c.steps(c.boss)
	_, page := c.ofPage()
	c.starts()
	if now := c.session(c.boss); !c.hidden() || !reflect.DeepEqual(now, was) {
		t.Errorf("after a new start:\n%+v\nnot\n%+v", now, was)
	}
	if _, now := c.ofPage(); now != page || !strings.Contains(page, `"kind":"quiet"`) {
		t.Errorf("a page gets\n%s\nnot\n%s", now, page)
	}
	// Reading back, in parts.
	_, last := c.do("phone", "GET", fmt.Sprintf("/api/sessions/%s/events?own=1&before=%d", c.boss, was.Last), nil)
	if strings.Contains(last, `"kind":"quiet"`) {
		t.Error("the parts are not by number")
	}
	// Without its last line.
	path := filepath.Join(c.s.opt.Dir, "sessions", c.boss+".jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.LastIndex(strings.TrimSuffix(string(b), "\n"), "\n") + 1
	for _, end := range []int{cut, cut + 20} { // before it, and in the middle
		if err := os.WriteFile(path, b[:end], 0o600); err != nil {
			t.Fatal(err)
		}
		c.starts()
		if x := c.session(c.boss); c.hidden() || x.Shown != 0 || x.Now.Text == "It is at work." || len(c.steps(c.boss)) != len(evs)-1 {
			t.Errorf("cut at %d: %+v %+v", end, x, x.Now)
		}
	}
}

// A model gets the same with a hidden turn as with one that shows. Only the numbers of what comes after
// it differ, because the step has one.
func TestTheModelNeverHearsThatATurnIsHidden(t *testing.T) {
	tells := func(hides bool) (out []string) {
		c := newCalm(t)
		c.happen(c.kid, well("I painted it.")...)
		c.takes(c.boss)
		code, text := c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "nothing", Why: "its checks run"})
		if out = append(out, fmt.Sprint(code, text)); !hides {
			c.s.decided(c.boss)
		}
		c.happen(c.boss, append(c.uses(own+nothingForUser, ""), well("Nothing for you.")...)...)
		if c.hidden() != hides {
			t.Fatal("hidden:", !hides)
		}
		if !hides { // a step in the same place that nobody sees either
			if _, err := c.s.store.Append(c.boss, wire.Event{Kind: wire.Measured}); err != nil {
				t.Fatal(err)
			}
		}
		me := c.session(c.boss)
		for _, q := range []wire.SupervisorAsk{{Do: "look"}, {Do: "read", To: c.kid}, {Do: "back"}, {Do: "back", From: 1}, {Do: "back", Find: "nothing"}, {Do: "back", Open: true}} {
			q.Session = c.boss
			got, err := c.s.supervised(me, c.l, q)
			out = append(out, fmt.Sprintf("%+v %v", got, err))
		}
		out = append(out, c.s.store.History(c.boss, me.Last+1, store.MaxHistory), c.s.said(c.boss, 4000, 0), c.s.ending(c.boss, 0, 0),
			c.s.recall(c.l, me, wire.Event{Seq: me.Last + 1, Kind: wire.User, Account: "d", Model: "m"}).text)
		c.write(c.boss, "go on")
		for _, x := range c.got() {
			out = append(out, x.Text+x.History+x.Type)
		}
		for i := range out {
			out[i] = regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d|\d+ (seconds?|minutes?) ago`).ReplaceAllString(strings.ReplaceAll(strings.ReplaceAll(out[i], c.kid, "KID"), c.boss, "BOSS"), "T")
		}
		return out
	}
	with, without := tells(true), tells(false)
	if len(with) != len(without) {
		t.Fatal(len(with), len(without))
	}
	for i := range with {
		if with[i] != without[i] || strings.Contains(with[i], "quiet") || strings.Contains(with[i], nothingForUser) && !strings.HasPrefix(with[i], "User: ") {
			t.Errorf("%d: with a hidden turn\n%s\nand with one that shows\n%s", i, with[i], without[i])
		}
	}
}

// got gives the messages that went to an agent since the last time.
func (c *calm) got() (list []wire.Command) {
	for len(c.l.out) > 0 {
		if x := <-c.l.out; x.Session == c.boss && store.ForAgent(x.Type) {
			list = append(list, x)
		}
	}
	return list
}
