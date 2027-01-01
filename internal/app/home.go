package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/inside"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Where the sessions, notes and shared files of this app are: Config.Home.
const (
	HomeAsk    = "ask"    // nobody chose yet, so nothing starts
	HomeHere   = "here"   // on this computer, in a server inside this app
	HomeServer = "server" // with a server on the network
)

// ownServer is the server inside this app.
type ownServer interface {
	App() http.RoundTripper    // the way in for the app, and so for what an agent can reach
	Person() http.RoundTripper // the one for who sits at the window
	Empty() bool
	ServeUpdates() error // so that this app can be replaced while sessions are at work
	Close()
}

type homes struct {
	open func(dir, key, name string) (ownServer, error) // a test has another one

	turn sync.Mutex // held while it opens, or while the choice changes; taken first
	mu   sync.Mutex
	now  ownServer // nothing while it is not open
}

func openInside(dir, key, name string) (ownServer, error) {
	h, err := inside.Open(dir, key, name)
	if err != nil {
		return nil, err // and no Home that is nil
	}
	return h, nil
}

func (h *homes) get() ownServer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *homes) set(x ownServer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = x
}

// dataDir is the data folder of the server inside this app. It has the same files as
// that of workmate-server.
func (a *App) dataDir() string { return filepath.Join(a.opt.Dir, "server") }

// home gives the choice at a start. An older version drops it when it saves, so without
// one the folder tells: coming forward again must not end with an empty Workmate. A
// program that cannot ask goes on as before there was a choice.
func (a *App) home() string {
	switch a.cfg.Home {
	case HomeHere, HomeServer:
		return a.cfg.Home
	case HomeAsk:
		if a.opt.Ask {
			return HomeAsk
		}
		return HomeServer
	}
	if a.hasData() {
		return HomeHere
	}
	if a.cfg.Key == "" && a.opt.Ask {
		return HomeAsk
	}
	return HomeServer
}

// hasData reports whether there is work in the data folder. If that is there and cannot
// be followed or read, such as a link to a disk that is not connected, nobody knows. Then
// it counts as work, so that the window says what is wrong and nothing else is chosen.
func (a *App) hasData() bool {
	_, err := os.Stat(filepath.Join(a.dataDir(), "sessions"))
	if err == nil {
		return true
	}
	if st, err := os.Lstat(a.dataDir()); err != nil || st.Mode().IsRegular() {
		return false
	}
	_, unread := os.ReadDir(a.dataDir())
	return server.PrivateThere(a.dataDir()) || unread != nil || !errors.Is(err, os.ErrNotExist)
}

// host is the name by which this app asks its server.
func (c Config) host() string {
	if c.Home == HomeHere {
		return inside.Host
	}
	return c.Server
}

var (
	errAsk     = errors.New("nobody chose yet where Workmate keeps its work")
	errNotOpen = errors.New("Workmate has not opened its data on this computer")
)

type trips func(*http.Request) (*http.Response, error)

func (f trips) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func refuses(r *http.Request, err error) (*http.Response, error) {
	if r.Body != nil {
		r.Body.Close()
	}
	return nil, err
}

// client reaches the server of this app. All that an agent can bring about goes this
// way, so it is never the person.
func (a *App) client() *http.Client {
	switch a.Config().Home {
	case HomeAsk:
		return &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) { return refuses(r, errAsk) })}
	case HomeHere:
		return &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) {
			h := a.homes.get()
			if h == nil {
				return refuses(r, errNotOpen)
			}
			return h.App().RoundTrip(r)
		})}
	}
	return a.opt.Client
}

// fromWindow is client for what somebody does in the window. If the server is inside
// this app, that is the person, but not while a session has the mouse: then an agent
// could press it.
func (a *App) fromWindow(r *http.Request) (*http.Response, error) {
	if h := a.homes.get(); h != nil && a.Config().Home == HomeHere && !a.guarded() {
		return h.Person().RoundTrip(r)
	}
	via := a.client().Transport
	if via == nil {
		via = http.DefaultTransport
	}
	resp, err := via.RoundTrip(r)
	if err == nil && resp.StatusCode == http.StatusForbidden && a.Config().Home == HomeHere {
		resp.Body.Close() // the server says to use a phone, and there is none
		resp.Body, resp.ContentLength = io.NopCloser(strings.NewReader(whyGuarded)), int64(len(whyGuarded))
		resp.Header.Del("Content-Length")
	}
	return resp, err
}

const whyGuarded = "a session uses this computer now and could press this itself; stop it first"

// says gives the words for what goes wrong. An app that works alone has no server and no
// phone to name.
func (a *App) says(server, alone string) string {
	if a.Config().Home == HomeHere {
		return alone
	}
	return server
}

// guardedText says why the window changes nothing now, and where a person still can.
func (a *App) guardedText(elsewhere string) string {
	return a.says("a session uses this computer now and could press this itself; "+elsewhere, whyGuarded)
}

