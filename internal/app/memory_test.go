package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/filetest"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// With this set, the test program is an agent: it answers each message, but
// at "hog" it takes a lot of memory and says nothing more. If it names a file,
// that gets what the agent hears. Under the name docker or wsl it is that one.
const actsAsAgent = "WORKMATE_TEST_AGENT"

func TestMain(m *testing.M) {
	// No test reaches another computer, whatever name it asks for: the name that an app
	// begins with can be that of a real server.
	http.DefaultTransport.(*http.Transport).DialContext = func(ctx context.Context, network, at string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(at); err != nil || host != "localhost" && !net.ParseIP(host).IsLoopback() {
			return nil, errors.New("a test asks for " + at)
		}
		c, err := (&net.Dialer{}).DialContext(ctx, network, at)
		if errors.Is(err, noPorts) {
			log.Print("no port is free: ", whoHasPorts())
		}
		return c, err
	}
	// And none looks for the sign-in of this computer: that can take 15 seconds.
	signIn = func(context.Context) (string, error) { return "", github.ErrNoSignIn }
	// Nor does the clock decide what asks: on a busy computer git can need more than the 5
	// seconds of a look. The tests about that limit set it themselves.
	longSeen = time.Hour
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name == "docker" || name == "wsl" {
		os.Exit(actsAsDocker(name, filepath.Dir(os.Args[0]), os.Args[1:]))
	}
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name == "workmate-update" {
		os.Exit(actsAsUpdate(os.Args[1:]))
	}
	if name := filepath.Base(os.Args[0]); strings.HasPrefix(name, keeperName) {
		os.Exit(actsAsVaultKeeper())
	}
	if len(os.Args) == 3 && os.Args[1] == "look" {
		os.Exit(looksAtItself(os.Args[2]))
	}
	if port := os.Getenv("WORKMATE_TEST_SERVER"); port != "" {
		modelServer(port)
		return
	}
	if dir := os.Getenv(worksAsAgent); dir != "" {
		workingAgent(dir)
		return
	}
	if dir := os.Getenv(worksAlone); dir != "" {
		os.Unsetenv(worksAlone)
		appAlone(dir)
		return
	}
	if os.Getenv(actsAsAgent) == "" {
		// An app updates its agents when it starts, and lets that go on after its own end. In
		// the empty home folder of a test that is a whole new Claude Code.
		os.Setenv("DISABLE_UPDATES", "1")
		os.Exit(filetest.Own(func() int {
			defer noDocker()()
			return m.Run()
		}))
	}
	if slices.Contains(os.Args, "app-server") {
		answersAsCodex(os.Getenv(actsAsAgent))
		return
	}
	answersAsAgent()
}

