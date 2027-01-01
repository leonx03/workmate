//go:build check

package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestContext fills a conversation with each kind of agent and has it
// summarised: when asked, at a limit, and not at all.
func TestContext(t *testing.T) {
	url := fakeModel(t, t.TempDir())
	for _, c := range []struct {
		account agent.Account
		model   string
		size    int // of the window, as the agent tells it
		stop    int // where it summarises by itself
	}{
		{ownModels(t, url), "own-model", 65536, 65536 - 8192 - 13000},
		{openAI(t, url), "gpt-6-sol", 258400, 244800},
	} {
		t.Run(c.account.Kind, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var evs []wire.Event
			h := &agent.Host{Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() }}
			defer h.Close()
			// until collects what happens up to and including a kind of event.
			until := func(kind string) (got []wire.Event) {
				t.Helper()
				for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					mu.Lock()
					for i, ev := range evs {
						if ev.Kind == kind {
							got, evs = evs[:i+1:i+1], evs[i+1:]
							mu.Unlock()
							return got
						}
					}
					mu.Unlock()
				}
				t.Fatalf("waited in vain for %s", kind)
				return nil
			}
			count := func(list []wire.Event, kind string) (n int) {
				for _, ev := range list {
					if ev.Kind == kind {
						n++
					}
				}
				return
			}
			job := agent.Job{Session: "s", Folder: t.TempDir(), Account: c.account, Model: c.model}
			if h.Compact(job, "") == nil {
				t.Error("a summary of nothing")
			}
			say := func(text string) {
				t.Helper()
				if err := h.Send(job, text); err != nil {
					t.Fatal(err)
				}
			}
			// full waits for a size that ok agrees with.
			full := func(ok func(wire.Context) bool) wire.Context {
				t.Helper()
				for {
					got := until(wire.Measured)
					if now := *got[len(got)-1].Context; ok(now) {
						return now
					}
				}
			}

			say("hello")
			job.Conversation = until(wire.Agent)[0].ID
			first := full(func(c wire.Context) bool { return c.Used > 0 })
			if first.Size != c.size || first.Stop != c.stop {
				t.Errorf("window: %+v, want %d and %d", first, c.size, c.stop)
			}
			if c.account.Kind == wire.Own && (first.Fixed == 0 || first.Fixed > first.Used) {
				t.Errorf("no share of instructions and tools: %+v", first)
			}
			say("fill: 12000")
			// Not all 12000: before the first answer Claude Code guesses the size
			// of its tools, and that is more than the fake model counts.
			grown := full(func(c wire.Context) bool { return c.Used > first.Used+6000 })

			for range 3 { // what was said last stays as it is
				say("a short one")
				until(wire.Text)
			}

			// When a person asks for it.
			if err := h.Compact(job, "the secret word"); err != nil {
				t.Fatal(err)
			}
			got := until(wire.Compacted)
			ev := got[len(got)-1]
			if !ev.OK || ev.Auto || ev.Before < grown.Used || ev.After == 0 || ev.After >= ev.Before-5000 || count(got, wire.Compacting) != 1 {
				t.Errorf("%+v, from %+v", ev, grown)
			}
			if c.account.Kind == wire.Own && (!strings.HasPrefix(ev.Text, "A made-up summary") || strings.Contains(ev.Text, ".jsonl")) {
				t.Errorf("the summary: %q", ev.Text)
			}
			done := until(wire.Done)
			if done[len(done)-1].Text != "" {
				t.Errorf("%+v", done)
			}
			// What the program says about it is not from the agent.
			if all := append(got, done...); count(all, wire.Text)+count(all, wire.Delta) != 0 || strings.ContainsAny(ev.Text, "<>") {
				t.Errorf("words of the program: %+v", all)
			}

			// At the limit of a person, after the answer, and nobody waits for it.
			job.Room.Limit = ev.After + 5000
			say("fill: 12000")
			say("and this one waits")
			if got := until(wire.Done); count(got, wire.Compacted) != 0 {
				t.Error("summarised before the answer was finished")
			}
			got = until(wire.Compacted)
			if ev := got[len(got)-1]; !ev.OK || !ev.Auto || ev.Before < job.Room.Limit || ev.After >= ev.Before {
				t.Errorf("%+v, limit %d", ev, job.Room.Limit)
			}
			if count(got, wire.Done) == 0 {
				until(wire.Done)
			}

			// By hand: the agent goes past the limit, and no summary comes.
			job.Room.Manual = true
			say("fill: 12000")
			if now := full(func(c wire.Context) bool { return c.Used >= job.Room.Limit }); c.account.Kind == wire.Own && now.Stop != 0 {
				t.Errorf("it would still summarise by itself at %d", now.Stop)
			}
			time.Sleep(time.Second)
			mu.Lock()
			if count(evs, wire.Compacting) != 0 {
				t.Error("summarised although nobody asked")
			}
			mu.Unlock()
		})
	}
}

