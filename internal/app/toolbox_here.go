package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// The half of this computer, in toolbox.json: what a person said yes to in its own window. The app
// looks at it before each call, so neither the server nor another computer can switch a tool on
// here, or make it wider. See toolbox.Half for what it allows.

type toolsHere struct {
	path string
	mu   sync.Mutex
}

// toolFile is toolbox.json. It belongs to one server, and to one time that this computer was
// linked with it.
type toolFile struct {
	Link  string                 `json:"link"`
	Since int64                  `json:"since,omitempty"` // when it was linked, as the server says. A file of part 1 has none
	Tools map[string]toolbox.Yes `json:"tools"`           // by ID
	All   bool                   `json:"all,omitempty"`   // what is added or changed on another computer may work here too
	Asked bool                   `json:"asked,omitempty"` // the window asked about that

	Sessions map[string]map[string]toolbox.Only `json:"sessions,omitempty"` // by session and tool
}

// toolLink is what the file has to be of. Without a name it is not known, and nothing counts.
type toolLink struct {
	name  string
	since int64 // 0 if the server does not say it
}

// read gives what counts for a link. A file that is gone or cannot be read has nothing.
func (h *toolsHere) read(l toolLink) toolFile { // with the lock
	none := toolFile{Link: l.name, Since: l.since, Tools: map[string]toolbox.Yes{}}
	var f toolFile
	b, err := os.ReadFile(h.path)
	if err != nil || l.name == "" || json.Unmarshal(b, &f) != nil || f.Link != l.name || f.Tools == nil {
		return none
	}
	// Linked once more a computer can have the same ID, and what it had before is over.
	if l.since > 0 && f.Since != l.since {
		if info, err := os.Stat(h.path); f.Since != 0 || err != nil || info.ModTime().UnixMilli() < l.since {
			return none
		}
	}
	for id, y := range f.Tools {
		f.Tools[id] = y.Upgraded()
	}
	f.Since = max(f.Since, l.since)
	return f
}

// link is that of the file itself.
func (h *toolsHere) link() toolLink {
	h.mu.Lock()
	defer h.mu.Unlock()
	var f toolFile
	if b, err := os.ReadFile(h.path); err != nil || json.Unmarshal(b, &f) != nil {
		return toolLink{}
	}
	return toolLink{f.Link, f.Since}
}

func (h *toolsHere) of(l toolLink) toolFile {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.read(l)
}

// change writes what f makes of it, if f says that it is something else.
func (h *toolsHere) change(l toolLink, f func(*toolFile) bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	x := h.read(l)
	if !f(&x) {
		return nil
	}
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return store.WriteFile(h.path, b)
}

// only forgets the yes for each tool that is not there any more.
func (h *toolsHere) only(l toolLink, ids []string) {
	err := h.change(l, func(f *toolFile) bool {
		n := len(f.Tools)
		maps.DeleteFunc(f.Tools, func(id string, _ toolbox.Yes) bool { return !slices.Contains(ids, id) })
		return onlyTools(f.Sessions, ids) || len(f.Tools) != n
	})
	if err != nil {
		log.Printf("storage: %v", err)
	}
}

// toolLink names the server and the link that this app has with it now. With another server, or
// linked once more, it is another one.
func (a *App) toolLink() toolLink {
	a.comes.mu.Lock()
	own, since := a.comes.own, a.comes.since
	a.comes.mu.Unlock()
	if own == "" {
		return toolLink{}
	}
	cfg := a.Config()
	sum := sha256.Sum256([]byte(strings.Join([]string{cfg.Home, cfg.host(), own}, "\n")))
	return toolLink{hex.EncodeToString(sum[:]), since}
}

// toolHalf is what this computer allows now.
func (a *App) toolHalf() toolbox.Half {
	return a.toolHalfOf(a.Config())
}

func (a *App) toolHalfOf(cfg Config) toolbox.Half {
	f := a.yesHere.of(a.toolLink())
	h := toolbox.Half{All: f.All, Tools: f.Tools, Sessions: f.Sessions, Made: map[string]map[string]int{}}
	h.Names, h.Accounts = toolNames(cfg.Folders), toolWho(cfg.Accounts)
	for path, ids := range cfg.ByPhone {
		name := rights.Name(cfg.Folders, path)
		if was, both := h.Made[name]; both { // two folders with one name: both have to have the yes
			ids = toolbox.Both(was, ids)
		}
		if h.Made[name] = ids; ids == nil {
			h.Made[name] = map[string]int{}
		}
	}
	return h
}

