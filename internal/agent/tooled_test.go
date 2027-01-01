package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A message after a person turned a tool on goes to an agent that has it. One at work ends its turn first,
// and gives the message back.
func TestAMessageAfterAToolWasTurnedOn(t *testing.T) {
	s := newStage(t)
	job := func(id string, tools ...Tool) error {
		return s.h.Send(Job{Session: "s", Message: id, Folder: t.TempDir(), Account: Account{ID: "c", Kind: wire.Claude}, Model: "big-1", Tools: tools, Tooled: id != "1"}, "say "+id)
	}
	tool := Tool{Name: "notes__search", Sum: "x"}
	if err := job("1"); err != nil {
		t.Fatal(err)
	}
	s.says(`{"type":"system","subtype":"init","session_id":"talk"}`, answer("big-1"))
	s.until("it is at work", func() bool { return len(s.seen(wire.Text)) == 1 })
	first := s.last()
	err := job("2", tool)
	s.says(turned)
	s.over(1)
	s.until("the message came back", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return err != nil || slices.Contains(s.back, "2") })
	if said, _ := first.heard(); strings.Contains(said, "say 2") {
		t.Error("the agent without the tool got it")
	}
	if err := job("2", tool); err != nil {
		t.Fatal(err)
	}
	second := s.last()
	if second == first {
		t.Fatal("there is no new agent")
	}
	s.until("it hears of its tools", func() bool { said, _ := second.heard(); return strings.Contains(said, `"sdkMcpServers":["workmate"]`) })
	if r := s.h.get("s"); !r.hasTools(s.h, []Tool{tool}) || r.unlike(&Job{Model: "big-1", Tools: []Tool{tool}, Tooled: true}) {
		t.Error("one that has the tool cannot go on")
	}
}

// A new conversation in the same session knows what was said, and never goes back to the one before.
func TestANewConversationForATool(t *testing.T) {
	s := newStage(t)
	job := Job{Session: "s", Message: "1", Folder: t.TempDir(), Account: Account{ID: "g", Kind: wire.OpenAI}, Model: "big", History: "what was said"}
	job.Anew, job.Conversation = true, "old"
	s.h.talks.Store("s", talk{"g", "older"})
	if err := s.h.Send(job, "say it"); err != nil {
		t.Fatal(err)
	}
	s.says(`{"id":1,"result":{}}`)
	s.until("it begins", func() bool { said, _ := s.last().heard(); return strings.Contains(said, "thread/") })
	said, _ := s.last().heard()
	if strings.Contains(said, "thread/resume") || strings.Contains(said, "old") || !strings.Contains(said, "thread/start") {
		t.Errorf("it goes on in the one before: %s", said)
	}
	if _, is := s.h.talks.Load("s"); is {
		t.Error("the old one is kept")
	}
}
