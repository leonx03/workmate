package server

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func diagnose(evs ...wire.Event) (out []wire.Diagnosis) {
	d := newDiagnosis(func(x *wire.Diagnosis) { out = append(out, *x) })
	for i, ev := range evs {
		ev.Seq = int64(i + 1)
		d.add(ev)
	}
	d.finish()
	return out
}

func TestDiagnosis(t *testing.T) {
	user := func(id string) wire.Event {
		return wire.Event{Kind: wire.User, ID: id, Text: "secret", Account: "a", Model: "m"}
	}
	got := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: "user:" + id} }
	turned := func(x wire.Turn) wire.Event { return wire.Event{Kind: wire.Turned, Turn: &x} }
	list := diagnose(
		user("1"), got("1"), user("2"), got("2"), // the second waits in line
		wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "secret", Detail: "secret"},
		wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash"}, wire.Event{Kind: wire.Answer, ID: "q", By: "phone"},
		wire.Event{Kind: wire.Ask, ID: "q2", Tool: "Bash"}, wire.Event{Kind: wire.Answer, ID: "q2", By: "Workmate", Nobody: true}, // no refusal
		wire.Event{Kind: wire.Result, ID: "t", Text: "secret", MS: 700},
		turned(wire.Turn{Model: 300, Tools: 700}), wire.Event{Kind: wire.Done, MS: 1000},
		turned(wire.Turn{Own: true, Compact: 50}),
		turned(wire.Turn{Queue: 1000, Model: 5}), wire.Event{Kind: wire.Done, MS: 5, Text: "API Error: 429 secret"},
		user("3"), got("3"), wire.Event{Kind: wire.Stopped, Text: "no such folder"},
		user("4"), got("4"), user("5"), got("5"), user("6"),
		turned(wire.Turn{Model: 9}), wire.Event{Kind: wire.Stopped, Text: "exit status 1"},
	)
	want := []struct{ end, why string }{{wire.EndOK, ""}, {wire.EndOK, ""}, {wire.EndBad, wire.WhyLimit}, {wire.EndBad, wire.WhyStart}, {wire.EndBad, wire.WhyCrash}, {wire.EndBad, wire.WhyCrash}, {wire.EndWorking, ""}}
	if len(list) != len(want) {
		t.Fatalf("%d turns: %+v", len(list), list)
	}
	for i, w := range want {
		if list[i].End != w.end || list[i].Why != w.why {
			t.Errorf("turn %d: %s %s, not %v", i, list[i].End, list[i].Why, w)
		}
	}
	one := list[0]
	if len(one.Tools) != 1 || one.Tools[0] != (wire.ToolUse{Name: "Bash", N: 1, Bad: 1, MS: 700, Max: 700}) || one.Refused != 1 || one.MS != 1000 {
		t.Errorf("%+v", one)
	}
	if b, _ := json.Marshal(list); strings.Contains(string(b), "secret") {
		t.Errorf("it holds something of the conversation: %s", b)
	}
}

// How often a conversation was shortened, and whether what was asked went back.
func TestDiagnosisOfSummaries(t *testing.T) {
	msg := func(id string) []wire.Event {
		return []wire.Event{{Kind: wire.User, ID: id, Text: "secret", Account: "a", Model: "m"}, {Kind: wire.Got, ID: "user:" + id, OK: true}}
	}
	sum, gave, not, done := wire.Event{Kind: wire.Compacted, OK: true, Text: "secret"}, wire.Event{Kind: wire.GaveBack, OK: true, Text: "secré"}, wire.Event{Kind: wire.GaveBack, Why: "secret"}, wire.Event{Kind: wire.Done}
	talk := func(name string) wire.Event { return wire.Event{Kind: wire.Agent, ID: name, Account: "a"} }
	for what, x := range map[string]struct {
		evs  []wire.Event
		want wire.Shortened
	}{
		"none":                      {[]wire.Event{done}, wire.Shortened{}},
		"at once":                   {[]wire.Event{sum, gave, done}, wire.Shortened{Times: 1, AtOnce: 1, Chars: 5}},
		"at once, after the turn":   {[]wire.Event{sum, done, gave}, wire.Shortened{Times: 1, AtOnce: 1, Chars: 5}},
		"twice in a turn":           {[]wire.Event{sum, gave, sum, gave, done}, wire.Shortened{Times: 2, AtOnce: 2, Chars: 10}},
		"later in the turn":         {[]wire.Event{sum, not, gave, done}, wire.Shortened{Times: 1, Late: 1, Chars: 5}},
		"with the next message":     {append([]wire.Event{sum, done}, append(msg("2"), gave, done)...), wire.Shortened{Times: 1, Late: 1, Chars: 5}},
		"never":                     {[]wire.Event{sum, not, done}, wire.Shortened{Times: 1, Not: 1}},
		"not before the next one":   {[]wire.Event{sum, not, sum, gave, done}, wire.Shortened{Times: 2, AtOnce: 1, Not: 1, Chars: 5}},
		"a summary that failed":     {[]wire.Event{{Kind: wire.Compacted, Text: "secret"}, done}, wire.Shortened{}},
		"the row of a new one":      {[]wire.Event{{Kind: wire.Compacted, OK: true, By: "Workmate"}, done}, wire.Shortened{}},
		"another account":           {append([]wire.Event{talk("t"), done}, append(msg("2"), talk("u"), gave, done)...), wire.Shortened{}},
		"another account after one": {append([]wire.Event{talk("t"), sum, done}, append(msg("2"), talk("u"), gave, done)...), wire.Shortened{Times: 1, Not: 1}},
	} {
		var got wire.Shortened
		d := newDiagnosis(func(*wire.Diagnosis) {})
		d.short = func(at *wire.Diagnosis, x wire.Shortened) {
			if at.Account != "a" || at.Model != "m" {
				t.Errorf("%s: of %+v", what, at)
			}
			shortens(&got, x)
		}
		for _, ev := range append(msg("1"), x.evs...) {
			d.add(ev)
		}
		d.finish()
		if got != x.want {
			t.Errorf("%s: %+v, not %+v", what, got, x.want)
		}
	}
}

