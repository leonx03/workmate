package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- A made-up Claude Code that lets messages join ----

// joiningAgent is the agent of the tests in a turn that began with a message that ends with
// (joins). Files with the name of its list and one of these endings tell it what to do:
//
//	.asks   it asks whether it may do a command
//	.helps  a subagent in the background asks that
//	.reads  it reads what waits
//	.goes   its turn ends, and it goes on with what waits
//	.dies   it stops
//	.keeps  as long as this is there, it says that it cannot give back a message
type joiningAgent struct {
	mu    sync.Mutex
	file  string
	on    bool
	did   bool // it had such a turn
	waits []sentTo
}

type sentTo struct{ name, text string }

func (x sentTo) is(state string) {
	fmt.Printf(`{"type":"command_lifecycle","command_uuid":%q,"state":%q,"session_id":"talk"}`+"\n", x.name, state)
}

// takes takes a line in such a turn, or one that begins one.
func (j *joiningAgent) takes(line []byte) bool {
	var m struct {
		Type, UUID string
		ID         string `json:"request_id"`
		Message    struct{ Content json.RawMessage }
		Request    struct {
			Subtype string
			Now     bool   `json:"send_now"`
			About   string `json:"message_uuid"`
		}
		Response struct {
			Response struct{ Behavior string }
		}
	}
	json.Unmarshal(line, &m)
	j.mu.Lock()
	defer j.mu.Unlock()
	replies := func(more string) {
		fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{%s}}}`+"\n", m.ID, more)
	}
	switch {
	case m.Type == "user":
		x := sentTo{name: m.UUID}
		if json.Unmarshal(m.Message.Content, &x.text) != nil {
			x.text = string(m.Message.Content) // with a picture
		}
		if j.file != "1" {
			hears(j.file+".all", x.text)
		}
		if j.on {
			hears(j.file+".has", x.text)
			x.is("queued")
			j.waits = append(j.waits, x)
			return true
		} else if !strings.HasSuffix(x.text, "(joins)") {
			if j.did {
				x.is("started")
			}
			return false
		}
		j.on, j.did = true, true
		x.is("started")
		fmt.Println(`{"type":"system","subtype":"init","session_id":"talk","capabilities":["interrupt_send_now_v1"]}`)
		hears(j.file, x.text)
		go j.works()
	case m.Type == "control_response" && j.did:
		hears(j.file+".said", m.Response.Response.Behavior)
	case !j.on:
		return false
	case m.Request.Subtype == "cancel_async_message":
		i := slices.IndexFunc(j.waits, func(x sentTo) bool { return x.name == m.Request.About })
		_, err := os.Stat(j.file + ".keeps")
		if i < 0 || err == nil {
			replies(`"cancelled":false`)
			return true
		}
		x := j.waits[i]
		j.waits = slices.Delete(j.waits, i, i+1)
		x.is("cancelled")
		replies(`"cancelled":true`)
	case m.Request.Subtype == "interrupt" && m.Request.Now:
		hears(j.file+".now", m.Request.About)
		replies("")
		j.reads()
	case m.Request.Subtype == "interrupt":
		replies("")
		j.waits = nil
		j.ends()
	default:
		return false
	}
	return true
}

func (j *joiningAgent) reads() {
	for _, x := range j.waits {
		x.is("started")
		hears(j.file, x.text)
	}
	j.waits = nil
}

func (j *joiningAgent) ends() {
	fmt.Println(`{"type":"result"}`)
	j.on = len(j.waits) > 0
	j.reads()
}

func (j *joiningAgent) works() {
	for on := true; on; time.Sleep(5 * time.Millisecond) {
		j.mu.Lock()
		if gone(j.file + ".dies") {
			os.Exit(3)
		}
		if gone(j.file + ".asks") {
			fmt.Println(`{"type":"control_request","request_id":"q","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"t","input":{"command":"make install"}}}`)
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"make install"}}]}}`)
		}
		if gone(j.file + ".helps") {
			fmt.Println(`{"type":"assistant","parent_tool_use_id":null,"message":{"content":[{"type":"tool_use","id":"1","name":"Agent","input":{"description":"do a part","prompt":"do it","run_in_background":true}}]}}`)
			fmt.Println(`{"type":"system","subtype":"task_started","task_id":"h","tool_use_id":"1","description":"do a part","is_backgrounded":true,"task_type":"local_agent"}`)
			fmt.Println(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"h","task_type":"local_agent","description":"do a part"}]}`)
			fmt.Println(`{"type":"user","parent_tool_use_id":null,"message":{"content":[{"type":"tool_result","tool_use_id":"1","content":"It runs."}]}}`)
			fmt.Println(`{"type":"assistant","parent_tool_use_id":"1","message":{"content":[{"type":"tool_use","id":"2","name":"Bash","input":{"command":"make install"}}]}}`)
			fmt.Println(`{"type":"control_request","request_id":"q","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"2","agent_id":"h","input":{"command":"make install"}}}`)
		}
		if j.on && gone(j.file+".reads") {
			j.reads()
		}
		if j.on && gone(j.file+".goes") {
			j.ends()
		}
		on = j.on
		j.mu.Unlock()
	}
}

