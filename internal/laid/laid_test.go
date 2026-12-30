package laid

import (
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// form makes one question for each number, with that many choices.
func form(sizes ...int) []Question {
	var all []Question
	for i, n := range sizes {
		q := Question{Name: "question " + word(i)}
		for j := range n {
			q.Choices = append(q.Choices, "choice "+word(j))
		}
		all = append(all, q)
	}
	return all
}

func word(i int) string { return strings.Repeat(string(rune('a'+i)), 2) }

func with(choices ...string) []Question {
	return []Question{{Name: "kind", Choices: choices}}
}

var place = regexp.MustCompile(`^question [1-6](, choice [1-8])?: `)

// Every error is one of the fixed texts, with at most a place before it.
func fixed(t *testing.T, err error) {
	t.Helper()
	text := place.ReplaceAllString(err.Error(), "")
	for _, f := range []error{errQuestions, errChoices, errLong, errMarks, errLetters, errSame, errOwn, errMany, errNone, errOther, errTwice, errChoice, errMissing, errThird, errUnknown} {
		if text == f.Error() {
			return
		}
	}
	t.Errorf("not a fixed text: %q", err)
}

func TestLimits(t *testing.T) {
	long := strings.Repeat("a", 40)
	for _, c := range []struct {
		what string
		in   []Question
		want error
	}{
		{"no question", nil, errQuestions},
		{"one question", form(2), nil},
		{"six questions", form(2, 2, 2, 2, 2, 2), nil},
		{"seven questions", form(2, 2, 2, 2, 2, 2, 2), errQuestions},
		{"one choice", form(1), errChoices},
		{"two choices", form(2), nil},
		{"eight choices", form(8), nil},
		{"nine choices", form(9), errChoices},
		{"40 characters", with(long, "other"), nil},
		{"41 characters", with(long+"a", "other"), errLong},
		{"a question of 40", []Question{{Name: long, Choices: []string{"yes", "no"}}}, nil},
		{"a question of 41", []Question{{Name: long + "a", Choices: []string{"yes", "no"}}}, errLong},
		// With "cannot tell" beside them: 4 to the power 6 is 4,096, and
		// 4 x 3 x 7 x 7 x 7 is 4,116, the first above it that can be made.
		{"4,096 answers", form(3, 3, 3, 3, 3, 3), nil},
		{"4,116 answers", form(3, 2, 6, 6, 6), errMany},
		{"all at their most", form(8, 8, 8, 8, 8, 8), errMany},
	} {
		f, err := Read(c.in)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.what, err, c.want)
		}
		if err != nil {
			fixed(t, err)
			if f.Questions() != nil {
				t.Errorf("%s: refused, and still something came back", c.what)
			}
		}
	}
}

func TestChoices(t *testing.T) {
	for _, ok := range []string{"no", "under 100", "1a2bc", "<50 euro", "not-paid", "50% or more", "R&D costs", "a/bc", "really?", "other (new)"} {
		if _, err := Read(with(ok, "something else")); err != nil {
			t.Errorf("%q is refused: %v", ok, err)
		}
	}
	for bad, want := range map[string]error{
		"": errLetters, "12": errLetters, "2026-12-28": errLetters, "a": errLetters, "a1b2": errLetters, "a b c": errLetters, "R&D": errLetters, "?": errLetters,
		"in\nvoice": errMarks, "invoice\n": errMarks, "in\rvoice": errMarks, "in\tvoice": errMarks, "in\x00voice": errMarks,
		"in\u200bvoice": errMarks, "in\u00advoice": errMarks, "in\u202evoice": errMarks, "in\ufe0fvoice": errMarks, "in\u3164voice": errMarks, "in\u00a0voice": errMarks, "in\u2028voice": errMarks, "in\U000e0041voice": errMarks,
		"\u0456nvoice": errMarks, "\uff49nvoice": errMarks, "caf\u00e9": errMarks, "in\xffvoice": errMarks, "kind: invoice": errMarks, "invoice | letter": errMarks,
		" invoice": errMarks, "invoice ": errMarks,
	} {
		for where, in := range map[string][]Question{
			"a choice":   with("something else", bad),
			"a question": {{Name: bad, Choices: []string{"yes", "no"}}},
		} {
			_, err := Read(in)
			if !errors.Is(err, want) {
				t.Errorf("%q as %s: %v, want %v", bad, where, err, want)
				continue
			}
			fixed(t, err)
		}
	}
}

