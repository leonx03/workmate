package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// The rules of a tool are at the server, which cannot tell the window of a computer from a
// program on it. So each computer also keeps what a person said yes to in its own window, and
// looks at that before each call. Then neither the server nor another computer can switch a
// tool on here, or make it wider.

// toolYes is what a person said yes to here: the tool with its address, and all that it was
// allowed at that moment.
type toolYes struct {
	At      string        `json:"at"` // a hash of the address
	Round   int           `json:"round"`
	Folders []string      `json:"folders"`
	Who     []toolbox.Who `json:"who"`
	Sums    []string      `json:"sums"` // of the actions
}

type toolsHere struct {
	path string
	mu   sync.Mutex
}

// toolFile is toolbox.json. Its yeses belong to one server, and to one link with it.
type toolFile struct {
	Link  string             `json:"link"`
	Tools map[string]toolYes `json:"tools"` // by ID
}

// read gives the yeses that count for a link. A file that is gone or cannot be read has none.
func (h *toolsHere) read(link string) map[string]toolYes { // with the lock
	var f toolFile
	b, err := os.ReadFile(h.path)
	if err != nil || link == "" || json.Unmarshal(b, &f) != nil || f.Link != link || f.Tools == nil {
		return map[string]toolYes{}
	}
	return f.Tools
}

func (h *toolsHere) get(link, id string) (toolYes, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	y, ok := h.read(link)[id]
	return y, ok
}

// of gives all that count for a link.
func (h *toolsHere) of(link string) map[string]toolYes {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.read(link)
}

// set keeps a yes, or takes it away.
func (h *toolsHere) set(link, id string, y *toolYes) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	all := h.read(link)
	if _, there := all[id]; y == nil && !there {
		return nil
	}
	if delete(all, id); y != nil {
		all[id] = *y
	}
	b, err := json.Marshal(toolFile{link, all})
	if err != nil {
		return err
	}
	return store.WriteFile(h.path, b)
}

// only forgets the yes for each tool that is not there any more.
func (h *toolsHere) only(link string, ids []string) {
	h.mu.Lock()
	all := h.read(link)
	h.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(all)) {
		if !slices.Contains(ids, id) {
			if err := h.set(link, id, nil); err != nil {
				log.Printf("storage: %v", err)
			}
		}
	}
}

// toolLink names the server and the link that this app has with it now. Linked once more, or
// with another server, it is another one. Empty means that it is not known.
func (a *App) toolLink() string {
	a.comes.mu.Lock()
	own := a.comes.own
	a.comes.mu.Unlock()
	if own == "" {
		return ""
	}
	cfg := a.Config()
	sum := sha256.Sum256([]byte(strings.Join([]string{cfg.Home, cfg.host(), own}, "\n")))
	return hex.EncodeToString(sum[:])
}

// sayYes keeps that a person said yes here to a tool as it is now, with what they chose in the
// window of this computer. It does not take that from the answer of the server.
func (a *App) sayYes(v toolbox.View, r toolbox.Rules) error {
	on := []string{}
	for sum, c := range r.Actions {
		if c != toolbox.Off {
			on = append(on, sum)
		}
	}
	return a.yesHere.set(a.toolLink(), v.ID, &toolYes{At: v.At, Round: v.Round, Folders: r.Folders, Who: r.Who, Sums: on})
}

// mayHere is the half of this computer: whether a person said yes here to this action, for this
// folder, account and model, and in the sandbox. The other half is toolbox.May, at the server.
func (a *App) mayHere(w work, o toolbox.Offer) bool {
	return a.saysHere(w, func(id string, y toolYes) bool {
		return o.Use == toolbox.Once && id == o.Tool && y.At == o.At && y.Round == o.Round && slices.Contains(y.Sums, o.Action.Sum)
	})
}

// anyHere reports whether that can be so for any action. Without one nobody has to ask the server.
func (a *App) anyHere(w work) bool {
	return a.saysHere(w, func(_ string, y toolYes) bool { return len(y.Sums) > 0 })
}

// saysHere reports whether there is such a yes for this folder, account and model.
func (a *App) saysHere(w work, is func(id string, y toolYes) bool) bool {
	if w.guest() || w.Apart || w.Place != wire.Sandbox || w.Folder == "" || w.Real == "" {
		return false
	}
	cfg := a.Config()
	i := slices.IndexFunc(cfg.Accounts, func(x agent.Account) bool { return x.ID == w.Account })
	if i < 0 || rights.Around(cfg.Folders, w.Folder) == nil || may(a.rules(w), w) != nil {
		return false
	}
	name := rights.Name(cfg.Folders, w.Folder)
	for id, y := range a.yesHere.of(a.toolLink()) {
		in := slices.ContainsFunc(y.Folders, func(f string) bool { return f != "" && (name == f || strings.HasPrefix(name, f+"/")) })
		if in && is(id, y) && slices.ContainsFunc(y.Who, func(x toolbox.Who) bool {
			return x.Kind == cfg.Accounts[i].Kind && x.Name == cfg.Accounts[i].Name && slices.Contains(x.Models, w.Real)
		}) {
			return true
		}
	}
	return false
}