// ---- A made-up Codex that lets messages join ----

// joiningCodex is that for Codex, with the same files. It only gets a message after a step:
//
//	.steps    a step begins and ends
//	.dropped  a list of what it had and the model did not read, when its turn was broken off
type joiningCodex struct {
	joiningAgent
	turn int
	cut  bool // its turn was broken off, so the next one is as long
}

func (j *joiningCodex) says(method, params string) {
	fmt.Printf(`{"method":%q,"params":{"threadId":"talk",%s}}`+"\n", method, params)
}

// takes takes a request in such a turn, or one that begins one.
func (j *joiningCodex) takes(line []byte) bool {
	var m struct {
		ID     json.RawMessage
		Method string
		Params struct {
			Client string `json:"clientUserMessageId"`
			Input  []struct{ Text string }
		}
	}
	json.Unmarshal(line, &m)
	j.mu.Lock()
	defer j.mu.Unlock()
	replies := func(result string) { fmt.Printf(`{"id":%s,"result":%s}`+"\n", m.ID, result) }
	var got []sentTo
	for _, x := range m.Params.Input {
		got = append(got, sentTo{m.Params.Client, x.Text})
	}
	if m.Method == "turn/start" || m.Method == "turn/steer" && j.on { // else it refuses that, and does not have it
		for _, x := range got {
			hears(j.file+".all", x.text)
		}
	}
	switch {
	case m.Method == "turn/start" && (j.did || strings.HasSuffix(got[0].text, "(joins)")):
		long := j.cut || !j.did
		j.on, j.did, j.cut = true, true, false
		j.turn++
		replies(fmt.Sprintf(`{"turn":{"id":"u%d"}}`, j.turn))
		j.says("turn/started", fmt.Sprintf(`"turn":{"id":"u%d"}`, j.turn))
		j.waits = got
		if j.reads(); long {
			go j.works()
		} else {
			j.ends("completed")
		}
	case !j.on:
		return false
	case m.Method == "turn/steer":
		replies(fmt.Sprintf(`{"turnId":"u%d"}`, j.turn))
		j.waits = append(j.waits, got...)
	case m.Method == "turn/interrupt":
		replies(`{}`)
		for _, x := range j.waits {
			hears(j.file+".dropped", x.text)
		}
		j.waits, j.cut = nil, true
		j.ends("interrupted")
	default:
		return false
	}
	return true
}

func (j *joiningCodex) reads() {
	last := ""
	for _, x := range j.waits {
		if x.name != last { // all that came in one request is one message
			j.says("item/started", fmt.Sprintf(`"item":{"type":"userMessage","id":"m","clientId":%q}`, x.name))
		}
		last = x.name
		hears(j.file, x.text)
	}
	j.waits = nil
}