// Messages that joined a turn are a part of that, and what comes after it has its own.
func TestDiagnosisOfWhatJoined(t *testing.T) {
	user := func(id string) wire.Event { return wire.Event{Kind: wire.User, ID: id, Account: "a", Model: "m"} }
	got := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: "user:" + id, OK: true} }
	read := func(id string) wire.Event { return wire.Event{Kind: wire.Read, ID: "user:" + id} }
	list := diagnose(user("1"), got("1"), user("2"), user("3"), user("4"), read("2"), read("3"), read("3"), wire.Event{Kind: wire.Done, MS: 7},
		got("4"), wire.Event{Kind: wire.Done, Text: "exit status 1"})
	if len(list) != 2 || list[0].Seq != 1 || list[0].End != wire.EndOK || list[0].MS != 7 || list[1].Seq != 5 || list[1].End != wire.EndBad {
		t.Errorf("%+v", list)
	}
}

func TestTheLongestSilence(t *testing.T) {
	var all wire.Turn
	for _, ms := range []int64{8000, 64000, 16000} {
		sum(&all, &wire.Turn{Silent: ms})
	}
	if all.Silent != 64000 {
		t.Errorf("%d", all.Silent)
	}
}

func TestWhy(t *testing.T) {
	for text, want := range map[string]string{
		"Not logged in · Please run /login":             wire.WhySignIn,
		"You've hit your session limit":                 wire.WhyLimit,
		"Prompt is too long":                            wire.WhyFull,
		"API Error: 529 Overloaded":                     wire.WhyBusy,
		"API Error: Unable to connect to API":           wire.WhyNetwork,
		"Workmate restarted on this computer":           wire.WhyRestart,
		"This computer was almost out of memory, ":      wire.WhyMemory,
		"something new":                                 wire.WhyOther,
		"Context limit reached":                         wire.WhyFull,
		"Disk quota exceeded":                           wire.WhyOther,
		"You exceeded your current quota":               wire.WhyLimit,
		"You've reached your Fable limit for this week": wire.WhyLimit,
		"You're out of usage credits":                   wire.WhyLimit,
		"Your workspace is out of credits":              wire.WhyLimit,
		"You hit your spend cap":                        wire.WhyLimit,
		"You've hit your 5-hour limit · resets 2:10pm (UTC) · out of usage credits": wire.WhyLimit,
	} {
		if got := why(wire.Event{Kind: wire.Done, Text: text}, true); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
}

// What the app measured comes out for the session and for the model.
func TestDiagnosticsOverTheNetwork(t *testing.T) {
	n := newNet(t)
	n.join("phone", "")
	pc := n.join("pc", "key")
	id, _, err := n.srv.store.Create(wire.Session{Title: "secret", Computer: pc, Folder: "/secret", Account: "a", Model: "m"}, "secret", "phone")
	if err != nil {
		t.Fatal(err)
	}
	post := []wire.Posted{
		{Session: id, Event: wire.Event{Src: "x", N: 1, Kind: wire.Turned, Turn: &wire.Turn{Model: 40, In: 9, First: 7}}},
		{Session: id, Event: wire.Event{Src: "x", N: 2, Kind: wire.Compacted, OK: true, Text: "secret"}},
		{Session: id, Event: wire.Event{Src: "x", N: 3, Kind: wire.GaveBack, Why: "secret"}},
		{Session: id, Event: wire.Event{Src: "x", N: 4, Kind: wire.GaveBack, OK: true, Text: "secret", From: "secret"}},
		{Session: id, Event: wire.Event{Src: "x", N: 5, Kind: wire.Compacted, OK: true, Text: "secret"}},
		{Session: id, Event: wire.Event{Src: "x", N: 6, Kind: wire.Done, MS: 40}},
	}
	short := wire.Shortened{Times: 2, Late: 1, Not: 1, Chars: 6}
	if code := n.do("pc", "key", "POST", "/api/app/events", post); code != 204 {
		t.Fatal(code)
	}
	get := func(path string, v any) {
		t.Helper()
		resp := n.request(t.Context(), "phone", "", "GET", path, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if err := json.Unmarshal(b, v); err != nil || strings.Contains(string(b), "secret") {
			t.Fatalf("%v %s", err, b)
		}
	}
	var r wire.Report
	get("/api/sessions/"+id+"/diagnostics", &r)
	if r.Count != 1 || r.Bad != 0 || r.Total.In != 9 || r.Turns[0].Turn.Model != 40 || r.Shortened != short {
		t.Errorf("%+v", r)
	}
	var f []wire.Fleet
	get("/api/diagnostics", &f)
	if len(f) != 1 || f[0].Turns != 1 || f[0].Median != 40 || f[0].First != 7 || f[0].Model != "m" || f[0].Shortened != short {
		t.Errorf("%+v", f)
	}
}