func answersAsAgent() {
	filetest.NoGC()
	var hog []byte
	model := "its usual one"
	for _, x := range os.Args {
		if name, ok := strings.CutPrefix(x, "--model="); ok {
			model = name
		}
	}
	packed := false // it made a summary, and Workmate did not hear the new size yet
	gives := false  // Workmate wants to be asked after a summary, and the test too
	joins := &joiningAgent{file: os.Getenv(actsAsAgent)}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var m struct {
			Type    string
			ID      string `json:"request_id"`
			Message struct{ Content string }
			Request struct {
				Brief string `json:"appendSystemPrompt"`
				Model string
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			continue
		}
		model = cmp.Or(m.Request.Model, model)
		if joins.takes(in.Bytes()) {
			continue
		}
		if bytes.Contains(in.Bytes(), []byte(`"SessionStart"`)) {
			_, err := os.Stat(os.Getenv(actsAsAgent) + ".asks")
			gives = err == nil
		}
		if packed && strings.HasPrefix(m.ID, "get_context_usage") {
			packed = false
			fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":2000,"rawMaxTokens":200000}}}`+"\n", m.ID)
		}
		file := os.Getenv(actsAsAgent)
		if m.Request.Brief != "" && file != "1" {
			hears(file+".brief", m.Request.Brief)
		}
		if m.Type != "user" {
			continue
		}
		text := m.Message.Content
		if _, err := os.Stat(file + ".unnamed"); err == nil {
			os.Exit(3)
		}
		if file != "1" {
			fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", cmp.Or(os.Getenv(actsAsAgent+"_TALK"), "talk"))
			hears(file, text)
			if _, err := os.Stat(file + ".hangs"); err == nil {
				go func() { // until a test lets it end its turn
					for !gone(file + ".turn") {
						time.Sleep(10 * time.Millisecond)
					}
					fmt.Println(`{"type":"result"}`)
				}()
				continue
			}
		}
		packs := func() {
			fmt.Println(`{"type":"system","subtype":"status","status":"compacting"}`)
			if gone(file + ".ends") { // the summary is made, and it did not say so
				os.Exit(3)
			}
			if gone(file + ".fails") {
				fmt.Println(`{"type":"system","subtype":"status","compact_result":"failed","compact_error":"too long"}`)
				return
			}
			packed = true
			if gives { // as Claude Code does: before it says that there is a summary
				fmt.Println(`{"type":"control_request","request_id":"after","request":{"subtype":"hook_callback","callback_id":"after a summary","input":{"hook_event_name":"SessionStart","source":"compact"}}}`)
				for in.Scan() {
					var m struct {
						Response struct {
							ID       string `json:"request_id"`
							Response struct {
								Out struct {
									Text string `json:"additionalContext"`
								} `json:"hookSpecificOutput"`
							}
						}
					}
					if json.Unmarshal(in.Bytes(), &m) == nil && m.Response.ID == "after" {
						hears(file+".given", m.Response.Response.Out.Text)
						break
					}
				}
			}
			fmt.Println(`{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":9000}}`)
			fmt.Println(`{"type":"user","isSynthetic":true,"message":{"role":"user","content":"This session is being continued from a previous conversation.\n\nSummary:\nA file."}}`)
		}
		if _, names, is := strings.Cut(text, "calls: "); is { // tools of Workmate, whether it has them or not
			callsTools(in, file, names)
			fmt.Println(`{"type":"result"}`)
			continue
		}
		switch {
		case strings.HasPrefix(text, "/compact"):
			packs()
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(packs)"): // in the middle of its turn
			packs()
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(packs twice)"):
			packs()
			for packed && in.Scan() { // it says how full it is
				var m struct {
					ID string `json:"request_id"`
				}
				if json.Unmarshal(in.Bytes(), &m); strings.HasPrefix(m.ID, "get_context_usage") {
					packed = false
					fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":2000,"rawMaxTokens":200000}}}`+"\n", m.ID)
				}
			}
			packs()
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(fills)"): // says that the conversation is long
			packed = true
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(ends)"), strings.Contains(text, "(ends)\n\n---\n\nThe user added these files"): // the ID in a path can have a word of below
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(waits)"):
			waitsFor(file + ".goes")
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(works)"):
			fmt.Println(saysAtWork)
			waitsFor(file + ".goes")
			fmt.Println(`{"type":"result"}`)
		case strings.HasSuffix(text, "(works later)"): // what it left running ends, and it begins by itself
			fmt.Println(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`)
			fmt.Println(`{"type":"result"}`)
			go func() {
				waitsFor(file + ".wakes")
				fmt.Println(`{"type":"system","subtype":"init","session_id":"` + madeUpTalk + `"}` + "\n" + saysAtWork)
				waitsFor(file + ".goes")
				fmt.Println(`{"type":"result"}`)
			}()
		case strings.HasSuffix(text, "(breaks)"):
			fmt.Println(`{"type":"result","is_error":true,"result":"it broke"}`)
		case strings.HasSuffix(text, "(dies)"):
			os.Exit(3)
		case strings.Contains(text, cutText):
			fmt.Println(`{"type":"result"}`)
		case strings.Contains(text, "hog"):
			hog = make([]byte, blame+blame/4)
			for i := 0; i < len(hog); i += 4096 {
				hog[i] = 1
			}
		case strings.Contains(text, "half"):
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"The first part."}]}}`)
		case strings.Contains(text, "command"):
			fmt.Println(`{"type":"control_request","request_id":"q","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"t","input":{"command":"make install"}}}`)
			fmt.Println(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"make install"}}]}}`)
		case strings.Contains(text, "serve"): // it goes on after the turn
			fmt.Println(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`)
			fmt.Println(`{"type":"result"}`)
			go func() { // a turn that it begins by itself
				for _, x := range []string{`.wakes {"type":"system","subtype":"init","session_id":"talk"}`, `.rests {"type":"result"}`} {
					name, line, _ := strings.Cut(x, " ")
					for !gone(file + name) {
						time.Sleep(10 * time.Millisecond)
					}
					fmt.Println(line)
				}
			}()
		case strings.Contains(text, "which model"):
			fmt.Printf(`{"type":"assistant","message":{"content":[{"type":"text","text":"runs %s"}]}}`+"\n", model)
			fmt.Println(`{"type":"result"}`)
		case strings.Contains(text, "which helpers"):
			fmt.Printf(`{"type":"assistant","message":{"content":[{"type":"text","text":"helpers run %s"}]}}`+"\n", os.Getenv("CLAUDE_CODE_SUBAGENT_MODEL"))
			fmt.Println(`{"type":"result"}`)
		case strings.Contains(text, "think"):
		case strings.Contains(text, "slow"): // to end, also when it is asked to stop
			fmt.Println(`{"type":"control_request","request_id":"old","request":{"subtype":"can_use_tool","tool_name":"Odd","input":{}}}`)
			time.Sleep(500 * time.Millisecond)
			fmt.Println(`{"type":"result"}`)
		default:
			fmt.Println(`{"type":"result"}`)
		}
	}
	runtime.KeepAlive(hog)
}