func (j *joiningCodex) ends(how string) {
	j.reads() // it does not end before that
	j.on = false
	j.says("turn/completed", fmt.Sprintf(`"turn":{"id":"u%d","status":%q}`, j.turn, how))
}

func (j *joiningCodex) works() {
	j.mu.Lock()
	mine := j.turn
	j.mu.Unlock()
	for on := true; on; time.Sleep(5 * time.Millisecond) {
		j.mu.Lock()
		if on = j.on && j.turn == mine; on {
			if gone(j.file + ".dies") {
				os.Exit(3)
			}
			if gone(j.file + ".steps") {
				step := `"item":{"type":"commandExecution","id":"s","command":"make it","aggregatedOutput":"","exitCode":0}`
				j.says("item/started", step)
				j.says("item/completed", step)
			}
			if gone(j.file + ".reads") {
				j.reads()
			}
			if gone(j.file + ".goes") {
				j.ends("completed")
			}
		}
		j.mu.Unlock()
	}
}

// ---- With commands as the server gives them ----

// does leaves a file that tells the agent what to do. Windows refuses that while the agent takes
// the one of before away, so then it waits until that is gone.
func (n *noted) does(what string) {
	n.t.Helper()
	err := os.WriteFile(n.file()+what, nil, 0o600)
	for end := time.Now().Add(inTime); beingTaken(err) && time.Now().Before(end); time.Sleep(time.Millisecond) {
		err = os.WriteFile(n.file()+what, nil, 0o600)
	}
	if err != nil {
		n.t.Fatal(err)
	}
}

// beingTaken reports whether Windows says that somebody else has the file, or that it is being deleted.
func beingTaken(err error) bool {
	const denied, sharing = syscall.Errno(5), syscall.Errno(32)
	return runtime.GOOS == "windows" && (errors.Is(err, denied) || errors.Is(err, sharing))
}

// reads lets the agent read what waits, once it has this message too. That one is given is written
// down before its agent gets it, and an agent that reads just then reads nothing.
func (n *noted) reads(text string) {
	n.t.Helper()
	eventually(n.t, "the agent has "+text, func() bool { return slices.Contains(n.lines(".all"), text) })
	n.does(".reads")
}

// lines gives what the made-up agent wrote in one of its lists.
func (n *noted) lines(what string) (list []string) {
	b, _ := os.ReadFile(n.file() + what)
	for _, l := range strings.Split(string(b), "\n") {
		if s, err := strconv.Unquote(l); err == nil {
			list = append(list, s)
		}
	}
	return list
}

func (n *noted) sends(id, text string) {
	n.t.Helper()
	c := n.command(wire.User, id, text)
	c.Joins = true
	n.a.do(n.t.Context(), c)
}

// steps gives what the server hears of the messages, orders, questions and ends of the session.
func (n *noted) steps() (list []string) {
	n.a.outbox.mu.Lock()
	defer n.a.outbox.mu.Unlock()
	for _, x := range n.a.outbox.queue {
		ev, s := x.Event, ""
		switch ev.Kind {
		case wire.Got, wire.Given, wire.Read, wire.TakeBack, wire.Done, wire.Stopped, wire.Ask, wire.Answer:
			s = strings.TrimSpace(ev.Kind + " " + strings.ReplaceAll(ev.ID, "user:", ""))
		default:
			continue
		}
		if ev.OK {
			s += " ok"
		}
		if ev.Cuts {
			s += " cuts"
		}
		if ev.Why != "" && ev.Kind != wire.Ask {
			s += " " + ev.Why
		}
		if ev.Text != "" && (ev.Kind == wire.Done || ev.Kind == wire.Stopped) {
			s += " wrong"
		}
		if len(ev.Asks) > 0 {
			s += fmt.Sprint(" asks ", ev.Asks)
		}
		list = append(list, s)
	}
	return list
}

func (n *noted) hears(step string) {
	n.t.Helper()
	eventually(n.t, "the server hears "+step, func() bool { return slices.Contains(n.steps(), step) })
}

