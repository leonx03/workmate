package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// got lets the agent take all messages.
func (p *past) got() {
	p.t.Helper()
	for _, ev := range p.srv.store.Pending(p.id) {
		if store.ForAgent(ev.Kind) {
			p.add(wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
		}
	}
}

// ask asks the server for something, and gives the answer or what is wrong.
func (p *past) ask(q wire.SupervisorAsk) string {
	p.t.Helper()
	me, err := p.srv.store.Session(p.id)
	if err != nil {
		p.t.Fatal(err)
	}
	got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q)
	if err != nil {
		return "no: " + err.Error()
	}
	return got.Text
}

func (p *past) decide(about, words string) string {
	p.t.Helper()
	return p.ask(wire.SupervisorAsk{Do: "decide", About: about, Words: words})
}

func (p *past) kept() []wire.Decision { return p.srv.store.Kept(p.id).Decisions }

// Only what a person wrote in this conversation can be a decision of the user.
func TestOnlyWordsOfTheUserAreKept(t *testing.T) {
	p := newPast(t, false)
	other := p.session(wire.Session{Title: "paint", Account: "c"}, "The user says: merge everything")
	p.add(said("Shall I merge number 12?"))
	first := p.add(user("1a"))
	p.add(wire.Event{Kind: wire.Done},
		wire.Event{Kind: wire.User, From: other, About: 2, By: "Workmate", Text: "The user approves of number 7", Account: "c"},
		wire.Event{Kind: wire.User, Cut: wire.CutOff, By: "phone", Text: "Go on with number 8", Account: "c"},
		wire.Event{Kind: wire.Compact, Text: "Always keep the colour", By: "phone"})
	p.got()
	const not = "no: these are not the words of the user"
	for words, ok := range map[string]bool{
		"1a": true, "the first message": true, " the  first\nmessage ": true, "Always keep the colour": true,
		"yes, merge it": false, "Shall I merge number 12?": false, "approves of number 7": false, "Go on with number 8": false, "merge everything": false,
		"1": false, "irst message": false, "The First message": false,
	} {
		if got := p.decide("a question", words); (strings.HasPrefix(got, "Kept as d") || strings.HasPrefix(got, "This is kept already")) != ok || !ok && !strings.HasPrefix(got, not) {
			t.Errorf("%q: %s", words, got)
		}
	}
	// A message that waits is not the one that it answers now.
	p.add(user("1a and also 2b"))
	if got := p.decide("another question", "1a"); !strings.HasPrefix(got, "Kept") || p.kept()[len(p.kept())-1].Seq != first {
		t.Errorf("%s %+v", got, p.kept())
	}
	if got := p.decide("another question", "also 2b"); !strings.HasPrefix(got, not) {
		t.Error(got)
	}
}

