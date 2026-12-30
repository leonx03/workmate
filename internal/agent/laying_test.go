package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

// While the files of a message are put in the sandbox, Claude Code can begin a turn by itself.
// If the files do not get there, only the message is off, and that turn goes on.
func TestFilesThatFailLeaveATurnOfItsOwn(t *testing.T) {
	for _, how := range []string{"fails", "stopped", "stopped just when they are there"} {
		t.Run(how, func(t *testing.T) {
			x := newHeld(t, wire.Claude, wire.Yes)
			x.r.box, x.r.feed = &box.Box{}, &feed{to: x.out}
			x.r.stdin = x.r.feed
			x.says(serves, turned)
			fails, ended, unsent := make(chan error, 1), 0, []int{}
			files := func(ctx context.Context, _ Place) error {
				select {
				case err := <-fails:
					return err
				case <-ctx.Done():
					if how != "stopped" {
						return nil
					}
					return ctx.Err()
				}
			}
			if err := x.r.say(&turn{id: "m", text: "hello", job: &Job{Files: files, Unsent: func() { unsent = append(unsent, len(x.events)) }}}); err != nil {
				t.Fatal(err)
			}
			x.says(`{"type":"command_lifecycle","command_uuid":"other","state":"completed"}`, `{"type":"system","subtype":"init","session_id":"c"}`)
			if how == "fails" {
				fails <- errors.New("no room")
			} else if back := x.h.Interrupt("s", "m"); len(back) != 0 {
				t.Errorf("it gives back %q", back)
			}
			own := func() (is bool, why string) {
				x.r.work.Lock()
				defer x.r.work.Unlock()
				x.r.mu.Lock()
				defer x.r.mu.Unlock()
				n := 0
				for _, ev := range x.events {
					if ev.Kind == wire.Done {
						n, why = n+1, ev.Text
					}
				}
				ended = n
				return n == 2 && x.r.begun && x.r.turns == 1 && x.r.now.id == "", why
			}
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				is, why := own()
				if is {
					if want := map[string]string{"fails": "no room"}[how]; why != want {
						t.Errorf("the message ends with %q, want %q", why, want)
					}
					break
				} else if time.Now().After(end) {
					t.Fatalf("its own turn does not go on; %d ends", ended)
				}
			}
			x.says(`{"type":"result","origin":{"kind":"task"}}`)
			if own(); ended != 3 || x.r.turns != 0 {
				t.Errorf("its own turn has no end: %d ends, %d turns", ended, x.r.turns)
			}
			if len(unsent) != 1 || slices.ContainsFunc(x.events[:unsent[0]], func(ev wire.Event) bool { return ev.Kind == wire.Done && ev.Text == "no room" }) {
				t.Errorf("that it did not go out is told %d times, or after its end", len(unsent))
			}
			for _, all := x.r.feed.rests(); !all; _, all = x.r.feed.rests() {
				time.Sleep(time.Millisecond)
			}
			if got := x.answered(); strings.Contains(got, "hello") {
				t.Errorf("the agent got the message: %s", got)
			}
			x.there("after that", true)
		})
	}
}

// laid gives an agent that puts the files of message m ready. They end with what is sent on fails,
// or with an error once a person stops m.
func laid(t *testing.T, kind string) (x *held, fails chan error) {
	x, fails = newHeld(t, kind, wire.Yes), make(chan error, 1)
	x.r.box, x.r.feed = &box.Box{}, &feed{to: x.out}
	x.r.stdin = x.r.feed
	t.Cleanup(func() { // else a Stop ends this made-up agent after a while
		x.r.mu.Lock()
		x.r.halted = false
		x.r.mu.Unlock()
	})
	if kind == wire.Claude {
		x.says(serves, turned)
	} else {
		x.says(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`)
	}
	files := func(ctx context.Context, _ Place) error {
		select {
		case err := <-fails:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := x.r.say(&turn{id: "m", text: "hello", job: &Job{Files: files}}); err != nil {
		t.Fatal(err)
	}
	return x, fails
}

// soon waits until this is so of the run.
func (x *held) soon(what string, is func() bool) {
	x.t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		x.r.work.Lock()
		x.r.mu.Lock()
		ok := is()
		x.r.mu.Unlock()
		x.r.work.Unlock()
		if ok {
			return
		} else if time.Now().After(end) {
			x.t.Fatal("not in time: " + what)
		}
	}
}

// got gives what the agent got since the last time, once all of it is written.
func (x *held) got() string {
	for _, all := x.r.feed.rests(); !all; _, all = x.r.feed.rests() {
		time.Sleep(time.Millisecond)
	}
	return x.answered()
}

// If the files of one message fail during a turn of its own, the next message begins while Claude
// Code is still in that. A Stop then takes that one back too, or Claude Code begins with it.
func TestAMessageAfterFilesThatFailWaitsForATurnOfItsOwn(t *testing.T) {
	for _, how := range []string{"it waited", "it comes after that"} {
		t.Run(how, func(t *testing.T) {
			x, fails := laid(t, wire.Claude)
			next := func() {
				if err := x.r.say(&turn{id: "b", text: "the next"}); err != nil {
					t.Fatal(err)
				}
			}
			if how == "it waited" {
				next()
			}
			x.says(`{"type":"command_lifecycle","command_uuid":"other","state":"completed"}`, `{"type":"system","subtype":"init","session_id":"c"}`)
			fails <- errors.New("no room")
			if how != "it waited" {
				x.soon("its own turn goes on", func() bool { return x.r.begun && x.r.now.id == "" })
				x.says(`{"type":"result","origin":{"kind":"task"}}`)
				next()
			}
			x.soon("the next one begins", func() bool { return x.r.begun && x.r.now.id == "b" })
			if got := x.got(); !strings.Contains(got, "the next") || strings.Contains(got, "hello") {
				t.Fatalf("the agent got %s", got)
			}
			x.h.Interrupt("s", "b")
			// Without a turn of its own before it, there is nothing to take back.
			if got := x.got(); !strings.Contains(got, `"interrupt"`) || strings.Contains(got, "cancel_async_message") != (how == "it waited") {
				t.Errorf("a Stop sends %s", got)
			}
		})
	}
}

// Codex can begin a turn by itself too while files are put ready. A Stop takes the message back,
// and that turn is one that a second Stop ends.
func TestAStopDuringFilesLeavesATurnOfCodex(t *testing.T) {
	for _, how := range []string{"stopped", "fails"} {
		t.Run(how, func(t *testing.T) {
			x, fails := laid(t, wire.OpenAI)
			x.says(`{"method":"turn/started","params":{"threadId":"t","turn":{"id":"v"}}}`)
			if how == "stopped" {
				x.h.Interrupt("s", "m")
			} else {
				fails <- errors.New("no room")
			}
			x.soon("its own turn goes on", func() bool { return x.r.begun && x.r.turns == 1 && x.r.now.id == "" })
			if got := x.got(); strings.Contains(got, "hello") || strings.Contains(got, "turn/interrupt") {
				t.Errorf("the agent got %s", got)
			}
			x.h.Interrupt("s")
			if got := x.got(); !strings.Contains(got, "turn/interrupt") || !strings.Contains(got, `"turnId":"v"`) {
				t.Errorf("a second Stop sends %q", got)
			}
			x.says(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"v","status":"interrupted"}}}`)
			x.soon("it rests", func() bool { return !x.r.begun && x.r.turns == 0 && !x.r.halted })
		})
	}
}