// are checks all steps about these messages, orders and questions, and the ends.
func (n *noted) are(when string, want ...string) {
	n.t.Helper()
	if got := n.steps(); !slices.Equal(got, want) {
		n.t.Errorf("%s:\n got %q\nwant %q", when, got, want)
	}
}

func (n *noted) orders(kind, id string, only ...string) {
	n.a.do(n.t.Context(), wire.Command{Type: kind, Session: "s", ID: id, Only: only})
}

// joinable gives a session with a turn that messages can join.
func joinable(t *testing.T) *noted {
	n := newNoted(t, wire.Claude)
	n.sends("a", "a (joins)")
	n.hears("got a ok")
	eventually(t, "it is at work", func() bool { return len(n.heard()) == 1 })
	return n
}

var began = []string{"got has:a", "got a ok"}

func TestTwoMessagesJoinATurn(t *testing.T) {
	n := joinable(t)
	n.sends("b", "b (ends)")
	n.sends("c", "c (ends)")
	n.hears("given c ok cuts")
	n.reads("c (ends)")
	n.hears("read c")
	n.does(".goes")
	n.rests()
	n.hears("done")
	got := slices.DeleteFunc(n.steps(), func(s string) bool { return s == "got has:b cuts" || s == "got has:c cuts" })
	if want := append(slices.Clone(began), "got has:b", "given b ok cuts", "got has:c", "given c ok cuts", "read b", "read c", "done"); !sameBut(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if got := n.heard(); !slices.Equal(got, []string{"a (joins)", "b (ends)", "c (ends)"}) {
		t.Errorf("the model read %q", got)
	}
	if len(n.a.held.all)+len(n.a.held.joins)+len(n.a.held.given) > 0 {
		t.Errorf("still held: %+v", &n.a.held)
	}
}

// sameBut compares steps, whatever the order of those that a message in preparation and the one
// before it told at the same time.
func sameBut(got, want []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) && got[len(got)-1] == want[len(want)-1] &&
		slices.Index(got, "given b ok cuts") < slices.Index(got, "read b") && slices.Index(got, "read b") < slices.Index(got, "read c")
}

// That a message is given is on disk before the agent has it. If it cannot be written, the agent
// never gets it.
func TestGivenIsOnDiskFirst(t *testing.T) {
	n := joinable(t)
	n.a.outbox.file.Close()
	if n.a.reaches("s", "user:x", agent.Reach{Given: true}) == nil {
		t.Error("the agent hears that it is written down")
	}
	n.sends("b", "b (ends)")
	eventually(t, "the agent is stopped", func() bool { return noAgents(n.a) })
	if got := n.lines(".has"); len(got) > 0 {
		t.Errorf("it got %q", got)
	}
}

// A message whose folder was closed meanwhile is refused. The turn goes on, and so does the
// question that is open in it.
func TestAMessageForAFolderThatWasClosed(t *testing.T) {
	n := joinable(t)
	n.does(".asks")
	n.hears("ask q")
	late := make(chan struct{})
	n.mu.Lock()
	n.late = late
	n.mu.Unlock()
	n.sends("b", "b (ends)")
	may := n.a.Config().Folders
	time.Sleep(50 * time.Millisecond) // it was looked at when it came, and its notes are on their way
	n.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		c.Folders[0].Who["c"] = wire.Rule{Use: wire.No}
	})
	close(late)
	n.hears("done wrong asks [q]")
	n.are("refused", append(began, "ask q", "got has:b", "got b", "done wrong asks [q]")...)
	if len(n.lines(".has")) > 0 || !n.a.opt.Agent.Working("s") {
		t.Errorf("the agent has %q, and works: %v", n.lines(".has"), n.a.opt.Agent.Working("s"))
	}
	n.a.keep(func(c *Config) { c.Folders = may })
	if !n.a.opt.Agent.Answer("s", "q", true, false) {
		t.Error("the question is not open any more")
	}
	eventually(t, "the agent hears the answer", func() bool { return slices.Equal(n.lines(".said"), []string{"allow"}) })
	n.does(".goes")
	n.rests()
	n.hears("done")
}

