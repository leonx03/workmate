// Package laid holds what a private thread may say to the thread that asked it
// something: choices and questions that were laid down beforehand. It gives back
// only those texts. What somebody wrote as an answer never comes back out, also
// not in an error.
package laid

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// CannotTell is a choice that every question has. Nobody lays it down.
const CannotTell = "cannot tell"

const (
	mostQuestions  = 6
	mostChoices    = 8 // without CannotTell
	mostCharacters = 40
	mostAnswers    = 4096 // different ones together, with CannotTell
)

// The errors of Read say what is wrong and at which place, never what was there.
var (
	errQuestions = errors.New("there have to be 1 to 6 questions")
	errChoices   = errors.New("there have to be 2 to 8 choices")
	errLong      = errors.New("it is longer than 40 characters")
	errMarks     = errors.New("it can only have the letters a to z, digits, spaces between them, and - + & / % < > ? ( )")
	errLetters   = errors.New("it needs two letters after each other")
	errSame      = errors.New("it looks the same as one before it")
	errOwn       = errors.New(`"cannot tell" is always there, so leave it out`)
	errMany      = errors.New("together there are more than 4,096 different answers")
)

// The errors of Compare do not even say the place. They are only for the thread that answers: the
// one that asked never hears which of them it was, or that would be an answer too.
var (
	errNone    = errors.New("no questions were laid down")
	errOther   = errors.New("there is an answer to a question that was not asked")
	errTwice   = errors.New("there is more than one answer to a question")
	errChoice  = errors.New("there is an answer that is not one of the choices")
	errMissing = errors.New("there is a question without an answer")
)

var (
	errThird   = errors.New("two questions were asked already")
	errUnknown = errors.New("there is no such question")
)

// A Question has a name, such as "kind", and the choices to answer it with.
type Question struct {
	Name    string   `json:"name"`
	Choices []string `json:"choices"`
}

// An Answer is one choice for one question.
type Answer struct {
	Question string `json:"question"`
	Choice   string `json:"choice"`
}

// A Form is a list of questions that was checked. Only Read makes one.
type Form struct{ questions []Question }

// Read checks questions with their choices.
func Read(asked []Question) (Form, error) {
	if len(asked) < 1 || len(asked) > mostQuestions {
		return Form{}, errQuestions
	}
	var f Form
	names := map[string]bool{}
	answers := 1
	for i, q := range asked {
		if err := check(q.Name, names); err != nil {
			return Form{}, fmt.Errorf("question %d: %w", i+1, err)
		}
		if len(q.Choices) < 2 || len(q.Choices) > mostChoices {
			return Form{}, fmt.Errorf("question %d: %w", i+1, errChoices)
		}
		choices := map[string]bool{}
		for j, c := range q.Choices {
			err := check(c, choices)
			if err == nil && ownChoice(c) {
				err = errOwn
			}
			if err != nil {
				return Form{}, fmt.Errorf("question %d, choice %d: %w", i+1, j+1, err)
			}
		}
		answers *= len(q.Choices) + 1
		f.questions = append(f.questions, Question{q.Name, slices.Clone(q.Choices)})
	}
	if answers > mostAnswers {
		return Form{}, errMany
	}
	return f, nil
}

// check looks at one name or choice, and adds how it looks to those before it.
// Only plain characters are taken: then nothing is invisible, and no letter of
// another alphabet passes for one of these.
func check(s string, before map[string]bool) error {
	letters, two := 0, false
	for _, r := range s {
		switch {
		case 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z':
			letters++
			two = two || letters == 2
			continue
		case '0' <= r && r <= '9' || strings.ContainsRune(" -+&/%<>?()", r):
			letters = 0
		default:
			return errMarks
		}
	}
	switch {
	case strings.Trim(s, " ") != s:
		return errMarks
	case len(s) > mostCharacters:
		return errLong
	case !two:
		return errLetters
	case before[look(s)]:
		return errSame
	}
	before[look(s)] = true
	return nil
}

var (
	oneFor = strings.NewReplacer("0", "o", "1", "l", "i", "l", "5", "s", "8", "b")
	twoFor = strings.NewReplacer("rn", "m", "vv", "w", "cl", "d")
)

// look is the same for texts that a person can take for each other: capitals and spaces do not
// count, and neither do 0 for o, 1 or i for l, 5 for s, 8 for b, rn for m, vv for w and cl for d. A
// dash counts only before a digit, and there only where it is a minus, at the start or after a
// space, or stands between two numbers.
func look(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for i, r := range s {
		if r == '-' {
			next := strings.TrimLeft(s[i+1:], " ")
			if next == "" || !digit(rune(next[0])) || i > 0 && s[i-1] != ' ' && !digit(rune(s[i-1])) {
				continue
			}
		}
		if r != ' ' {
			b.WriteRune(r)
		}
	}
	return twoFor.Replace(oneFor.Replace(b.String()))
}

func digit(r rune) bool { return '0' <= r && r <= '9' }