// scripted is a model that decides by itself when a conversation is full. It asks for a step after
// each request, says at the requests in full that the window is used up, and ends with the last one.
type scripted struct {
	mu    sync.Mutex
	full  []int // of the requests that are no summary, from 1
	last  int
	does  func(body, last string) (tool, input string) // the step of Claude Code for a request with that last message, or nothing to end; without it, last says so
	wait  func(n int)                                  // before the answer to such a request, so that no test depends on how fast it goes
	n     int
	asked []sentTo
}

// sentTo is a request: how often each text is in it that was given back.
type sentTo struct {
	summary bool
	marks   []string
}

var mark = regexp.MustCompile(`QUINCE-\d+`)

func (m *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var q struct {
		Tools    []json.RawMessage
		Messages []json.RawMessage
		Input    []json.RawMessage
	}
	path := r.URL.Path // Claude Code also asks how large each part is
	if r.Method != http.MethodPost || path != "/v1/messages" && path != "/v1/responses" || json.Unmarshal(body, &q) != nil {
		http.NotFound(w, r)
		return
	}
	codex, last := len(q.Input) > 0, ""
	if codex {
		last = string(q.Input[len(q.Input)-1])
	} else if len(q.Messages) > 0 {
		last = string(q.Messages[len(q.Messages)-1])
	}
	remote := strings.Contains(last, `"compaction_trigger"`)
	sums := remote || strings.Contains(last, "CONTEXT CHECKPOINT COMPACTION") || strings.Contains(last, "detailed summary")
	m.mu.Lock()
	m.asked = append(m.asked, sentTo{sums, mark.FindAllString(string(body), -1)})
	if !sums {
		m.n++
	}
	n, used, ends := m.n, 9000, m.n >= m.last
	if !sums && slices.Contains(m.full, n) {
		if used = 60000; codex {
			used = 250000
		}
	}
	m.mu.Unlock()
	if !sums && m.wait != nil {
		m.wait(n)
	}
	id := strconv.FormatInt(time.Now().UnixNano(), 10)
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		w.(http.Flusher).Flush()
	}
	if codex {
		say := func(text string) map[string]any {
			return map[string]any{"type": "message", "id": "msg_" + id, "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}
		}
		item := map[string]any{"type": "custom_tool_call", "id": "ctc_" + id, "call_id": "call_" + id, "name": "exec", "input": `text(JSON.stringify(await tools.exec_command({"cmd":"echo step"})))`}
		switch {
		case remote:
			item = map[string]any{"type": "compaction", "id": "cmp_" + id, "encrypted_content": "made up"}
		case sums:
			item = say("A made-up summary.")
		case ends:
			item = say("finished")
		}
		send("response.created", map[string]any{"response": map[string]any{"id": "resp_" + id}})
		send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
		send("response.completed", map[string]any{"response": map[string]any{"id": "resp_" + id, "usage": map[string]any{"input_tokens": used, "output_tokens": 20, "total_tokens": used + 20}}})
		return
	}
	tool, input := "Bash", `{"command":"echo step","description":"a step"}`
	if m.does != nil && !sums {
		if tool = ""; len(q.Tools) > 0 {
			tool, input = m.does(string(body), last)
		}
		ends = tool == ""
	}
	text, stop := "I go on.", "tool_use"
	if sums {
		text, stop = "<summary>A made-up summary.</summary>", "end_turn"
	} else if ends {
		text, stop = "finished", "end_turn"
	}
	send("message_start", map[string]any{"message": map[string]any{"id": "msg_" + id, "type": "message", "role": "assistant", "model": "own-model", "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": used, "output_tokens": 1}}})
	send("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
	send("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
	send("content_block_stop", map[string]any{"index": 0})
	if stop == "tool_use" {
		send("content_block_start", map[string]any{"index": 1, "content_block": map[string]any{"type": "tool_use", "id": "toolu_" + id, "name": tool, "input": map[string]any{}}})
		send("content_block_delta", map[string]any{"index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": input}})
		send("content_block_stop", map[string]any{"index": 1})
	}
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 20}})
	send("message_stop", map[string]any{})
}