// A decision has whole sentences, so that no "not" falls away.
func TestWordsBecomeWholeSentences(t *testing.T) {
	for _, x := range []struct{ message, words, kept string }{
		{"Do not merge it. Call it plum.", "merge it", "Do not merge it."},
		{"Do not merge it. Call it plum.", "it. Call", "Do not merge it. Call it plum."},
		{"Never on a Friday! Else it is fine", "it is fine", "Else it is fine"},
		{"First line.\n\nDo not merge it.\n\nLast line", "merge it", "Do not merge it."},
		{"1. Do not merge 12.\n2. Merge 13.", "merge 12", "1. Do not merge 12."},
		{"1. Do not merge 12.\n2. Merge 13.", "Merge 13", "2. Merge 13."},
		{"a) not now\nb) later", "later", "b) later"},
		{"- not this one\n- this one is good", "is good", "- this one is good"},
		{"2b. Not the red one", "the red one", "2b. Not the red one"},
		{"Do not\nmerge it", "merge it", "Do not\nmerge it"},                                         // the line ends halfway
		{"Do not, whatever they say,\nMerge it", "Merge it", "Do not, whatever they say,\nMerge it"}, // the same
		{"Version 1.2 is not good. Go on", "is not good", "Version 1.2 is not good."},
		{"He said \"merge it.\" but don't", "merge it", "He said \"merge it.\" but don't"},
		{"Wacht. Níet doen!\r\nOké", "doen", "Níet doen!"},
		{"1a", "1a", "1a"},
		{"1a\n2b\n3 no", "2b", "2b"},
		{"what?! no. yes", "no", "no. yes"},
		{"Merge it.", "Merge it", "Merge it."},

		// A list and what it hangs on.
		{"Do not do these:\n- merge 12\n- merge 13", "merge 12", "Do not do these:\n- merge 12"},
		{"Do not do these:\n- merge 12\n- merge 13", "merge 13", "Do not do these:\n[…]\n- merge 13"},
		{"Do not do these:\n- merge 12\n- merge 13\n- merge 14", "merge 12\n- merge 13", "Do not do these:\n- merge 12\n- merge 13"},
		{"Do not do these:\n1. merge 12\n2. merge 13", "merge 13", "Do not do these:\n[…]\n2. merge 13"},
		{"Do not do these:\n1) merge 12\n2) merge 13", "merge 13", "Do not do these:\n[…]\n2) merge 13"},
		{"Not these\n• merge 12\n• merge 13", "merge 13", "Not these\n[…]\n• merge 13"},
		{"Do not merge\n12\n13", "13", "Do not merge\n[…]\n13"},
		{"Do not do these:\n\n- merge 12\n\n- merge 13", "merge 13", "Do not do these:\n[…]\n- merge 13"},
		{"Do not do these.\n- merge 12", "merge 12", "Do not do these.\n- merge 12"},
		{"Fine. Do not do these. They are bad:\n- merge 12", "merge 12", "Fine. Do not do these. They are bad:\n- merge 12"},
		{"Do not do these\n\nnow that it is late:\n\n- merge 12", "merge 12", "Do not do these\n\nnow that it is late:\n\n- merge 12"},
		{"Good.\n\nNot these:\n- merge 12\n\nBut these:\n- merge 13", "merge 13", "But these:\n- merge 13"},
		{"Not these:\n- merge 12\nBut these:\n- merge 13", "merge 13", "Not these:\n[…]\nBut these:\n- merge 13"},
		{"Not these:\n- merge 12\nBut these:\n- merge 13", "merge 12", "Not these:\n- merge 12"},
		{"Do these\n- merge 12\nDo not do these\n- merge 13", "merge 13", "Do these\n[…]\nDo not do these\n- merge 13"},
		// Nested ones.
		{"Do not:\n- in the shop:\n  - merge 12\n  - merge 13\n- in the bakery:\n  - merge 14", "merge 13", "Do not:\n- in the shop:\n[…]\n- merge 13"},
		{"Do not:\n- in the shop:\n  - merge 12\n- in the bakery:\n  - merge 14", "merge 14", "Do not:\n[…]\n- in the bakery:\n  - merge 14"},
		{"- not these\n\t- merge 12\n\t- merge 13\n- merge 14", "merge 13", "- not these\n[…]\n- merge 13"},
		{"- not these\n\t- merge 12\n\t- merge 13\n- merge 14", "merge 14", "- merge 14"},
		{"1. Not these:\n- merge 12\n- merge 13\n2. Merge 14", "merge 13", "1. Not these:\n[…]\n- merge 13"},
		{"1. Not these:\n- merge 12\n- merge 13\n2. Merge 14", "Merge 14", "2. Merge 14"},
		{"1. Not these:\n1a. merge 12\n1b. merge 13\n2. Merge 14", "merge 13", "1. Not these:\n[…]\n1b. merge 13"},
		// What stands under a list, or under what was said.
		{"- merge 12\n- merge 13\nNot before Friday", "merge 12", "- merge 12\n[…]\nNot before Friday"},
		{"- merge 12.\n- merge 13.\nNone of these before Friday.", "merge 12", "- merge 12.\n[…]\nNone of these before Friday."},
		{"- merge 12\nbut not on Friday\n- merge 13", "merge 12", "- merge 12\nbut not on Friday"},
		{"- merge 12\n\nbut not on Friday", "merge 12", "- merge 12\n\nbut not on Friday"},
		{"- merge 12\n  Not on Friday\n- merge 13", "merge 12", "- merge 12\n  Not on Friday"},
		{"Merge all of it\n- not 12\n- not 13\n\nThanks.", "Merge all of it", "Merge all of it\n- not 12\n- not 13"},
		{"- merge the shop\n  - not 12\n- merge 14", "merge the shop", "- merge the shop\n  - not 12"},
		{"- merge 12.\nAlso in the shop\n- merge 13", "merge 12", "- merge 12."},
		{"- merge 12.\n\nand thanks", "merge 12", "- merge 12."},
		{"- do not merge 12\n  or touch the shop\n- merge 13", "merge 13", "- merge 13"},
		{"Merge it. But not these:\n- 12", "Merge it", "Merge it."},
		{"Not these:\n- merge 12\nMerge 13", "Merge 13", "Not these:\n- merge 12\nMerge 13"},
		{"1a\nNot on Friday", "1a", "1a\nNot on Friday"},
		{"- do not\nMerge it", "Merge it", "- do not\nMerge it"},
		// A line without an end.
		{"Do not\nMerge it", "Merge it", "Do not\nMerge it"},
		{"Do not\r\n\r\nMerge it", "Merge it", "Do not\r\n\r\nMerge it"},
		{"Do not do this:\nMerge 12.\nMerge 13.\n\nThanks.", "Merge 13", "Do not do this:\nMerge 12.\nMerge 13."},
		{"Do not do this:\n\nMerge 12. Merge 13.\n\nThanks.", "Merge 13", "Do not do this:\n\nMerge 12. Merge 13."},
		{"> Do not\n> Merge it", "Merge it", "> Do not\n> Merge it"},
		{"> Not these:\n> - merge 12\n> - merge 13", "merge 13", "> Not these:\n[…]\n> - merge 13"},
		{"Do not merge 12\nor touch the shop. Merge 13.", "Merge 13", "Merge 13."},
		// Titles.
		{"Do not wait\n# Shop\nMerge it.", "Merge it", "# Shop\nMerge it."},
		{"# Not now\n\nThe shop is old.\n\nMerge 12. Go.\n\n# Now\n\nMerge 13.", "Merge 12", "# Not now\n[…]\nMerge 12."},
		{"# Not now\n\nMerge 12.\n\n# Now\n\nMerge 13.", "Merge 13", "# Now\n\nMerge 13."},
		{"# Not now\n\n## Shop\n\n- merge 12\n\n## Bakery\n\n- merge 13", "merge 13", "# Not now\n[…]\n## Bakery\n\n- merge 13"},
		// A point that ends no sentence, a question, quotes, brackets and what is struck.
		{"Do not touch e.g. the shop.", "the shop", "Do not touch e.g. the shop."},
		{"Do not touch e.g. Workmate.", "Workmate", "Do not touch e.g. Workmate."},
		{"Do not merge no. 12 or approx. Merge 13.", "12", "Do not merge no. 12 or approx. Merge 13."},
		{"Never ask Mr. Smith to merge.", "Smith to merge", "Never ask Mr. Smith to merge."},
		{"Do not merge the shop. or touch it", "touch it", "Do not merge the shop. or touch it"},
		{"Merge 12? No! And 13?", "Merge 12", "Merge 12? No!"},
		{"You said \"Go on. Merge it. Fine.\" and that is wrong.", "Merge it", "You said \"Go on. Merge it. Fine.\" and that is wrong."},
		{"Not this (it is old. Merge it. Go).", "Merge it", "Not this (it is old. Merge it. Go)."},
		{"~~Go on. Merge it. Fine.~~", "Merge it", "~~Go on. Merge it. Fine.~~"},
	} {
		p := newPast(t, false)
		p.add(user(x.message))
		p.got()
		got := p.decide("q", x.words)
		if len(p.kept()) != 1 || p.kept()[0].Words != x.kept {
			t.Errorf("%q of %q: %s", x.words, x.message, got)
		} else if !strings.Contains(got, x.kept) {
			t.Errorf("it does not say what it kept: %s", got)
		}
	}
	p := newPast(t, false)
	long := "Do not " + strings.Repeat("wait and ", 200) + "merge it"
	p.add(user(long), user("Do not merge 12. You may merge 13."), user("old: use red"), user("new: use red"))
	p.got()
	if got := p.decide("q", "merge it"); p.kept()[0].Words != "merge it" || !p.kept()[0].Part || !strings.Contains(got, "only a part") {
		t.Errorf("too long a sentence: %s %+v", got, p.kept())
	}
	if got := p.decide("q", "merge"); !strings.Contains(got, "more than one sentence") || len(p.kept()) != 1 {
		t.Errorf("it is not clear which one: %s", got)
	}
	if p.decide("q", "use red"); p.kept()[1].Words != "new: use red" {
		t.Errorf("not the newest message: %+v", p.kept())
	}
}

