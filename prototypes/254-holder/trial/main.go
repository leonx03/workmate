// The trial: builds holder, app and agent into a temp folder and tries what #254 asks.
// go run ./trial [-cycles 300] [-only stress]
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"

	"trial254/wire"
)

var (
	cycles = flag.Int("cycles", 300, "")
	only   = flag.String("only", "", "")
	bin    = flag.String("bin", "", "folder with the programs")
	mk     = flag.Bool("build", false, "make the programs in -bin and stop")
	dir    string
	wrong  int
	count  int
)

func p(n string) string { return filepath.Join(dir, n) }

func check(ok bool, f string, a ...any) {
	s := "ok   "
	if !ok {
		s = "WRONG"
		wrong++
	}
	fmt.Printf("  %s %s\n", s, fmt.Sprintf(f, a...))
}
func note(f string, a ...any) { fmt.Printf("  --    "+f+"\n", a...) }

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func compile(out, pkg, flags string) {
	c := exec.Command("go", "build", "-ldflags", "-s -w "+flags, "-o", filepath.Join(*bin, out), "./"+pkg)
	b, err := c.CombinedOutput()
	if err != nil {
		panic(string(b))
	}
}

func copyFile(from, to string) {
	b, err := os.ReadFile(p(from))
	must(err)
	must(os.WriteFile(p(to), b, 0o700))
}

func pipeName() string {
	count++
	return fmt.Sprintf(`\\.\pipe\trial254-%d-%d`, os.Getpid(), count)
}

type run struct {
	*exec.Cmd
	out *bufio.Reader
	buf []string
}

func app(exe, pipe, log, agent string, more ...string) *run {
	a := append([]string{"-pipe", pipe, "-holder", p("holder.exe"), "-log", p(log), "-agent", p("agent.exe") + "|" + agent}, more...)
	c := exec.Command(p(exe), a...)
	c.Stderr = os.Stderr
	o, err := c.StdoutPipe()
	must(err)
	must(c.Start())
	return &run{Cmd: c, out: bufio.NewReader(o)}
}

// wait reads until the app says this, or ends.
func (r *run) wait(what string) bool {
	for {
		l, err := r.out.ReadString('\n')
		if l != "" {
			r.buf = append(r.buf, strings.TrimSpace(l))
		}
		if strings.HasPrefix(l, what) {
			return true
		}
		if err != nil {
			return false
		}
	}
}
func (r *run) kill() { r.Process.Kill(); r.Wait() }

type rec struct {
	App, K, Said, Bad string
	To, Got, Seq      uint64
	N, ID, Size       int
	MS                int64
	Pids              []int
}

func logOf(name string) (rs []rec) {
	b, _ := os.ReadFile(p(name))
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		var r rec
		if json.Unmarshal(l, &r) == nil {
			rs = append(rs, r)
		}
	}
	return
}

// judge looks whether every line and every message is there, once and in order.
func judge(name string) (apps, lines, msgs int) {
	n, got, bad := 0, uint64(0), []string{}
	big := 0
	asked, answered, sentAns := map[int]int{}, map[int]int{}, map[int]int{}
	var sent uint64
	for _, r := range logOf(name) {
		if r.App != "" {
			apps++
			continue
		}
		if r.Bad != "" || r.K == "bad" {
			bad = append(bad, r.K+" "+r.Bad+r.Said)
		}
		if r.Seq > 0 {
			sent = r.Seq
			if r.K == "answer" {
				sentAns[r.ID]++
			}
			continue
		}
		n++
		big = max(big, r.Size)
		if r.N != n {
			bad = append(bad, fmt.Sprintf("line %d where %d was due", r.N, n))
			n = r.N
		}
		switch r.K {
		case "ask":
			asked[r.ID]++
		case "answered":
			answered[r.ID]++
		}
		if r.K == "got" || r.K == "stopped" || r.K == "answered" || r.K == "end" {
			got++
			if r.Got != got {
				bad = append(bad, fmt.Sprintf("message %d where %d was due", r.Got, got))
				got = r.Got
			}
		}
	}
	for id := range asked {
		if asked[id] != 1 || answered[id] != 1 || sentAns[id] != 1 {
			bad = append(bad, fmt.Sprintf("question %d: asked %d, sent %d, answered %d", id, asked[id], sentAns[id], answered[id]))
		}
	}
	check(len(bad) == 0 && got == sent && n > 0, "%d lines (longest %.1f MB), %d of %d messages, %d questions: each once, whole, in order", n, float64(big)/(1<<20), got, sent, len(asked))
	for i, b := range bad {
		if i < 5 {
			note("%s", b)
		}
	}
	return apps, n, int(got)
}

