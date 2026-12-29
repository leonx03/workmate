package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// runs keeps the own servers that Workmate started. They go on when the app
// stops, because loading a large model takes minutes.
type runs struct {
	busy sync.Mutex // held while one starts or stops
	// using is held for reading from the look whether a model is on until its message is among those
	// that are made ready. So none is stopped in between for the end of a private thread.
	using sync.RWMutex
	mu    sync.Mutex
	path  string
	all   map[string]proc // by account
	now   map[string]string
	bad   map[string]string // why one is not on
}

type proc struct {
	PID  int   `json:"pid"`
	Born int64 `json:"born"`

	Private bool `json:"private,omitempty"` // a private thread used it, so the end of one can stop it
	Ended   bool `json:"ended,omitempty"`   // since then one ended
}

func (p proc) alive() bool { return p.PID > 0 && p.Born != 0 && born(p.PID) == p.Born }

func (r *runs) open(path string) {
	r.path, r.all, r.now, r.bad = path, map[string]proc{}, map[string]string{}, map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &r.all)
	}
	if r.all == nil {
		r.all = map[string]proc{}
	}
}

func (r *runs) keep(id string, p proc) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p.PID == 0 {
		delete(r.all, id)
	} else {
		r.all[id] = p
	}
	return r.save()
}

func (r *runs) save() error {
	b, err := json.Marshal(r.all)
	if err != nil {
		return err
	}
	return store.WriteFile(r.path, b)
}

// private notes that a private thread uses a server that Workmate started, or that it does not go
// off for that any more. If the disk does not take it, a crash can leave that server on.
func (r *runs) private(id string, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, there := r.all[id]; there && p.Private != on {
		p.Private, p.Ended = on, false
		r.all[id] = p
		r.save()
	}
}

// ends notes that a private thread ended. It does not say which model that had, and it can be any.
func (r *runs) ends() {
	r.mu.Lock()
	defer r.mu.Unlock()
	news := false
	for id, p := range r.all {
		if p.Private && !p.Ended {
			p.Ended, news = true, true
			r.all[id] = p
		}
	}
	if news {
		r.save()
	}
}

// ended are the accounts whose server can go off now, after the end of a private thread.
func (r *runs) ended() (list []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, p := range r.all {
		if p.Ended {
			list = append(list, id)
		}
	}
	slices.Sort(list)
	return list
}

func (r *runs) get(id string) proc {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.all[id]
}

func (r *runs) ours(id string) bool { return r.get(id).alive() }

func (r *runs) state(id string) (state, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now[id] == "" {
		return wire.RunsOff, r.bad[id]
	}
	return r.now[id], r.bad[id]
}

func (r *runs) set(id, state, problem string) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed = r.now[id] != state || r.bad[id] != problem
	r.now[id], r.bad[id] = state, problem
	return changed
}

// start is what the window shows about how a server starts.
type start struct {
	File    string `json:"file"`
	Args    string `json:"args"`
	Changed bool   `json:"changed"` // since the person chose it
}

func (a *App) starts() map[string]start {
	out := map[string]start{}
	for _, x := range a.Config().Accounts {
		if x.Start != "" {
			sum, err := sumOfFile(x.Start)
			out[x.ID] = start{File: x.Start, Args: x.Args, Changed: err != nil || sum != x.Sum}
		}
	}
	return out
}

func sumOfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) accountOf(id string) (agent.Account, error) {
	list := a.Config().Accounts
	i := slices.IndexFunc(list, func(x agent.Account) bool { return x.ID == id && x.Kind == wire.Own })
	if i < 0 {
		return agent.Account{}, errors.New("this account has no server of your own")
	}
	return list[i], nil
}

// SetStart chooses what starts the server of an account. Without a file only
// the arguments change. It is for the window alone: what is chosen here runs
// with all rights of the person, also when a phone says so.
func (a *App) SetStart(id, file, args string) error {
	a.runs.busy.Lock()
	defer a.runs.busy.Unlock()
	x, err := a.accountOf(id)
	if err != nil {
		return err
	}
	if file != "" {
		if !filepath.IsAbs(file) {
			return errors.New("choose a file on this computer")
		}
		if x.Sum, err = sumOfFile(file); err != nil {
			return err
		}
		x.Start = file
	}
	if x.Start == "" {
		return errors.New("choose the file that starts this server first")
	}
	x.Args = strings.Join(strings.Fields(args), " ")
	return a.setStart(x)
}