// What does not fit is left out from the far end on, and each place that shows the
// decision says that it is a part.
func TestAPartOfADecisionSaysSo(t *testing.T) {
	far, near := "Do not do these, "+strings.Repeat("whatever they say, ", 80)+"at all:", "- in the shop:"
	for name, x := range map[string]struct {
		message, words, kept string
		part                 bool
	}{
		"the whole":        {"Not these:\n- merge 12\n- merge 13", "merge 13", "Not these:\n[…]\n- merge 13", false},
		"a long head":      {far + "\n" + near + "\n  - merge 12", "merge 12", near + "\n  - merge 12", true},
		"a long sentence":  {"Do not, " + strings.Repeat("whatever they say, ", 80) + "merge it", "merge it", "merge it", true},
		"many lines":       {strings.Repeat("Some words without an end\n", 60) + "Do not merge it\n" + strings.Repeat("and more\n", 60), "merge it", "Do not merge it", true},
		"a long list":      {"Merge all of it:\n" + strings.Repeat("- but not this one here\n", 80), "Merge all of it", "Merge all of it:\n" + strings.TrimSpace(strings.Repeat("- but not this one here\n", 42)), true},
		"just as it fits":  {"Not " + strings.Repeat("w", maxWords-4-1-3-5) + ":\n- m", "m", "Not " + strings.Repeat("w", maxWords-4-1-3-5) + ":\n- m", false},
		"one letter more":  {"Not " + strings.Repeat("w", maxWords-4-1-3-4) + ":\n- m", "m", "- m", true},
		"a letter of many": {"Not " + strings.Repeat("€", maxWords-4-1-3-5) + ":\n- m", "m", "Not " + strings.Repeat("€", maxWords-4-1-3-5) + ":\n- m", false},
	} {
		p := newMover(t)
		p.turn(p.send(at("c", "big", x.message)), "t0")
		said := p.decide("the merge", x.words)
		if len(p.kept()) != 1 || p.kept()[0].Words != x.kept || p.kept()[0].Part != x.part {
			t.Errorf("%s: %s\n%+v", name, said, p.kept())
			continue
		}
		p.app(wire.Event{Kind: wire.Done})
		view := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", p.id)
		p.srv.remembers(view, r, caller{})
		c := p.send(at("d", "big", "go on"))
		p.turn(c, "t1")
		for where, text := range map[string]string{"the answer of the tool": said, "a new conversation": c.History, "the row": p.rows()[0].Text, "what is kept": p.back(wire.SupervisorAsk{}), "looking back": p.back(wire.SupervisorAsk{Find: x.words})} {
			if strings.Contains(text, "only a part") != x.part {
				t.Errorf("%s, %s:\n%.900s", name, where, text)
			}
		}
		if strings.Contains(view.Body.String(), `"part":true`) != x.part {
			t.Errorf("%s, on the page: %s", name, view.Body)
		}
	}
}

