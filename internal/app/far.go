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
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	runTime   = 10 * time.Minute // for a command that gives its output
	runOutput = 32 << 10         // of that output; the end counts
	startTime = 2 * time.Second  // how long to see whether something starts
	lostTime  = 5 * time.Minute  // without the server
)

// ---- The computer that runs the session ----

var computerTool = agent.Tool{Name: "use_computer", Description: "Uses a computer of the user outside your own files: another one, or the one you run on. Only when the user wants something there. list: which computers can be used now. look: reads a text file or lists a folder. get: copies a file to the shared files, from where shared_files takes it. run: runs a command and gives its output, within 10 minutes. start: starts a program that goes on. The user approves each place that you look in once, and each run and start.",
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
	b, err := json.Marshal(wire.Far{Session: session, To: q.Computer, Do: q.Do, Path: q.Path, Command: q.Command, Reason: line(q.Reason)})
	if err != nil {
		return err.Error(), false
	}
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
	turn  map[string]*sync.Mutex
}

type far struct {
	wire.Far
	stop   context.CancelFunc
	asks   bool
	answer chan bool
}

func (f *fars) doing() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, slices.Collect(maps.Keys(f.all))...)
}

// SetFar lets sessions ask things of this computer, or not any more.
func (a *App) SetFar(on bool) error {
	err := a.change(func(c *Config) { c.Far = on })
	if err == nil && !on {
		f := &a.fars
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, x := range f.all {
			x.stop()
		}
		f.reads = nil
	}
	return err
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
)

func (a *App) farDo(ctx context.Context, x *far) (string, error) {
	if !a.Config().Far {
		return "", errFarOff
	}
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
	// Two requests at once ask one question.
	f := &a.fars
	f.mu.Lock()
	if f.turn == nil {
		f.turn = map[string]*sync.Mutex{}
	}
	if f.turn[x.Session] == nil {
		f.turn[x.Session] = &sync.Mutex{}
	}
	turn := f.turn[x.Session]
	f.mu.Unlock()
	turn.Lock()
	defer turn.Unlock()
	f.mu.Lock()
	known := slices.ContainsFunc(f.reads[x.Session], func(p string) bool { return within(p, real) })
	f.mu.Unlock()
	if known {
		return real, nil
	}
	if !a.farAsk(ctx, x, "Read", real, "read: "+real, "After a yes this session may read this, and all that is below it, and copy files from it to its shared files, until Workmate stops on this computer. Sign-ins and keys stay closed. The model, and who runs it, sees what it reads.") {
		return "", errRefused
	}
	if now, err := realPath(path); err != nil || now != real || shut(a.closed(), now) || a.farNever(x, now) || !a.Config().Far {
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

// farAsk asks a person, in the session, and waits. All words but the reason are
// those of this computer and the server.
func (a *App) farAsk(ctx context.Context, x *far, tool, text, what, about string) bool {
	detail := "on: " + a.Config().Name + "\n" + what + "\n\n" + x.For + "\n\n" + about
	if why := line(x.Reason); why != "" {
		detail += "\n\nThe agent says: " + why
	}
	a.fars.mu.Lock()
	x.asks = true
	a.fars.mu.Unlock()
	if a.step(ctx, x.ID, wire.FarStep{Do: "ask", ID: "1", Tool: tool, Text: text, Detail: detail}) != nil {
		return false
	}
	select {
	case ok := <-x.answer:
		return ok && ctx.Err() == nil
	case <-ctx.Done():
		return false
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
		return err == nil && a.farNever(x, real)
	}
	if never() {
		return "", errFarNever
	}
	tool, about := "Run", "This runs with all your rights on this computer and reaches everything there. The session gets the output."
	if x.Do == wire.FarStart {
		tool, about = "Start", "This runs with all your rights on this computer and reaches everything there. It goes on when the session ends; stop it there yourself."
	}
	if !a.farAsk(ctx, x, tool, x.Command, strings.ToLower(tool)+": "+x.Command+"\nin: "+dir, about) {
		return "", errRefused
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