// The same just before the agent gets it, which only the rules at that moment show.
func TestTheRulesCountWhenAMessageJoins(t *testing.T) {
	n := joinable(t)
	n.a.held.join("s", "user:b", false)
	n.a.held.may("s", "user:b")
	n.a.held.changes("s", "user:b", func(w *work) {})
	n.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		c.Folders[0].Who["c"] = wire.Rule{Use: wire.No}
	})
	no := agent.Refused{}
	if err, is := n.a.reaches("s", "user:b", agent.Reach{Given: true, Back: true}).(agent.Refused); !is || err.Tell == nil {
		t.Fatalf("not refused: %v", err)
	} else {
		no = err
	}
	if n.a.held.isGiven("s", "user:b") || slices.Contains(n.steps(), "given b ok") {
		t.Error("it is told as given")
	}
	no.Tell()
	n.are("refused", append(began, "got b", "done wrong")...)
}

// An older server sends no Joins, and hears nothing that it does not know: such a message gets
// a turn of its own, as before.
func TestAMessageOfAnOlderServer(t *testing.T) {
	n := joinable(t)
	n.gives(wire.User, "b (ends)")
	n.does(".goes")
	n.hears("got b ok")
	n.rests()
	n.are("with a turn of its own", "got has:a", "got a ok", "got has:b", "done", "got b ok", "done")
	if got := n.lines(".has"); len(got) > 0 {
		t.Errorf("the agent got %q in the turn", got)
	}
}

// ---- Orders ----

func TestAMessageIsTakenBackOnce(t *testing.T) {
	n := joinable(t)
	n.sends("b", "b (ends)")
	n.hears("given b ok cuts")
	n.orders(wire.TakeBack, "one", "user:b")
	n.orders(wire.TakeBack, "one", "user:b") // the link broke, so the server asks again
	n.hears("got back:one ok")
	n.orders(wire.TakeBack, "one", "user:b")
	n.orders(wire.TakeBack, "two", "user:b") // it is not there any more
	n.hears("got back:two")
	n.does(".goes")
	n.rests()
	n.hears("done")
	n.are("taken back", append(began, "got has:b", "given b ok cuts", "got back:one ok", "got back:two", "done")...)
	if got := n.heard(); len(got) != 1 {
		t.Errorf("the model read %q", got)
	}
}

func TestAMessageThatWasReadStays(t *testing.T) {
	n := joinable(t)
	n.sends("b", "b (ends)")
	n.hears("given b ok cuts")
	n.does(".keeps")
	n.orders(wire.TakeBack, "one", "user:b")
	n.hears("got back:one")
	n.reads("b (ends)")
	n.hears("read b")
	n.are("read", append(began, "got has:b", "given b ok cuts", "got back:one", "read b")...)
}