func link(pipe string) (*wire.Conn, wire.HelloMsg, error) {
	t := 5 * time.Second
	raw, err := winio.DialPipe(pipe, &t)
	if err != nil {
		return nil, wire.HelloMsg{}, err
	}
	c := &wire.Conn{ReadWriteCloser: raw}
	c.JSON(wire.Hello, wire.HelloMsg{Proto: 1, Build: "trial"})
	k, b, err := wire.Read(c)
	var h wire.HelloMsg
	if err == nil && k != wire.Hello {
		err = fmt.Errorf("refused: %s", b)
	}
	json.Unmarshal(b, &h)
	return c, h, err
}

func stats(c *wire.Conn) (s wire.StatMsg) {
	c.Send(wire.Stat)
	for {
		k, b, err := wire.Read(c)
		must(err)
		if k == wire.Stat {
			json.Unmarshal(b, &s)
			return
		}
	}
}

// watch holds a process, so that its number cannot be used again.
type watch struct{ h windows.Handle }

func look(pid int) watch {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	must(err)
	return watch{h}
}
func (w watch) goneIn(d time.Duration) bool {
	r, _ := windows.WaitForSingleObject(w.h, uint32(d.Milliseconds()))
	return r == windows.WAIT_OBJECT_0
}
func all(ws []watch, d time.Duration) (gone int, took time.Duration) {
	t := time.Now()
	for _, w := range ws {
		if w.goneIn(max(0, d-time.Since(t))) {
			gone++
		}
	}
	return gone, time.Since(t)
}

