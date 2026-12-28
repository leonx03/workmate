package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/desk"
)

// TestALongTextFits: DeskDive ends a step after 60 seconds, and part of those go
// to looking before and after it. It waits 15 ms between characters, but a coarse
// clock of Windows ticks 64 times a second, and then that takes two ticks.
func TestALongTextFits(t *testing.T) {
	if took := mostText * 2 * time.Second / 64; took > 50*time.Second {
		t.Errorf("the longest text takes %v", took)
	}
	step := func(text string) error { return deskStep{Do: desk.Type, Text: text}.check() }
	for _, letter := range []string{"x", "é", "字", "😀"} { // characters count, as the time does
		if err := step(strings.Repeat(letter, mostText)); err != nil {
			t.Errorf("%s: %v", letter, err)
		}
		if err := step(strings.Repeat(letter, mostText+1)); err == nil || !strings.Contains(err.Error(), "at most 1500 characters") || !strings.Contains(err.Error(), "in several steps") {
			t.Errorf("one %s too many: %v", letter, err)
		}
	}
	if step("") == nil {
		t.Error("no text at all")
	}
	if b, _ := json.Marshal(deskTool.Input); !strings.Contains(string(b), "at most 1500 characters") {
		t.Error("the tool does not say how long a text may be")
	}
}

// oneWindow is a desktop on which nothing else comes to the front.
type oneWindow struct{ Desk }

var notesOpen = desk.Window{ID: 1, Program: desk.Program{Path: `C:\Apps\Notes.exe`, Name: "Notes"}}

func (oneWindow) Front() (desk.Window, error) { return notesOpen, nil }

type failing struct {
	DeskDriver
	err error
}

func (f failing) Do(context.Context, desk.Step) error { return f.err }

// TestWhatTheModelHearsOfAText: "not done" only if that is certain, for else it
// types the text twice.
func TestWhatTheModelHearsOfAText(t *testing.T) {
	a := &App{link: Linked}
	a.opt.Desk = oneWindow{}
	for name, x := range map[string]struct {
		err     error
		certain bool
	}{
		"the time was over": {errors.New("DeskDive did not finish this: failed Model deadline exceeded"), false},
		"it is gone":        {errors.New("DeskDive stopped"), false},
		"a pause":           {&desk.Halt{State: desk.Paused}, false},
		"a refusal":         {&desk.Refused{Why: "DeskDive did not do this: nack"}, true},
		"busy":              {&desk.Halt{State: desk.Busy}, true},
	} {
		err := a.typed(t.Context(), &task{program: notesOpen.Program}, failing{err: x.err}, desk.Step{Do: desk.Type, Text: "a long text"})
		if !errors.Is(err, x.err) {
			t.Errorf("%s: the reason is gone: %v", name, err)
		}
		if got := fell(1, err); strings.Contains(got, "was not done") != x.certain || strings.Contains(got, "something of the text can be there") == x.certain {
			t.Errorf("%s: %s", name, got)
		}
	}
	if err := a.typed(t.Context(), &task{program: notesOpen.Program}, failing{}, desk.Step{Do: desk.Type, Text: "x"}); err != nil {
		t.Error(err)
	}
}