// A message can be taken back while its files or notes are still on their way, and one behind it
// before anything of it began. No model gets it, and nothing is told of an end.
func TestAMessageIsTakenBackInPreparation(t *testing.T) {
	n := joinable(t)
	late := make(chan struct{})
	n.mu.Lock()
	n.late = late
	n.mu.Unlock()
	n.sends("b", "b (ends)")
	n.sends("c", "c (ends)")
	n.sends("d", "d (ends)")
	n.orders(wire.TakeBack, "third", "user:c")
	n.hears("got back:third ok") // the one before it is still busy
	n.orders(wire.TakeBack, "second", "user:b")
	time.Sleep(20 * time.Millisecond)
	close(late)
	n.hears("got back:second ok")
	n.hears("given d ok cuts")
	n.does(".goes")
	n.hears("read d")
	if got := n.heard(); !slices.Equal(got, []string{"a (joins)", "d (ends)"}) {
		t.Errorf("the model read %q", got)
	}
	got := n.steps() // that b is back and that d goes on is told at the same time
	if want := append(slices.Clone(began), "got has:b", "got has:c", "got has:d", "got back:third ok", "got back:second ok", "given d ok cuts", "read d"); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// The server is asked for a message that an agent took along when it went away. An order about it
// waits for that: with a no a person would hear that the model read it.
func TestAnOrderForAMessageThatIsWithTheServer(t *testing.T) {
	n := joinable(t)
	n.links()
	n.goesBack("b")
	n.orders(wire.TakeBack, "one", "user:b")
	n.a.works.pending.Wait()
	n.are("not here", began...)
	n.links()
	n.sends("b", "b (ends)") // it comes again, and the order after it
	n.orders(wire.TakeBack, "one", "user:b")
	n.hears("got back:one ok")
}

// The server keeps a message that a person takes back, also if the session is at work at the next
// link. Then only the order comes, and it has an answer: no agent gets that message any more.
func TestAnOrderForAMessageThatDoesNotComeAgain(t *testing.T) {
	n := joinable(t)
	n.links()
	n.goesBack("b")
	n.orders(wire.TakeBack, "one", "user:b") // on the line that is there still
	n.links()
	n.orders(wire.TakeBack, "one", "user:b")
	n.orders(wire.TakeBack, "one", "user:b")
	n.a.works.pending.Wait()
	n.are("it is back, once", append(slices.Clone(began), "got back:one ok")...)
	n.sends("b", "b (ends)") // too late
	n.a.works.pending.Wait()
	if got := n.lines(".all"); !slices.Equal(got, []string{"a (joins)"}) {
		t.Errorf("the agent got %q", got)
	}
}

// A Stop without names can come again with the same ID. By then the session can do something newer,
// so it only gets its answer once more.
func TestAStopWithoutNamesCountsOnce(t *testing.T) {
	n := joinable(t)
	stop := wire.Command{Type: "stop", Session: "s", ID: "x"}
	n.a.do(t.Context(), stop)
	n.hears("got stop:x")
	n.hears("done")
	n.rests()
	n.sends("b", "b (joins)")
	eventually(t, "it is at work again", func() bool { return len(n.heard()) == 2 })
	n.a.do(t.Context(), stop)
	n.sends("c", "c (ends)")
	n.hears("given c ok cuts") // so the turn of b is not being stopped
	count := 0
	for _, x := range n.steps() {
		if x == "got stop:x" {
			count++
		}
	}
	if count != 2 {
		t.Errorf("the Stop has %d answers", count)
	}
}

func TestSendNowIsAnsweredOnce(t *testing.T) {
	n := joinable(t)
	n.does(".asks")
	n.hears("ask q")
	n.sends("b", "b (ends)")
	n.sends("c", "c (ends)")
	n.orders(wire.SendNow, "one", "user:b", "user:c") // before they are with the agent
	n.orders(wire.SendNow, "one", "user:b", "user:c")
	n.hears("got now:one ok")
	n.hears("read c")
	n.orders(wire.SendNow, "one", "user:b", "user:c")
	n.orders(wire.SendNow, "two", "user:b") // the model read it
	n.hears("got now:two")
	n.a.works.pending.Wait()
	count := func(s string) (c int) {
		for _, x := range n.steps() {
			if x == s {
				c++
			}
		}
		return c
	}
	if count("got now:one ok") != 1 || count("got now:two") != 1 || count("done") != 0 {
		t.Errorf("%q", n.steps())
	}
	if got := n.lines(".now"); len(got) != 1 {
		t.Errorf("the agent let go %d times", len(got))
	}
	if n.a.opt.Agent.Answer("s", "q", true, false) && slices.Contains(n.lines(".said"), "allow") {
		t.Error("a question of the step that was let go of can still be approved")
	}
	if got := n.lines(".said"); slices.Contains(got, "allow") {
		t.Errorf("Send now said %q to a question", got)
	}
}

// A message that is still on its way holds up Send now for what comes behind it, because that keeps
// its place. It does not if the agent has one of the messages already.
func TestSendNowWaitsForItsOwnMessage(t *testing.T) {
	n := joinable(t)
	slow := func() chan struct{} {
		late := make(chan struct{})
		n.mu.Lock()
		defer n.mu.Unlock()
		n.late = late
		return late
	}
	late := slow()
	n.sends("b", "b (ends)")
	n.sends("c", "c (ends)")
	n.orders(wire.SendNow, "one", "user:c")
	time.Sleep(50 * time.Millisecond)
	n.are("c is behind b", append(began, "got has:b", "got has:c")...)
	close(late)
	n.hears("got now:one ok")
	n.hears("read c")

	n.sends("d", "d (ends)")
	n.hears("given d ok cuts")
	late = slow()
	n.sends("e", "e (ends)")
	n.sends("f", "f (ends)")
	n.orders(wire.SendNow, "two", "user:d", "user:f")
	n.hears("got now:two ok")
	n.hears("read d")
	if s := n.steps(); slices.Contains(s, "given e ok cuts") || slices.Contains(s, "given f ok cuts") {
		t.Errorf("e was not on its way, so this proves nothing: %q", s)
	}
	close(late)
	n.hears("given f ok cuts")
	n.reads("f (ends)")
	n.hears("read f")
	n.does(".goes")
	n.rests()
	if got := n.heard(); !slices.Equal(got, []string{"a (joins)", "b (ends)", "c (ends)", "d (ends)", "e (ends)", "f (ends)"}) {
		t.Errorf("the model read %q", got)
	}
}

// ---- Stop ----

// With a Stop the messages that waited are back, without an end of their own. The turn has its one.
func TestAStopWithMessagesThatWait(t *testing.T) {
	n := joinable(t)
	n.sends("b", "b (ends)")
	n.hears("given b ok cuts")
	late := make(chan struct{})
	n.mu.Lock()
	n.late = late
	n.mu.Unlock()
	n.sends("c", "c (ends)") // that is still on its way
	n.a.do(t.Context(), wire.Command{Type: "stop", Session: "s", ID: "x", Only: []string{"user:a", "user:b", "user:c"}})
	close(late)
	n.hears("back c ok")
	n.hears("done")
	n.rests()
	got := slices.DeleteFunc(n.steps(), func(s string) bool { return s == "given b ok" }) // Send now does nothing any more
	if want := append(slices.Clone(began), "got has:b", "given b ok cuts", "got has:c", "got stop:x", "back b ok", "back c ok", "done"); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if got := n.heard(); len(got) != 1 {
		t.Errorf("the model read %q", got)
	}
}

// A Stop without names is only about the turn. What waits for it was not stopped by anybody.
func TestAStopOfTheTurnAlone(t *testing.T) {
	n := joinable(t)
	n.sends("b", "b (ends)")
	n.hears("given b ok cuts")
	n.a.interrupt("s")
	n.hears("got b ok")
	n.rests()
	if got := n.heard(); !slices.Equal(got, []string{"a (joins)", "b (ends)"}) {
		t.Errorf("the model read %q", got)
	}
	if slices.Contains(n.steps(), "back b ok") {
		t.Errorf("%q", n.steps())
	}
}

// A yes for the use of the desktop stays as it was: no message that joins, is taken back or is
// read at once takes it away, or gets one.
func TestAYesForTheDesktopStays(t *testing.T) {
	n := joinable(t)
	d := &n.a.desks
	yes := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.yes["s"]) + d.ended["s"]*10
	}
	does := func(ids ...string) {
		for _, id := range ids {
			n.sends(id, id+" (ends)")
			n.hears("given " + id + " ok cuts")
		}
		n.orders(wire.TakeBack, ids[0], "user:"+ids[0])
		n.hears("got back:" + ids[0] + " ok")
		n.orders(wire.SendNow, ids[1], "user:"+ids[1])
		n.hears("got now:" + ids[1] + " ok")
		n.hears("read " + ids[1])
	}
	was := yes()
	if does("b", "c"); yes() != was {
		t.Error("it got a yes")
	}
	d.mu.Lock()
	d.yes = map[string][]grant{"s": {{}}}
	d.mu.Unlock()
	was = yes()
	if does("d", "e"); yes() != was {
		t.Error("the yes is gone")
	}
}

