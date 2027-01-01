package replace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/filetest"
	"github.com/leonx03/workmate/internal/inside"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// These tests have the code of the real app and the real server, each in a process
// of its own, and an agent at work. Only the window, the network and the agent are
// made up. They open a port on this computer, for the server. An app that is its own
// server has it inside, as the real one, and the port is only for the test: behind it
// is the window of the app.

// What the processes get from the test: the folder where the agent writes, and this
// program without a role.
const (
	workerIn = "WORKMATE_TEST_WORKER"
	selfAt   = "WORKMATE_TEST_SELF"
	isReal   = "WORKMATE_TEST_REAL"
)

var slower = times{Look: 200 * time.Millisecond, Ask: 20 * time.Second, Lost: 30 * time.Second, Answer: 15 * time.Second, Link: 25 * time.Second, Relink: 15 * time.Second, Silent: 30 * time.Second,
	Settle: time.Second, Close: 15 * time.Second, End: 15 * time.Second, Gone: time.Minute, InUse: 10 * time.Second, Command: time.Minute}

// realRole does what a process of these tests has to do, and reports false if this
// is not one.
func realRole(role string, args []string) bool {
	switch {
	case os.Getenv(workerIn) != "":
		worker(os.Getenv(workerIn))
	case strings.HasPrefix(role, "real-"):
		os.Exit(realApp(strings.TrimPrefix(role, "real-")))
	case len(args) == 3 && args[0] == "realserver":
		realServer(args[1], args[2])
		time.Sleep(5 * time.Minute)
	case len(args) > 2 && args[0] == "realreach":
		os.Exit(server.UpdateCommand(server.AdminSocket(args[1]), args[3:], os.Stdout))
	case len(args) == 3 && args[0] == "realrenew":
		os.Exit(realRenew(args[1], args[2]))
	case len(args) == 2 && args[0] == "realsetup":
		os.Exit(realSetup(args[1]))
	default:
		return false
	}
	return true
}

func logTo(dir, name string) {
	if f, err := os.OpenFile(filepath.Join(dir, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
		log.SetFlags(log.Lmicroseconds)
	}
}

// realServer is the server on a folder, which also says there what the tests need.
func realServer(dir, version string) {
	logTo(dir, "server")
	log.Print("server ", version)
	if version == "silent" {
		return
	}
	hour := time.Hour
	server.Commit = version
	opt := server.Options{Dir: dir, Update: server.UpdateTimes{Long: hour, Again: hour, Gone: hour, Stale: hour, Look: 100 * time.Millisecond},
		HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
			id := r.Header.Get("X-Peer")
			return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
		}}
	var srv *server.Server
	if err := patient(10*time.Second, func() (err error) { srv, err = server.New(opt); return err }); err != nil {
		log.Fatal(err)
	}
	port, _ := os.ReadFile(filepath.Join(dir, "port"))
	var ln net.Listener
	if err := patient(10*time.Second, func() (err error) { ln, err = net.Listen("tcp", "127.0.0.1:"+string(port)); return err }); err != nil {
		log.Fatal(err)
	}
	os.Remove(server.AdminSocket(dir))
	admin, err := net.Listen("unix", server.AdminSocket(dir))
	if err != nil {
		log.Fatal(err)
	}
	go http.Serve(admin, srv.UpdateHandler())
	go http.Serve(ln, srv)
	go func() {
		known := "" // written once and whole, because others read it at any moment
		for ; ; time.Sleep(50 * time.Millisecond) {
			for _, d := range srv.Devices() {
				if d.Waiting {
					srv.Approve(d.ID)
				} else if d.Computer && d.ID != known {
					known = d.ID
					whole(filepath.Join(dir, "computer"), []byte(known))
				}
			}
		}
	}()
}

