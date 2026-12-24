package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	runTime   = 10 * time.Minute // for a command that gives its output
	runOutput = 32 << 10         // of that output; the end counts
	startTime = 2 * time.Second  // how long to see whether something starts
	lostTime  = 5 * time.Minute  // without the server
)

// ---- The computer that runs the session ----

var computerTool = agent.Tool{Name: "use_computer", Description: "Uses a computer of the user outside your own files: another one, or the one you run on. Only when the user wants something there. list: which computers can be used now. look: reads a text file or lists a folder. get: copies a file to the shared files, from where shared_files takes it. run: runs a command and gives its output, within 10 minutes. start: starts a program that goes on. The user approves each place that you look in once, and each run and start, unless they chose for this folder that you go on by yourself.",
	Input: map[string]any{"type": "object", "required": []string{"do"}, "properties": map[string]any{
		"do":       map[string]any{"type": "string", "enum": []string{"list", wire.FarLook, wire.FarGet, wire.FarRun, wire.FarStart}},
		"computer": str("Its name, as list gives it."),
		"path":     str("Full path there; ~ is the home folder. For run and start: the folder to work in, which is the home folder if you leave it out."),
		"command":  str("For run and start: PowerShell on windows, sh elsewhere."),
		"reason":   str("Why, in one sentence for the user."),
	}}}

// useComputer passes a request on and waits for how it ends. The computer that
// it is for decides, and asks.
func (a *App) useComputer(session string, w work, input json.RawMessage) (string, bool) {
	var q struct{ Do, Computer, Path, Command, Reason string }
	if json.Unmarshal(input, &q) != nil {
		return "unreadable input", false
	}
	if q.Do == wire.FarRun || q.Do == wire.FarStart {
		f := rights.Around(a.Config().Folders, w.Folder)
		if f == nil || rights.Least(rights.Of(f, w.Account).Run, rights.Of(f, w.Account).Write) == wire.No {
			return "This account may not run commands in this folder, so it may not do that elsewhere either.", false
		}
	}
	it := wire.Far{Session: session, To: q.Computer, Do: q.Do, Path: q.Path, Command: q.Command, Reason: line(q.Reason)}
	b, err := json.Marshal(it)
	if err != nil {
		return err.Error(), false
	}
	defer a.fars.sent(it)()
	var got struct {
		ID, Text string
		OK       bool
	}
	ask := func(method, path string, body []byte) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), silence)
		defer cancel()
		resp, code, err := a.fetch(ctx, method, path, bytes.NewReader(body))
		if err != nil || code == http.StatusNoContent {
			return code, err
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			return 0, err
		}
		return code, nil
	}
	if _, err := ask(http.MethodPost, "/api/app/far", b); err != nil {
		return err.Error(), false
	}
	if q.Do == "list" {
		return got.Text, true
	}
	for last := time.Now(); ; {
		code, err := ask(http.MethodGet, "/api/app/far/"+got.ID, nil)
		switch {
		case err == nil && code == http.StatusOK:
			return got.Text, got.OK
		case err == nil:
			last = time.Now()
		case code >= 400 && code < 500:
			return err.Error(), false
		case time.Since(last) > lostTime:
			return "The server cannot be reached, so nobody knows how this ended.", false
		default:
			pause(context.Background(), time.Second)
		}
	}
}

// ---- The computer that it is for ----

// fars is what sessions asked of this computer.
type fars struct {
	mu    sync.Mutex
	all   map[string]*far
	reads map[string][]string // by session, where a person let it read
	stays map[string]string   // by session, the account and model that a person did not let out of the sandbox
	turn  map[string]*sync.Mutex
	own   []*wire.Far // that sessions on this computer wait for, to any computer
}

type far struct {
	wire.Far
	stop   context.CancelFunc
	here   bool // a session on this computer asked it
	asks   bool
	answer chan bool
}

func (f *fars) doing() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, slices.Collect(maps.Keys(f.all))...)
}

// sent keeps what a session here asks, for as long as it waits.
func (f *fars) sent(q wire.Far) (over func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.own = append(f.own, &q)
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.own = slices.DeleteFunc(f.own, func(p *wire.Far) bool { return p == &q })
	}
}

