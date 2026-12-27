package agent

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// busyAgent plays an agent that has much to say after the greeting, and only reads
// on once Workmate took all of that.
func busyAgent() {
	in := bufio.NewReader(os.Stdin)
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
