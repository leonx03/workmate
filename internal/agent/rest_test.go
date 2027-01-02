package agent

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

const (
	serves = `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`
	served = `{"type":"system","subtype":"background_tasks_changed","tasks":[]}`
	turned = `{"type":"result"}`
)

// lost is what the conversation says of work that ended with the agent.
func (x *held) lost() (what, why string) {
	id := ""
	for _, ev := range x.events {
		if ev.Kind == wire.Tool && ev.Tool == wire.Self {
			if id != "" {
				x.t.Errorf("told twice: %+v", x.events)
			}
			id, what = ev.ID, ev.Text+"\n"+ev.Detail
		} else if ev.Kind == wire.Result && ev.ID == id && id != "" {
			why = ev.Text
		}
	}
	return what, why
}

func (x *held) there(what string, want bool) {
	x.t.Helper()
	x.r.mu.Lock()
	defer x.r.mu.Unlock()
	if got := x.r.stdin != nil; got != want {
		x.t.Errorf("%s: the agent is there: %v", what, got)
	}
}

// hasProgram gives the agent a group, so that it can be let go. Nothing runs in it.
func (x *held) hasProgram() {
	c := exec.Command(thisProgram(), "-test.run", "^$")
	x.r.group, x.r.gone = newGroup(c, ""), make(chan struct{})
	if err := c.Start(); err != nil {
		x.t.Fatal(err)
	}
	x.r.group.started()
	x.t.Cleanup(func() { x.r.group.kill(); c.Wait() })
}

func TestTimeDoesNotEndWorkInTheBackground(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(serves, turned)
	for range 3 {
		x.r.rested()
		x.there("while it serves", true)
	}
	x.says(served)
	x.there("it has its time first", true)
	x.r.rested()
	x.there("after that work", false)
	if what, _ := x.lost(); what != "" {
		t.Errorf("nothing ended with it, but it says %s", what)
	}

	x = newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(turned)
	x.r.rested()
	x.there("one that left nothing", false)
}

// more adds agents that rest, each one later than the one before.
func (x *held) more(n int) (out []*held) {
	x.r.began = time.Now().Add(-time.Hour)
	for i := range n {
		y := newHeld(x.t, wire.Claude, wire.Yes)
		y.hasProgram()
		y.r.host, y.r.session = x.h, fmt.Sprint("more", i)
		y.r.turns, y.r.begun, y.r.began = 0, false, x.r.began.Add(time.Duration(i+1)*time.Minute)
		x.h.all[y.r.session] = y.r
		out = append(out, y)
	}
	return out
}

func TestTheLimitDoesNotEndWorkInTheBackground(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(serves)
	x.r.turns, x.r.begun = 0, false // without what comes after a turn
	list := x.more(mostIdle)
	if n := x.h.Trim(mostIdle); n != 0 {
		t.Errorf("%d went, and only four rest without such work", n)
	}
	list = x.more(mostIdle + 1)
	if n := x.h.Trim(mostIdle); n != 1 {
		t.Errorf("%d went", n)
	}
	x.there("the longest idle one, that serves", true)
	list[0].there("the next one", false)
	list[1].there("the one after that", true)
	x.says(served)
	x.h.Trim(mostIdle)
	x.there("once that work ended", false)
	list[1].there("a later one", true)
}

// However many agents have work in the background, one that just finished stays for
// what comes after a turn, such as the summary at the limit that a person set.
func TestWorkInTheBackgroundPushesNobodyOut(t *testing.T) {
	for _, n := range []int{mostIdle, mostIdle + 2} {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.hasProgram()
		for _, y := range x.more(n) {
			y.says(serves)
		}
		x.r.now.room = wire.Room{Limit: 1000}
		x.says(turned)
		x.h.Trim(mostIdle) // the end of the turn does that too, but beside this
		x.there("just after its turn", true)
		x.answered()
		x.says(sized)
		if sent := x.answered(); !strings.Contains(sent, "/compact") || !x.r.now.compact || !x.r.now.own {
			t.Errorf("with %d others no summary began: %s", n, sent)
		}
	}
}