// openHome opens the server inside this app, if it is not open yet.
func (a *App) openHome() error {
	h := &a.homes
	h.turn.Lock()
	defer h.turn.Unlock()
	cfg := a.Config()
	if cfg.Home != HomeHere || h.get() != nil {
		return nil
	}
	x, err := h.open(a.dataDir(), cfg.Key, cfg.Name)
	if err != nil {
		return err
	}
	h.set(x)
	if err := x.ServeUpdates(); err != nil {
		a.journal.write("error: no update can begin while this runs: " + err.Error())
	}
	return nil
}

func (a *App) closeHome() {
	h := &a.homes
	h.turn.Lock()
	defer h.turn.Unlock()
	if x := h.get(); x != nil {
		h.set(nil)
		x.Close()
	}
}

func serverName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if u, err := url.Parse("http://" + name + "/"); err != nil || name == "" || u.Host != name || strings.ContainsAny(name, "/@?# ") {
		return "", errors.New("this is not a server name")
	}
	return name, nil
}

var (
	errLinked    = errors.New("this computer was linked to a server already, so its work is there")
	errHasWork   = errors.New("there is work on this computer already: a session, a note, a shared file, a tool or a step that waits. So it stays here")
	errKeepsHere = errors.New("this Workmate keeps its work on this computer, and uses no server")
)

// SetHome chooses where the work is; name is that of the server. As long as nothing can
// get lost by it, somebody can choose again. It never copies or deletes work.
func (a *App) SetHome(to, name string) error {
	if to != HomeAsk && to != HomeHere && to != HomeServer {
		return errors.New("unreadable request")
	}
	if to == HomeAsk && !a.opt.Ask {
		return errors.New("this program cannot ask that")
	}
	var err error
	if to == HomeServer {
		if name, err = serverName(name); err != nil {
			return err
		}
	}
	h := &a.homes
	h.turn.Lock()
	defer h.turn.Unlock()
	switch cfg := a.Config(); {
	case cfg.Home == to && to == HomeServer:
		return a.toServer(name)
	case cfg.Home == to:
		return nil
	case cfg.Home == HomeServer && a.wasLinked(cfg):
		return errLinked
	case cfg.Home == HomeHere:
		if err := a.leaveHere(); err != nil {
			return err
		}
	}
	return a.choose(to, name)
}

// choose writes the choice down, unless a server let this computer in just now. The caller
// looked at all the rest, and holds the turn.
func (a *App) choose(to, name string) error {
	late := false
	err := a.change(func(c *Config) {
		if late = c.Home == HomeServer && c.Cut != nil; late { // somebody let it in just now
			return
		}
		if c.Home, c.Cut, c.Pending, c.Hold = to, nil, nil, nil; to == HomeServer { // those belong to one server
			c.Server = name
		}
	})
	if late {
		return errLinked
	}
	if err == nil {
		a.unbars()
		a.afresh()
	}
	return err
}

// noPrivates says whether this app has no private thread, also none that still has to be cleared up:
// that needs the server that has its conversation.
func (a *App) noPrivates() bool { return a.privateBook() == nil && len(a.ends.book.Of()) == 0 }

// wasLinked reports whether this computer was ever let in by its server. Then there can
// be work of it.
func (a *App) wasLinked(cfg Config) bool { return cfg.Cut != nil || a.LinkState() == Linked }

// canChoose reports whether the choice can change now. The page goes by it, and SetHome looks
// for itself.
func (a *App) canChoose() bool {
	if !a.opt.Ask {
		return false
	}
	switch cfg := a.Config(); cfg.Home {
	case HomeHere:
		h := a.homes.get()
		return h != nil && h.Empty() && a.outbox.told() && a.noPrivates()
	case HomeServer:
		return !a.wasLinked(cfg)
	}
	return true
}

// homeState is what the page has to know of the choice.
func (a *App) homeState(into map[string]any) {
	home := a.Config().Home
	into["home"], into["again"] = home, a.canChoose()
	if home == HomeHere {
		into["data"], into["lacks"] = a.dataDir(), a.opt.Agent.Lacks()
	}
}

// leaveHere closes the server inside this app if there is nothing in it. If something
// comes just then, it stays, and opens again by itself. The caller holds the turn.
func (a *App) leaveHere() error {
	h := &a.homes
	x := h.get()
	if x == nil { // nobody can tell what is in it
		return errNotOpen
	}
	if err := a.privateBook(); err != nil {
		return err // else nobody would know why it stays
	}
	empty := func() bool { return x.Empty() && a.outbox.told() && a.noPrivates() }
	if !empty() {
		return errHasWork
	}
	h.set(nil)
	x.Close() // after this nothing comes any more
	if !empty() {
		return errHasWork
	}
	// This folder tells an app without a choice that there is work here. It only goes
	// if there is nothing in it: Remove takes no folder that is not empty.
	sessions := filepath.Join(a.dataDir(), "sessions")
	if b, err := os.ReadFile(filepath.Join(sessions, "reports.json")); err == nil && store.NoneOld(b) {
		if list, err := os.ReadDir(sessions); err == nil && len(list) == 1 {
			os.Remove(filepath.Join(sessions, "reports.json"))
		}
	}
	os.Remove(sessions)
	return nil
}