func toolNames(list []wire.Folder) []string {
	out := []string{}
	for _, x := range list {
		out = append(out, rights.Name(list, x.Path))
	}
	return out
}

func toolWho(list []agent.Account) []toolbox.Who {
	out := []toolbox.Who{}
	for _, x := range list {
		out = append(out, toolbox.Who{Kind: x.Kind, Name: x.Name})
	}
	return out
}

// toolsStay is for folders that are unlinked and an account that is removed: they go out of each yes
// before they are gone here, so another one that gets the same name has none. That is also so without
// a server, so it goes by the link that the file is of.
func (a *App) toolsStay(folders []wire.Folder, accounts []agent.Account) error {
	return a.saysYes(a.yesHere.link(), toolbox.Act{Stays: true, Names: toolNames(folders), Accounts: toolWho(accounts)})
}

// saysYes writes what this computer allows after something that a person did, or after another name for
// a folder. What that is, toolbox.Half.Next says, and nothing else writes a yes.
func (a *App) saysYes(l toolLink, x toolbox.Act) error { return a.saysYesIn(a.Config(), l, x) }

// saysYesIn is that with the folders as they were when the person said it.
func (a *App) saysYesIn(cfg Config, l toolLink, x toolbox.Act) error {
	h := a.toolHalfOf(cfg)
	was := h.Made
	if err := a.yesHere.change(l, func(f *toolFile) bool {
		h.All, h.Tools, h.Sessions = f.All, f.Tools, f.Sessions
		h = h.Next(x)
		now := toolFile{Link: f.Link, Since: f.Since, Tools: h.Tools, All: h.All, Asked: f.Asked || x.Switch != nil, Sessions: h.Sessions}
		if len(now.Sessions) == 0 {
			now.Sessions = nil
		}
		same := reflect.DeepEqual(now, *f)
		*f = now
		return !same
	}); err != nil || reflect.DeepEqual(was, h.Made) {
		return err
	}
	return a.keep(func(c *Config) {
		next := maps.Clone(c.ByPhone)
		for path, ids := range next {
			// One that changed since was not in what the person said yes to, so that goes on waiting.
			name := rights.Name(c.Folders, path)
			if now, is := h.Made[name]; is && name == rights.Name(cfg.Folders, path) && maps.Equal(ids, cfg.ByPhone[path]) {
				if next[path] = now; toolbox.NoneWait(now) {
					delete(next, path)
				}
			}
		}
		if len(next) == 0 {
			next = nil
		}
		c.ByPhone = next
	})
}

// mayHere is the half of this computer for an action that the server offers a session. The other
// half is toolbox.May, at the server.
func (a *App) mayHere(w work, o toolbox.Offer) toolbox.Choice {
	s, ok := a.toolAsker(w)
	if !ok {
		return toolbox.Off
	}
	h := a.toolHalf()
	c := h.Lets(o, s)
	for _, id := range o.By { // who gave it along, and who began this turn: as they are on this computer
		by, ok := a.toolAsker(a.works.get(id))
		if !ok {
			return toolbox.Off
		}
		c = toolbox.Strictest(c, h.LetsGive(o, by))
	}
	return c
}

// anyHere reports whether that can be more than nothing for any action. If not, nobody has to ask
// the server.
func (a *App) anyHere(w work) bool {
	s, ok := a.toolAsker(w)
	if !ok {
		return false
	}
	h := a.toolHalf()
	if h.All && s.Sandbox || slices.ContainsFunc(slices.Collect(maps.Values(h.Sessions[s.ID])), func(x toolbox.Only) bool { return !x.Off }) {
		return true
	}
	for _, y := range h.Tools {
		if _, in := toolbox.Nearest(s.Folder, y.Folders, y.Not); in && len(y.Uses) > 0 && (s.Sandbox || y.Direct) && toolbox.Has(y.Who, s.Kind, s.Account, s.Model) {
			return true
		}
	}
	return false
}

