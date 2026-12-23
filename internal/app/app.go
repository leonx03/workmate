// Package app is what the Workmate app does, without its window: it connects
// out to the server and runs agents in the linked folder.
package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const silence = 25 * time.Second

// Config is what the app remembers.
type Config struct {
	Server string `json:"server"` // name on the network
	Name   string `json:"name"`   // of this computer
	Folder string `json:"folder"`
	Key    string `json:"key"`

	Accounts []agent.Account `json:"accounts"`
}

// Options of the app.
type Options struct {
	Dir     string
	Version string
	Client  *http.Client // reaches the server by name
	Addrs   func() []string
	Agent   *agent.Host
	GitHub  *github.Client // empty means: with the sign-in on this computer
}

// App is one running app.
type App struct {
	opt    Options
	outbox *outbox

	mu     sync.Mutex
	cfg    Config
	link   string // how the connection is doing
	relink context.CancelFunc
	taken  map[string]bool // commands that were carried out
	lives  map[string]*liveFeed
	usage  map[string]wire.Account // by account
	stale  map[string]string       // by kind, why its agent could not be updated
	look   chan struct{}           // asks for a fresh look at the usage
	works  works
}

// States of the connection.
const (
	Connecting = "connecting"
	Waiting    = "waiting" // for approval
	Linked     = "linked"
)

// Open reads the settings in opt.Dir, and makes them at the first start.
func Open(opt Options) (*App, error) {
	if err := os.MkdirAll(opt.Dir, 0o700); err != nil {
		return nil, err
	}
	if opt.GitHub == nil {
		opt.GitHub = &github.Client{Token: git.GitHubToken}
	}
	a := &App{opt: opt, link: Connecting, taken: map[string]bool{}, lives: map[string]*liveFeed{}, usage: map[string]wire.Account{}, stale: map[string]string{}, look: make(chan struct{}, 1), relink: func() {}}
	b, err := os.ReadFile(filepath.Join(opt.Dir, "config.json"))
	if err == nil {
		err = json.Unmarshal(b, &a.cfg)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if len(a.cfg.Accounts) == 0 {
		a.cfg.Accounts = []agent.Account{{ID: "default", Name: "Claude", Kind: wire.Claude}}
	}
	if a.cfg.Key == "" {
		a.cfg.Key = store.NewID() + store.NewID()
		a.cfg.Server = "workmate"
		if a.cfg.Name, err = os.Hostname(); err != nil {
			a.cfg.Name = runtime.GOOS
		}
		if err := a.save(); err != nil {
			return nil, err
		}
	}
	if err := a.works.open(filepath.Join(opt.Dir, "work.json")); err != nil {
		return nil, err
	}
	if a.outbox, err = openOutbox(filepath.Join(opt.Dir, "outbox.jsonl")); err != nil {
		return nil, err
	}
	opt.Agent.Emit = func(session string, ev wire.Event) {
		a.outbox.add(session, ev)
		a.notice(session, ev)
		if ev.Kind == wire.Done {
			a.lookAtUsage()
		}
	}
	return a, nil
}

func (a *App) save() error {
	b, err := json.MarshalIndent(a.cfg, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFile(filepath.Join(a.opt.Dir, "config.json"), b)
}

// Config returns the settings.
func (a *App) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

func (a *App) change(f func(*Config)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	old := a.cfg
	f(&a.cfg)
	if err := a.save(); err != nil {
		a.cfg = old
		return err
	}
	a.relink()
	return nil
}

// SetServer points the app at a server by its name.
func (a *App) SetServer(name string) error {
	name = strings.TrimSpace(name)
	if u, err := url.Parse("http://" + name + "/"); err != nil || name == "" || u.Host != name || strings.ContainsAny(name, "/@?# ") {
		return errors.New("this is not a server name")
	}
	return a.change(func(c *Config) { c.Server = name })
}

// LinkFolder links a test folder in place of the one before.
func (a *App) LinkFolder(path string) error {
	path, err := linkable(path)
	if err != nil {
		return err
	}
	if err := mark(path); err != nil {
		return err
	}
	return a.change(func(c *Config) { c.Folder = path })
}

// UnlinkFolder leaves the folder as it is, without agents.
func (a *App) UnlinkFolder() error {
	a.opt.Agent.Close()
	return a.change(func(c *Config) { c.Folder = "" })
}

func (a *App) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	cfg := a.Config()
	r, err := http.NewRequestWithContext(ctx, method, "http://"+cfg.Server+path, body)
	if err != nil {
		return nil, err
	}
	a.sign(r, cfg)
	return r, nil
}

func (a *App) sign(r *http.Request, cfg Config) {
	r.Header.Set("Authorization", "Bearer "+cfg.Key)
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("X-Workmate-Name", cfg.Name)
}

func (a *App) post(ctx context.Context, path string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := a.opt.Client.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("server: %s", resp.Status)
	}
	return nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// Run keeps the app connected until ctx ends.
func (a *App) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() {
		a.outbox.run(ctx, func(ctx context.Context, b []byte) error { return a.post(ctx, "/api/app/events", b) },
			func(ctx context.Context) { pause(ctx, time.Second) })
	})
	wg.Go(func() { a.watchUsage(ctx) })
	wg.Go(func() { a.watchPRs(ctx) })
	wg.Go(func() { a.updateAgents(ctx) })
	for ctx.Err() == nil {
		one, cancel := context.WithCancel(ctx)
		a.mu.Lock()
		a.relink = cancel
		a.mu.Unlock()
		err := a.connect(ctx, one)
		changed := one.Err() != nil
		cancel()
		if !errors.Is(err, errNotApproved) {
			a.setLink(Connecting)
		}
		if !changed {
			pause(ctx, time.Second)
		}
	}
	a.works.pending.Wait()
	a.opt.Agent.Close()
	wg.Wait()
}