// SetServer points the app at a server by its name.
func (a *App) SetServer(name string) error {
	name, err := serverName(name)
	if err != nil {
		return err
	}
	if a.Config().Home != HomeServer {
		return errKeepsHere
	}
	return a.toServer(name)
}

func (a *App) toServer(name string) error {
	err := a.change(func(c *Config) { c.Server = name })
	if err == nil {
		a.afresh()
	}
	return err
}

// ---- What can be wrong with it ----

const (
	whyTaken = "Another Workmate uses the same data on this computer. Close that one. This one goes on by itself."
	whyFull  = "The disk with the data of Workmate is full. Make room. Work that waits goes on by itself."

	// Of a server elsewhere, and of the one in this app.
	whyReadOnly     = "The disk of the server can only be read now." + restartThere
	whyFails        = "The disk of the server gives errors." + restartThere
	whyReadOnlyHere = "The disk with the data of Workmate can only be read now." + restartHere
	whyFailsHere    = "The disk with the data of Workmate gives errors." + restartHere

	restartThere = " Check whether the drive of its computer is full, and then start the system of the server again. Work that waits goes on by itself."
	restartHere  = " Check whether the drive of this computer is full, and then start this computer again. Work that waits goes on by itself."
)

// ofDisk says what is wrong with the disk if the server could not store something because of
// that, or nothing. The server says it with a status, also if it cannot write anything.
func ofDisk(err error, here bool) string {
	var status badStatus
	errors.As(err, &status)
	readOnly, fails := whyReadOnly, whyFails
	if here {
		readOnly, fails = whyReadOnlyHere, whyFailsHere
	}
	switch {
	case store.ReadOnly(err), status == wire.StatusReadOnly:
		return readOnly
	case store.Full(err), status == http.StatusInsufficientStorage:
		return whyFull
	case store.Fails(err), status == wire.StatusDiskFails:
		return fails
	}
	return ""
}

// causeHere is cause for the server inside this app.
func causeHere(err error) string {
	var bad *server.Unreadable
	var path *os.PathError
	var status badStatus
	name, disk := "", ofDisk(err, true)
	switch {
	case errors.Is(err, store.ErrTaken):
		return whyTaken
	case disk != "":
		return disk
	case errors.As(err, &bad):
		name = bad.Name
	case errors.As(err, &path):
		name = filepath.Base(path.Path)
	case errors.As(err, &status):
		return fmt.Sprintf("The part of Workmate that keeps your work answers with an error (%d). It tries again by itself.", int(status))
	default:
		return "The part of Workmate that keeps your work does not answer. It tries again by itself. If this stays, close Workmate and open it again."
	}
	return "Workmate cannot read what it keeps on this computer (" + name + "). Nothing was changed. Settings says where it is."
}

// ---- What an agent may not do with it ----

// configDirs are the names by which a shell knows the folder with settings.
var configDirs = regexp.MustCompile(`(?i)\$(?:env:)?\{?(?:env:)?(APPDATA|XDG_CONFIG_HOME|WORKMATE_DIR)\b\}?|%(APPDATA|WORKMATE_DIR)%`)

// namesData reports whether a command, directly on the computer, names the folder with
// all conversations and notes, or something in it. The tools of an agent are refused
// there, but a command is not. It only reads the text, so this is a warning and no wall.
func (a *App) namesData(w work, act agent.Action) bool {
	dir := a.dataDir()
	if _, err := os.Lstat(dir); err != nil {
		return false
	}
	command := configDirs.ReplaceAllStringFunc(act.Command, func(s string) string {
		m := configDirs.FindStringSubmatch(s)
		if to := os.Getenv(strings.ToUpper(m[1] + m[2])); to != "" {
			return filepath.ToSlash(to)
		}
		return s
	})
	data, at := names(dir), startOf(w, act)
	for _, p := range kinds.Named(command, at) {
		real, err := a.realOf(w, p)
		if err != nil && err != errUnopened {
			real = p
		}
		if shuts(data, real) {
			return true
		}
	}
	text := flat(kinds.Unsaid(command, at))
	return slices.ContainsFunc(data, func(name string) bool {
		rel, err := filepath.Rel(at.Home, name)
		return says(text, flat(name)) || err == nil && filepath.IsLocal(rel) && says(text, flat(rel))
	})
}

// flat writes a path or a command so that the two can be compared.
func flat(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, `\`, "/"), "//", "/"))
}

// says reports whether a text has a path in it, and not only the begin of a longer name.
func says(text, path string) bool {
	for {
		i := strings.Index(text, path)
		if i < 0 {
			return false
		}
		text = text[i+len(path):]
		if text == "" || !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789_-", rune(text[0])) {
			return true
		}
	}
}