// realRenew ends the server that is there and starts another one, as Docker does with a
// container. Which process that is stands in "pid" before this returns. The server itself
// would write it later, and who ends the server just before that would end the one before it.
func realRenew(dir, version string) int {
	b, _ := os.ReadFile(filepath.Join(dir, "pid"))
	if pid, err := strconv.Atoi(string(b)); err == nil {
		end(pid)
	}
	time.Sleep(200 * time.Millisecond)
	self, _ := os.Executable()
	c, err := startApart(func() *exec.Cmd { return exec.Command(self, "realserver", dir, version) })
	if err != nil {
		fmt.Println(err)
		return 1
	}
	whole(filepath.Join(dir, "pid"), []byte(strconv.Itoa(c.Process.Pid)))
	return 0
}

// peer sends requests as one device of a made-up network.
type peer struct{ name, dir string }

func (p peer) RoundTrip(r *http.Request) (*http.Response, error) {
	port, err := os.ReadFile(filepath.Join(p.dir, "port"))
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Host, r.URL.Host = "workmate", "127.0.0.1:"+string(port)
	if p.name == "nobody" {
		return nil, fmt.Errorf("this version cannot reach the server")
	}
	r.Header.Set("X-Peer", p.name)
	r.Header.Set("X-Workmate", "1")
	return http.DefaultTransport.RoundTrip(r)
}

// post sends something from the phone.
func post(dir, path string, body, out any) error {
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest("POST", "http://workmate"+path, bytes.NewReader(b))
	resp, err := (&http.Client{Transport: peer{"phone", dir}, Timeout: 10 * time.Second}).Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%d %s", resp.StatusCode, text)
	}
	if out != nil {
		return json.Unmarshal(text, out)
	}
	return nil
}

func openReal(role, client string, leave func()) (*app.App, error) {
	return app.Open(app.Options{Dir: os.Getenv("WORKMATE_DIR"), Version: role, Client: &http.Client{Transport: peer{client, os.Getenv("WORKMATE_TEST_SERVER")}},
		Agent:  &agent.Host{Claude: os.Getenv(selfAt), Env: []string{workerIn + "=" + os.Getenv("WORKMATE_TEST_WORK")}},
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }, Close: leave})
}

// carries is the server of an app that never comes further than that: it links to nothing.
func carries(far string) (*inside.Home, error) {
	h, err := inside.Open(far, "a-made-up-key", "pc")
	if err == nil {
		err = h.ServeUpdates()
	}
	return h, err
}

// archives is a person who changes something in the window of such an app.
func archives(h *inside.Home, session string) error {
	r, err := http.NewRequest("POST", "http://"+inside.Host+"/api/sessions/"+session+"/archive", strings.NewReader(`{"ok":true}`))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer a-made-up-key")
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("X-Workmate-Name", "pc")
	resp, err := h.Person().RoundTrip(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return errors.New(resp.Status)
	}
	return nil
}

// windowOf lets the test reach the window of an app that is its own server.
func windowOf(ctx context.Context, a *app.App, far string) error {
	port, _ := os.ReadFile(filepath.Join(far, "port"))
	var ln net.Listener
	if err := patient(10*time.Second, func() (err error) { ln, err = net.Listen("tcp", "127.0.0.1:"+string(port)); return err }); err != nil {
		return err
	}
	window := a.Window(app.Desktop{LoginURL: func() string { return "" }})
	go http.Serve(ln, window)
	context.AfterFunc(ctx, func() { ln.Close() })
	for ; ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		var me struct{ ID string }
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest("GET", "/api/me", nil))
		if json.Unmarshal(w.Body.Bytes(), &me) == nil && me.ID != "" && a.LinkState() == app.Linked {
			whole(filepath.Join(far, "computer"), []byte(me.ID))
			return nil
		}
	}
	return nil
}