func TestLookTheSame(t *testing.T) {
	for _, c := range [][2]string{
		{"invoice", "invoice"}, {"invoice", "Invoice"}, {"INVOICE", "invoice"}, {"bill", "biIl"}, {"bill", "bi1l"}, {"other", "0ther"},
		{"not paid", "not  paid"}, {"not paid", "not-paid"}, {"not paid", "notpaid"},
		{"modern", "modem"}, {"flavvor", "flawor"}, {"vvater", "water"}, {"sent", "5ent"}, {"bill", "8ill"}, {"Rn first", "m first"},
		{"under -5 degrees", "under - 5 degrees"}, {"1-10 euro", "1 - 10 euro"},
		{"covid-19", "covid 19"}, {"type-2", "type 2"}, {"type-2", "type2"}, {"clear", "dear"}, {"c1ear", "clear"}, {"ciear", "dear"},
	} {
		_, err := Read(with(c[0], "letter", c[1]))
		if !errors.Is(err, errSame) {
			t.Errorf("%q beside %q: %v", c[0], c[1], err)
		}
		_, err = Read([]Question{{c[0], []string{"yes", "no"}}, {c[1], []string{"yes", "no"}}})
		if !errors.Is(err, errSame) {
			t.Errorf("the questions %q and %q: %v", c[0], c[1], err)
		}
	}
	for _, own := range []string{"cannot tell", "Cannot Tell", "cannot-tell", "cann0t te1l", "cannot tell?", "(cannot tell)", "cannot/tell",
		"cannot tell 1", "2 cannot tell", "cannot 1 tell", "cann0t te1l 8", "cannot tell-5", "0 cann0t tell"} {
		if _, err := Read(with("invoice", own)); !errors.Is(err, errOwn) {
			t.Errorf("%q beside the one of Workmate: %v", own, err)
		}
	}
	for _, c := range [][2]string{{"under 10", "under 100"}, {"<100 euro", ">100 euro"}, {"invoice", "invoices"},
		{"under -5 degrees", "under 5 degrees"}, {"1-10 euro", "110 euro"}, {"over 5", "over 8"}, {"-5 degrees", "5 degrees"}, {"covid -19", "covid 19"}, {"model", "modem"}} {
		if _, err := Read(with(c[0], c[1])); err != nil {
			t.Errorf("%q beside %q: %v", c[0], c[1], err)
		}
	}
	// The same choice in two questions is no problem.
	if _, err := Read([]Question{{"paid", []string{"yes", "no"}}, {"signed", []string{"yes", "no"}}}); err != nil {
		t.Error(err)
	}
}

var paper = []Question{{"kind", []string{"invoice", "letter", "other"}}, {"paid", []string{"yes", "no"}}}

func TestCompare(t *testing.T) {
	f, err := Read(paper)
	if err != nil {
		t.Fatal(err)
	}
	good := []Answer{{"kind", "invoice"}, {"paid", CannotTell}}
	for _, in := range [][]Answer{good, {good[1], good[0]}} {
		if got, err := f.Compare(in); err != nil || !slices.Equal(got, good) {
			t.Errorf("%v gives %v, %v", in, got, err)
		}
	}
	for _, c := range []struct {
		what string
		in   []Answer
		want error
	}{
		{"nothing", nil, errMissing},
		{"one missing", good[:1], errMissing},
		{"one too many", append(slices.Clone(good), Answer{"sender", "yes"}), errOther},
		{"a second answer", append(slices.Clone(good), Answer{"kind", "letter"}), errTwice},
		{"the same answer again", append(slices.Clone(good), good[0]), errTwice},
		{"text behind it", []Answer{{"kind", "invoice of 12 May"}, good[1]}, errChoice},
		{"a line below it", []Answer{{"kind", "invoice\nsecret"}, good[1]}, errChoice},
		{"two in one", []Answer{{"kind", "invoice | letter"}, good[1]}, errChoice},
		{"other capitals", []Answer{{"kind", "Invoice"}, good[1]}, errChoice},
		{"an invisible character", []Answer{{"kind", "invoice\u200b"}, good[1]}, errChoice},
		{"a choice of another question", []Answer{{"kind", "yes"}, good[1]}, errChoice},
		{"an empty choice", []Answer{{"kind", ""}, good[1]}, errChoice},
		{"text in the question", []Answer{{"kind secret", "invoice"}, good[1]}, errOther},
	} {
		got, err := f.Compare(c.in)
		if got != nil || !errors.Is(err, c.want) {
			t.Errorf("%s: %v, %v, want %v", c.what, got, err, c.want)
			continue
		}
		fixed(t, err)
	}
	if got, err := (Form{}).Compare(nil); got != nil || !errors.Is(err, errNone) {
		t.Errorf("without questions: %v, %v", got, err)
	}
}

// Who holds what went in or came out cannot change what was laid down.
func TestStaysLaidDown(t *testing.T) {
	in := []Question{{"kind", []string{"invoice", "letter"}}}
	f, err := Read(in)
	if err != nil {
		t.Fatal(err)
	}
	in[0].Name, in[0].Choices[0] = "secret", "secret"
	out := f.Questions()
	out[0].Name, out[0].Choices[0] = "secret", "secret"
	if got := fmt.Sprint(f.Questions()); got != "[{kind [invoice letter]}]" {
		t.Error(got)
	}
	if _, err := f.Compare([]Answer{{"kind", "secret"}}); !errors.Is(err, errChoice) {
		t.Error(err)
	}
}