func bye(pipe string) {
	for range 100 {
		c, _, err := link(pipe)
		if err == nil {
			c.Send(wire.End)
			wire.Read(c)
			c.Close()
			return
		}
		if os.IsNotExist(err) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func main() {
	flag.Parse()
	var err error
	if *mk {
		build()
		return
	}
	dir, err = os.MkdirTemp("", "trial254-")
	must(err)
	defer os.RemoveAll(dir)
	for _, n := range []string{"holder.exe", "holder2.exe", "app-a.exe", "app-b.exe", "app-2.exe", "agent.exe"} {
		fetch(n)
	}
	for _, s := range []struct {
		name string
		do   func()
	}{{"stress", stress}, {"long", long}, {"question", question}, {"ends", ends}, {"half", half}, {"fit", fit}, {"door", door}, {"cost", cost}} {
		if *only == "" || strings.Contains(*only, s.name) {
			fmt.Println(s.name)
			s.do()
		}
	}
	fmt.Println("wrong:", wrong)
}

func fetch(n string) {
	b, err := os.ReadFile(filepath.Join(*bin, n))
	must(err)
	must(os.WriteFile(p(n), b, 0o700))
}

func build() {
	compile("holder.exe", "holder", "")
	compile("holder2.exe", "holder", "-X main.proto=2 -X main.build=holder-2")
	compile("app-a.exe", "app", "-X main.build=app-A")
	compile("app-b.exe", "app", "-X main.build=app-B")
	compile("app-2.exe", "app", "-X main.proto=2 -X main.build=app-new")
	compile("agent.exe", "agent", "")
}

// 1 and 4: the app is ended hard at a random moment and replaced by another build, many times.
func stress() {
	pipe, t := pipeName(), time.Now()
	agent := "-every|1ms|-asks|40"
	linked := 0
	for i := range *cycles {
		two := []string{"app-a.exe", "app-b.exe"}
		if i > 0 {
			must(os.Rename(p("app.exe"), p(two[(i+1)%2])))
		}
		must(os.Rename(p(two[i%2]), p("app.exe")))
		a := app("app.exe", pipe, "stress.log", agent, "-say")
		if rand.IntN(10) > 0 { // one in ten is ended while it starts
			if a.wait("LINKED") {
				linked++
			} else {
				check(false, "app %d did not link: %v", i, a.buf)
				break
			}
			time.Sleep(time.Duration(rand.IntN(250)) * time.Millisecond)
		} else {
			time.Sleep(time.Duration(rand.IntN(30)) * time.Millisecond)
		}
		a.kill()
		if rand.IntN(5) == 0 {
			time.Sleep(time.Duration(rand.IntN(200)) * time.Millisecond)
		}
	}
	var c *wire.Conn
	for range 200 {
		if c, _, _ = link(pipe); c != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s := stats(c)
	c.Send(wire.Detach, wire.Head(0, 5000))
	c.Close()
	a := app("app.exe", pipe, "stress.log", agent, "-finish")
	check(a.wait("DONE"), "the last app reads to the end: %v", a.buf)
	a.Wait()
	apps, _, _ := judge("stress.log")
	note("%d times ended hard and replaced by another build, %d after linking, %d started in the log, in %.0f s", *cycles, linked, apps, time.Since(t).Seconds())
	note("holder: %d links, %d frames broken off by a dying app and thrown away, %d messages offered twice and dropped", s.Links, s.Partial, s.Twice)
	bye(pipe)
}

// 1: much is written while no app is there, and one line is longer than the room.
func long() {
	flood("long.log", "-every|0|-long|67108864")
	flood("flood.log", "-every|0")
}

func flood(log, agent string) {
	pipe := pipeName()
	a := app("app-a.exe", pipe, log, agent, "-grace", "30s")
	a.wait("LINKED")
	time.Sleep(300 * time.Millisecond) // within the long line
	a.kill()
	time.Sleep(3 * time.Second)
	c, _, err := link(pipe)
	must(err)
	s := stats(c)
	time.Sleep(500 * time.Millisecond)
	s2 := stats(c)
	check(s.Buffered[1] == s2.Buffered[1], "without a reader the agent waits; the holder keeps %.1f MB (room 8 MB, %s)", float64(s.Buffered[1])/(1<<20), agent)
	c.Send(wire.Detach, wire.Head(0, 20000))
	c.Close()
	a = app("app-b.exe", pipe, log, agent, "-finish")
	check(a.wait("DONE"), "the new app reads to the end: %v", a.buf)
	a.Wait()
	judge(log)
	bye(pipe)
}

// 2: questions without an app.
func question() {
	pipe := pipeName()
	agent := "-every|20ms|-asks|25"
	// The old app reads the question but does not answer; it is stored, then it dies.
	a := app("app-a.exe", pipe, "q.log", agent, "-silent", "-until", "ask", "-leave", "20000")
	a.wait("DONE")
	a.Wait()
	time.Sleep(3 * time.Second) // more questions come, with no app at all
	before := 0
	for _, r := range logOf("q.log") {
		if r.K == "answered" {
			before++
		}
	}
	a = app("app-b.exe", pipe, "q.log", agent, "-finish")
	a.wait("DONE")
	a.Wait()
	var ms []int64
	for _, r := range logOf("q.log") {
		if r.K == "answered" {
			ms = append(ms, r.MS)
		}
	}
	check(before == 0 && len(ms) >= 4 && ms[0] >= 3000, "no answer without an app; the new app answers %d questions, which waited %v ms", len(ms), ms)
	judge("q.log")
	bye(pipe)
}

func family(pipe, log string, more ...string) (ws []watch, holder watch) {
	a := app("app-a.exe", pipe, log, "-kids|3", append(more, "-until", "kids", "-leave", "20000")...)
	a.wait("DONE")
	a.Wait()
	for _, r := range logOf(log) {
		if r.K == "kids" {
			for _, x := range r.Pids {
				ws = append(ws, look(x))
			}
		}
	}
	for range 100 {
		c, h, err := link(pipe)
		if err != nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		ws = append(ws, look(h.Agents[0].Pid))
		holder = look(h.Pid)
		s := stats(c)
		check(s.Programs[1] >= 4, "agent and what it started: %d programs, %.0f MB measured through the holder", s.Programs[1], float64(s.Memory[1])/(1<<20))
		c.Send(wire.Detach, wire.Head(0, 20000))
		c.Close()
		return
	}
	panic("no link")
}

// 3: how it ends.
func ends() {
	pipe := pipeName()
	ws, h := family(pipe, "e1.log")
	c, _, err := link(pipe)
	must(err)
	c.Send(wire.Kill, wire.Head(1, 0))
	g, d := all(ws, 5*time.Second)
	check(g == len(ws) && !h.goneIn(0), "told to end the agent: %d of %d programs gone in %d ms, holder stays", g, len(ws), d.Milliseconds())
	c.Send(wire.End)
	c.Close()
	check(h.goneIn(5*time.Second), "told to end all: holder gone")

	pipe = pipeName()
	ws, h = family(pipe, "e2.log")
	c, _, err = link(pipe)
	must(err)
	c.Send(wire.Detach, wire.Head(0, 1500))
	c.Close()
	time.Sleep(time.Second)
	early, _ := all(ws, 0)
	g, d = all(append(ws, h), 5*time.Second)
	check(early == 0 && g == len(ws)+1, "app said 1500 ms and stayed away: none gone at 1000 ms, all %d and the holder gone at %d ms", len(ws), 1000+d.Milliseconds())

	pipe = pipeName()
	ws, h = family(pipe, "e3.log", "-grace", "2s")
	a := app("app-b.exe", pipe, "e3.log", "")
	a.wait("LINKED")
	a.kill()
	g, d = all(append(ws, h), 10*time.Second)
	check(g == len(ws)+1 && d > 1500*time.Millisecond, "app ended hard, no update announced, grace 2 s: all gone at %d ms", d.Milliseconds())

	pipe = pipeName()
	ws, h = family(pipe, "e4.log")
	a = app("app-b.exe", pipe, "e4.log", "", "-say", "-until", "got", "-end")
	t := time.Now()
	a.Wait()
	g, d = all(append(ws, h), 5*time.Second)
	check(g == len(ws)+1, "Workmate closed without an update: all gone %d ms after it started closing", time.Since(t).Milliseconds())

	pipe = pipeName()
	ws, h = family(pipe, "e5.log")
	x, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pidOf(h))
	must(err)
	windows.TerminateProcess(x, 1)
	g, d = all(ws, 5*time.Second)
	check(g == len(ws), "the holder itself is ended hard: %d of %d programs gone in %d ms (job object)", g, len(ws), d.Milliseconds())
}

func pidOf(w watch) uint32 {
	id, err := windows.GetProcessId(w.h)
	must(err)
	return id
}

// 4: exactly half a message.
func half() {
	pipe := pipeName()
	a := app("app-a.exe", pipe, "h.log", "-every|5ms", "-say", "-half", "20")
	a.wait("HALF")
	time.Sleep(200 * time.Millisecond)
	a.kill()
	time.Sleep(100 * time.Millisecond)
	c, h, err := link(pipe)
	must(err)
	s := stats(c)
	check(s.Partial == 1 && h.Agents[0].Last == 19, "the holder threw away %d broken frame; the last message it took is %d", s.Partial, h.Agents[0].Last)
	c.Send(wire.Detach, wire.Head(0, 9000))
	c.Close()
	a = app("app-b.exe", pipe, "h.log", "-every|5ms", "-say", "-until", "got", "-leave", "9000")
	a.wait("DONE")
	a.Wait()
	a = app("app-b.exe", pipe, "h.log", "-every|5ms", "-finish")
	a.wait("DONE")
	a.Wait()
	note("message 20 of 2 MB was broken off at half by a hard end, then sent again by the new app")
	judge("h.log")
	bye(pipe)

	pipe = pipeName()
	cuts := []int{1, 3, 5, 6, 16, 17, 18, 100, -1, -2, 1 << 30}
	broken, whole := 0, 0
	const times = 150
	for i := range times {
		n := cuts[i%len(cuts)]
		if i%3 == 0 {
			n = 1 + rand.IntN(2<<20)
		}
		a := app([]string{"app-a.exe", "app-b.exe"}[i%2], pipe, "h2.log", "-every|1ms|-asks|40", "-say", "-cut", fmt.Sprint(n))
		if !a.wait("HALF") {
			check(false, "run %d: %v", i, a.buf)
			break
		}
		a.kill()
		rs := logOf("h2.log")
		var sent uint64
		for _, r := range rs {
			sent = max(sent, r.Seq)
		}
		c, h, err := link(pipe)
		for err != nil {
			c, h, err = link(pipe)
		}
		switch h.Agents[0].Last {
		case sent:
			whole++
		case sent - 1:
			broken++
		default:
			check(false, "sent %d, taken %d", sent, h.Agents[0].Last)
		}
		c.Send(wire.Detach, wire.Head(0, 9000))
		c.Close()
	}
	a = app("app-b.exe", pipe, "h2.log", "", "-finish")
	a.wait("DONE")
	a.Wait()
	note("%d times ended hard at a chosen byte of a message: %d messages not taken and sent again, %d taken whole and not sent again", times, broken, whole)
	judge("h2.log")
	bye(pipe)
}

// 5: the file of the holder, and versions.
func fit() {
	pipe := pipeName()
	ws, h := family(pipe, "f.log")
	err := os.WriteFile(p("holder.exe"), []byte("x"), 0o700)
	check(err != nil, "writing over the file of a running holder is refused")
	err = os.Remove(p("holder.exe"))
	check(err != nil, "removing it is refused")
	err = os.Rename(p("holder.exe"), p("holder.old"))
	check(err == nil, "renaming it works")
	copyFile("holder2.exe", "holder.exe")

	a := app("app-2.exe", pipe, "f2.log", "-every|1ms")
	fits := a.wait("LINKED")
	a.Wait()
	check(!fits && a.ProcessState.ExitCode() == 3, "new app at old holder: %v", a.buf)
	g, _ := all(ws, 0)
	check(g == 0 && !h.goneIn(0), "nothing of the old holder is touched by that")

	pipe2 := pipeName()
	a = app("app-2.exe", pipe2, "f2.log", "-every|1ms", "-until", "tick", "-leave", "9000")
	check(a.wait("DONE"), "new app starts a new holder from the same path, beside the old one")
	a.Wait()
	a = app("app-b.exe", pipe2, "f3.log", "-every|1ms")
	fits = a.wait("LINKED")
	a.Wait()
	check(!fits, "old app at new holder: %v", a.buf)
	a = app("app-b.exe", pipe, "f.log", "", "-finish")
	check(a.wait("DONE"), "the old app still reaches the old holder")
	a.Wait()
	bye(pipe)
	h.goneIn(5 * time.Second)
	check(os.Remove(p("holder.old")) == nil, "the old file can go once its holder rests")
	a = app("app-2.exe", pipe2, "f2.log", "", "-until", "tick", "-end")
	a.Wait()
	must(copyBack())
}

func copyBack() error {
	time.Sleep(200 * time.Millisecond)
	os.Remove(p("holder.exe"))
	fetch("holder.exe")
	return nil
}

// Who may link.
func door() {
	pipe := pipeName()
	a := app("app-a.exe", pipe, "d.log", "-link|"+strings.ReplaceAll(pipe, "|", ""), "-until", "tried", "-leave", "9000")
	a.wait("DONE")
	a.Wait()
	for _, r := range logOf("d.log") {
		if r.K == "tried" {
			check(strings.HasPrefix(r.Said, "refused"), "the agent links as if it were the app, app linked too: %s", r.Said)
		}
	}
	c, _, err := link(pipe)
	check(err == nil, "another program of the same user, not started by the agent, is let in: this is no wall")
	_, _, err2 := link(pipe)
	check(err2 != nil, "a second app beside the first: %v", err2)
	_, err = winio.ListenPipe(pipe, nil)
	check(err != nil, "somebody else makes a pipe with this name: %v", err)

	// The same computer, the same sign-in, but without the right of the user.
	runtime.LockOSThread()
	var tok, less, imp windows.Token
	must(windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &tok))
	u, _ := tok.GetTokenUser()
	off := windows.SIDAndAttributes{Sid: u.User.Sid}
	r, _, e := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(tok), 0, 1, uintptr(unsafe.Pointer(&off)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&less)))
	if r == 0 {
		panic(e)
	}
	must(windows.DuplicateTokenEx(less, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &imp))
	open := func() error {
		n, _ := windows.UTF16PtrFromString(pipe)
		h, err := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		return err
	}
	plain := open()
	must(windows.SetThreadToken(nil, imp))
	err = open()
	windows.RevertToSelf()
	runtime.UnlockOSThread()
	check(plain == nil && err == windows.ERROR_ACCESS_DENIED, "without the right of this user (others, services without it): %v", err)
	c.Send(wire.End)
	c.Close()
}