// realApp is a version of the app. One that is "alone" is its own server.
func realApp(role string) int {
	far := os.Getenv("WORKMATE_TEST_SERVER")
	logTo(far, "app")
	log.Print("app ", role)
	server.Commit = role
	server.Release = releaseOf[role] // as the build of a release sets it
	for began := time.Now(); is(far, "power off") && time.Since(began) < time.Minute; time.Sleep(10 * time.Millisecond) {
	}
	how, alone := strings.CutPrefix(role, "alone-")
	if alone && (how == "ends" || how == "mute") {
		var h *inside.Home
		if err := patient(10*time.Second, func() (err error) { h, err = carries(far); return err }); err != nil {
			log.Print(err)
			return 2
		}
		if id, _ := os.ReadFile(filepath.Join(far, "late")); how == "ends" && len(id) > 0 {
			if err := archives(h, string(id)); err != nil {
				log.Print(err)
			}
		}
		if how == "mute" {
			time.Sleep(5 * time.Minute)
		}
		h.Close()
		return 1
	}
	if id, _ := os.ReadFile(filepath.Join(far, "late")); how == "ends" && len(id) > 0 {
		// A person changes a conversation before it fails, and that is kept.
		if err := patient(10*time.Second, func() error {
			return post(far, "/api/sessions/"+string(id)+"/archive", map[string]bool{"ok": true}, nil)
		}); err != nil {
			log.Print(err)
		}
	}
	if how == "ends" {
		return 1
	}
	client := "pc"
	if how == "mute" || alone { // which asks nobody
		client = "nobody"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	a, err := openReal(role, client, cancel)
	if err != nil {
		log.Print(err)
		return 2
	}
	go presses(ctx, a, far)
	if alone {
		go func() {
			if err := windowOf(ctx, a, far); err != nil {
				log.Print(err)
			}
		}()
	}
	a.Run(ctx)
	log.Print("app closes")
	return 0
}

// presses is the person in the window of the app. The test writes down what they press.
func presses(ctx context.Context, a *app.App, far string) {
	for ; ctx.Err() == nil; time.Sleep(20 * time.Millisecond) {
		at := filepath.Join(far, "press")
		b, err := os.ReadFile(at)
		if err != nil || patient(time.Second, func() error { return os.Remove(at) }) != nil {
			continue
		}
		r := httptest.NewRequest(http.MethodPost, "/app/update", bytes.NewReader(b))
		r.Header.Set("X-Workmate", "1")
		w := httptest.NewRecorder()
		a.Window(app.Desktop{LoginURL: func() string { return "" }}).ServeHTTP(w, r)
		log.Printf("pressed %s: %d %s", b, w.Code, w.Body)
		whole(filepath.Join(far, "pressed"), []byte(strconv.Itoa(w.Code)))
	}
}

// realSetup links a folder in which an account may do all.
func realSetup(work string) int {
	a, err := openReal("setup", "nobody", nil)
	if err == nil {
		err = a.LinkFolder(work)
	}
	if err == nil {
		err = a.Change("me", true, false, wire.Change{Folder: work, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: work, Account: "c", What: wire.Who, To: wire.Yes})
	}
	if err == nil {
		all := []wire.Change{}
		for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
			all = append(all, wire.Change{Folder: work, Account: "c", What: what, To: wire.Yes})
		}
		err = a.Change("me", true, false, append(all, wire.Change{Folder: work, Account: "c", What: wire.Always, Allow: kinds.Auto, To: wire.Yes})...)
	}
	if err != nil {
		fmt.Println(err)
		return 1
	}
	return 0
}

// ---- The agent ----