// ---- What went back to the server ----

// goesBack lets a message go back to the server that came before all that is made ready now, as
// when the one before it is refused.
func (n *noted) goesBack(id string) {
	n.a.held.join("s", "user:"+id, false)
	n.a.mu.Lock()
	n.a.taken["suser:"+id] = true
	n.a.mu.Unlock()
	n.a.dropped("s", []string{"user:" + id})
}

// links is a new line to the server.
func (n *noted) links() {
	n.a.mu.Lock()
	defer n.a.mu.Unlock()
	n.a.line = &downlink{}
}

// An agent can begin a turn by itself while older messages are with the server again. A newer one
// does not join it, and Send now does not let the model read it: it comes after those.
func TestNoMessageJoinsBeforeAnOlderOne(t *testing.T) {
	n := joinable(t)
	n.links()
	first := true
	n.a.opt.Agent.Reach = func(session, id string, r agent.Reach) error {
		if first && id == "user:c" { // just before its agent gets it
			first = false
			n.goesBack("b")
		}
		return n.a.reaches(session, id, r)
	}
	n.sends("c", "c (ends)")
	n.a.works.pending.Wait()
	n.sends("d", "d (ends)") // on the line that is there still
	n.orders(wire.SendNow, "one", "user:c", "user:d")
	n.hears("got now:one")
	if got := n.lines(".all"); !slices.Equal(got, []string{"a (joins)"}) {
		t.Errorf("before the older one the agent got %q", got)
	}

	n.links()
	for _, id := range []string{"b", "c", "d"} {
		n.sends(id, id+" (ends)")
	}
	n.hears("given d ok cuts")
	n.reads("d (ends)")
	n.hears("read d")
	if got := n.heard(); !slices.Equal(got, []string{"a (joins)", "b (ends)", "c (ends)", "d (ends)"}) {
		t.Errorf("the model read %q", got)
	}
}

