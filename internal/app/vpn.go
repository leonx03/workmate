package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
)

// VPN is the choice for a VPN. Its WireGuard file is beside the settings, and
// never leaves this computer.
type VPN struct {
	Name string `json:"name"`          // of the file that was chosen
	All  bool   `json:"all,omitempty"` // also what the agents say to their own provider
}

type vpns struct {
	mu      sync.Mutex
	now     *box.VPN
	busy    bool
	ready   bool
	problem string
}

func (a *App) vpnFile() string { return filepath.Join(a.opt.Dir, "vpn.conf") }

// tunnel is the connection that belongs to the file that was chosen.
func (a *App) tunnel() (*box.VPN, error) {
	a.vpn.mu.Lock()
	defer a.vpn.mu.Unlock()
	if a.vpn.now == nil {
		conf, err := os.ReadFile(a.vpnFile())
		if err != nil {
			return nil, errors.New("the file of the VPN is gone; choose it again in Settings")
		}
		if a.vpn.now, err = a.opt.Sandbox.NewVPN(conf); err != nil {
			return nil, err
		}
	}
	return a.vpn.now, nil
}

// routeFor says how something leaves a sandbox. It is asked for each
// connection, so a change counts at once. Without a working VPN there is no
// other way for what has to go through it.
func (a *App) routeFor(session string, agent bool) (*box.Route, error) {
	if cfg := a.Config(); !throughVPN(cfg, a.works.get(session).Folder) || agent && !cfg.VPN.All {
		return box.Plain, nil
	}
	v, err := a.tunnel()
	if err != nil {
		return nil, err
	}
	return v.Route(), nil
}

func throughVPN(cfg Config, folder string) bool {
	f := rights.Around(cfg.Folders, folder)
	return cfg.VPN != nil && (f == nil || !f.NoVPN)
}

// needVPN connects for a session in the sandbox of a folder, if it goes through
// the VPN. Nothing waits for that here: a command that is sooner waits for the
// same start, and goes around it never.
func (a *App) needVPN(folder string) {
	a.vpn.mu.Lock()
	defer a.vpn.mu.Unlock()
	if !a.vpn.busy && !a.vpn.ready && throughVPN(a.Config(), folder) {
		go a.connectVPN()
	}
}

// connectVPN connects before a command needs it, and keeps how that went for
// the window.
func (a *App) connectVPN() {
	v, err := a.tunnel()
	s := &a.vpn
	if err == nil {
		s.mu.Lock()
		s.busy, s.ready, s.problem = true, false, ""
		s.mu.Unlock()
		if !a.Config().Tunnel { // first, as this app can end at any moment
			a.keep(func(c *Config) { c.Tunnel = true })
		}
		err = v.Start(context.Background())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v != nil && s.now != v {
		return // another one was chosen meanwhile
	}
	s.busy, s.ready, s.problem = false, err == nil, ""
	if err != nil {
		s.problem = err.Error()
	}
}

// SetVPN takes a WireGuard file. From then on every sandbox uses it, except in
// folders where a person switched that off.
func (a *App) SetVPN(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	conf, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return err
	}
	if _, err := a.opt.Sandbox.NewVPN(conf); err != nil {
		return err
	}
	if err := store.WriteFile(a.vpnFile(), conf); err != nil {
		return err
	}
	if err := a.change(func(c *Config) {
		v := VPN{Name: filepath.Base(path)}
		if c.VPN != nil {
			v.All = c.VPN.All
		}
		c.VPN = &v
	}); err != nil {
		return err
	}
	a.dropVPN()
	go a.connectVPN()
	return nil
}

// AllVPN chooses whether the agents reach their own provider through the VPN.
func (a *App) AllVPN(all bool) error {
	return a.keep(func(c *Config) {
		if c.VPN != nil {
			c.VPN = &VPN{c.VPN.Name, all}
		}
	})
}

// RemoveVPN forgets the VPN. Sandboxes then use the ordinary connection.
func (a *App) RemoveVPN() error {
	if err := a.change(func(c *Config) { c.VPN = nil }); err != nil {
		return err
	}
	a.dropVPN()
	return os.Remove(a.vpnFile())
}

func (a *App) dropVPN() {
	a.vpn.mu.Lock()
	old := a.vpn.now
	a.vpn.now, a.vpn.busy, a.vpn.ready, a.vpn.problem = nil, false, false, ""
	a.vpn.mu.Unlock()
	if old != nil && old.Close() == nil {
		a.noTunnel()
	}
}

// sweepVPN removes the VPN of an app that did not end well. Otherwise it stays
// connected until a session needs it, and the provider counts it all that time.
func (a *App) sweepVPN(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	v, err := a.tunnel()
	if err == nil {
		err = v.Sweep(ctx) // one that connects meanwhile stays
	} else {
		err = a.opt.Sandbox.DropVPN(ctx) // its file is gone
	}
	if err == nil {
		a.noTunnel()
	}
}

// noTunnel keeps that nothing of a VPN runs, unless one was started since.
func (a *App) noTunnel() {
	a.vpn.mu.Lock()
	defer a.vpn.mu.Unlock()
	if !a.vpn.busy && !a.vpn.ready && a.Config().Tunnel {
		a.keep(func(c *Config) { c.Tunnel = false })
	}
}

func (a *App) usesVPN() bool {
	cfg := a.Config()
	if cfg.VPN == nil {
		return false
	}
	for _, f := range cfg.Folders {
		if f.Sandbox && !f.NoVPN {
			return true
		}
	}
	return false
}

func (a *App) vpnState() map[string]any {
	cfg := a.Config()
	if cfg.VPN == nil {
		return nil
	}
	a.vpn.mu.Lock()
	defer a.vpn.mu.Unlock()
	return map[string]any{"name": cfg.VPN.Name, "all": cfg.VPN.All, "busy": a.vpn.busy, "ready": a.vpn.ready, "problem": a.vpn.problem}
}