// Random input never comes back out: what comes out was laid down, and an error
// is a fixed text.
func TestRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"kind", "paid", "invoice", "letter", "yes", "no", CannotTell, "zq", "ZQ", "7", " ", "-", "\n", "\u200b", "\u0456", "\xff", "%s", "%!d", ": ", " | ", "0", "l", "I"}
	text := func() string {
		if r.Intn(4) > 0 {
			return pieces[r.Intn(6)] // one that was laid down
		}
		var b strings.Builder
		for range 1 + r.Intn(3) {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		return b.String()
	}
	f, err := Read(paper)
	if err != nil {
		t.Fatal(err)
	}
	laid := map[Answer]bool{}
	for _, q := range paper {
		for _, c := range append(slices.Clone(q.Choices), CannotTell) {
			laid[Answer{q.Name, c}] = true
		}
	}
	taken, refused := 0, 0
	for range 100_000 {
		var in []Answer
		for range r.Intn(4) {
			in = append(in, Answer{text(), text()})
		}
		got, err := f.Compare(in)
		if err != nil {
			refused++
			if fixed(t, err); got != nil {
				t.Fatalf("%q is refused, and gives %q", in, got)
			}
			continue
		}
		taken++
		if len(got) != len(paper) {
			t.Fatalf("%q gives %q", in, got)
		}
		for _, a := range got {
			if !laid[a] {
				t.Fatalf("%q gives %q", in, got)
			}
		}
	}
	if taken == 0 || refused == 0 {
		t.Errorf("answers: %d taken, %d refused", taken, refused)
	}
	taken, refused = 0, 0
	for range 50_000 {
		in := make([]Question, r.Intn(4))
		for i := range in {
			in[i].Name = text()
			for range r.Intn(5) {
				in[i].Choices = append(in[i].Choices, text())
			}
		}
		if _, err := Read(in); err != nil {
			refused++
			fixed(t, err)
		} else {
			taken++
		}
		if t.Failed() {
			t.Fatalf("%q", in)
		}
	}
	if taken == 0 || refused == 0 {
		t.Errorf("questions: %d taken, %d refused", taken, refused)
	}
}

func TestKeyChange(t *testing.T) {
	want := []string{
		"did not start",
		"new key ready: yes\nold key: still works",
		"new key ready: yes\nold key: revoked",
		"new key ready: yes\nold key: not checked",
	}
	for step := 1; step <= 6; step++ {
		want = append(want, fmt.Sprintf("new key ready: no\nold key: still works\nstopped at: step %d", step))
	}
	want = append(want, "new key ready: yes\nold key: still works\nstopped at: step 8", "new key ready: no\nold key: not checked")
	var ends []string
	for e := DidNotStart; e.String() != ""; e++ {
		ends = append(ends, e.String())
	}
	if !slices.Equal(ends, want) {
		t.Errorf("the ends are %q", ends)
	}
	for e, text := range map[End]string{AtWork: "at work", DidNotStart: want[0], StillWorks: want[1], Revoked: want[2], NotChecked: want[3], NotReady: want[11], -1: "", 13: ""} {
		if e.String() != text {
			t.Errorf("end %d is %q, want %q", int(e), e, text)
		}
	}
	for step := -1; step <= 10; step++ {
		e, ok := StoppedAt(step)
		if known := step >= 1 && step <= 8 && step != 7; ok != known || ok && !strings.HasSuffix(e.String(), fmt.Sprintf("stopped at: step %d", step)) || !ok && e != AtWork {
			t.Errorf("stopped at %d: %q, %v", step, e, ok)
		}
	}

	var asks []Ask
	for a := WhichKey; a.String() != ""; a++ {
		asks = append(asks, a)
		if a.ForThread() != slices.Contains([]Ask{WhichKey, NoKeyFits, NewKeyFails}, a) {
			t.Errorf("%q for the thread: %v", a, a.ForThread())
		}
	}
	if len(asks) != 8 || asks[7] != OtherStep {
		t.Errorf("the questions are %q", asks)
	}
	for _, a := range []Ask{-1, 0, 9} {
		if a.String() != "" || a.ForThread() {
			t.Errorf("question %d is %q", int(a), a)
		}
		if err := MayAsk(nil, a); !errors.Is(err, errUnknown) {
			t.Errorf("question %d: %v", int(a), err)
		}
	}

	// All that a thread can hear at its most: 12 ends, after no question, one
	// or two of them.
	heard := map[string]bool{}
	var hear func(asked []Ask)
	hear = func(asked []Ask) {
		for _, e := range ends {
			heard[fmt.Sprintf("%q %q", asked, e)] = true
		}
		for _, a := range asks {
			if err := MayAsk(asked, a); err == nil {
				hear(append(slices.Clone(asked), a))
			} else if len(asked) < 2 || !errors.Is(err, errThird) {
				t.Fatalf("%q after %q: %v", a, asked, err)
			}
		}
	}
	hear(nil)
	if len(heard) != 876 || len(heard) > mostAnswers {
		t.Errorf("%d different outcomes", len(heard))
	}
}