const saysAtWork = `{"type":"assistant","message":{"content":[{"type":"text","text":"at work"}]}}`

// gone takes a file away, and reports whether it was there.
func gone(file string) bool { return os.Remove(file) == nil }

func waitsFor(file string) {
	for late := time.Now().Add(time.Minute); !gone(file) && time.Now().Before(late); {
		time.Sleep(10 * time.Millisecond)
	}
}

// answersAsCodex is answersAsAgent for the other kind of agent, as far as the tests of
// notes need it.
func answersAsCodex(file string) {
	filetest.NoGC()
	joins := &joiningCodex{joiningAgent: joiningAgent{file: file}}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var m struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Input []struct{ Text string }
				Items []struct{ Content []struct{ Text string } } // of thread/inject_items
				Brief string                                      `json:"developerInstructions"`
				Tools []struct{ Name string }                     `json:"dynamicTools"`
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue
		}
		if joins.takes(in.Bytes()) {
			continue
		}
		ends := func(more string) {
			fmt.Println(`{"method":"turn/completed","params":{"threadId":"talk","turn":{"id":"u","status":"completed"` + more + `}}}`)
		}
		packs := func() {
			fmt.Println(`{"method":"item/started","params":{"threadId":"talk","item":{"type":"contextCompaction","id":"p"}}}`)
			if gone(file + ".ends") {
				os.Exit(3)
			}
			if !gone(file + ".fails") {
				fmt.Println(`{"method":"item/completed","params":{"threadId":"talk","item":{"type":"contextCompaction","id":"p"}}}`)
				ends("")
				return
			}
			ends(`,"error":{"message":"too long"}`)
		}
		if _, err := os.Stat(file + ".unnamed"); err == nil && m.Method == "thread/start" {
			fmt.Printf(`{"id":%s,"error":{"message":"not now"}}`+"\n", m.ID)
			continue
		}
		if m.Params.Brief != "" {
			hears(file+".brief", m.Params.Brief)
		}
		if m.Method == "thread/start" {
			names := []string{}
			for _, t := range m.Params.Tools {
				names = append(names, t.Name)
			}
			hears(file+".tools", strings.Join(names, " "))
		}
		result := `{}`
		if strings.HasPrefix(m.Method, "thread/") {
			result = `{"thread":{"id":"talk"}}`
		}
		fmt.Printf(`{"id":%s,"result":%s}`+"\n", m.ID, result)
		switch m.Method {
		case "thread/inject_items":
			hears(file+".given", m.Params.Items[0].Content[0].Text)
		case "thread/compact/start":
			hears(file, "/compact")
			packs()
		case "turn/start":
			text := m.Params.Input[0].Text
			hears(file, text)
			switch {
			case strings.HasSuffix(text, "(packs)"):
				packs()
			case strings.HasSuffix(text, "(fills)"):
				fmt.Println(`{"method":"thread/tokenUsage/updated","params":{"threadId":"talk","tokenUsage":{"last":{"totalTokens":2000},"modelContextWindow":200000}}}`)
				ends("")
			case strings.HasSuffix(text, "(waits)"):
				waitsFor(file + ".goes")
				ends("")
			case strings.HasSuffix(text, "(breaks)"):
				ends(`,"error":{"message":"it broke"}`)
			case strings.HasSuffix(text, "(dies)"):
				os.Exit(3)
			default:
				ends("")
			}
		}
	}
}

// hears keeps a message to the agent of the tests, as a line of its own.
func hears(file, text string) {

	if f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%q\n", text)
		f.Close()
	}
}