// worker asks for each step as Claude Code does, and writes down what it ran. A
// message is a list of steps between semicolons, such as "run quick a; run slow b".
// A slow one goes on until there is a file "go-b". After an update it first does
// what did not run, and then the rest.
func worker(dir string) {
	filetest.NoGC()
	w := &working{dir: dir, talk: fmt.Sprintf("talk-%d", os.Getpid()), waits: map[string]chan string{}}
	for _, a := range os.Args {
		if m := regexp.MustCompile(`talk-\d+`).FindString(a); m != "" {
			w.talk = m
		}
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var m struct {
			Type     string
			Message  struct{ Content string }
			Response struct {
				ID       string `json:"request_id"`
				Response json.RawMessage
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			continue
		}
		w.mu.Lock()
		if c := w.waits[m.Response.ID]; m.Type == "control_response" && c != nil {
			c <- string(m.Response.Response)
		} else if m.Type == "user" {
			go w.answer(m.Message.Content)
		}
		w.mu.Unlock()
	}
}

type working struct {
	dir, talk string
	mu, turn  sync.Mutex
	n         int
	waits     map[string]chan string
}

func (w *working) says(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Printf(format+"\n", args...)
}

func (w *working) note(file, text string) {
	if f, err := os.OpenFile(filepath.Join(w.dir, file), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%q\n", text)
		f.Close()
	}
}

func (w *working) asks(id, request string) string {
	c := make(chan string, 1)
	w.mu.Lock()
	w.waits[id] = c
	w.mu.Unlock()
	w.says(`{"type":"control_request","request_id":%q,"request":%s}`, id, request)
	return <-c
}

var notRun = regexp.MustCompile(`(?m)^- Bash: (.+)$`)

func (w *working) answer(text string) {
	w.turn.Lock()
	defer w.turn.Unlock()
	w.note("heard", text)
	w.says(`{"type":"system","subtype":"init","session_id":%q}`, w.talk)
	rest, steps := filepath.Join(w.dir, "rest-"+w.talk), []string{}
	if strings.Contains(text, "This comes from Workmate") {
		if _, list, ok := strings.Cut(text, "These steps did not run"); ok {
			list, _, _ = strings.Cut(list, "\n\n")
			for _, m := range notRun.FindAllStringSubmatch(list, -1) {
				steps = append(steps, "run "+m[1])
			}
		}
		if b, _ := os.ReadFile(rest); len(b) > 0 {
			steps = append(steps, strings.Split(string(b), "; ")...)
		}
	} else if _, list, ok := strings.Cut(text, "do: "); ok {
		steps = strings.Split(strings.TrimSpace(list), "; ")
	}
	for i, s := range steps {
		os.WriteFile(rest, []byte(strings.Join(steps[i+1:], "; ")), 0o600)
		w.run(strings.TrimPrefix(s, "run "))
	}
	w.says(`{"type":"result"}`)
}

func (w *working) run(what string) {
	w.n++
	id := fmt.Sprintf("use-%d-%d", os.Getpid(), w.n)
	input := fmt.Sprintf(`{"command":%q,"description":%q}`, what, what)
	ends := func(ok bool, text string) {
		w.says(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":%v,"content":%q}]},"tool_use_result":{"stdout":""}}`, id, !ok, text)
	}
	w.says(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":"Bash","input":%s}]}}`, id, input)
	hook := w.asks("hook-"+id, fmt.Sprintf(`{"subtype":"hook_callback","callback_id":"where","tool_use_id":%q,"input":{"cwd":%q,"tool_name":"Bash","tool_input":%s}}`, id, w.dir, input))
	if strings.Contains(hook, `"deny"`) || !strings.Contains(w.asks("may-"+id, fmt.Sprintf(`{"subtype":"can_use_tool","tool_use_id":%q,"tool_name":"Bash","input":%s}`, id, input)), `"allow"`) {
		w.note("refused", what)
		ends(false, "refused")
		return
	}
	w.note("ran", what)
	if name, slow := strings.CutPrefix(what, "slow "); slow {
		for !is(w.dir, "go-"+name) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	w.note("done", what)
	ends(true, "completed")
}

// ---- The tests ----

// office is a computer with a session at work, and its server.
type office struct {
	*testing.T
	dir, set, far, work, app, fresh, self string
	alone                                 bool
	late                                  bool   // a person changes a conversation while the new version is there
	other                                 string // that one
	docker                                madeUp // the server is in this one, if it has a folder
}

func newOffice(t *testing.T, old, fresh string) *office {
	t.Helper()
	dir, err := os.MkdirTemp("", "wm") // the path of a socket may not be long
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	o := &office{T: t, dir: dir, set: filepath.Join(dir, "a set"), far: filepath.Join(dir, "far"), work: filepath.Join(dir, "work"), app: filepath.Join(dir, "my app", "wm.exe"), fresh: filepath.Join(dir, "new wm.exe")}
	if o.alone = strings.HasPrefix(old, "alone-"); o.alone {
		o.far = filepath.Join(o.set, "server")
	}
	if o.self, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{o.set, o.far, o.work, filepath.Join(dir, "my app"), filepath.Join(dir, "seat"), filepath.Join(dir, "home"), filepath.Join(dir, "notes")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(o.clean)
	stand(t, o.app, "real-"+old)
	stand(t, o.fresh, "real-"+fresh)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	os.WriteFile(filepath.Join(o.far, "port"), []byte(port), 0o600)
	home := app.HomeServer
	if o.alone {
		home = app.HomeHere
	}
	cfg, _ := json.Marshal(map[string]any{"server": "workmate", "name": "pc", "key": "a-made-up-key", "home": home,
		"accounts": []agent.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: filepath.Join(dir, "seat")}}})
	os.WriteFile(filepath.Join(o.set, "config.json"), cfg, 0o600)
	if out, err := o.process("realsetup", o.work).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if !o.alone {
		o.server("old")
	}
	o.start()
	return o
}

func (o *office) process(args ...string) *exec.Cmd { return o.env(exec.Command(o.self, args...)) }

func (o *office) env(c *exec.Cmd, more ...string) *exec.Cmd {
	c.Env = append(os.Environ(), append([]string{"WORKMATE_DIR=" + o.set, "WORKMATE_TEST_SERVER=" + o.far, "WORKMATE_TEST_WORK=" + filepath.Join(o.dir, "notes"),
		selfAt + "=" + o.self, "HOME=" + filepath.Join(o.dir, "home"), "DISABLE_AUTOUPDATER=1", isReal + "=1", dockerAt + "=" + o.docker.dir}, more...)...)
	return c
}

func (o *office) clean() {
	if o.Failed() {
		for _, f := range []string{filepath.Join(o.set, "replace.json"), filepath.Join(o.far, "app.log"), filepath.Join(o.far, "server.log"), filepath.Join(o.far, "update.json"),
			filepath.Join(o.dir, "notes", "ran"), filepath.Join(o.dir, "notes", "heard")} {
			b, _ := os.ReadFile(f)
			o.Logf("%s:\n%s", filepath.Base(f), b[max(0, len(b)-6000):])
		}
	}
	for range 100 {
		list, _ := runsFrom(o.app)
		for _, pid := range list {
			end(pid)
		}
		if len(list) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if b, _ := os.ReadFile(filepath.Join(o.far, "pid")); !o.alone {
		if pid, err := strconv.Atoi(string(b)); err == nil {
			end(pid)
		}
	}
	if err := patient(10*time.Second, func() error { return os.RemoveAll(o.dir) }); err != nil {
		o.Errorf("something still runs: %v", err)
	}
}

func (o *office) soon(what string, ok func() bool) {
	o.Helper()
	for began := time.Now(); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Since(began) > 40*time.Second {
			o.Fatal("waited in vain: " + what)
		}
	}
}

func (o *office) server(version string) {
	o.Helper()
	if out, err := o.process("realrenew", o.far, version).CombinedOutput(); err != nil {
		o.Fatalf("%v %s", err, out)
	}
	o.soon("the server answers", func() bool { return o.status().Server == version })
}

func (o *office) status() server.UpdateState {
	var b strings.Builder
	server.UpdateCommand(server.AdminSocket(o.far), []string{"status"}, &b)
	x, _ := readState(b.String())
	return x
}

// run gives the start of the app that is linked.
func (o *office) run() string {
	for _, a := range o.status().Apps {
		return a.Run
	}
	return ""
}

func (o *office) start() {
	o.Helper()
	c, err := startApart(func() *exec.Cmd { return o.env(exec.Command(o.app)) })
	if err != nil {
		o.Fatal(err)
	}
	go c.Wait()
	o.soon("the app links", func() bool { return o.run() != "" })
}

// works begins a session of which one step runs, and two are still to come.
func (o *office) works() {
	o.Helper()
	computer := ""
	o.soon("the computer is known", func() bool {
		b, _ := os.ReadFile(filepath.Join(o.far, "computer"))
		computer = string(b)
		return computer != ""
	})
	begins := func(text string) string {
		var made struct{ ID string }
		o.soon("a session begins", func() bool {
			return post(o.far, "/api/sessions", map[string]string{"computer": computer, "folder": o.work, "account": "c", "place": wire.Direct, "text": text}, &made) == nil
		})
		return made.ID
	}
	if o.late {
		o.other = begins("do: run quick other")
		o.soon("the other session ends", func() bool { return strings.Contains(o.conversation(), `"kind":"done"`) })
		os.WriteFile(filepath.Join(o.far, "late"), []byte(o.other), 0o600)
	}
	begins("do: run slow a; run quick b; run quick c")
	o.soon("its first step runs", func() bool { return o.count("ran", "slow a") == 1 })
}

// conversation is that of the session that rests meanwhile, as it is on disk.
func (o *office) conversation() string {
	b, _ := os.ReadFile(filepath.Join(o.far, "sessions", o.other+".jsonl"))
	return string(b)
}

func (o *office) count(file, what string) (n int) {
	b, _ := os.ReadFile(filepath.Join(o.dir, "notes", file))
	for l := range strings.Lines(string(b)) {
		if s, _ := strconv.Unquote(strings.TrimSpace(l)); s == what {
			n++
		}
	}
	return n
}

func (o *office) args(serverTo string) []string {
	q := func(words ...string) string { return `"` + strings.Join(words, `" "`) + `"` }
	args := []string{"update"}
	if !o.alone {
		args = append(args, "-server", q(o.self, "realreach", o.far))
	}
	if serverTo != "" {
		args = append(args, "-replace", q(o.self, "realrenew", o.far, serverTo), "-back", q(o.self, "realrenew", o.far, "old"))
	}
	return args
}

func (o *office) apps() []string { return []string{"-app", o.app, "-new", o.fresh} }

// update starts the program while a step runs, and lets that step end once the
// others wait.
func (o *office) update(want int, env string, args []string) {
	o.Helper()
	c := o.env(exec.Command(o.self, args...), env)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		o.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	defer c.Process.Kill()
	if !is(o.dir, "notes/go-a") {
		o.soon("the sessions are held", func() bool { return o.status().Phase == wire.UpdateHolding })
		os.WriteFile(filepath.Join(o.dir, "notes", "go-a"), nil, 0o600)
	}
	select {
	case err := <-ended:
		if code(err) != want {
			o.Fatalf("it ended with %d, want %d:\n%s", code(err), want, &out)
		}
	case <-time.After(3 * time.Minute):
		o.Fatalf("it does not end:\n%s", &out)
	}
}

// once checks that each step ran once and came to its end, and that the turn did.
func (o *office) once(steps ...string) {
	o.Helper()
	for _, s := range steps {
		o.soon(s+" is done", func() bool { return o.count("done", s) > 0 })
	}
	o.soon("the turn ends", func() bool {
		for _, w := range o.status().Went {
			if w.State == "waiting" {
				return false
			}
		}
		return true
	})
	time.Sleep(500 * time.Millisecond)
	for _, s := range steps {
		if a, b := o.count("ran", s), o.count("done", s); a != 1 || b != 1 {
			o.Errorf("%q began %d times and ended %d times", s, a, b)
		}
	}
}

func (o *office) is(role, outcome string) {
	o.Helper()
	if got := roleOf(o.app); got != "real-"+role {
		o.Errorf("the app is %q, want %q", got, role)
	}
	if list, err := runsFrom(o.app); len(list) != 1 {
		o.Errorf("%d apps run: %v", len(list), err)
	}
	b, _ := os.ReadFile(filepath.Join(o.set, "replace.json"))
	var s state
	json.Unmarshal(b, &s)
	if s.Step != stepOver || s.Outcome != outcome {
		o.Errorf("%s", b)
	}
	// The app links anew once, to tell that the version that was ready is not any more.
	var x server.UpdateState
	o.soon("the app is linked", func() bool { x = o.status(); return x.Linked })
	if x.Phase != wire.UpdateDone && x.Phase != wire.UpdateOff {
		o.Errorf("%+v", x)
	}
}

func TestRealUpdate(t *testing.T) {
	for _, x := range []struct {
		name, old, fresh, server string
		code                     int
		outcome, app             string
		late                     bool // a person changed a conversation while the new version was there
	}{
		{"app and server", "old", "new", "newer", exitDone, outcomeNew, "new", false},
		{"only the app", "old", "new", "", exitDone, outcomeNew, "new", false},
		{"the app ends at once", "old", "ends", "newer", exitBack, outcomeBack, "old", true},
		{"the app never links", "old", "mute", "newer", exitBack, outcomeBack, "old", false},
		{"alone", "alone-old", "alone-new", "", exitDone, outcomeNew, "alone-new", false},
		{"alone and it ends at once", "alone-old", "alone-ends", "", exitBack, outcomeBack, "alone-old", true},
		{"alone and it never links", "alone-old", "alone-mute", "", exitBack, outcomeBack, "alone-old", false},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, x.old, x.fresh)
			o.late = x.late
			o.works()
			was := o.run()
			o.update(x.code, "", append(o.args(x.server), o.apps()...))
			o.once("slow a", "quick b", "quick c")
			if n := strings.Count(o.conversation(), `"kind":"archive"`); x.late && n != 1 {
				t.Errorf("what a person changed meanwhile is there %d times", n)
			}
			o.is(x.app, x.outcome)
			if o.run() == was {
				t.Error("the same start of the app is still there")
			}
			if want := map[int]string{exitDone: "newer", exitBack: "old"}[x.code]; x.server != "" && o.status().Server != want {
				t.Errorf("the server is %s", o.status().Server)
			}
		})
	}
}