// after gives the requests that follow each summary, up to the next one.
func (m *scripted) after() (out [][]sentTo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.asked {
		if x.summary {
			out = append(out, nil)
		} else if len(out) > 0 {
			out[len(out)-1] = append(out[len(out)-1], x)
		}
	}
	return out
}

// TestContextGiven runs the real agents, that get again what was asked after each summary: twice in
// one turn, by hand between two turns, and when the server is away for a while.
func TestContextGiven(t *testing.T) {
	for _, kind := range []string{wire.Own, wire.OpenAI} {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, " late=", late), func(t *testing.T) {
				t.Parallel()
				m := &scripted{full: []int{2, 6}, last: 10}
				hs := httptest.NewServer(m)
				defer hs.Close()
				account, model, first := ownModels(t, hs.URL), "own-model", 0
				if kind == wire.OpenAI { // it has it one request later
					account, model, first = openAI(t, hs.URL), "gpt-6-sol", 1
				}
				var mu sync.Mutex
				var evs []wire.Event
				asked, came := 0, 0
				h := &agent.Host{GiveTime: 300 * time.Millisecond, GiveEvery: 50 * time.Millisecond, Decide: func(string, agent.Action) string { return wire.Yes },
					Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() },
					GiveBack: func(ctx context.Context, _ string) (agent.Again, error) {
						mu.Lock()
						asked++
						n := asked
						mu.Unlock()
						if late && n%2 == 1 {
							<-ctx.Done()
							return agent.Again{}, ctx.Err()
						}
						mu.Lock()
						defer mu.Unlock()
						came++
						return agent.Again{Text: fmt.Sprintf("QUINCE-%d", n)}, nil
					}}
				defer h.Close()
				count := func(kind string, ok bool) (n int) {
					mu.Lock()
					defer mu.Unlock()
					for _, ev := range evs {
						if ev.Kind == kind && ev.OK == ok {
							n++
						}
					}
					return n
				}
				until := func(what string, n int, is func() int) {
					t.Helper()
					for end := time.Now().Add(30 * time.Second); is() < n; time.Sleep(20 * time.Millisecond) {
						if time.Now().After(end) {
							told := []string{}
							mu.Lock()
							defer mu.Unlock()
							for _, ev := range evs {
								told = append(told, ev.Kind+" "+ev.Why)
							}
							t.Fatalf("waited in vain for %s: %q, and it was asked %+v", what, told, m.after())
						}
					}
				}
				// The first request after each summary waits until the text is there. Codex has it then, and
				// Claude Code gets it with one of the steps that still come.
				m.wait = func(n int) {
					i := slices.Index(m.full, n-1) + 1
					for end := time.Now().Add(20 * time.Second); i > 0; time.Sleep(5 * time.Millisecond) {
						if time.Now().After(end) {
							t.Errorf("request %d waited in vain for the text", n)
							return
						}
						mu.Lock()
						there := came
						mu.Unlock()
						if kind == wire.OpenAI {
							there = count(wire.GaveBack, true)
						}
						if there >= i {
							return
						}
					}
				}
				job := agent.Job{Session: "s", Folder: t.TempDir(), Account: account, Model: model, Room: wire.Room{Size: 65536}}
				if err := h.Send(job, "do the steps"); err != nil {
					t.Fatal(err)
				}
				until("the end of the turn", 1, func() int { return count(wire.Done, false) })
				until("two lines", 2, func() int { return count(wire.GaveBack, true) })
				after := m.after()
				if len(after) != 2 {
					t.Fatalf("%d summaries: %+v", len(after), after)
				}
				for i, list := range after {
					have := slices.IndexFunc(list, func(x sentTo) bool { return len(x.marks) > 0 })
					if have < 0 || !late && have > first {
						t.Errorf("after summary %d it is there from request %d: %+v", i+1, have+1, list)
						continue
					}
					for _, x := range list[have:] {
						if len(x.marks) != 1 || x.marks[0] != list[have].marks[0] || i > 0 && x.marks[0] == after[0][len(after[0])-1].marks[0] {
							t.Errorf("after summary %d: %+v", i+1, list)
							break
						}
					}
				}
				want := 0
				if late {
					want = 2
				}
				if n := count(wire.GaveBack, false); n != want {
					t.Errorf("%d times it was told that it was late, want %d", n, want)
				}
				if late {
					return
				}

				// By hand, and then a next turn.
				mu.Lock()
				for _, ev := range evs {
					if ev.Kind == wire.Agent {
						job.Conversation = ev.ID
					}
				}
				mu.Unlock()
				if err := h.Compact(job, ""); err != nil {
					t.Fatal(err)
				}
				until("the third line", 3, func() int { return count(wire.GaveBack, true) })
				until("the end of the summary", 2, func() int { return count(wire.Done, false) })
				if err := h.Send(job, "one more"); err != nil {
					t.Fatal(err)
				}
				until("the end of the next turn", 3, func() int { return count(wire.Done, false) })
				if after = m.after(); len(after) != 3 || len(after[2]) == 0 || !slices.Equal(after[2][0].marks, []string{"QUINCE-3"}) {
					t.Errorf("after the one by hand: %+v", after)
				}
			})
		}
	}
}