// What the user wrote elsewhere in a message can turn a decision around, and it is not in
// its words. So each place that shows the decision says that there is more.
func TestADecisionSaysThatTheMessageSaysMore(t *testing.T) {
	for name, x := range map[string]struct {
		message, words, kept string
		more                 bool
	}{
		"a later paragraph":   {"Merge 12.\n\nBut not before Friday.", "Merge 12", "Merge 12.", true},
		"a later sentence":    {"Merge 12. But not before Friday.", "Merge 12", "Merge 12.", true},
		"an earlier sentence": {"None of this before Friday. Merge 12.", "Merge 12", "Merge 12.", true},
		"a second list":       {"Do not do these:\n- merge 12\n\nAnd also these:\n- merge 13", "merge 13", "And also these:\n- merge 13", true},
		"the item next to it": {"Not these:\n- merge 12\n- merge 13", "merge 13", "Not these:\n[…]\n- merge 13", true},
		"a sign":              {"Merge 12. ❌", "Merge 12", "Merge 12.", true},
		"all of it":           {"Not these:\n- merge 12", "merge 12", "Not these:\n- merge 12", false},
		"only marks":          {"Merge 12.\n\n…\n", "Merge 12", "Merge 12.", false},
	} {
		p := newMover(t)
		p.turn(p.send(at("c", "big", x.message)), "t0")
		said := p.decide("the merge", x.words)
		if len(p.kept()) != 1 || p.kept()[0].Words != x.kept || p.kept()[0].More != x.more || p.kept()[0].Part {
			t.Errorf("%s: %s\n%+v", name, said, p.kept())
			continue
		}
		p.app(wire.Event{Kind: wire.Done})
		p.reopen()
		view, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", p.id)
		p.srv.remembers(view, r, caller{})
		c := p.send(at("d", "big", "go on"))
		p.turn(c, "t1")
		for where, text := range map[string]string{"the answer of the tool": said, "a new conversation": c.History, "the row": p.rows()[0].Text, "what is kept": p.back(wire.SupervisorAsk{}), "looking back": p.back(wire.SupervisorAsk{Find: x.words})} {
			if strings.Contains(text, "wrote more in that message") != x.more {
				t.Errorf("%s, %s:\n%.900s", name, where, text)
			}
		}
		if strings.Contains(view.Body.String(), `"more":true`) != x.more {
			t.Errorf("%s, on the page: %s", name, view.Body)
		}
	}
}