func TestMemoryEndsWorkInTheBackgroundLast(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(serves)
	x.r.turns, x.r.begun = 0, false
	other := x.more(1)[0]
	if n := x.h.Trim(0); n != 1 {
		t.Errorf("%d went", n)
	}
	other.there("the other", false)
	x.there("the one that serves", true)

	// The other is not gone yet, so what it gives back is not known.
	soon, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if !x.h.MakeRoom(soon, true) {
		t.Error("it does not wait for the one that goes")
	}
	x.there("while another goes", true)
	x.h.mu.Lock()
	delete(x.h.all, other.r.session)
	x.h.mu.Unlock()
	close(x.r.gone)
	if x.h.MakeRoom(t.Context(), false) {
		t.Error("only what has work in the background was there")
	}
	x.there("while others only start", true)
	if !x.h.MakeRoom(t.Context(), true) {
		t.Error("nothing made room")
	}
	x.there("without another", false)
	if what, why := x.lost(); !strings.Contains(what, "serve") || !strings.Contains(why, "short of memory") {
		t.Errorf("the conversation says %q, because %q", what, why)
	}
	x.h.all = map[string]*run{}
	if x.h.MakeRoom(t.Context(), true) {
		t.Error("nobody was there")
	}

	// Without such work nobody waits until an agent is gone.
	x = newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(turned)
	if !x.h.MakeRoom(t.Context(), true) || x.h.MakeRoom(t.Context(), true) {
		t.Error("one can go, and then no other")
	}
	x.there("one that left nothing", false)
}

func TestTheConversationSaysWhatEnded(t *testing.T) {
	for name, end := range map[string]func(x *held){
		"short of memory": func(x *held) { x.h.End("s", "It is short of memory.") },
		"folder changed":  func(x *held) { x.h.Renew("s", "The folder changed.") },
		"new agent":       func(x *held) { x.r.rest(startsAnew) },
		"Workmate":        func(x *held) { x.h.Close() },
		"by itself": func(x *held) {
			x.r.feed = &feed{to: x.out}
			x.r.read(strings.NewReader(""))
		},
	} {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.hasProgram()
		x.says(serves, turned)
		end(x)
		x.r.mu.Lock()
		x.r.loses("again")
		x.r.mu.Unlock()
		if what, why := x.lost(); !strings.Contains(what, "in the background: serve") || !strings.Contains(why, name) {
			t.Errorf("%s: it says %q, because %q", name, what, why)
		}
	}
	// After an update the session hears it from the server.
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(serves, turned)
	x.r.pause.parking = true
	x.r.stop(closed)
	if what, _ := x.lost(); what != "" {
		t.Errorf("for an update it says %s", what)
	}
}

// What a stopped turn waited for ended with it, also if nobody says so.
func TestAStoppedTurnLeavesNothingToWaitFor(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(use("1", "Agent", `{"prompt":"look"}`), hooked("1", "Agent", `{"prompt":"look"}`),
		`{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":false}`, turned)
	x.r.rested()
	x.there("Claude Code", false)

	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.hasProgram()
	for _, id := range []string{"1", "2"} {
		x.says(fmt.Sprintf(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":%q,"command":"make it"}}}`, id))
	}
	x.says(`{"method":"turn/completed","params":{"threadId":"t","turn":{"status":"interrupted"}}}`)
	x.want("nobody knows yet", "background 1", "background 2")
	lists := func(data string) {
		t.Helper()
		if !strings.Contains(x.answered(), listCommands) {
			t.Fatal("it does not ask what goes on")
		}
		for id, method := range x.r.p.(*codex).calls {
			if method == listCommands {
				x.says(fmt.Sprintf(`{"id":%s,"result":%s}`, id, data))
			}
		}
	}
	lists(`{"data":[{"itemId":"2","processId":"9"}],"nextCursor":"more"}`)
	x.want("there are more", "background 1", "background 2")
	x.r.rested()
	lists(`{"data":[{"itemId":"2","processId":"9"}],"nextCursor":null}`)
	x.want("one goes on", "background 2")
	x.r.rested()
	x.there("Codex with a command", true)
	lists(`{"data":[]}`)
	x.r.rested()
	x.there("Codex", false)
}

// programs is an agent of which the test says what it runs.
type programs struct {
	process
	mu  sync.Mutex
	now map[int]bool
}

func (p *programs) programs() (map[int]bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.now), p.now != nil
}

func (p *programs) runs(ids ...int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = map[int]bool{}
	for _, id := range ids {
		p.now[id] = true
	}
}

// hides makes that nobody can see what runs.
func (p *programs) hides() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = nil
}