type memoryTest struct {
	*App
	t    *testing.T
	free atomic.Uint64
}

func newMemoryTest(t *testing.T, free uint64) *memoryTest {
	server := httptest.NewServer(http.NotFoundHandler()) // one without notes
	t.Cleanup(server.Close)
	return memoryTestAt(t, free, server.Client(), strings.TrimPrefix(server.URL, "http://"))
}

// memoryTestAt is one with another server, or a stand-in for it.
func memoryTestAt(t *testing.T, free uint64, client *http.Client, server string) *memoryTest {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &memoryTest{t: t}
	m.free.Store(free)
	host := &agent.Host{Claude: self, Env: []string{actsAsAgent + "=1"}}
	m.App, err = Open(Options{Dir: t.TempDir(), Client: client, Agent: host, Memory: func() (memory.Room, error) {
		return memory.Room{Free: m.free.Load(), Total: 16 << 30}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Server = server
	opened(m.App)
	folder, err := filepath.EvalSymlinks(t.TempDir()) // on GitHub it has a short name
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Folders = []wire.Folder{{Path: folder, Direct: true, Who: map[string]wire.Rule{"default": {}}}}
	t.Cleanup(func() {
		m.works.pending.Wait()
		host.Close()
		m.until("all agents are gone", func() bool { return host.Busy()+host.Idle() == 0 && len(host.Memory()) == 0 })
		m.outbox.file.Close()
	})
	return m
}

func (m *memoryTest) say(ctx context.Context, session, text string) {
	folder := m.cfg.Folders[0].Path
	m.prepare(ctx, wire.Command{Session: session, Folder: folder, Account: "default", Place: wire.Direct, Text: text},
		agent.Job{Session: session, Folder: folder, Account: m.cfg.Accounts[0]})
}

func (m *memoryTest) events(session string) (all []wire.Event) {
	m.outbox.mu.Lock()
	defer m.outbox.mu.Unlock()
	for _, p := range m.outbox.queue {
		if p.Session == session {
			all = append(all, p.Event)
		}
	}
	return all
}

func (m *memoryTest) has(session, kind string) bool {
	return slices.ContainsFunc(m.events(session), func(ev wire.Event) bool { return ev.Kind == kind })
}

func (m *memoryTest) until(what string, ok func() bool) {
	m.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	m.t.Errorf("waited in vain: %s", what)
}

// Twenty sessions at once on a computer with room for three.
func TestManySessionsWaitForMemory(t *testing.T) {
	m := newMemoryTest(t, spare(16<<30)+3*agentNeeds)
	names := []string{}
	for i := range 20 {
		names = append(names, fmt.Sprintf("session%03d", i))
		m.say(t.Context(), names[i], "think")
	}
	host := m.opt.Agent
	m.until("three agents run", func() bool { return host.Busy() == 3 })
	time.Sleep(1500 * time.Millisecond)
	if n := host.Busy(); n != 3 {
		t.Fatalf("%d agents run", n)
	}
	waits := func() (list []string) {
		for _, s := range names {
			if m.has(s, wire.Tool) && !m.has(s, wire.Result) {
				list = append(list, s)
			}
		}
		return list
	}
	m.until("the others say that they wait", func() bool { return len(waits()) == 17 })

	// Taking a message back works while it waits.
	gone := waits()[5]
	m.do(t.Context(), wire.Command{Type: "stop", Session: gone})
	m.until("a waiting session stops", func() bool { return m.has(gone, wire.Done) })

	// With more room, the next ones go on by themselves.
	m.free.Add(2 * agentNeeds)
	m.until("two more run", func() bool { return host.Busy() == 5 })
	m.memory.mu.Lock()
	line := slices.Clone(m.memory.line)
	m.memory.mu.Unlock()
	for _, s := range line {
		m.do(t.Context(), wire.Command{Type: "stop", Session: s})
	}
}

// Stop always gives an end, or the server would show the session at work for ever.
func TestStopAlwaysEnds(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	stop := func(session string) { m.do(t.Context(), wire.Command{Type: "stop", Session: session}) }
	ends := func(session string) (n int) {
		for _, ev := range m.events(session) {
			if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
				n++
			}
		}
		return n
	}

	stop("nothing0") // nothing here knows of it
	m.until("a session without an agent ends", func() bool { return ends("nothing0") == 1 })

	m.say(t.Context(), "resting0", "hello")
	m.until("it answers", func() bool { return ends("resting0") == 1 && m.opt.Agent.Busy() == 0 })
	m.works.pending.Wait()
	stop("resting0")
	m.until("a session with an agent at rest ends", func() bool { return ends("resting0") == 2 })

	free := make(chan struct{}) // the message waits for something before it
	m.works.inOrder("waiting0", func() { <-free })
	m.say(t.Context(), "waiting0", "think")
	stop("waiting0")
	close(free)
	m.until("a message on its way is taken back", func() bool { return ends("waiting0") == 1 })
	if n := m.opt.Agent.Busy(); n != 0 {
		t.Errorf("%d agents at work", n)
	}

	m.say(t.Context(), "hanging0", "think") // this agent does not listen either
	m.until("it is at work", func() bool { return m.opt.Agent.Busy() == 1 })
	m.works.pending.Wait()
	stop("hanging0")
	m.until("an agent that does not listen is ended", func() bool { return ends("hanging0") == 1 && m.opt.Agent.Busy() == 0 })
}

func TestIdleAgentsMakeRoom(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	host := m.opt.Agent
	for i := range 7 {
		m.say(t.Context(), fmt.Sprintf("session%03d", i), "hello")
	}
	m.until("all seven answered", func() bool {
		for i := range 7 {
			if !m.has(fmt.Sprintf("session%03d", i), wire.Done) {
				return false
			}
		}
		return true
	})
	m.until("at most four stay", func() bool { return host.Idle() == 4 })

	// The computer is full: the first agent can still work, once the idle ones are gone.
	m.free.Store(spare(16<<30) + agentNeeds/2)
	m.memory.mu.Lock()
	clear(m.memory.fresh)
	m.memory.mu.Unlock()
	m.say(t.Context(), "newcomer01", "think")
	m.until("the new one works", func() bool { return host.Busy() == 1 })
	if n := host.Idle(); n != 0 {
		t.Errorf("%d idle agents kept their memory", n)
	}
}

// What still runs in the background ends only if nothing else makes room.
func TestWorkInTheBackgroundMakesRoomLast(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	host := m.opt.Agent
	ends := func(session string) bool {
		return slices.ContainsFunc(m.events(session), func(ev wire.Event) bool {
			return ev.Tool == wire.Self && strings.Contains(ev.Text, "in the background: serve")
		})
	}
	for _, id := range []string{"serving001", "serving002"} { // the longest idle ones
		m.say(t.Context(), id, "serve")
		m.until(id+" rests", func() bool { return m.has(id, wire.Done) })
	}
	for i := range 5 {
		m.say(t.Context(), fmt.Sprintf("session%03d", i), "hello")
	}
	// Six are also there while the last one still has to start, and that one would pass for the newcomer.
	m.until("all five answered", func() bool {
		for i := range 5 {
			if !m.has(fmt.Sprintf("session%03d", i), wire.Done) {
				return false
			}
		}
		return true
	})
	m.until("at most four stay beside those", func() bool { return host.Busy() == 0 && len(host.Memory()) == 6 })
	if ends("serving001") || ends("serving002") {
		t.Fatal("the limit ended what ran in the background")
	}
	m.free.Store(spare(16<<30) + agentNeeds/2)
	m.memory.mu.Lock()
	clear(m.memory.fresh)
	m.memory.mu.Unlock()
	go func() { // there is room once the first of the two is gone
		for !ends("serving001") && t.Context().Err() == nil {
			time.Sleep(time.Millisecond)
		}
		m.free.Store(15 << 30)
	}()
	m.say(t.Context(), "newcomer01", "think")
	m.until("the new one works", func() bool { return host.Busy() == 1 })
	if !ends("serving001") || ends("serving002") || host.Idle() != 1 {
		t.Errorf("ended: %v and %v; %d idle", ends("serving001"), ends("serving002"), host.Idle())
	}
}

// Agents that just started get their part kept free, but work in the background does not
// end for that: soon they count for what they use, and there can be room as it is.
func TestWorkInTheBackgroundStaysWhileOthersStart(t *testing.T) {
	m := memoryTestAt(t, 15<<30, &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: http.NoBody}, nil // one without notes
	})}, "server.invalid")
	host := m.opt.Agent
	until := func(what string, ok func() bool) { // each next step needs the one before
		t.Helper()
		if m.until(what, ok); t.Failed() {
			t.FailNow()
		}
	}
	ends := func() bool {
		return slices.ContainsFunc(m.events("serving001"), func(ev wire.Event) bool {
			return ev.Tool == wire.Self && strings.Contains(ev.Text, "in the background: serve")
		})
	}
	started := func(ago time.Duration) {
		m.memory.mu.Lock()
		defer m.memory.mu.Unlock()
		clear(m.memory.fresh)
		for i := range 3 {
			m.memory.fresh[fmt.Sprintf("other%04d", i)] = time.Now().Add(-ago)
		}
	}
	m.say(t.Context(), "serving001", "serve")
	until("it rests", func() bool { return m.has("serving001", wire.Done) && host.Idle() == 1 })
	m.say(t.Context(), "resting001", "hello")
	until("the other rests too", func() bool { return m.has("resting001", wire.Done) && host.Idle() == 2 })

	// Enough for one more, but not for the three that just started as well.
	started(0)
	m.free.Store(spare(16<<30) + 2*agentNeeds)
	m.say(t.Context(), "newcomer01", "think")
	until("the new one waits", func() bool { return m.has("newcomer01", wire.Tool) })
	time.Sleep(1500 * time.Millisecond) // so that it looks once more
	if ends() || host.Busy() != 0 {
		t.Fatalf("work in the background ended: %v; %d at work", ends(), host.Busy())
	}
	if n := host.Idle(); n != 1 {
		t.Errorf("%d idle agents, and only the one that serves had to stay", n)
	}
	started(settles + time.Second)
	until("the new one works", func() bool { return host.Busy() == 1 })
	if ends() {
		t.Error("work in the background ended, although there was room")
	}

	// Not even enough for one: then it goes, whoever just started.
	started(0)
	m.free.Store(spare(16<<30) + agentNeeds/2)
	m.say(t.Context(), "newcomer02", "think")
	until("work in the background makes room", ends)
	m.free.Store(15 << 30)
	until("the second one works", func() bool { return host.Busy() == 2 })
}