// The app and its agent go on as they were when only the server is replaced, or
// when a new server does not answer.
func TestRealServerOnly(t *testing.T) {
	for how, want := range map[string]int{"newer": exitDone, "silent": exitBack} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, "old", "new")
			o.works()
			was := o.run()
			o.update(want, "", o.args(how))
			o.once("slow a", "quick b", "quick c")
			o.is("old", map[int]string{exitDone: outcomeNew, exitBack: outcomeBack}[want])
			if o.run() != was {
				t.Error("the app started anew")
			}
		})
	}
}

// All of it is ended hard halfway: the program, the server and what runs of the app.
// A person starts the server and the app by hand, and the work goes on.
func TestRealPowerCut(t *testing.T) {
	for _, at := range []string{"closed", "swapped", "started", "alone closed", "alone swapped", "alone started"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			at, alone := strings.CutPrefix(at, "alone ")
			old, fresh, newer := "old", "new", "newer"
			if alone {
				old, fresh, newer = "alone-old", "alone-new", ""
			}
			o := newOffice(t, old, fresh)
			o.works()
			// The power goes before the new app does anything, however long it takes here
			// until that is ended. What it began by then would be cut off halfway.
			off := filepath.Join(o.far, "power off")
			os.WriteFile(off, nil, 0o600)
			o.update(99, cutAt+"="+at, append(o.args(newer), o.apps()...))
			for list, _ := runsFrom(o.app); len(list) > 0; list, _ = runsFrom(o.app) {
				end(list[0])
				time.Sleep(20 * time.Millisecond)
			}
			os.Remove(off)
			if !alone {
				o.server(newer)
			}
			o.start()
			o.once("slow a", "quick b", "quick c")
			now, code, outcome := fresh, exitDone, outcomeNew
			if at == "closed" {
				now, code, outcome = old, exitBack, outcomeBack
			}
			o.update(code, "", append(o.args(newer), o.apps()...))
			o.is(now, outcome)
			o.once("slow a", "quick b", "quick c")
		})
	}
}