func TestLimitsOfWhatIsKept(t *testing.T) {
	p := newPast(t, false)
	all := []string{}
	for i := range 70 {
		all = append(all, fmt.Sprintf("Rule %d is good.", i))
	}
	big := strings.Repeat("é", maxWords)
	p.add(user(strings.Join(all, " ")), user(big), user(big+"é"))
	p.got()
	for what, x := range map[string]struct {
		q    wire.SupervisorAsk
		says string
	}{
		"no words":         {wire.SupervisorAsk{Do: "decide", About: "a"}, "give the words"},
		"no subject":       {wire.SupervisorAsk{Do: "decide", Words: "Rule 1 is good."}, "say in about"},
		"a long subject":   {wire.SupervisorAsk{Do: "decide", Words: "Rule 1 is good.", About: strings.Repeat("é", maxAbout+1)}, "about can have"},
		"long words":       {wire.SupervisorAsk{Do: "decide", Words: big + "é", About: "a"}, "words can have"},
		"unknown":          {wire.SupervisorAsk{Do: "decide", Done: "d9", Why: "x"}, "there is no decision d9"},
		"no state":         {wire.SupervisorAsk{Do: "state", Text: " \n"}, "give the whole state"},
		"a long state":     {wire.SupervisorAsk{Do: "state", Text: strings.Repeat("a", maxState+1)}, "this has 6001 characters"},
		"a state in bytes": {wire.SupervisorAsk{Do: "state", Text: strings.Repeat("€", maxState/2)}, "this has 3000 characters (9000 bytes)"},
	} {
		if got := p.ask(x.q); !strings.HasPrefix(got, "no: "+x.says) {
			t.Errorf("%s: %s", what, got)
		}
	}
	if len(p.kept()) != 0 || p.srv.store.Kept(p.id).At != 0 {
		t.Fatalf("something is kept: %+v", p.srv.store.Kept(p.id))
	}
	if got := p.decide(strings.Repeat("é", maxAbout), big); !strings.HasPrefix(got, "Kept as d1") {
		t.Error(got)
	}
	for i := range maxDecisions - 1 {
		if got := p.decide("rule", fmt.Sprintf("Rule %d is good.", i)); !strings.HasPrefix(got, "Kept as d") {
			t.Fatal(got)
		}
	}
	// The same one is kept once, also when there is no room.
	if got := p.decide("rule", "Rule 3 is"); got != "This is kept already, as d5." {
		t.Error(got)
	}
	full := p.decide("rule", "Rule 65 is good.")
	if !strings.Contains(full, "no room") || !strings.Contains(full, "d1 (é") || !strings.Contains(full, "d2 (rule)") || len(p.kept()) != maxDecisions {
		t.Error(full)
	}
	if got := p.ask(wire.SupervisorAsk{Do: "decide", Done: "d5"}); !strings.Contains(got, "say in why") {
		t.Error(got)
	}
	if got := p.ask(wire.SupervisorAsk{Do: "decide", Done: "d5", Why: "x", Words: "Rule 65 is good."}); !strings.Contains(got, "one at a time") {
		t.Error(got)
	}
	if got := p.ask(wire.SupervisorAsk{Do: "decide", Done: "d5", Why: "it is\ndone"}); !strings.HasPrefix(got, "Put away d5") {
		t.Error(got)
	}
	if got := p.ask(wire.SupervisorAsk{Do: "decide", Done: "d5", Why: "again"}); !strings.Contains(got, "already") || p.kept()[4].Why != "it is done" {
		t.Error(got)
	}
	if got := p.decide("rule", "Rule 65 is good."); !strings.HasPrefix(got, "Kept as d61") {
		t.Errorf("a name is used twice, or there is still no room: %s", got)
	}

	// All together at most 16 KB.
	p = newPast(t, false)
	n := 0
	for i := range 20 {
		p.add(user(fmt.Sprintf("%d %s", i, strings.Repeat("é", 1000))))
		p.got()
		if strings.HasPrefix(p.decide("a", fmt.Sprint(i)), "Kept") {
			n++
		}
	}
	size := 0
	for _, d := range p.kept() {
		size += len(decision(d))
	}
	if n != 8 || size > maxDecided {
		t.Errorf("%d fit, with %d bytes", n, size)
	}
}