// Who removes or changes a message that went back to the server has it back once, also if it is
// here twice for a moment: the old one that ends, and the one that came again.
func TestAMessageThatCameAgainIsTakenBack(t *testing.T) {
	n := joinable(t)
	n.links()
	free := make(chan struct{})
	n.a.works.inOrder("s", func() { <-free })
	n.sends("c", "c (ends)")
	n.goesBack("b")
	n.links()
	n.sends("b", "b (ends)")
	n.sends("c", "c (ends)")
	n.orders(wire.TakeBack, "one", "user:c")
	n.hears("got back:one ok")
	close(free)
	n.hears("given b ok cuts")
	n.a.works.pending.Wait()
	n.reads("b (ends)")
	n.hears("read b")
	n.does(".goes")
	n.rests()
	if got := n.lines(".all"); !slices.Equal(got, []string{"a (joins)", "b (ends)"}) {
		t.Errorf("the agent got %q", got)
	}
	if got := n.steps(); slices.ContainsFunc(got, func(s string) bool { return s == "back c ok" || s == "got c" || s == "read c" }) {
		t.Errorf("told of it: %q", got)
	}
}

// A message can go back to the server at the last moment, when its agent already gets it for the
// end of the turn. It does not stay there: it would begin beside the one that comes again.
func TestAMessageThatWentBackDoesNotWait(t *testing.T) {
	n := joinable(t)
	free := make(chan struct{})
	n.a.works.inOrder("s", func() { <-free })
	n.a.do(t.Context(), n.command(wire.User, "c", "c (ends)")) // it may not join
	n.a.works.mu.Lock()
	for _, h := range n.a.works.halts { // sendsBack, but nobody looked after it any more
		h.again = n.a.held.leave("s", h.message)
	}
	n.a.works.mu.Unlock()
	close(free)
	n.a.works.pending.Wait()
	if n.a.opt.Agent.Knows("s", "user:c") {
		t.Error("it waits for the turn")
	}
	n.does(".goes")
	n.rests()
	if got := n.lines(".all"); !slices.Equal(got, []string{"a (joins)"}) {
		t.Errorf("the agent got %q", got)
	}
}
