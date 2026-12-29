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
