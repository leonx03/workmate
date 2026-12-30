package agent

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// busyAgent plays an agent that has much to say after the greeting, and only reads
// on once Workmate took all of that.
func busyAgent() {
	in := bufio.NewReader(os.Stdin)
	if how, file, is := strings.Cut(os.Getenv("CHECK_BUSY_AGENT"), " "); is {
		leavingAgent(in, how, file)
		return
	}
	in.ReadString('\n')
	fmt.Println(`{"type":"control_request","request_id":"1","request":{"subtype":"mcp_message","message":{"id":1,"method":"tools/list"}}}`)
	for range 64 {
		fmt.Printf(`{"type":"nothing","result":%q}`+"\n", strings.Repeat("x", 16<<10))
	}
	for {
		l, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if strings.HasPrefix(l, `{"message"`) {
			fmt.Println(`{"type":"result","subtype":"success"}`)
		}
	}
}

// leavingAgent plays one that ends when a second message comes. It writes the messages
// that it got whole in a file, by their first word. An agent after it stays.
//
//	leaves  it ends a while after that message began to come, and reads nothing of it
//	waits   the same, but it ends once there is a file with .go after the name
//	speaks  as waits, but its last line says that it begins a turn by itself
//	reads   it reads that message, and then ends without a word
//	deaf    it never reads anything
func leavingAgent(in *bufio.Reader, how, file string) {
	if how == "deaf" {
		time.Sleep(time.Minute)
		return
	}
	_, err := os.Stat(file)
	first, n := err != nil, 0
	for {
		if first && n == 1 && how == "leaves" {
			time.Sleep(4 * feedTime)
			return
		}
		if first && n == 1 && (how == "waits" || how == "speaks") {
			for err := error(os.ErrNotExist); err != nil; _, err = os.Stat(file + ".go") {
				time.Sleep(10 * time.Millisecond)
			}
			if how == "speaks" {
				fmt.Println(`{"type":"system","subtype":"init"}`)
			}
			return
		}
		l, err := in.ReadString('\n')
		if err != nil {
			return
		}
		_, text, is := strings.Cut(l, `"content":"`)
		if !is {
			continue
		}
		n++
		word, _, _ := strings.Cut(text, " ")
		f, _ := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, word)
		f.Close()
		if first && n == 2 {
			return
		}
		if how == "speaks" {
			fmt.Println(`{"type":"system","subtype":"init"}`)
		}
		fmt.Println(`{"type":"result","subtype":"success"}`)
	}
}

// ends collects how the turns of a session end.
func ends(t *testing.T, how, file string) (*Host, func() string) {
	t.Helper()
	t.Setenv("CHECK_BUSY_AGENT", how+" "+file)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 20)
	h := &Host{Claude: self, Emit: func(_ string, ev wire.Event) {
		if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
			seen <- strings.TrimSpace(ev.Kind + " " + ev.Cut)
		}
	}}
	t.Cleanup(func() { h.Stop("s") })
	return h, func() string {
		t.Helper()
		select {
		case s := <-seen:
			return s
		case <-time.After(20 * time.Second):
			t.Fatal("the turn does not end")
			return ""
		}
	}
}

// An agent can end while a message to it still waits. If it did not get all of it, it
// did nothing with it, so a new one gets it. What it did get never goes out twice.
func TestAMessageThatAnAgentDidNotGet(t *testing.T) {
	for how, want := range map[string]struct{ end, heard string }{
		"leaves": {wire.Done, "one two three"},
		"reads":  {wire.Stopped + " " + wire.CutOff, "one two three"},
	} {
		t.Run(how, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "heard")
			h, end := ends(t, how, file)
			say := func(text string) {
				t.Helper()
				if err := h.Send(Job{Session: "s", Message: text, Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}, text+strings.Repeat(" long", 200<<10)); err != nil {
					t.Fatal(err)
				}
			}
			for _, x := range []struct{ text, end string }{{"one", wire.Done}, {"two", want.end}, {"three", wire.Done}} {
				say(x.text)
				if got := end(); got != x.end {
					t.Errorf("%s ended with %q, want %q", x.text, got, x.end)
				}
			}
			if b, _ := os.ReadFile(file); strings.Join(strings.Fields(string(b)), " ") != want.heard {
				t.Errorf("the agents got %q", b)
			}
		})
	}
}

