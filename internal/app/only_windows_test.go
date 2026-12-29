package app

import (
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// An agent that is woken has no message, so nothing looks again when a turn begins. If its
// folder becomes kept after the last look at the rules, just before it starts, it goes too.
// Only Windows has the holder, which this uses to come in between.
func TestAnAgentThatWakesWhileItsFolderIsKept(t *testing.T) {
	m, id, say := keptFor(t, false)
	say("s", "big", "hello")
	m.opt.Agent.Stop("s")
	came := false
	m.opt.Agent.Holder.On = func() bool {
		if !came {
			came = true
			if err := m.ChooseModels(ModelChoice{Folder: m.Config().Folders[0].Path, Picks: map[string][]string{id: {"big-1"}}}); err != nil {
				t.Error(err)
			}
		}
		return false
	}
	err := m.wake(t.Context(), wire.Command{Session: "s", Folder: m.Config().Folders[0].Path, Account: id, Model: "big"})
	m.works.pending.Wait()
	if err != nil || !came {
		t.Fatalf("this proves nothing: %v, %v", err, came)
	}
	m.until("it is gone", func() bool { return !m.opt.Agent.Has("s", id) })
}