type counters struct {
	cb, faults                                                   uint32
	peakWS, ws, qpp, qp, qpnp, qnp, pagefile, peakPagefile, priv uintptr
}

func memory(w watch) (ws, priv float64) {
	var m counters
	m.cb = uint32(unsafe.Sizeof(m))
	r, _, e := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo").Call(uintptr(w.h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb))
	if r == 0 {
		panic(e)
	}
	return float64(m.ws) / (1 << 20), float64(m.priv) / (1 << 20)
}

// tick is in seconds, from the fine clock; time.Now goes in steps of half a millisecond here.
func tick() float64 {
	var n, f int64
	k := windows.NewLazySystemDLL("kernel32.dll")
	k.NewProc("QueryPerformanceCounter").Call(uintptr(unsafe.Pointer(&n)))
	k.NewProc("QueryPerformanceFrequency").Call(uintptr(unsafe.Pointer(&f)))
	return float64(n) / float64(f)
}

func startHolder(pipe string) *exec.Cmd {
	c := exec.Command(p("holder.exe"), "-pipe", pipe, "-grace", "60s")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	must(c.Start())
	return c
}

func start(c *wire.Conn, id uint32, args ...string) {
	c.JSON(wire.Start, wire.StartMsg{ID: id, Path: p("agent.exe"), Args: args, Env: os.Environ()})
	c.Send(wire.Attach, wire.Head(id, 0))
}

