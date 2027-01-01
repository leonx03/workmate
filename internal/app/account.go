package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const usageEvery = 10 * time.Minute

// AddAccount adds an account and returns its id. Without a folder it gets one
// of its own, and still has to sign in.
func (a *App) AddAccount(ctx context.Context, x agent.Account) (string, error) {
	x.Name = strings.Join(strings.Fields(x.Name), " ")
	if x.Name == "" || len(x.Name) > 60 {
		return "", errors.New("give it a short name")
	}
	switch x.Kind {
	case wire.Claude, wire.OpenAI:
		x.URL, x.Key = "", ""
	case wire.Own:
		if !strings.Contains(x.URL, "://") {
			x.URL = "http://" + x.URL
		}
		x.URL = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(x.URL), "/"), "/v1")
		if u, err := url.Parse(x.URL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return "", errors.New("this is not an address, such as localhost:8080")
		}
	default:
		return "", errors.New("unknown kind of account")
	}
	if x.Kind != wire.Claude && x.Dir != "" {
		return "", errors.New("only Claude can use a folder that is there already")
	}
	if slices.ContainsFunc(a.Config().Accounts, func(y agent.Account) bool {
		return x.Dir != "" && y.Dir == x.Dir || strings.EqualFold(y.Name, x.Name)
	}) {
		return "", errors.New("this account is there already")
	}
	x.ID = store.NewID()[:10]
	x.Start, x.Args, x.Sum = "", "", "" // chosen afterwards, with SetStart
	if x.Dir == "" {
		x.Dir = filepath.Join(a.opt.Dir, "accounts", x.ID)
		if err := os.MkdirAll(x.Dir, 0o700); err != nil {
			return "", err
		}
	}
	a.readUsage(ctx, x)
	a.setup.Lock()
	defer a.setup.Unlock()
	s := a.setting() // it follows that, but for folders that are only for others
	s.Accounts[x.ID] = x.Kind == wire.Own
	now := rights.Fill(a.Config().Folders, s)
	return x.ID, a.change(func(c *Config) { c.Accounts, c.Folders = append(slices.Clone(c.Accounts), x), now })
}

// RemoveAccount makes Workmate forget an account. The sign-in itself stays
// where it is.
func (a *App) RemoveAccount(id string) error {
	if len(a.Config().Accounts) == 1 {
		return errors.New("this is the only account")
	}
	if a.runs.ours(id) {
		return errors.New("Workmate runs the server of this account; stop it first")
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	if err := a.toolsStay(cfg.Folders, slices.DeleteFunc(slices.Clone(cfg.Accounts), func(x agent.Account) bool { return x.ID == id })); err != nil {
		return err
	}
	defer func(old []wire.Folder) { a.enforce(old, a.Config().Folders); a.recheckDesk() }(cfg.Folders)
	return a.change(func(c *Config) {
		c.Accounts = slices.DeleteFunc(slices.Clone(c.Accounts), func(x agent.Account) bool { return x.ID == id })
		c.Apart = slices.DeleteFunc(slices.Clone(c.Apart), func(x string) bool { return x == id })
		c.Folders = rights.Clone(c.Folders)
		for _, f := range c.Folders {
			delete(f.Who, id)
			delete(f.Models, id)
			delete(f.Known, id)
			delete(f.Always, id)
			delete(f.Off, id)
			delete(f.Set, id)
		}
	})
}

// SignIn opens the sign-in page of an account and waits until it is done.
func (a *App) SignIn(ctx context.Context, id string) error {
	for _, x := range a.Config().Accounts {
		if x.ID == id {
			err := a.opt.Agent.SignIn(ctx, x)
			a.readUsage(ctx, x)
			a.tellAccounts(ctx)
			return err
		}
	}
	return errors.New("unknown account")
}

// accounts lists the accounts with what is known about them.
func (a *App) accounts() []wire.Account {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []wire.Account{}
	for _, x := range a.cfg.Accounts {
		u, seen := a.usage[x.ID]
		u.ID, u.Name, u.Kind, u.Sandbox, u.Unseen = x.ID, x.Name, x.Kind, x.Sandbox || x.Kind == wire.Own, !seen
		u.Models = append([]wire.Model{}, u.Models...)
		for i := range u.Models {
			u.Models[i].Sees = u.Models[i].Images != wire.No && sees(x, rights.Real(&u, u.Models[i].ID))
		}
		if u.Problem == "" {
			u.Problem = a.stale[program(x.Kind)]
		}
		if u.Runs = ""; x.Start != "" {
			// That nobody answers is no news while the server is off.
			if state, problem := a.runs.state(x.ID); state != wire.RunsOn && state != wire.RunsOutside {
				u.Runs, u.Problem = state, problem
			} else {
				u.Runs = state
			}
		}
		u.Private, u.Here = a.cfg.Privates.privately(x.ID), x.Kind == wire.Own && atHome(x.URL)
		out = append(out, u)
	}
	return out
}

func (a *App) lookAtUsage() {
	select {
	case a.look <- struct{}{}:
	default:
	}
}

func (a *App) readUsage(ctx context.Context, x agent.Account) {
	u, err := a.opt.Agent.Look(ctx, x)
	a.mu.Lock()
	defer a.mu.Unlock()
	// A failed look keeps the last known numbers, which show their age.
	if err != nil {
		if old := a.usage[x.ID]; old.SignedIn {
			u = old
		}
		u.Problem = err.Error()
	}
	a.usage[x.ID] = u
	if len(u.Models) > 0 {
		a.works.pending.Go(a.remember) // not here: who calls can hold what that needs
	}
}

func (a *App) tellAccounts(ctx context.Context) {
	a.telling.Lock()
	defer a.telling.Unlock()
	if a.LinkState() != Linked {
		return
	}
	a.checkPrivates()
	if b, err := json.Marshal(a.accounts()); err == nil {
		a.post(ctx, "/api/app/accounts", b)
	}
}

// program is the kind of account whose agent also does the work of this kind.
func program(kind string) string {
	if kind == wire.Own {
		return wire.Claude
	}
	return kind
}

// updateAgents keeps Claude Code and Codex up to date: at the start and once a
// day, while no session is busy. They do not do it themselves when a program
// drives them, and an old one does not know the new models.
func (a *App) updateAgents(ctx context.Context) {
	for done := map[string]time.Time{}; ctx.Err() == nil; pause(ctx, time.Minute) {
		for _, x := range a.Config().Accounts {
			kind := program(x.Kind)
			if time.Since(done[kind]) < 24*time.Hour || len(a.opt.Agent.Live()) > 0 {
				continue
			}
			done[kind] = time.Now()
			problem := ""
			if err := a.opt.Agent.Update(ctx, x); err != nil {
				problem = "Could not update the agent, so new models may be missing: " + err.Error()
			}
			a.mu.Lock()
			a.stale[kind] = problem
			a.mu.Unlock()
			a.lookAtUsage()
		}
	}
}

// watchUsage keeps the numbers fresh: at the start, now and then, and after a
// turn, but at most once a minute for that.
func (a *App) watchUsage(ctx context.Context) {
	for ctx.Err() == nil {
		for _, x := range a.Config().Accounts {
			a.readUsage(ctx, x)
		}
		a.tellAccounts(ctx)
		pause(ctx, time.Minute)
		select {
		case <-a.look:
		case <-time.After(usageEvery - time.Minute):
		case <-ctx.Done():
		}
	}
}
