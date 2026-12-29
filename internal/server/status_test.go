package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// An agent with an outside model can ask for the status. Of a private session it
// only hears that there is one that holds the update up.
func TestTheStatusKeepsPrivateSessionsPrivate(t *testing.T) {
	srv, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	begin := func(x wire.Session) string {
		x.Computer, x.Folder, x.Account = "pc", "/w", "a"
		id, _, err := srv.store.Create(x, "SECRET", "phone")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	open := begin(wire.Session{Title: "The shop"})
	own := begin(wire.Session{Title: "SECRET", Own: true})
	stopped := begin(wire.Session{Title: "SECRET too", Own: true})
	if _, err := srv.store.Append(stopped, wire.Event{Kind: wire.Done, Text: "SECRET end"}); err != nil {
		t.Fatal(err)
	}

	n := &net{t: t, srv: srv}
	steps := []wire.Step{
		{ID: "a", Session: open, Kind: wire.StepRuns, Tool: "Bash", Text: "make test", Since: 1},
		{ID: "b", Session: own, Kind: wire.StepBackground, Tool: "SECRET tool", Text: "SECRET command", Since: 2, Sign: 3, Asked: own, Said: wire.LookWorks, Why: "SECRET reason", Person: true},
		{ID: "c", Session: own, Kind: wire.StepQuestion, Tool: "SECRET tool", Text: "SECRET question", Since: 4},
		{ID: "d", Session: open, Kind: wire.StepHelper, Text: "look", Since: 5, Asked: own, Said: wire.LookStuck, Why: "SECRET words of its supervisor"},
		{ID: "e", Session: open, Kind: wire.StepHelper, Text: "read", Since: 6, Asked: open, Said: wire.LookWorks, Why: "halfway"},
		{ID: "f", Session: "gone", Kind: wire.StepRuns, Text: "SECRET of who knows"},
	}
	n.sets(update{ID: "u", Computer: "pc", Phase: wire.UpdateGathering, Since: 1, Looks: true, Steps: steps})
	got := srv.UpdateState(false)
	want := []UpdateStep{
		{Step: steps[0], Title: "The shop"},
		{Step: wire.Step{ID: "b", Session: own, Kind: wire.StepBackground, Text: "at work", Since: 2, Sign: 3, Asked: own, Said: wire.LookWorks, Person: true}, Title: "A session on a local model", Long: true},
		{Step: wire.Step{ID: "c", Session: own, Kind: wire.StepQuestion, Text: "waits for an answer", Since: 4}, Title: "A session on a local model"},
		{Step: wire.Step{ID: "d", Session: open, Kind: wire.StepHelper, Text: "look", Since: 5, Asked: own, Said: wire.LookStuck}, Title: "The shop"},
		{Step: steps[4], Title: "The shop"},
		{Step: wire.Step{ID: "f", Session: "gone", Kind: wire.StepRuns, Text: "at work"}},
	}
	if len(got.Steps) != len(want) {
		t.Fatalf("%+v", got.Steps)
	}
	for i := range want {
		if got.Steps[i] != want[i] {
			t.Errorf("%+v, want %+v", got.Steps[i], want[i])
		}
	}
	if got.Code != UpdateChoose {
		t.Errorf("a script does not hear that a person has to choose: %d", got.Code)
	}
	all, _ := json.Marshal(got)

	// Afterwards it says how they went on.
	n.sets(update{ID: "u", Computer: "pc", Phase: wire.UpdateDone, Since: 1, Steps: []wire.Step{}, Went: []went{{Session: open}, {Session: own}, {Session: stopped}}})
	got = srv.UpdateState(false)
	if len(got.Went) != 3 || got.Went[0] != (UpdateWent{open, "The shop", "waiting", ""}) || got.Went[1] != (UpdateWent{own, "A session on a local model", "waiting", ""}) ||
		got.Went[2] != (UpdateWent{stopped, "A session on a local model", "not", "the page says why"}) {
		t.Errorf("%+v", got.Went)
	}
	after, _ := json.Marshal(got)
	if s := string(all) + string(after); strings.Contains(s, "SECRET") {
		t.Errorf("it shows what is private:\n%s", s)
	}
	if steps[1].Text != "SECRET command" {
		t.Error("the update itself lost what a session does")
	}
}