// fromHere reports whether a session on this computer asked exactly this. The
// name of a session is not enough: it can have moved to another computer. Each
// request counts once.
func (f *fars) fromHere(q wire.Far) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.own, func(p *wire.Far) bool {
		return p.Session == q.Session && p.To == q.To && p.Do == q.Do && p.Path == q.Path && p.Command == q.Command
	})
	if i >= 0 {
		f.own = slices.Delete(f.own, i, i+1)
	}
	return i >= 0
}

// one lets the requests of a session go one by one, so that two at once ask
// one question.
func (f *fars) one(session string) (next func()) {
	f.mu.Lock()
	if f.turn == nil {
		f.turn = map[string]*sync.Mutex{}
	}
	if f.turn[session] == nil {
		f.turn[session] = &sync.Mutex{}
	}
	turn := f.turn[session]
	f.mu.Unlock()
	turn.Lock()
	return turn.Unlock
}

// SetFar lets sessions ask things of this computer, or not any more.
func (a *App) SetFar(on bool) error {
	if on && a.mode() == wire.ModeSandbox {
		return errors.New("on this computer agents only work in the sandbox; that is the first choice in Settings")
	}
	err := a.change(func(c *Config) { c.Far = on })
	if err == nil {
		a.farChanged(on)
	}
	return err
}

// farChanged stops what is busy when sessions may not use this computer any more.
func (a *App) farChanged(on bool) {
	if !on {
		f := &a.fars
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, x := range f.all {
			x.stop()
		}
		f.reads, f.stays = nil, nil
	}
}

// far takes the commands of the server about this, and reports whether it was
// one.
func (a *App) far(life context.Context, c wire.Command) bool {
	f := &a.fars
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.all[c.ID]
	switch c.Type {
	case wire.FarDo:
		if x != nil || c.Far == nil || c.Far.ID != c.ID || !goodID.MatchString(c.ID) {
			return true
		}
		ctx, stop := context.WithCancel(life)
		x = &far{Far: *c.Far, stop: stop, answer: make(chan bool, 1)}
		if f.all == nil {
			f.all = map[string]*far{}
		}
		f.all[c.ID] = x
		go a.carryOut(ctx, x)
	case wire.FarAnswer:
		if x != nil {
			x.give(c.OK)
		}
	case wire.FarStop:
		if x != nil {
			x.stop()
		}
	default:
		return false
	}
	return true
}

// give passes the answer on, if there is a question. The caller holds the lock.
func (x *far) give(ok bool) {
	if x.asks {
		x.asks = false
		x.answer <- ok
	}
}

// farWindow answers in the window of this computer what a session asks of it.
func (a *App) farWindow(ctx context.Context, session, ask string, ok bool) bool {
	id, _ := strings.CutPrefix(ask, "far-")
	id, _ = strings.CutSuffix(id, "-1")
	a.fars.mu.Lock()
	x := a.fars.all[id]
	open := x != nil && x.asks && x.Session == session
	a.fars.mu.Unlock()
	if !open || a.step(ctx, id, wire.FarStep{Do: "answer", ID: "1", OK: ok}) != nil {
		return false
	}
	a.fars.mu.Lock()
	defer a.fars.mu.Unlock()
	x.give(ok)
	return true
}

var errNobody = errors.New("nobody waits for this any more")

// step tells the server how it goes, until that has it.
func (a *App) step(ctx context.Context, id string, s wire.FarStep) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	for {
		short, cancel := context.WithTimeout(ctx, silence)
		resp, code, err := a.fetch(short, http.MethodPost, "/api/app/far/"+id+"/step", bytes.NewReader(b))
		if err == nil {
			resp.Body.Close()
		}
		cancel()
		switch {
		case err == nil:
			return nil
		case code >= 400 && code < 500:
			return errNobody
		case ctx.Err() != nil:
			return ctx.Err()
		}
		pause(ctx, time.Second)
	}
}

// carryOut does what a session asked. Before anything happens the server knows
// that it began, so that it is never done twice.
func (a *App) carryOut(ctx context.Context, x *far) {
	defer func() {
		x.stop()
		a.fars.mu.Lock()
		delete(a.fars.all, x.ID)
		a.fars.mu.Unlock()
	}()
	if a.step(ctx, x.ID, wire.FarStep{Do: "take"}) != nil {
		return
	}
	text, err := a.farDo(ctx, x)
	if err != nil {
		text = strings.TrimSpace(text + "\n" + err.Error())
	}
	// Also after a stop: the server then does not wait for it.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), lostTime)
	defer cancel()
	a.step(end, x.ID, wire.FarStep{Do: "done", Text: text, OK: err == nil})
}