// What a command may have left running is looked at when it has ended, also while the
// agent works on, and it only counts as long as there is something.
func TestWhatACommandLeftIsLookedAtOnceItEnded(t *testing.T) {
	const serve = `{"command":"serve &"}`
	begin := func() (*held, *programs) {
		x, p := newHeld(t, wire.Claude, wire.Yes), &programs{}
		x.h.Looks = -1 // also on a coarse clock
		x.r.group = p
		p.runs(1, 2)
		return x, p
	}
	left := func(x *held) bool { x.r.mu.Lock(); defer x.r.mu.Unlock(); return x.r.pause.left != nil }
	is := func(x *held, what string, want bool) {
		t.Helper()
		for range 200 {
			if left(x) == want {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if left(x) != want {
			t.Errorf("%s: left is %v", what, !want)
		}
	}
	does := func(x *held, id, input string) { x.says(use(id, "Bash", input), hooked(id, "Bash", input)) }

	x, _ := begin()
	does(x, "1", serve)
	x.want("it runs", "step 1")
	x.says(result("1"))
	is(x, "nothing is there any more", false)

	x, p := begin()
	does(x, "1", serve)
	p.runs(1, 2, 3)
	x.says(result("1"))
	does(x, "2", makeIt)
	x.h.Steps()
	is(x, "it still runs", true)
	p.runs(1, 2)
	x.h.Steps() // the next step goes on meanwhile
	is(x, "it is gone during the next step", false)
	x.want("only the step", "step 2")

	// A look before a command began says nothing about what it leaves.
	x, p = begin()
	does(x, "1", serve)
	p.runs(1, 2, 3)
	x.says(result("1"))
	is(x, "the first runs", true)
	does(x, "2", serve)
	p.runs(1, 2)
	x.h.Steps()
	is(x, "the first is gone", false)
	p.runs(1, 2, 4)
	x.says(result("2"))
	is(x, "the second runs", true)

	// Where nobody can look it counts.
	x, p = begin()
	p.hides()
	does(x, "1", serve)
	x.says(result("1"))
	x.h.Steps()
	is(x, "it cannot be seen", true)
}

// Commands can overlap, and end in another order than they began. What one of them
// left counts then, also if it was there already when another one began.
func TestWhatCommandsThatOverlapLeave(t *testing.T) {
	const serve = `{"command":"serve &"}`
	begin := func() (*held, *programs) {
		x, p := newHeld(t, wire.Claude, wire.Yes), &programs{}
		x.h.Looks = -1 // also on a coarse clock
		x.r.group = p
		return x, p
	}
	does := func(x *held, id string) { x.says(use(id, "Bash", serve), hooked(id, "Bash", serve)) }
	is := func(x *held, what string, want bool) {
		t.Helper()
		x.h.Steps() // it looks
		x.r.mu.Lock()
		defer x.r.mu.Unlock()
		if got := x.r.pause.left != nil; got != want {
			t.Errorf("%s: left is %v", what, got)
		}
	}

	// 3 is what the first left, and 4 is of the first too, until that ends.
	x, p := begin()
	p.runs(1)
	does(x, "1")
	p.runs(1, 3)
	does(x, "2")
	p.runs(1, 3, 4)
	x.says(result("2"))
	is(x, "the second ended", true)
	x.says(result("1"))
	p.runs(1, 3)
	is(x, "the second to begin ended first", true)
	p.runs(1)
	is(x, "all is gone", false)

	// Each of three leaves one, and they end in each order.
	for _, order := range []string{"123", "132", "213", "231", "312", "321"} {
		for _, stays := range []int{11, 12, 13} {
			x, p := begin()
			p.runs(1)
			does(x, "1")
			p.runs(1, 11)
			does(x, "2")
			p.runs(1, 11, 12)
			does(x, "3")
			p.runs(1, 11, 12, 13, 14)
			for _, id := range order {
				x.says(result(string(id)))
				x.h.Steps()
			}
			p.runs(1, stays)
			is(x, fmt.Sprintf("ended as %s, %d stays", order, stays), true)
			p.runs(1)
			is(x, "ended as "+order+", all is gone", false)
		}
	}

	// If it is not known what ran before one of them, it is not known of both.
	for _, unknown := range []string{"1", "2"} {
		for _, order := range []string{"12", "21"} {
			x, p := begin()
			for _, id := range []string{"1", "2"} {
				if p.runs(1); id == unknown {
					p.hides()
				}
				does(x, id)
			}
			p.runs(1, 3)
			for _, id := range order {
				x.says(result(string(id)))
				x.h.Steps()
			}
			p.runs(1)
			is(x, "not known of "+unknown+", ended as "+order, true)
		}
	}

	// A turn that ends takes its steps in any order.
	for range 20 {
		x, p := begin()
		p.runs(1)
		does(x, "1")
		p.runs(1, 3)
		does(x, "2")
		x.says(turned)
		is(x, "the turn ended", true)
		p.runs(1)
		is(x, "the turn ended and all is gone", false)
	}
}

// The list names it in one line.
func TestWhatIsLeftIsNamedShort(t *testing.T) {
	for text, want := range map[string]string{
		"serve &":                      "serve &",
		"cat > a <<'E'\nx\nE\nserve &": "cat > a <<'E' …",
		strings.Repeat("é", 101):       strings.Repeat("é", 100) + " …",
	} {
		if got := firstLine(text); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// A command can leave something running without a name. Then it is about the programs.
func TestWhatACommandLeftKeepsItsAgent(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	if os.Getenv("WORKMATE_TEST_SERVES") != "" {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	x.h.Looks = time.Nanosecond
	c := exec.Command(thisProgram(), "-test.run", "^TestWhatACommandLeftKeepsItsAgent$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_SERVES=1")
	in, _ := c.StdinPipe()
	x.r.group = newGroup(c, "")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	x.r.group.started()
	t.Cleanup(func() { in.Close(); x.r.group.kill(); c.Wait() })
	now, ok := x.r.programs()
	x.says(turned)
	x.r.pause.left = &remains{id: "left-1", text: "serve &", since: time.Now(), before: map[int]bool{}}
	x.r.rested()
	x.there("a program is new", true)
	if !ok {
		return // it cannot be seen here, so the agent stays
	}
	for range 100 { // on Windows a program can get another one beside it when it starts
		x.r.pause.left = &remains{id: "left-1", text: "serve &", since: time.Now(), before: now}
		if x.r.rested(); x.r.stdin == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
		now, _ = x.r.programs()
	}
	x.there("no program is new", false)
}

// Work in the background keeps an agent, and its time begins anew each time. Since when it
// rests stays what it was: when memory is short, the one that rested longest goes first.
func TestTheOneThatRestedLongestGoesFirst(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.hasProgram()
	x.says(serves, turned)
	other := x.more(1)[0]
	other.says(serves)
	x.r.rested() // its ten minutes are over once more
	x.r.mu.Lock()
	if x.r.idle == nil || !x.r.idle.Stop() {
		t.Error("nobody looks at it again")
	}
	x.r.mu.Unlock()
	close(x.r.gone)
	close(other.r.gone)
	if !x.h.MakeRoom(t.Context(), true) {
		t.Fatal("nothing made room")
	}
	x.there("the one that rested an hour", false)
	other.there("the one that rested a minute less", true)
}