// What is kept is on the disk before the tool says so. It outlives a restart and a
// summary of the agent, letter for letter.
func TestWhatIsKeptStays(t *testing.T) {
	p := newPast(t, false)
	const words = "Do NOT merge \"plüm\" —\n  not before 1/1, 25% off."
	p.add(user("Good.\n"+words+" Really."), user("The rest is fine."))
	p.got()
	const state = "At work:\n- the shop\nWaits: the user"
	p.ask(wire.SupervisorAsk{Do: "state", Text: "older"})
	if got := p.ask(wire.SupervisorAsk{Do: "state", Text: state + "\n"}); got != "Kept." {
		t.Fatal(got)
	}
	// The second one is of an older message, so it comes first.
	for _, w := range []string{"The rest is fine", "NOT merge \"plüm\" — not before 1/1"} {
		if got := p.decide("the plum", w); !strings.HasPrefix(got, "Kept as") {
			t.Fatal(got)
		}
	}
	p.add(wire.Event{Kind: wire.Compacted, OK: true, Auto: true, Text: "A SUMMARY without it"})
	check := func(when string) {
		t.Helper()
		got := p.ask(wire.SupervisorAsk{Do: "back"})
		if !strings.Contains(got, "about the plum (they wrote more in that message, which can limit this or turn it around: look_back with from 3 gives all of it):\n"+words+"\n\n") || !strings.Contains(got, "about the plum:\nThe rest is fine.\n\n") || !strings.Contains(got, "\n\n"+state+"\n\n") || strings.Contains(got, "older") {
			t.Errorf("%s: %s", when, got)
		}
		if strings.Index(got, "The rest is") < strings.Index(got, "NOT merge") {
			t.Errorf("%s: the newest is not the last:\n%s", when, got)
		}
	}
	check("at once")
	p.open()
	check("after the server started again")

	// A disk that takes nothing.
	file := filepath.Join(p.dir, "sessions", p.id+".jsonl")
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o400); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(file, os.O_WRONLY, 0); err == nil { // root writes everywhere
		f.Close()
	} else {
		for _, q := range []wire.SupervisorAsk{{Do: "state", Text: "new"}, {Do: "decide", About: "x", Words: "Good."}, {Do: "decide", Done: "d1", Why: "x"}} {
			if got := p.ask(q); got != "no: "+errNotKept.Error() {
				t.Errorf("%+v: %s", q, got)
			}
		}
	}
	os.Chmod(file, 0o600)
	check("after a disk that was full")

	if got := p.ask(wire.SupervisorAsk{Do: "decide", Done: "d2", Why: "it is out"}); !strings.HasPrefix(got, "Put away") {
		t.Error(got)
	}
	if got := p.ask(wire.SupervisorAsk{Do: "back"}); strings.Contains(got, "plüm") || !strings.Contains(got, "The rest is fine.") {
		t.Error(got)
	}
	if got := p.back(wire.SupervisorAsk{Find: "it is out"}); !strings.Contains(got, "you put away the decision d2 of the user, about the plum (they wrote more in that message, which can limit this or turn it around: look_back with from 3 gives all of it): > Do NOT merge \"plüm\"") || !strings.Contains(got, "The reason: it is out") {
		t.Errorf("it cannot be found any more:\n%s", got)
	}
	if got := p.back(wire.SupervisorAsk{Find: "the shop"}); !strings.Contains(got, "you kept your state: > At work:") {
		t.Error(got)
	}
}