// halfway gives a session an agent that got one message and will not get the second. It
// ends when leave is called. More goes to the agents as say does it.
func halfway(t *testing.T) (h *Host, end, heard func() string, say func(string), leave func()) {
	t.Helper()
	h, end, heard, say, leave = afterOne(t, "waits")
	say("two")
	return h, end, heard, say, leave
}

// afterOne is halfway before the second message.
func afterOne(t *testing.T, how string) (h *Host, end, heard func() string, say func(string), leave func()) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "heard")
	h, end = ends(t, how, file)
	say = func(text string) {
		if err := h.Send(Job{Session: "s", Message: text, Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}, text+strings.Repeat(" long", 200<<10)); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	heard = func() string {
		b, _ := os.ReadFile(file)
		return strings.Join(strings.Fields(string(b)), " ")
	}
	say("one")
	if got := end(); got != wire.Done {
		t.Fatalf("the first message ended with %q", got)
	}
	return h, end, heard, say, func() {
		t.Helper()
		if err := os.WriteFile(file+".go", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The job of a message says what the agent may not see. Once that changed, no agent may
// start with it any more: the message is prepared anew.
func TestNoNewAgentWithAnOldJob(t *testing.T) {
	h, end, heard, say, leave := halfway(t)
	h.Renew("s", "")
	leave()
	if got := end(); got != wire.Stopped+" "+wire.CutOff {
		t.Errorf("the turn ended with %q", got)
	}
	say("three")
	if got := end(); got != wire.Done || heard() != "one three" {
		t.Errorf("the next one ended with %q, and the agents got %q", got, heard())
	}
}

// between does something just when an agent ended and its message can go to a new one: that
// waits for the lock of the host here, and what is done stands in line for it already. Who
// waits first gets it first, whatever else runs.
func between(t *testing.T, h *Host, leave, do func()) {
	t.Helper()
	h.mu.Lock()
	waits := func(who, name string) {
		t.Helper()
		all := make([]byte, 4<<20)
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			for _, g := range strings.Split(string(all[:runtime.Stack(all, true)]), "\n\n") {
				// In its first line, because before that it is not in line yet.
				if first, rest, _ := strings.Cut(g, "\n"); strings.Contains(first, "[sync.Mutex.Lock") && strings.Contains(rest, name) {
					return
				}
			}
			if time.Now().After(end) {
				h.mu.Unlock()
				t.Fatal(who + " does not wait")
			}
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	waits("what is done", "agent.between.func")
	leave()
	waits("the end of the agent", "(*run).read(")
	h.mu.Unlock()
	<-done
}

// A stop that comes just when an agent ended is not lost: no new one goes on after it.
func TestAStopJustWhenAnAgentEnded(t *testing.T) {
	cut := wire.Stopped + " " + wire.CutOff
	for name, x := range map[string]struct {
		do   func(h *Host)
		want string
	}{
		"stop":      {func(h *Host) { h.Stop("s") }, cut},
		"end":       {func(h *Host) { h.End("s", "why") }, cut},
		"interrupt": {func(h *Host) { h.Interrupt("s", "two") }, wire.Stopped},
		"renew":     {func(h *Host) { h.Renew("s", "why") }, cut},
		"old job":   {func(h *Host) { h.Renew("s", "") }, cut},
	} {
		t.Run(name, func(t *testing.T) {
			h, end, heard, _, leave := halfway(t)
			r := h.get("s")
			between(t, h, leave, func() { x.do(h) })
			if got := end(); got != x.want {
				t.Errorf("the turn ended with %q, want %q", got, x.want)
			}
			<-r.gone
			if h.get("s") != nil || heard() != "one" {
				t.Errorf("a new agent went on, and the agents got %q", heard())
			}
		})
	}
}

// Who wants an agent gone does not hear that it is, while a new one goes on.
func TestNobodyLeavesWhileAMessageGoesOn(t *testing.T) {
	h, end, _, _, leave := halfway(t)
	between(t, h, leave, func() {
		if h.Leave(t.Context(), "s") {
			t.Error("no agent is left, it says")
		}
	})
	if got := end(); got != wire.Done {
		t.Errorf("the turn ended with %q", got)
	}
}

// A message that comes just when an agent ended waits for the one before it.
func TestANewerMessageWaitsForTheOlder(t *testing.T) {
	h, end, heard, say, leave := halfway(t)
	h.Dropped = func(_ string, ids []string) { // the server sends those again
		for _, id := range ids {
			go say(id) // they come over a line, and Dropped may not call the Host
		}
	}
	three := Job{Session: "s", Message: "three", Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}
	between(t, h, leave, func() { // a short one, or making it takes so long that the older one goes first
		if err := h.Send(three, "three now"); err != nil {
			t.Error(err)
		}
	})
	for range 2 {
		if got := end(); got != wire.Done {
			t.Errorf("a turn ended with %q", got)
		}
	}
	if got := heard(); got != "one two three" {
		t.Errorf("the agents got %q", got)
	}
}

// A new agent gets the message that an agent at rest could not take, because that just
// ended. A last line of the old one, that it began by itself, does not send it again.
func TestAMessageDoesNotGoOutTwice(t *testing.T) {
	h, end, heard, say, leave := afterOne(t, "speaks")
	var before []string // it is asked for again, and then only the last counts
	h.Begin = func(_, id string, _ *string) (string, error) {
		if before = append(before, id); len(before) > 1 {
			return "newer ", nil
		}
		return "news ", nil
	}
	r := h.get("s")
	r.work.Lock() // that line waits here until the new agent has the message
	leave()
	for late := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := r.feed.to.Write([]byte("\n")); err != nil {
			break // it is gone
		}
		if time.Now().After(late) {
			r.work.Unlock()
			t.Fatal("the agent does not end")
		}
	}
	say("two")
	if got := end(); got != wire.Done {
		t.Errorf("the message ended with %q", got)
	}
	r.work.Unlock()
	if got := end(); got != wire.Stopped+" "+wire.CutOff {
		t.Errorf("the turn that began by itself ended with %q", got)
	}
	<-r.gone
	if got := heard(); got != "one newer" {
		t.Errorf("the agents got %q, and what comes before was asked for %q", got, before)
	}
}

// An agent that reads nothing can be stopped, its turn ends, and nothing of the
// writing stays behind.
func TestStoppingAnAgentThatDoesNotRead(t *testing.T) {
	h, end := ends(t, "deaf", filepath.Join(t.TempDir(), "heard"))
	if err := h.Send(Job{Session: "s", Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}, strings.Repeat("long ", 200<<10)); err != nil {
		t.Fatal(err)
	}
	writes := func() bool {
		all := make([]byte, 4<<20)
		return strings.Contains(string(all[:runtime.Stack(all, true)]), "(*feed).write(")
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	until("nothing waits", writes)
	h.Stop("s")
	if got := end(); !strings.HasPrefix(got, wire.Stopped) {
		t.Errorf("it ended with %q", got)
	}
	until("it still writes", func() bool { return !writes() })
}

// A new agent does not read yet, and all sessions wait while Workmate writes to it.
func TestNobodyWaitsForANewAgent(t *testing.T) {
	h, _ := ends(t, "deaf", filepath.Join(t.TempDir(), "heard"))
	if err := h.Send(Job{Session: "s", Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}, "hello"); err != nil {
		t.Fatal(err)
	}
	f := h.get("s").stdin.(*feed)
	began := time.Now()
	f.Write(make([]byte, 1<<20))
	if took := time.Since(began); took >= feedTime {
		t.Errorf("a write to it waited %v", took)
	}
}

// Workmate writes to an agent while that writes to Workmate. If both wait until the
// other reads, neither goes on, and with the lock of the host no other session does.
func TestALongMessageToAnAgentThatTalks(t *testing.T) {
	t.Setenv("CHECK_BUSY_AGENT", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 2)
	h := &Host{Claude: self, Emit: func(session string, ev wire.Event) {
		if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
			done <- session + " " + ev.Kind
		}
	}}
	t.Cleanup(func() {
		if !h.mu.TryLock() {
			return // it hangs, and that was told
		}
		all := slices.Collect(maps.Values(h.all))
		h.mu.Unlock()
		for _, r := range all {
			r.group.kill()
			<-r.gone
		}
	})
	for _, session := range []string{"a", "b"} {
		go h.Send(Job{Session: session, Message: session, Folder: os.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}}, strings.Repeat("long ", 200<<10))
	}
	got := map[string]bool{}
	for range 2 {
		select {
		case s := <-done:
			got[s] = true
		case <-time.After(20 * time.Second):
			t.Fatalf("the agent and Workmate wait for each other; ended: %v", got)
		}
	}
	if !got["a "+wire.Done] || !got["b "+wire.Done] {
		t.Errorf("ended: %v", got)
	}
}

type slowPipe struct {
	*io.PipeWriter
	closed chan struct{}
}

func (p slowPipe) Close() error { close(p.closed); return p.PipeWriter.Close() }

// What waits comes in order and whole, and the end comes after it.
func TestWhatWaitsForAnAgentComesInOrder(t *testing.T) {
	out, in := io.Pipe()
	p := slowPipe{in, make(chan struct{})}
	f := &feed{to: p}
	began := time.Now()
	for _, s := range []string{"one ", "two ", "three"} {
		if _, err := f.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	if took := time.Since(began); took > 10*feedTime {
		t.Errorf("writing waited %v for an agent that does not read", took)
	}
	select {
	case <-p.closed:
		t.Error("closed before the agent had all of it")
	default:
	}
	if b, err := io.ReadAll(out); string(b) != "one two three" || err != nil {
		t.Errorf("the agent got %q, %v", b, err)
	}
	if _, err := f.Write([]byte("late")); !errors.Is(err, errStopped) {
		t.Errorf("a write after the end: %v", err)
	}
}

// What has to happen first holds up what is written after it, and not who writes. If it
// fails, nothing of that goes out.
func TestWhatComesBeforeAWrite(t *testing.T) {
	for _, bad := range []error{nil, errors.New("no")} {
		out, in := io.Pipe()
		f, goes := &feed{to: in}, make(chan struct{})
		f.first(func() error { <-goes; return bad })
		began := time.Now()
		if _, err := f.Write([]byte("hello")); err != nil || time.Since(began) > feedTime {
			t.Errorf("the write waited %v: %v", time.Since(began), err)
		}
		f.Close()
		got := make(chan string)
		go func() { b, _ := io.ReadAll(out); got <- string(b) }()
		select {
		case s := <-got:
			t.Errorf("%q came before it", s)
		case <-time.After(50 * time.Millisecond):
		}
		close(goes)
		if s := <-got; (s == "hello") != (bad == nil) || f.lacks(5) != (bad != nil) {
			t.Errorf("after %v the agent got %q", bad, s)
		}
	}
}

// A message to an agent that is gone has to go to a new one, so the write says it.
func TestAWriteToAnAgentThatIsGone(t *testing.T) {
	out, in := io.Pipe()
	out.Close()
	f := &feed{to: in}
	for range 2 {
		if _, err := f.Write([]byte("hello")); err == nil {
			t.Error("a write to an agent that is gone went well")
		}
	}
}

// When an agent ends by itself, what waited for it goes back to the app. A newer message can
// stand in line just then, and may not begin before the app knows that.
func TestNothingBeginsBeforeWhatWaitedIsBack(t *testing.T) {
	h, end, _, say, leave := halfway(t)
	var mu sync.Mutex
	var steps []string
	step := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, s)
	}
	h.Begin = func(_, id string, _ *string) (string, error) { step("begins " + id); return "", nil }
	h.Dropped = func(_ string, ids []string) {
		go say("four")
		time.Sleep(200 * time.Millisecond)
		step("back " + strings.Join(ids, " "))
	}
	say("three")
	h.Renew("s", "") // so that the message of this turn goes to no new agent
	leave()
	for _, want := range []string{wire.Stopped + " " + wire.CutOff, wire.Done} {
		if got := end(); got != want {
			t.Errorf("a turn ended with %q, want %q", got, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"back three", "begins four"}; !slices.Equal(steps, want) {
		t.Errorf("in this order: %q, want %q", steps, want)
	}
}