var (
	errFarOff   = errors.New("the user does not let sessions use this computer")
	errFarNever = errors.New("the user decided that this model may never work there")
	errRefused  = errors.New("The user did not allow this. Do not ask it again unless they say so.")
	errStays    = errors.New("The user did not let this session leave the sandbox, so it does not work on this computer. That counts for the whole session: do not try again, and do it in the sandbox or tell the user what you need. They can take this back by switching Use from sessions off and on again, in Workmate on this computer.")
	errOther    = errors.New("the rights of this session changed while the user was asked; nothing was done")
)

func (a *App) farDo(ctx context.Context, x *far) (string, error) {
	if !a.Config().Far {
		return "", errFarOff
	}
	x.here = a.fars.fromHere(x.Far)
	switch x.Do {
	case wire.FarLook, wire.FarGet:
		real, err := a.farRead(ctx, x)
		if err != nil {
			return "", err
		}
		if x.Do == wire.FarLook {
			return peek(real)
		}
		return a.farSend(ctx, x, real)
	case wire.FarRun, wire.FarStart:
		return a.farRun(ctx, x)
	}
	return "", errors.New("this version of Workmate does not know that request")
}

func (a *App) farPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[1:])
	}
	if !filepath.IsAbs(path) || runtime.GOOS == "windows" && strings.HasPrefix(filepath.ToSlash(path), "//") {
		return "", errors.New("give the full path on that computer")
	}
	return path, nil
}

// farRead checks where a session wants to read, and asks once for each place.
func (a *App) farRead(ctx context.Context, x *far) (string, error) {
	path, err := a.farPath(x.Path)
	if err != nil {
		return "", err
	}
	// Before the answer the session hears nothing about what is there.
	real, err := realPath(path)
	if err != nil {
		real = filepath.Clean(path)
	}
	if shut(a.closed(), real) {
		return "", errors.New("this holds sign-ins or keys, and stays closed")
	}
	if a.farNever(x, real) {
		return "", errFarNever
	}
	f := &a.fars
	defer f.one(x.Session)()
	same := func() bool {
		now, err := realPath(path)
		return err == nil && now == real && !shut(a.closed(), now) && !a.farNever(x, now)
	}
	if free, err := a.farFree(ctx, x, "read: "+real, same); err != nil {
		return "", err
	} else if free {
		return real, nil
	}
	f.mu.Lock()
	known := slices.ContainsFunc(f.reads[x.Session], func(p string) bool { return within(p, real) })
	f.mu.Unlock()
	if known {
		return real, nil
	}
	if err := a.farAsk(ctx, x, "Read", real, "read: "+real, "After a yes this session may read this, and all that is below it, and copy files from it to its shared files, until Workmate stops on this computer. Sign-ins and keys stay closed. The model, and who runs it, sees what it reads."); err != nil {
		return "", err
	}
	if !same() || !a.Config().Far {
		return "", errors.New("this is not there, or it is not what the user was asked about")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads == nil {
		f.reads = map[string][]string{}
	}
	f.reads[x.Session] = append(f.reads[x.Session], real)
	return real, nil
}

// farNever reports whether the model that asks may never work in a linked
// folder of this computer. The accounts of the computers go by their names.
func (a *App) farNever(x *far, real string) bool {
	return slices.ContainsFunc(a.accounts(), func(y wire.Account) bool {
		return y.Kind == x.Kind && strings.EqualFold(y.Name, x.Account) && never(a.Config().Folders, real, y.ID, rights.Real(&y, x.Model))
	})
}

// farOpen returns the session that asks, if the questions about commands
// directly on this computer are switched off for it: it runs here, and its
// account may do everything in its folder without one. The rights are those of
// this moment. It also returns the folder that they are of.
func (a *App) farOpen(x *far) (w work, folder string, ok bool) {
	cfg := a.Config()
	w = a.works.get(x.Session)
	f := rights.Around(cfg.Folders, w.Folder)
	if !x.here || !cfg.Far || f == nil || !f.Direct || may(cfg.Folders, w) != nil {
		return w, "", false
	}
	return w, f.Path, freeIn(f, w.Account)
}

// farFree reports whether a step goes on without a question of its own. A
// session in the sandbox first asks, once, whether it may leave that. fits says
// whether this step is one that the switch is about. The caller has the turn of
// the session.
func (a *App) farFree(ctx context.Context, x *far, what string, fits func() bool) (bool, error) {
	w, folder, ok := a.farOpen(x)
	if !ok {
		return false, nil
	}
	f, who, boxed := &a.fars, w.Account+" "+w.Real, w.Place != wire.Direct
	f.mu.Lock()
	stays := boxed && f.stays[x.Session] == who
	f.mu.Unlock()
	if stays {
		return false, errStays
	}
	if !fits() {
		return false, nil
	}
	if boxed && w.Out != who {
		asks := "a release to production, for a folder with a rule of its own, and for a merge or a push to the main branch until you choose Always for that project"
		if a.mayPush(w) != wire.Yes {
			asks = "a release to production, for a folder with a rule of its own, and for pushing or merging, as pushing is not on yes"
		}
		err := a.farAsk(ctx, x, "Leave", "leave the sandbox", "There is no wall on this computer: this session leaves the sandbox and works there with all your rights.\n\nIt begins with\n"+what,
			"A yes counts for the whole session: after it, this session runs and starts commands here and reads and sends files, without asking again. It reaches everything there, and nobody looks first. "+
				"Workmate still asks for "+asks+". The yes ends with the session, or when its account or model changes. After a no it does not ask this again.")
		if err == errRefused {
			f.mu.Lock()
			if f.stays == nil {
				f.stays = map[string]string{}
			}
			f.stays[x.Session] = who
			f.mu.Unlock()
			return false, errStays
		} else if err != nil {
			return false, err
		}
		a.works.change(x.Session, func(w2 *work) {
			if w2.Account == w.Account && w2.Real == w.Real {
				w2.Out = who
			}
		})
		// One request asks once, so there is no second question here.
		if now, _, ok := a.farOpen(x); !ok || now.Out != who || now.Account != w.Account || now.Real != w.Real || !fits() {
			return false, errOther
		}
	}
	why := "Commands directly on the computer go on by themselves for " + a.accountName(w.Account) + " in " + folder + "."
	if boxed {
		why += " A person let this session leave the sandbox."
	}
	id, now := store.NewID(), time.Now().UnixMilli()
	// What cannot be written down does not happen.
	if err := a.record(x.Session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: "let this go on without a question: " + x.Do, Detail: what, At: now}); err != nil {
		return false, err
	}
	return true, a.record(x.Session, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: why, At: now})
}