// A person puts a version ready and presses the button in the window of the app. The
// app starts the program, which outlives it.
func TestRealButton(t *testing.T) {
	for _, x := range []struct {
		name, old, fresh, server, do string
		outcome, app                 string
	}{
		{"when the steps are done", "old", "new", "newer", wire.UpdateStart, outcomeNew, "new"},
		{"now", "old", "new", "newer", wire.UpdateNow, outcomeNew, "new"},
		{"from waiting to now", "old", "new", "", wire.UpdateStart + " " + wire.UpdateNow, outcomeNew, "new"},
		{"now, and it ends at once", "old", "ends", "newer", wire.UpdateNow, outcomeBack, "old"},
		{"alone, now", "alone-old", "alone-new", "", wire.UpdateNow, outcomeNew, "alone-new"},
		{"alone, now, and it ends at once", "alone-old", "alone-ends", "", wire.UpdateNow, outcomeBack, "alone-old"},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t, x.old, x.fresh)
			o.works()
			was := o.run()
			updater := filepath.Join(o.dir, "updater.exe")
			stand(t, updater, "updater")
			if out, err := o.env(exec.Command(updater, append(append(o.args(x.server)[1:], o.apps()...), "-ready")...)).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			offer, err := ready.Read(o.set)
			if err != nil || offer == nil {
				t.Fatal(err)
			}
			press := func(word map[string]string) {
				t.Helper()
				os.Remove(filepath.Join(o.far, "pressed"))
				b, _ := json.Marshal(word)
				whole(filepath.Join(o.far, "press"), b)
				// Just after it got its name, Windows can still refuse to read it.
				o.soon("the window answers", func() (ok bool) {
					var err error
					b, err = os.ReadFile(filepath.Join(o.far, "pressed"))
					return err == nil
				})
				if string(b) != "204" {
					t.Fatalf("%v: %s", word, b)
				}
			}
			do, then, _ := strings.Cut(x.do, " ")
			press(map[string]string{"do": do, "offer": offer.ID})
			atOnce := do == wire.UpdateNow || then != ""
			if do == wire.UpdateStart {
				o.soon("the sessions are held", func() bool { return o.status().Phase == wire.UpdateHolding })
				if o.count("done", "slow a") != 0 {
					t.Error("it did not wait for the step")
				}
			}
			if then != "" {
				b, _ := os.ReadFile(filepath.Join(o.far, "update.json"))
				var now struct{ ID string }
				json.Unmarshal(b, &now)
				press(map[string]string{"do": then, "id": now.ID})
			} else if !atOnce {
				os.WriteFile(filepath.Join(o.dir, "notes", "go-a"), nil, 0o600)
			}
			o.soon("it is over", func() bool {
				s := ready.Last(o.set)
				return s.Step == ready.Over && s.Offer == offer.ID
			})
			if o.once("quick b", "quick c"); !atOnce {
				o.once("slow a")
			} else if ran, done := o.count("ran", "slow a"), o.count("done", "slow a"); ran != 1 || done != 0 {
				t.Errorf("the step that was cut off began %d times and ended %d times", ran, done)
			}
			heard, _ := os.ReadFile(filepath.Join(o.dir, "notes", "heard"))
			if got := strings.Contains(string(heard), "Look first at what was done"); got != atOnce {
				t.Errorf("it heard that something was cut off: %v\n%s", got, heard)
			}
			o.is(x.app, x.outcome)
			if o.run() == was {
				t.Error("the same start of the app is still there")
			}
			now, _ := os.ReadFile(filepath.Join(o.far, "update.json"))
			if got := strings.Contains(string(now), `"back":`); got != (x.outcome == outcomeBack) {
				t.Errorf("the pages hear that it went back: %v\n%s", got, now)
			}
			if is(o.set, "offer.json") != (x.outcome == outcomeBack) {
				t.Error("it is ready still, or not any more")
			}
			o.soon("nothing is left", func() bool { return !is(o.set, "before") })
		})
	}
}