// ownChoice says whether a choice looks like CannotTell, also with digits before, in or after it.
func ownChoice(c string) bool {
	without := strings.Map(func(r rune) rune {
		if digit(r) {
			return -1
		}
		return r
	}, c)
	return slices.ContainsFunc([]string{c, without, strings.Trim(c, " 0123456789")}, func(s string) bool { return letters(look(s)) == letters(CannotTell) })
}

// letters leaves out all else.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' {
			return r
		}
		return -1
	}, s)
}

// Questions gives what was laid down, without CannotTell. Read takes it again.
func (f Form) Questions() []Question {
	all := slices.Clone(f.questions)
	for i := range all {
		all[i].Choices = slices.Clone(all[i].Choices)
	}
	return all
}

// Compare takes one answer to each question, in any order, and gives the texts
// that were laid down, in their own order. All of it fits, or nothing comes back. Its error goes
// to the thread that answered, and nowhere else.
func (f Form) Compare(given []Answer) ([]Answer, error) {
	if len(f.questions) == 0 {
		return nil, errNone
	}
	got := make([]Answer, len(f.questions))
	for _, a := range given {
		i := slices.IndexFunc(f.questions, func(q Question) bool { return q.Name == a.Question })
		if i < 0 {
			return nil, errOther
		}
		if got[i].Choice != "" {
			return nil, errTwice
		}
		q := f.questions[i]
		got[i] = Answer{q.Name, CannotTell}
		if a.Choice != CannotTell {
			j := slices.Index(q.Choices, a.Choice)
			if j < 0 {
				return nil, errChoice
			}
			got[i].Choice = q.Choices[j]
		}
	}
	if slices.Contains(got, Answer{}) {
		return nil, errMissing
	}
	return got, nil
}

// An End is how a key change ended. Its text is all that the thread that asked
// hears of it.
type End int

const (
	AtWork      End = iota // no end yet
	DidNotStart            // also if a person said no
	StillWorks             // the new key works, and the old one was not revoked
	Revoked
	// NotChecked is for a new key that is ready, while nobody saw how it is with the old one:
	//   - a person makes and revokes the keys there, and did not give the old one, or what was
	//     given cannot be it;
	//   - the service gave the old key another value, does not have it any more, or shows it as
	//     switched off;
	//   - there was no list of the service, no manager key, or no vault to get that one from;
	//   - it was asked to revoke the old key, and gave no clear answer or still has it.
	NotChecked
	// From here the ends of StoppedAt.

	// NotReady comes after those. The new key is not ready, and one of the same holds for the
	// old one, or that one was revoked and only then the new one failed.
	NotReady End = NotChecked + 8
)

var ends = []string{
	"at work",
	"did not start",
	"new key ready: yes\nold key: still works",
	"new key ready: yes\nold key: revoked",
	"new key ready: yes\nold key: not checked",
	"new key ready: no\nold key: still works\nstopped at: step 1",
	"new key ready: no\nold key: still works\nstopped at: step 2",
	"new key ready: no\nold key: still works\nstopped at: step 3",
	"new key ready: no\nold key: still works\nstopped at: step 4",
	"new key ready: no\nold key: still works\nstopped at: step 5",
	"new key ready: no\nold key: still works\nstopped at: step 6",
	"new key ready: yes\nold key: still works\nstopped at: step 8",
	"new key ready: no\nold key: not checked",
}

// String is empty for an end that does not exist.
func (e End) String() string { return at(ends, int(e)) }

// StoppedAt gives the end of a key change that failed at a step. Step 7, the
// clearing up, is no such end.
func StoppedAt(step int) (End, bool) {
	switch {
	case step >= 1 && step <= 6:
		return NotChecked + End(step), true
	case step == 8:
		return NotChecked + 7, true
	}
	return AtWork, false
}

// An Ask is one of the eight questions of a key change.
type Ask int

const (
	WhichKey Ask = iota + 1
	NoKeyFits
	ServiceRefuses
	TooManyKeys
	NewKeyFails
	NoVault
	VaultRefuses
	OtherStep
)

const mostAsks = 2 // for each key change

var asks = []string{
	"",
	"More than one key fits. Which one is meant?",
	"No key fits. Is it the right service?",
	"The service refuses access. Is this the right account?",
	"The service allows no more keys. Can another one go?",
	"The new key does not work. Is something still needed at the service?",
	"The vault cannot be reached",
	"The vault refuses",
	"The service wants a step that is not laid down",
}

// String is empty for a question that does not exist.
func (a Ask) String() string { return at(asks, int(a)) }

// ForThread says whether the thread that asked for the key change can help, with
// a hint. The other questions are only for a person.
func (a Ask) ForThread() bool { return a == WhichKey || a == NoKeyFits || a == NewKeyFails }

// MayAsk says whether a question can still be asked, after those before it in
// the same key change.
func MayAsk(before []Ask, a Ask) error {
	if a.String() == "" {
		return errUnknown
	}
	if len(before) >= mostAsks {
		return errThird
	}
	return nil
}

func at(texts []string, i int) string {
	if i < 0 || i >= len(texts) {
		return ""
	}
	return texts[i]
}