// farAsk asks a person, in the session, and waits. Without a yes it returns
// errRefused, or another error if nobody answered. All words but the reason are
// those of this computer and the server. A request can ask only once.
func (a *App) farAsk(ctx context.Context, x *far, tool, text, what, about string) error {
	detail := "on: " + a.Config().Name + "\n" + what + "\n\n" + x.For + "\n\n" + about
	if why := line(x.Reason); why != "" {
		detail += "\n\nThe agent says: " + why
	}
	a.fars.mu.Lock()
	x.asks = true
	a.fars.mu.Unlock()
	if err := a.step(ctx, x.ID, wire.FarStep{Do: "ask", ID: "1", Tool: tool, Text: text, Detail: detail}); err != nil {
		return err
	}
	select {
	case ok := <-x.answer:
		if !ok {
			return errRefused
		}
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// farSend copies a file to the shared files of the session that asked.
func (a *App) farSend(ctx context.Context, x *far, path string) (string, error) {
	f, err := openFile(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(ctx, fileTime)
	defer cancel()
	resp, _, err := a.fetch(ctx, http.MethodPost, "/api/app/far/"+x.ID+"/file?name="+url.QueryEscape(filepath.Base(path)), f)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var got wire.File
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return "", err
	}
	return "It is in the shared files as " + got.Name + ".", nil
}

// farPlain reports whether a command is one that the switch is about. As in a
// session directly on the computer, it is not if it looks as if it pushes or
// merges without a yes for pushing, or goes to GitHub from a folder that stays
// away from it. Nor is it if it asks for another reason; see holds. A command
// can hide that; there is no wall.
func (a *App) farPlain(x *far, dir string) bool {
	w := a.works.get(x.Session)
	real, err := realPath(dir)
	return err == nil && !a.farNever(x, real) &&
		!(stays(a.Config().Folders, w) && kinds.GitHub(x.Command)) &&
		a.plain(x, w, real)
}

func (a *App) plain(x *far, w work, dir string) bool {
	why, _ := a.holds(x.Session, w.outside(), farAct(x, dir))
	return why == ""
}

// outside is a session as it is where it leaves the sandbox for this computer.
func (w work) outside() work {
	w.Place = wire.Direct
	return w
}

func farAct(x *far, dir string) agent.Action {
	return agent.Action{What: wire.Run, Command: x.Command, Power: runtime.GOOS == "windows", Dir: dir}
}

func (a *App) farRun(ctx context.Context, x *far) (string, error) {
	if strings.TrimSpace(x.Command) == "" {
		return "", errors.New("say which command")
	}
	if x.Path == "" {
		x.Path = "~"
	}
	dir, err := a.farPath(x.Path)
	if err != nil {
		return "", err
	}
	never := func() bool {
		real, err := realPath(dir)
		if err != nil {
			return false
		}
		home, _ := os.UserHomeDir()
		return a.farNever(x, real) || slices.ContainsFunc(kinds.Named(x.Command, kinds.Where{Power: runtime.GOOS == "windows", Dir: real, Home: home}), func(p string) bool {
			if at, err := realPath(p); err == nil {
				p = at
			}
			return a.farNever(x, p)
		})
	}
	if never() {
		return "", errFarNever
	}
	tool, about := "Run", "This runs with all your rights on this computer and reaches everything there. The session gets the output."
	if x.Do == wire.FarStart {
		tool, about = "Start", "This runs with all your rights on this computer and reaches everything there. It goes on when the session ends; stop it there yourself."
	}
	what, free := strings.ToLower(tool)+": "+x.Command+"\nin: "+dir, false
	if w, _, open := a.farOpen(x); open {
		if to, _ := a.named(w.outside(), farAct(x, dir)); to == wire.No {
			return "", errFarNever
		}
		next := a.fars.one(x.Session)
		free, err = a.farFree(ctx, x, what, func() bool { return a.farPlain(x, dir) })
		next()
		if err != nil {
			return "", err
		}
	}
	if !free {
		if err := a.farAsk(ctx, x, tool, x.Command, what, about); err != nil {
			return "", err
		}
	}
	if !a.Config().Far {
		return "", errFarOff
	}
	if never() {
		return "", errFarNever
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", errors.New("there is no folder " + dir + " on that computer")
	}
	if x.Do == wire.FarStart {
		c := shell(context.WithoutCancel(ctx), x.Command)
		c.Dir = dir
		alone(c)
		if err := c.Start(); err != nil {
			return "", err
		}
		end := make(chan error, 1)
		go func() { end <- c.Wait() }()
		select {
		case err := <-end:
			if err != nil {
				return "", fmt.Errorf("it stopped at once: %w", err)
			}
			return "Started. The command itself is finished; a program that it opened goes on.", nil
		case <-time.After(startTime):
			return fmt.Sprintf("Started, and it runs as process %d.", c.Process.Pid), nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, runTime)
	defer cancel()
	c := shell(ctx, x.Command)
	c.Dir = dir
	alone(c)
	c.Cancel = func() error { stopAll(c); return nil }
	c.WaitDelay = 5 * time.Second
	out := &lastOf{most: runOutput}
	c.Stdout, c.Stderr = out, out
	err = c.Run()
	text := out.String()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = errors.New("stopped after 10 minutes")
	case errors.Is(err, exec.ErrWaitDelay):
		err = nil // it is finished; something that it started still holds its output
	case err != nil:
		err = fmt.Errorf("the command failed: %w", err)
	case text == "":
		text = "(no output)"
	}
	return text, err
}

func shell(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; "+command)
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

// lastOf keeps the end of what is written to it.
type lastOf struct {
	mu   sync.Mutex
	most int
	buf  []byte
	cut  bool
}

func (l *lastOf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if n := len(l.buf) - l.most; n > 0 {
		l.buf, l.cut = append([]byte(nil), l.buf[n:]...), true
	}
	return len(p), nil
}

func (l *lastOf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.ToValidUTF8(string(l.buf), "")
	if l.cut {
		s = "… (the beginning is left out)\n" + s
	}
	return s
}