func TestTheLargestStopsWhenMemoryRunsOut(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip()
	}
	m := newMemoryTest(t, 15<<30)
	host := m.opt.Agent
	m.say(t.Context(), "small00001", "think")
	m.say(t.Context(), "large00001", "hog")
	// Either of them can be the first to start.
	m.until("one uses much and one a little", func() bool { use := host.Memory(); return use["large00001"] > blame && use["small00001"] > 0 })
	if n := host.Memory()["small00001"]; n > 200<<20 {
		t.Errorf("the small one uses %d MB", n>>20)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { m.watchMemory(ctx); close(done) }()
	time.Sleep(500 * time.Millisecond)
	if host.Busy() != 2 {
		t.Fatal("something stopped while there was memory")
	}
	m.free.Store(spare(16<<30)/2 - 1)
	m.until("the large one stops", func() bool { return m.has("large00001", wire.Stopped) })
	if m.has("small00001", wire.Stopped) {
		t.Error("the small one stopped too")
	}
	for _, ev := range m.events("large00001") {
		if ev.Kind == wire.Stopped && !strings.Contains(ev.Text, "out of memory") {
			t.Errorf("it does not say why: %s", ev.Text)
		}
	}
	b, _ := json.Marshal(m.Memory())
	if !strings.Contains(string(b), "large00001") {
		t.Errorf("the server does not hear what it uses: %s", b)
	}
	cancel()
	<-done
}

// An agent that only has to be there, to be asked something for an update, is not worth
// waiting for memory. Its session shows nothing of it.
func TestWakingWaitsForNobody(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	m.memory.mu.Lock()
	m.memory.line = append(m.memory.line, "session000")
	m.memory.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := m.wake(ctx, wire.Command{Session: "boss0000", Folder: m.cfg.Folders[0].Path, Account: "default"})
	if err == nil || !strings.Contains(err.Error(), "were first") {
		t.Errorf("while others are first: %v", err)
	}
	if evs := m.events("boss0000"); len(evs) != 0 {
		t.Errorf("the session shows %+v", evs)
	}
	m.memory.mu.Lock()
	m.memory.line = nil
	m.memory.mu.Unlock()
	if err := m.wake(t.Context(), wire.Command{Session: "boss0000", Folder: m.cfg.Folders[0].Path, Account: "default"}); err != nil {
		t.Errorf("with room: %v", err)
	}
	if n := m.opt.Agent.Idle(); n != 1 || len(m.events("boss0000")) != 0 || m.memory.starting() != 1 {
		t.Errorf("%d agents, %d starting, and the session shows %+v", n, m.memory.starting(), m.events("boss0000"))
	}
}