// 6: what it costs.
func cost() {
	st, _ := os.Stat(p("holder.exe"))
	note("file of the holder: %.1f MB", float64(st.Size())/(1<<20))
	var ds []float64
	for range 30 {
		pipe := pipeName()
		t := time.Now()
		h := startHolder(pipe)
		for {
			c, _, err := link(pipe)
			if err == nil {
				ds = append(ds, float64(time.Since(t).Microseconds())/1000)
				c.Send(wire.End)
				c.Close()
				break
			}
			time.Sleep(time.Millisecond)
		}
		h.Wait()
	}
	sort.Float64s(ds)
	note("from start to the first answer, 30 times: middle %.0f ms, slowest %.0f ms", ds[15], ds[29])

	pipe := pipeName()
	h := startHolder(pipe)
	var c *wire.Conn
	for c == nil {
		c, _, _ = link(pipe)
	}
	w := look(h.Process.Pid)
	time.Sleep(500 * time.Millisecond)
	ws, pr := memory(w)
	note("memory without an agent: %.1f MB in use, %.1f MB its own", ws, pr)
	for i := range 10 {
		start(c, uint32(i+1), "-echo")
		if i == 0 || i == 9 {
			time.Sleep(time.Second)
			ws, pr = memory(w)
			s := stats(c)
			note("memory with %d agents: %.1f MB in use, %.1f MB its own (Go: heap %.1f, stacks %.1f, all %.1f)", i+1, ws, pr, float64(s.Heap)/(1<<20), float64(s.Stacks)/(1<<20), float64(s.Sys)/(1<<20))
		}
	}

	// How long a line takes there and back.
	const turns = 3000
	line := append(bytes.Repeat([]byte{'x'}, 200), '\n')
	var to []float64
	var off uint64
	for i := range turns {
		t := tick()
		c.Send(wire.Input, wire.Head(1, uint64(i+1)), line)
		for got := 0; got < len(line); {
			k, b, err := wire.Read(c)
			must(err)
			if k == wire.Output {
				got += len(b) - 12
			}
		}
		to = append(to, (tick()-t)*1e6)
		off += uint64(len(line))
		c.Send(wire.Kept, wire.Head(1, off))
	}
	d := exec.Command(p("agent.exe"), "-echo")
	in, _ := d.StdinPipe()
	o, _ := d.StdoutPipe()
	must(d.Start())
	var direct []float64
	r := bufio.NewReader(o)
	for range turns {
		t := tick()
		in.Write(line)
		r.ReadBytes('\n')
		direct = append(direct, (tick()-t)*1e6)
	}
	in.Close()
	d.Wait()
	sort.Float64s(to)
	sort.Float64s(direct)
	note("a line there and back: %.0f µs through the holder, %.0f µs direct (slowest 1 in 100: %.0f and %.0f)", to[turns/2], direct[turns/2], to[turns*99/100], direct[turns*99/100])

	const bulk = 300 << 20
	arg := fmt.Sprint(bulk)
	t := time.Now()
	start(c, 20, "-bulk", arg)
	seen := uint64(0)
	for {
		k, b, err := wire.Read(c)
		must(err)
		if k == wire.Output {
			seen += uint64(len(b) - 12)
			c.Send(wire.Kept, wire.Head(20, seen))
		} else if k == wire.Exit {
			break
		}
	}
	through := float64(seen) / (1 << 20) / time.Since(t).Seconds()
	d = exec.Command(p("agent.exe"), "-bulk", arg)
	o, _ = d.StdoutPipe()
	t = time.Now()
	must(d.Start())
	n, _ := io.Copy(io.Discard, o)
	d.Wait()
	note("output at full speed: %.0f MB/s through the holder, %.0f MB/s direct (%d bytes, %v)", through, float64(n)/(1<<20)/time.Since(t).Seconds(), seen, seen == uint64(n))
	ws, pr = memory(w)
	note("memory after that: %.1f MB in use, %.1f MB its own", ws, pr)
	time.Sleep(3 * time.Second)
	c.Send(wire.End)
	c.Close()
	h.Wait()
}