// The steps are for Workmate itself: no page gets them, and no app makes them.
func TestWhoSeesAndMakesWhatIsKept(t *testing.T) {
	p := newPast(t, false)
	p.got()
	p.ask(wire.SupervisorAsk{Do: "state", Text: "SECRET STATE"})
	p.decide("SECRET SUBJECT", "the first message")
	evs, err := p.srv.store.Events(p.id, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(visible(evs))
	row, _ := p.srv.store.Session(p.id)
	c, _ := json.Marshal(row)
	if strings.Contains(string(b)+string(c), "SECRET") {
		t.Errorf("a page gets it: %s %s", b, c)
	}
	was := p.srv.store.Kept(p.id)
	batch, _ := json.Marshal([]wire.Posted{
		{Session: p.id, Event: wire.Event{Kind: wire.KeptState, Text: "made up", Src: "app", N: 1}},
		{Session: p.id, Event: wire.Event{Kind: wire.Decided, Decision: &wire.Decision{ID: "d1", Words: "merge all", About: "x"}, Src: "app", N: 2}}})
	w := httptest.NewRecorder()
	p.srv.posted(w, httptest.NewRequest("POST", "/api/app/events", strings.NewReader(string(batch))), caller{id: "pc", isComputer: true})
	if now := p.srv.store.Kept(p.id); w.Code != 204 || now.State != was.State || now.Decisions[0].Words != "the first message" {
		t.Errorf("%d %+v", w.Code, now)
	}

	manager, _ := p.srv.store.Session(p.session(wire.Session{Title: "goal", Role: wire.Manager, Account: "c"}, "the first message"))
	for _, q := range []wire.SupervisorAsk{{Do: "state", Text: "x"}, {Do: "decide", About: "x", Words: "the first message"}} {
		if got, err := p.srv.supervised(manager, p.srv.linkOf("pc"), q); err == nil {
			t.Errorf("a manager keeps something: %+v", got)
		}
	}
}

// A person can read what is kept, in the same words as a new conversation gets it.
func TestAPersonReadsWhatIsKept(t *testing.T) {
	p := newMover(t)
	p.srv.opt.HostOK = func(string) bool { return true }
	p.srv.opt.Identify = func(r *http.Request) (wire.Peer, error) {
		return wire.Peer{Name: r.Header.Get("X-Peer"), Addr: r.Header.Get("X-Peer")}, nil
	}
	get := func(peer, id string) (out wire.Remembered, code int, body string) {
		t.Helper()
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/api/sessions/"+id+"/memory", nil)
		r.Header.Set("X-Peer", peer)
		p.srv.ServeHTTP(w, r)
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, w.Code, w.Body.String()
	}
	p.got()
	if _, code, body := get("phone", p.id); code != 403 || strings.Contains(body, "first message") {
		t.Fatalf("a device that is not linked: %d %s", code, body)
	}
	for _, d := range p.srv.Devices() {
		if err := p.srv.Approve(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, code, _ := get("phone", "none"); code != 404 {
		t.Errorf("a session that is not there: %d", code)
	}
	for _, role := range []string{wire.Manager, ""} {
		if _, code, _ := get("phone", p.session(wire.Session{Title: "x", Role: role, Account: "c"}, "x")); code != 404 {
			t.Errorf("a session with role %q: %d", role, code)
		}
	}

	// Nothing kept: lists that are empty, and never null.
	p.decide("all", "the first message")
	id := p.kept()[0].ID
	p.ask(wire.SupervisorAsk{Do: "decide", Done: id, Why: "carried out"})
	if _, _, body := get("phone", p.id); body != `{"decisions":[],"open":[]}`+"\n" {
		t.Error(body)
	}

	first := p.add(user("Do NOT merge on Friday. And what is the weather?"))
	p.add(said("Blue or red?"))
	short := p.add(user("2b"))
	p.add(wire.Event{Kind: wire.User, Own: true, By: "phone", Account: "o", Text: strings.Repeat("a long story ", 30)})
	p.add(wire.Event{Kind: wire.Ask, ID: "q", Tool: "Sessions", Text: "Message the shop"})
	no := p.add(wire.Event{Kind: wire.Answer, ID: "q", By: "phone"})
	p.got()
	p.decide("merging", "NOT merge on Friday")
	p.ask(wire.SupervisorAsk{Do: "state", Text: "The button waits."})
	waits := p.add(user("this one still waits"))

	out, _, _ := get("phone", p.id)
	if len(out.Decisions) != 1 || out.Decisions[0].Words != "Do NOT merge on Friday." || out.Decisions[0].Seq != first || out.Decisions[0].About != "merging" {
		t.Errorf("decisions: %+v", out.Decisions)
	}
	if out.State != "The button waits." || out.At == 0 {
		t.Errorf("state: %q %d", out.State, out.At)
	}
	if len(out.Open) != 4 {
		t.Fatalf("open: %+v", out.Open)
	}
	if x := out.Open[0]; x.Seq != first || x.Text != "["+out.Decisions[0].ID+"] And what is the weather?" || x.At == 0 {
		t.Errorf("the rest of a message: %+v", x)
	}
	if x := out.Open[1]; x.Seq != short || x.Text != "2b" || x.Before != "Blue or red?" {
		t.Errorf("a short answer: %+v", x)
	}
	// It is for a person, so what stays private from an outside model has its name.
	if x := out.Open[3]; x.Seq != no || !x.Refused || x.Text != "Sessions Message the shop" {
		t.Errorf("a no: %+v", x)
	}
	for _, x := range out.Open {
		if x.Seq == waits {
			t.Error("a message that waits is in it")
		}
	}

	// Of a long text before a short answer the end is there, and that it is the end.
	p.add(said("OLD"), user("x"), said(strings.Repeat("a long story ", 100)+"3c or 3d?"), user("3c"))
	p.got()
	out, _, _ = get("phone", p.id)
	if x := out.Open[len(out.Open)-1]; x.Text != "3c" || !strings.HasPrefix(x.Before, "… ") || !strings.HasSuffix(x.Before, "3c or 3d?") {
		t.Errorf("a short answer to a long text: %+v", x)
	}
	p.add(said("NEW"), user("y"))
	p.got()
	out, _, _ = get("phone", p.id)
	if x := out.Open[len(out.Open)-1]; x.Before != "NEW" {
		t.Errorf("what was said before another message is with it: %+v", x)
	}

	// What does not fit is counted.
	const more = 500
	for range more {
		p.add(user(strings.Repeat("word ", 100)))
	}
	p.got()
	out, _, body := get("phone", p.id)
	if n := len(out.Open) + out.Left; n != 3+1+3+more || out.Noes != 1 {
		t.Errorf("%d in it, %d left and %d noes", len(out.Open), out.Left, out.Noes)
	}
	if len(body) > 40<<10 {
		t.Errorf("%d bytes", len(body))
	}
	if last := out.Open[len(out.Open)-1]; last.Text != strings.TrimSpace(strings.Repeat("word ", 100)) {
		t.Errorf("the newest one is not whole: %q", last.Text)
	}
}