// ForgetStart takes back what SetStart chose.
func (a *App) ForgetStart(id string) error {
	a.runs.busy.Lock()
	defer a.runs.busy.Unlock()
	x, err := a.accountOf(id)
	if err != nil {
		return err
	}
	if a.runs.ours(id) {
		return errors.New("Workmate runs this server; stop it first")
	}
	x.Start, x.Args, x.Sum = "", "", ""
	return a.setStart(x)
}

func (a *App) setStart(x agent.Account) error {
	if x.Start != "" {
		a.lookAtServer(context.Background(), x)
	}
	return a.change(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		for i := range c.Accounts {
			if c.Accounts[i].ID == x.ID {
				c.Accounts[i].Start, c.Accounts[i].Args, c.Accounts[i].Sum = x.Start, x.Args, x.Sum
			}
		}
	})
}

// RunServer starts or stops the server of an account.
func (a *App) RunServer(id string, on bool) error {
	a.runs.busy.Lock()
	defer a.runs.busy.Unlock()
	x, err := a.accountOf(id)
	if err != nil {
		return err
	}
	if x.Start == "" {
		return errors.New("choose the file that starts this server first")
	}
	if on {
		err = a.startServer(x)
	} else {
		err = a.stopServer(x)
	}
	if err != nil {
		state, _ := a.runs.state(id)
		a.runs.set(id, state, err.Error())
	}
	a.tellAccounts(context.Background())
	return err
}

func (a *App) startServer(x agent.Account) error {
	if a.runs.ours(x.ID) || answering(context.Background(), x.URL) != "" {
		a.lookAtServer(context.Background(), x)
		return nil // it runs already
	}
	sum, err := sumOfFile(x.Start)
	if err != nil {
		return fmt.Errorf("the file that starts it cannot be read: %w", err)
	}
	if sum != x.Sum {
		// An agent can write files. What it changed must not start by itself.
		return errors.New("the file that starts it was changed since you chose it. Look at it, and choose it again in the Workmate window on that computer")
	}
	c := starter(x.Start, strings.Fields(x.Args))
	c.Dir = filepath.Dir(x.Start)
	// What it writes goes nowhere: it could hold a part of a conversation.
	alone(c)
	if err := c.Start(); err != nil {
		return fmt.Errorf("it did not start: %w", err)
	}
	p := proc{PID: c.Process.Pid, Born: born(c.Process.Pid)}
	go c.Wait()
	if err := a.runs.keep(x.ID, p); err != nil {
		stopTree(p.PID)
		return err
	}
	a.runs.set(x.ID, wire.RunsStarting, "")
	return nil
}

func (a *App) stopServer(x agent.Account) error {
	p := a.runs.get(x.ID)
	if !p.alive() {
		if answering(context.Background(), x.URL) != "" {
			return errors.New("Workmate did not start this server, so stop it where you started it")
		}
	} else {
		stopTree(p.PID)
		for range 50 {
			if !p.alive() {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if p.alive() {
			return errors.New("it does not stop")
		}
	}
	a.runs.set(x.ID, wire.RunsOff, "")
	return a.runs.keep(x.ID, proc{})
}

// starter makes the command for a script or program. A script gets the program
// that a person would start it with.
func starter(file string, args []string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".ps1":
		shell := "pwsh"
		if runtime.GOOS == "windows" {
			shell = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		}
		return exec.Command(shell, append([]string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file}, args...)...)
	case ".sh":
		return exec.Command("sh", append([]string{file}, args...)...)
	}
	return exec.Command(file, args...)
}

var plainly = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}

