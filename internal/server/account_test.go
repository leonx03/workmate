package server

import (
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

func TestTheAccountWithTheMostLeft(t *testing.T) {
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	seat := func(id string, limits ...wire.Limit) wire.Account {
		return wire.Account{ID: id, Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "opus"}}, Limits: limits}
	}
	used := func(name string, percent float64) wire.Limit {
		return wire.Limit{Name: name, Used: percent, Resets: later}
	}
	out := seat("out", used("five_hour", 0))
	out.SignedIn = false
	other := seat("other", used("five_hour", 0))
	other.Kind = wire.OpenAI
	old := seat("old", used("five_hour", 0))
	old.Models = []wire.Model{{ID: "haiku"}}
	for _, c := range []struct {
		what, atWork, want string
		list               []wire.Account
	}{
		{"the week counts as much as the hours", "", "b", []wire.Account{seat("a", used("five_hour", 0), used("seven_day", 90)), seat("b", used("five_hour", 50), used("seven_day", 50))}},
		{"only accounts that can do it", "", "b", []wire.Account{out, other, old, seat("b", used("five_hour", 99))}},
		{"known room goes first", "", "b", []wire.Account{seat("a"), seat("b", used("five_hour", 80))}},
		{"unknown is better than nothing", "", "a", []wire.Account{out, seat("a")}},
		{"a limit that started again", "", "b", []wire.Account{seat("a", used("five_hour", 10)), seat("b", wire.Limit{Name: "five_hour", Used: 100, Resets: past})}},
		{"a limit of other models", "", "b", []wire.Account{seat("a", used("five_hour", 10)), seat("b", used("five_hour", 5), used("seven_day_sonnet", 100))}},
		{"a session stays where it is", "a", "a", []wire.Account{seat("a", used("five_hour", 95)), seat("b", used("five_hour", 0))}},
		{"until nothing is left", "a", "b", []wire.Account{seat("a", used("five_hour", 100)), seat("b", used("five_hour", 20))}},
		{"nobody", "", "", []wire.Account{out, other}},
	} {
		got, chosen, _ := (&Server{}).account(&link{hello: wire.Hello{Accounts: c.list}}, "/x", wire.Direct, "auto:claude", "opus", c.atWork)
		if id := ""; !chosen || got != nil && got.ID != c.want || got == nil && c.want != id {
			t.Errorf("%s: got %+v, want %q", c.what, got, c.want)
		}
	}
}