// The turn can end before the server answered. Then the next message brings the text, once, also if a
// good answer came after the end of that turn.
func TestContextGivenAfterTheTurn(t *testing.T) {
	for _, kind := range []string{wire.Own, wire.OpenAI} {
		for _, good := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, " good=", good), func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				var told []string
				seen := func(what string) (n int) {
					mu.Lock()
					defer mu.Unlock()
					for _, x := range told {
						if x == what {
							n++
						}
					}
					return n
				}
				until := func(what string, n int) {
					t.Helper()
					for end := time.Now().Add(30 * time.Second); seen(what) < n; time.Sleep(5 * time.Millisecond) {
						if time.Now().After(end) {
							mu.Lock()
							defer mu.Unlock()
							t.Fatalf("waited in vain for %s: %q", what, told)
						}
					}
				}
				asks, over := make(chan struct{}), make(chan struct{})
				m := &scripted{full: []int{2}, last: 3, wait: func(n int) {
					if n == 3 { // the turn ends with this one, once somebody waits for the server
						select {
						case <-asks:
						case <-time.After(20 * time.Second):
							t.Error("nobody asked the server while the turn went on")
						}
					}
				}}
				hs := httptest.NewServer(m)
				defer hs.Close()
				account, model, at := ownModels(t, hs.URL), "own-model", 2 // Claude Code itself waits for the first answer
				if kind == wire.OpenAI {
					account, model, at = openAI(t, hs.URL), "gpt-6-sol", 1
				}
				asked := 0
				h := &agent.Host{GiveTime: time.Minute, GiveEvery: 5 * time.Millisecond, Decide: func(string, agent.Action) string { return wire.Yes },
					Emit: func(_ string, ev wire.Event) {
						what := ev.Kind
						if ev.Kind == wire.GaveBack {
							what = fmt.Sprint(what, " ", ev.OK)
						}
						mu.Lock()
						told = append(told, what)
						mu.Unlock()
					},
					GiveBack: func(context.Context, string) (agent.Again, error) {
						mu.Lock()
						asked++
						n := asked
						mu.Unlock()
						if n == at {
							close(asks)
							<-over
							if good {
								return agent.Again{Text: "QUINCE-1"}, nil
							}
						}
						return agent.Again{}, errors.New("away")
					}}
				defer h.Close()
				ends := sync.OnceFunc(func() { close(over) })
				defer ends()
				job := agent.Job{Session: "s", Folder: t.TempDir(), Account: account, Model: model, Room: wire.Room{Size: 65536}}
				h.Send(job, "do the steps")
				until(wire.Done, 1)
				ends()
				if good && kind == wire.OpenAI { // it takes it at rest too
					until("gaveback true", 1)
				} else {
					until("gaveback false", 1)
				}
				// The server gives it with the message, as long as it did not hear that the agent has it.
				job.Again = &agent.Again{Text: "QUINCE-2"}
				for i, text := range []string{"one more", "and one more"} {
					if err := h.Send(job, text); err != nil {
						t.Fatal(err)
					}
					until(wire.Done, i+2)
					list := m.after()
					if last := list[0][len(list[0])-1]; len(list) != 1 || len(last.marks) != 1 {
						t.Errorf("after %q: %+v", text, list)
					}
				}
				if n := seen("gaveback true"); n != 1 {
					t.Errorf("%d lines that it was given", n)
				}
			})
		}
	}
}