// answering says how the server at an address is: on, starting, or nothing if
// nobody answers. llama.cpp says 503 while it loads; a server that does not
// know the question is there too.
func answering(ctx context.Context, url string) string {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/health", nil)
	if err != nil {
		return ""
	}
	resp, err := plainly.Do(r)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusServiceUnavailable {
		return wire.RunsStarting
	}
	return wire.RunsOn
}

// lookAtServer brings the state of a server up to date, and says whether that
// changed.
func (a *App) lookAtServer(ctx context.Context, x agent.Account) bool {
	p := a.runs.get(x.ID)
	state, ours := answering(ctx, x.URL), p.alive()
	was, problem := a.runs.state(x.ID)
	switch {
	case state == wire.RunsOn && !ours:
		state, problem = wire.RunsOutside, ""
	case state != "":
		problem = ""
	case ours:
		state, problem = wire.RunsStarting, ""
	default:
		state = wire.RunsOff
		if p.PID != 0 {
			problem = "It stopped by itself. Start its file by hand once to see why."
			a.runs.keep(x.ID, proc{})
		}
	}
	if !a.runs.set(x.ID, state, problem) {
		return false
	}
	if on := func(s string) bool { return s == wire.RunsOn || s == wire.RunsOutside }; on(state) && !on(was) {
		a.readUsage(ctx, x) // only now it can say which models it has
	}
	return true
}

func (a *App) watchRuns(ctx context.Context) {
	for ; ctx.Err() == nil; pause(ctx, 3*time.Second) {
		changed := false
		for _, x := range a.Config().Accounts {
			if x.Start == "" || !a.runs.busy.TryLock() {
				continue
			}
			changed = a.lookAtServer(ctx, x) || changed
			a.runs.busy.Unlock()
		}
		if changed {
			a.tellAccounts(ctx)
		}
	}
}

// answers refuses a message to a model that is off, which would otherwise fail
// after a long wait.
func (a *App) answers(x agent.Account) error {
	if x.Start == "" {
		return nil
	}
	switch state, _ := a.runs.state(x.ID); state {
	case wire.RunsOff:
		return errors.New("the model is off. Start it, and send your message again")
	case wire.RunsStarting:
		return errors.New("the model is still starting. Send your message again when it is ready")
	}
	return nil
}

var (
	portIn = regexp.MustCompile(`--port[ =]+"?(\d{2,5})\b`)
	keyIn  = regexp.MustCompile(`(?i)[\w.$:{}\\/-]*key[\w-]*\.txt`)
	ahead  = regexp.MustCompile(`^(\$\{?\w+\}?|\.)[\\/]`) // a variable for the folder of the script itself
)

// guess reads in a script where its server will listen and which key that
// wants, so that a person does not have to copy those. The key is in a file
// beside the script.
func guess(file string) (url, key string) {
	info, err := os.Stat(file)
	if err != nil || info.Size() > 1<<20 {
		return "", ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", ""
	}
	if m := portIn.FindSubmatch(b); m != nil {
		url = "http://127.0.0.1:" + string(m[1])
	}
	for _, m := range keyIn.FindAll(b, 20) {
		p := filepath.FromSlash(strings.ReplaceAll(ahead.ReplaceAllString(string(m), ""), `\`, "/"))
		if !filepath.IsLocal(p) {
			continue
		}
		p = filepath.Join(filepath.Dir(file), p)
		if info, err := os.Stat(p); err != nil || info.Size() > 4<<10 {
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			if f := strings.Fields(string(b)); len(f) > 0 {
				return url, strings.TrimPrefix(f[0], "\ufeff")
			}
		}
	}
	return url, ""
}

// AddServer adds an account for a server that the given file starts.
func (a *App) AddServer(ctx context.Context, x agent.Account, file string) error {
	url, key := guess(file)
	if x.URL = strings.TrimSpace(x.URL); x.URL == "" {
		x.URL = url
	}
	if x.Key == "" {
		x.Key = key
	}
	if x.URL == "" {
		return errors.New("this file does not say on which port the server listens; fill in the address and choose it again")
	}
	args := x.Args
	id, err := a.AddAccount(ctx, x)
	if err != nil {
		return err
	}
	return a.SetStart(id, file, args)
}