// toolAsker is a session as the rules of tools see it, if it can have tools at all.
func (a *App) toolAsker(w work) (s toolbox.Session, ok bool) {
	if w.guest() || w.Apart || w.Folder == "" || w.Real == "" {
		return s, false
	}
	cfg := a.Config()
	i := slices.IndexFunc(cfg.Accounts, func(x agent.Account) bool { return x.ID == w.Account })
	if i < 0 || rights.Around(cfg.Folders, w.Folder) == nil || may(a.rules(w), w) != nil {
		return s, false
	}
	x := cfg.Accounts[i]
	return toolbox.Session{ID: w.id, Folder: rights.Name(cfg.Folders, w.Folder), Kind: x.Kind, Account: x.Name, Model: w.Real, Sandbox: w.Place == wire.Sandbox}, true
}

// tellTools tells the server the half of this computer, for the pages. An app that starts or links
// tells it again, because the server only keeps it in memory.
func (a *App) tellTools(ctx context.Context) {
	a.tellingTools.Lock()
	defer a.tellingTools.Unlock()
	if a.toolRules.Load() < 2 || a.LinkState() != Linked {
		return
	}
	b, err := json.Marshal(a.toolHalf())
	if err == nil && string(b) != a.toolsTold {
		if err = a.post(ctx, "/api/app/tools/here", b); err == nil {
			a.toolsTold = string(b)
		}
	}
	if err != nil {
		log.Printf("tools: the server does not know yet what this computer allows: %v", err)
	}
}

// anewTools forgets what was told: another server, or the same one after a start, knows nothing.
func (a *App) anewTools(ctx context.Context) {
	a.tellingTools.Lock()
	a.toolsTold = ""
	a.tellingTools.Unlock()
	a.tellTools(ctx)
}

// ---- Folders with another name ----

// toolsFollow gives the yeses another name for a folder. If a phone gave that, only what was off
// keeps up: see madeByPhone. Done twice it is the same as once. An app that starts does this before it knows
// its server, so it goes by the link that the file is of.
func (a *App) toolsFollow(x shift) error {
	cfg := a.Config()
	from, to := rights.Name(cfg.Folders, x.From), rights.Name(cfg.Folders, x.To)
	if from == to {
		return nil
	}
	return a.saysYes(a.yesHere.link(), toolbox.Act{From: from, To: to, Phone: x.Phone, Move: x.At, Back: cfg.wentBy(x.Back).At, Waits: x.Tools})
}

// madeByPhone notes that a folder got its name or its place on a phone, or not any more. Then no
// tool that was chosen for that name works in it until the window of this computer says so. What waits in it
// because of its name goes on waiting.
func (c *Config) madeByPhone(path string, phone bool) { c.waitsIn(path, phone, nil, nil) }

func (c *Config) waitsIn(path string, phone bool, tools, ends []string) {
	next := maps.Clone(c.ByPhone)
	now := toolbox.Named(next[path], phone, tools, ends)
	if delete(next, path); phone || len(now) > 0 {
		if next == nil {
			next = map[string]map[string]int{}
		}
		next[path] = now
	}
	if len(next) == 0 {
		next = nil
	}
	c.ByPhone = next
}

// toolsWait is for a folder that came to its new name: the tools that had a choice for that wait in it. One
// that is put back no longer waits for what began with the move that it undoes. Done twice it is the same.
func (c *Config) toolsWait(x shift) {
	was := c.ByPhone[x.To]
	c.waitsIn(x.To, x.Phone, x.Tools, c.wentBy(x.Back).Tools)
	c.Went = each(c.Went, func(w Went) Went {
		for _, id := range x.Tools {
			if w.At == x.At && was[id] >= 0 && !slices.Contains(w.Tools, id) {
				w.Tools = append(slices.Clone(w.Tools), id)
			}
		}
		return w
	})
}

// wentBy gives the one with this ID, or nothing.
func (c Config) wentBy(id string) Went {
	if i := slices.IndexFunc(c.Went, func(w Went) bool { return w.ID == id }); i >= 0 && id != "" {
		return c.Went[i]
	}
	return Went{}
}