func (a *App) setLink(s string) {
	a.mu.Lock()
	a.link = s
	a.mu.Unlock()
}

// LinkState says how the connection is doing.
func (a *App) LinkState() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.link
}

var errNotApproved = errors.New("not approved yet")

// connect holds one connection to the server and carries out what comes in. What
// it starts goes on when the connection breaks, but not longer than life.
func (a *App) connect(life, ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// First ask where we stand: this also puts a new computer on the list.
	ask, stop := context.WithTimeout(ctx, silence)
	defer stop()
	r, err := a.request(ask, http.MethodGet, "/api/me", nil)
	if err != nil {
		return err
	}
	resp, err := a.opt.Client.Do(r)
	if err != nil {
		return err
	}
	var me struct{ Waiting bool }
	err = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if err != nil {
		return err
	}
	if me.Waiting {
		a.setLink(Waiting)
		return errNotApproved
	}

	// What happened before must be told before saying what runs now.
	a.outbox.drained(ctx)
	cfg := a.Config()
	hello := wire.Hello{Name: cfg.Name, OS: runtime.GOOS, Version: a.opt.Version, Folders: []string{}, Live: append(a.preparing(), a.opt.Agent.Live()...), Addrs: a.addrs(), Accounts: a.accounts()}
	if cfg.Folder != "" {
		if _, err := linkable(cfg.Folder); err == nil {
			hello.Folders = append(hello.Folders, cfg.Folder)
		}
	}
	b, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	if r, err = a.request(ctx, http.MethodGet, "/api/app/link?hello="+url.QueryEscape(string(b)), nil); err != nil {
		return err
	}
	if resp, err = a.opt.Client.Do(r); err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server: %s", resp.Status)
	}
	a.setLink(Linked)

	go func() {
		for ctx.Err() == nil {
			pause(ctx, 8*time.Second)
			a.post(ctx, "/api/app/ping", nil)
		}
	}()
	quiet := time.AfterFunc(silence, cancel)
	defer quiet.Stop()
	lines := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return err
		}
		quiet.Reset(silence)
		eachLine(line, "data: ", func(b []byte) {
			var c wire.Command
			if json.Unmarshal(b, &c) == nil {
				a.do(life, c)
			}
		})
	}
}

func (a *App) addrs() []string {
	out := []string{}
	if list, err := net.InterfaceAddrs(); err == nil {
		for _, x := range list {
			if n, ok := x.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				out = append(out, n.IP.String())
			}
		}
	}
	if a.opt.Addrs != nil {
		out = append(out, a.opt.Addrs()...)
	}
	return out
}

func (a *App) do(ctx context.Context, c wire.Command) {
	if c.Type == "stop" {
		a.opt.Agent.Interrupt(c.Session)
		return
	}
	id := c.Type + ":" + c.ID
	a.mu.Lock()
	again := a.taken[c.Session+id]
	a.taken[c.Session+id] = true
	folder := a.cfg.Folder
	job := agent.Job{Session: c.Session, Folder: folder, Model: c.Model, Effort: c.Effort, Conversation: c.Agent, History: c.History}
	i := slices.IndexFunc(a.cfg.Accounts, func(x agent.Account) bool { return x.ID == c.Account })
	if i >= 0 {
		job.Account = a.cfg.Accounts[i]
	}
	a.mu.Unlock()
	if again {
		return
	}
	if c.Type == wire.Forget {
		a.forget(ctx, c)
		return
	}
	// Confirmed first: after a crash a lost turn is shown as stopped, while a
	// message carried out twice could do damage twice.
	a.outbox.add(c.Session, wire.Event{Kind: wire.Got, ID: id, At: time.Now().UnixMilli()})
	switch c.Type {
	case wire.Answer:
		a.opt.Agent.Answer(c.Session, c.ID, c.OK)
	case wire.User:
		err := errors.New("this folder is not linked on this computer any more")
		if i < 0 {
			err = errors.New("this account is not on this computer any more")
		} else if c.Folder == folder && folder != "" {
			// The rules of this computer decide, whatever the server says.
			if _, err = linkable(folder); err == nil {
				a.prepare(ctx, c, job)
				return
			}
		}
		if err != nil {
			a.outbox.add(c.Session, wire.Event{Kind: wire.Stopped, Text: err.Error(), At: time.Now().UnixMilli()})
		}
	}
}

// Client reaches the server as this app does.
func (a *App) Client() *http.Client { return a.opt.Client }
