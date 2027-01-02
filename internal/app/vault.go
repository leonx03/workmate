package app

import (
	"bufio"
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	speak "github.com/leonx03/workmate/internal/keeper/talk"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A vault is a password manager to which Workmate brings new keys: see "Vaults" in the plan.
// The app keeps its sign-in locked, and gives it to nobody but the keeper, a program of its
// own that the app fetches when the first vault is added. Only a person in the window of this
// computer adds, tries or removes one. For now it can only be tried.

// keeperNow is the one version of the keeper that this app takes, with the numbers that the
// signed list of that release has for it. Without a version there is no keeper yet, and then
// the window shows nothing of vaults and the app refuses them.
var keeperNow = keeperRelease{}

type keeperRelease struct {
	version       string
	pack, program release.Content
	at            string // the address, for tests
}

const (
	keeperPack = "workmate-keeper-windows.zst" // as internal/release/make calls it
	keeperDir  = "keeper"                      // in the settings folder, with the program and nothing else
	keeperName = "workmate-keeper-"

	fetchTime  = 5 * time.Minute
	keeperTime = 5 * time.Minute // for one task that can only try
	mostVaults = 10
	leastWord  = 12 // letters of a password, as for the key of a release
)

// Vault is what the app keeps of one. An older version drops it, and then the sign-in has to
// be given again.
type Vault struct {
	ID    string      `json:"id"`
	Kind  string      `json:"kind"`
	Name  string      `json:"name"`            // where new keys go
	Reads string      `json:"reads,omitempty"` // a second one, from which keys are only read
	Token []byte      `json:"token"`           // locked, see internal/seal
	Word  bool        `json:"word,omitempty"`  // with a password too
	Tried int64       `json:"tried,omitempty"` // when it last worked, in Unix milliseconds
	Note  *speak.Note `json:"note,omitempty"`  // the made-up value of a try that did not come to its end
}

type vaults struct {
	turn    sync.Mutex // held while one is used
	keepers keepers

	mu      sync.Mutex
	busy    string            // what goes on: fetching, trying or changing
	problem map[string]string // by vault, of the last try
	shut    bool              // no agent may begin to work directly
	inside  int               // commands from elsewhere that run here

	run func(context.Context) (path string, letGo func(), err error) // for tests: instead of keeperFile

	opened func(token []byte) // for tests: hears of each sign-in that openVault gives
}

func (a *App) hasKeeper() bool {
	return seal.Can && (keeperNow.version != "" || a.vaults.run != nil)
}

// vaultsAfter are the vaults that stay with these settings. When direct work is switched on
// all of them go, and where agents may work directly there is never one without a password.
func vaultsAfter(before, c Config) []Vault {
	switch {
	case !c.worksHere():
		return c.Vaults
	case !before.worksHere():
		return nil
	}
	return slices.DeleteFunc(slices.Clone(c.Vaults), func(v Vault) bool { return !v.Word })
}

// vaultState is what the window shows: never a sign-in, not even locked.
func (a *App) vaultState() any {
	cfg, x := a.Config(), &a.vaults
	runs := []map[string]any{}
	for _, r := range x.keepers.running() {
		loses := r.loses()
		if r.Change != "" && !a.keys.goesOn(r.Change) {
			loses = someLoses // nothing revokes a lost key any more
		} else if c, ok := a.keys.get(r.Change); ok && c.safe() {
			loses = readyLoses
		} else if ok && c.Rolled {
			loses = rolledLoses
		} else if ok && r.Hand && c.State == wire.KeyAlone {
			loses = handAlone
		}
		runs = append(runs, map[string]any{"id": r.ID, "vault": r.Vault, "at": r.At, "loses": loses})
	}
	if !a.hasKeeper() && len(cfg.Vaults)+len(runs) == 0 {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	list := []map[string]any{}
	for _, v := range cfg.Vaults {
		list = append(list, map[string]any{"id": v.ID, "name": v.Name, "reads": v.Reads, "word": v.Word, "tried": v.Tried, "problem": x.problem[v.ID]})
	}
	return map[string]any{"has": a.hasKeeper(), "word": cfg.worksHere(), "busy": x.busy, "list": list, "runs": runs}
}

var (
	errNoKeeper  = errors.New("this version of Workmate cannot use vaults yet")
	errVaultBusy = errors.New("a vault is in use already; wait until that is done")
	errAtWork    = errors.New("an agent works directly on this computer now; wait until it is done, or stop it first")
	errVaultGone = errors.New("this vault was removed")
	errToken     = errors.New("this is not the token of a service account of 1Password")
	errKeeper    = errors.New("the program that uses the vault stopped halfway; try it again")
)

// AddVault keeps a vault if it works: a made-up value goes in, comes back and is removed.
func (a *App) AddVault(name, reads, token, word string) error {
	name, reads, token = strings.TrimSpace(name), strings.TrimSpace(reads), strings.TrimSpace(token)
	cfg := a.Config()
	switch {
	case !a.hasKeeper():
		return errNoKeeper
	case name == "" || len(name) > 200 || len(reads) > 200:
		return errors.New("give the name of the vault, as 1Password shows it")
	case name == reads:
		return errors.New("the second vault has to be another one")
	case !strings.HasPrefix(token, "ops_") || len(token) > 16<<10 || strings.ContainsAny(token, " \t\r\n"):
		return errToken
	case len(cfg.Vaults) >= mostVaults:
		return errors.New("there are too many vaults; remove one first")
	case slices.ContainsFunc(cfg.Vaults, func(v Vault) bool { return v.Name == name }):
		return errors.New("this vault is there already; remove it first to give it another token")
	}
	if !cfg.worksHere() {
		word = ""
	} else if utf8.RuneCountInString(word) < leastWord {
		return fmt.Errorf("agents may work directly on this computer, so choose a password of %d characters or more", leastWord)
	}
	return a.withKeeper(func(ctx context.Context, program string) error {
		var locked []byte
		var err error
		if word == "" { // if direct work was switched on meanwhile, keep takes this one out again
			locked, err = seal.LockWithoutPassword([]byte(token))
		} else {
			locked, err = seal.LockWithPassword([]byte(token), word)
		}
		if err != nil {
			return err
		}
		v := Vault{ID: store.NewID(), Kind: "1password", Name: name, Reads: reads, Token: locked, Word: word != ""}
		if err := a.keep(func(c *Config) { c.Vaults = append(slices.Clone(c.Vaults), v) }); err != nil {
			return err
		}
		if err := a.tryVault(ctx, program, v.ID, token); err != nil {
			left := ""
			if v, ok := a.vault(v.ID); ok && v.Note != nil {
				left = "; a made-up value can still be in the vault, called " + v.Note.Name + "-try, and you can delete it there"
			}
			a.dropVault(v.ID)
			return fmt.Errorf("%w%s", err, left)
		}
		return nil
	})
}

// TryVault does that again, with the password if it has one.
func (a *App) TryVault(id, word string) error {
	if !a.hasKeeper() {
		return errNoKeeper
	}
	return a.withKeeper(func(ctx context.Context, program string) error {
		v, ok := a.vault(id)
		if !ok {
			return errVaultGone
		}
		token, err := a.openVault(v, word)
		if err != nil {
			return err
		}
		defer clear(token)
		err = a.tryVault(ctx, program, id, string(token))
		a.vaults.says(id, err)
		return err
	})
}

// openVault gives the sign-in of a vault. Where agents may work directly it has to be locked with
// a password, whatever the settings say of it: a program that can change its token there can
// change that too.
func (a *App) openVault(v Vault, word string) (token []byte, err error) {
	if a.Config().worksHere() || v.Word || word != "" {
		token, err = seal.OpenWithPassword(v.Token, word)
	} else {
		token, err = seal.OpenWithoutPassword(v.Token)
	}
	if err == nil && a.vaults.opened != nil {
		a.vaults.opened(token)
	}
	return token, err
}

// RemoveVault takes the sign-in away, also while it is tried.
func (a *App) RemoveVault(id string) error {
	if _, ok := a.vault(id); !ok {
		return errVaultGone
	}
	if err := a.dropVault(id); err != nil {
		return err
	}
	if len(a.Config().Vaults) == 0 && a.vaults.turn.TryLock() {
		defer a.vaults.turn.Unlock()
		a.tidyKeeper("")
	}
	return nil
}

func (a *App) dropVault(id string) error {
	a.vaults.says(id, nil)
	return a.keep(func(c *Config) {
		c.Vaults = slices.DeleteFunc(slices.Clone(c.Vaults), func(v Vault) bool { return v.ID == id })
	})
}

func (a *App) vault(id string) (Vault, bool) {
	all := a.Config().Vaults
	if at := slices.IndexFunc(all, func(v Vault) bool { return v.ID == id }); at >= 0 {
		return all[at], true
	}
	return Vault{}, false
}

// noteVault changes one that is still there.
func (a *App) noteVault(id string, do func(*Vault)) error {
	there := false
	err := a.keep(func(c *Config) {
		c.Vaults = slices.Clone(c.Vaults)
		for i := range c.Vaults {
			if c.Vaults[i].ID == id {
				there = true
				do(&c.Vaults[i])
			}
		}
	})
	if err == nil && !there {
		err = errVaultGone
	}
	return err
}

func (x *vaults) says(id string, err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.problem, id)
	if err != nil && err != errVaultGone {
		if x.problem == nil {
			x.problem = map[string]string{}
		}
		x.problem[id] = err.Error()
	}
}

func (x *vaults) does(what string) {
	x.mu.Lock()
	x.busy = what
	x.mu.Unlock()
}

// ---- Nobody works directly meanwhile ----

// enter waits as long as a vault is in use, and as long as any keeper lives, also one of an app
// that is gone: it has the sign-in to the vault, and perhaps keys. Whoever is about to work
// directly on this computer asks this first. That is no wall: what an agent left on this
// computer to start in another way goes on.
func (x *vaults) enter(ctx context.Context) (leave func(), err error) {
	for {
		if leave := x.tryEnter(); leave != nil {
			return leave, nil
		}
		select {
		case <-time.After(gateLook):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

const gateLook = 50 * time.Millisecond

// tryEnter gives nothing if it has to wait.
func (x *vaults) tryEnter() (leave func()) {
	x.mu.Lock() // a keeper only starts, and is written down, while aside holds it shut
	defer x.mu.Unlock()
	if x.shut || len(x.keepers.running()) > 0 {
		return nil
	}
	x.inside++
	return sync.OnceFunc(func() { x.mu.Lock(); x.inside--; x.mu.Unlock() })
}

// These say the same whatever goes on, because sessions see them: how far a key change is goes
// only to a person, with the key change itself.
const (
	gateWaits = "wait until the vault is not in use"
	gateWhy   = "Workmate uses a vault on this computer now, for a key, and no agent works directly here until that is done. That can take long if it waits for a person: the Workmate window of this computer shows what it needs."
	gateOver  = "The vault is not in use any more."
)

var errGate = errors.New("Nothing was run. " + gateWhy + " Tell the user, and try it again after that.")

// Shorter than this nobody hears of it, and a command from another session waits no longer than
// farGate: its agent stands still meanwhile.
var (
	gateSilent = time.Second
	farGate    = time.Minute
)

// passGate is enter for a message of a session. If it takes long the conversation says why, and
// an update does not wait for it, as at waitForRoom. A session that only wakes has no turn to
// say it in.
func (a *App) passGate(ctx context.Context, session string, wakes bool) error {
	x := &a.vaults
	if leave := x.tryEnter(); leave != nil {
		leave() // from here on aside finds this session by itself
		return nil
	}
	a.update.leave(session)
	defer a.update.enter(ctx, session)
	told, from := "", time.Now()
	say := func(ev wire.Event) {
		if told != "" {
			ev.ID, ev.At = told, time.Now().UnixMilli()
			a.record(session, ev)
		}
	}
	for {
		if a.update.held() { // the same message comes again if this app is replaced
			say(wire.Event{Kind: wire.Result, OK: true, Text: "Workmate is being updated. This goes on after that."})
			told, from = "", time.Now()
			a.update.enter(ctx, session)
			a.update.leave(session)
		}
		if err := ctx.Err(); err != nil {
			say(wire.Event{Kind: wire.Result, Text: "Stopped before the vault was free."})
			return err
		}
		if leave := x.tryEnter(); leave != nil {
			leave()
			say(wire.Event{Kind: wire.Result, OK: true, Text: gateOver})
			return nil
		}
		if told == "" && !wakes && time.Since(from) >= gateSilent {
			told = store.NewID()
			say(wire.Event{Kind: wire.Tool, Tool: wire.Self, Text: gateWaits, Detail: gateWhy + " The message goes on by itself after that. Stop takes it back."})
		}
		pause(ctx, gateLook)
	}
}

// aside holds back who comes now, and says whether somebody works directly already. An agent
// that has nothing to do can still begin a turn by itself, so it goes: its next message starts
// it again. Once this gives free, no agent is directly on this computer. After free none begins as
// long as a keeper lives, see enter.
func (a *App) aside(ctx context.Context) (free func(), err error) {
	x := &a.vaults
	x.mu.Lock()
	x.shut = true
	inside := x.inside
	x.mu.Unlock()
	free = func() {
		x.mu.Lock()
		x.shut = false
		x.mu.Unlock()
	}
	// In this order: a session on its way to its agent is in the one list, and then in the other. One
	// that only waits for room on a drive is in none, and comes to passGate after that, which is shut.
	if inside > 0 || slices.ContainsFunc(a.onTheWay(), func(id string) bool {
		w := a.works.get(id)
		return w.Place == wire.Direct || w.Folder == "" // of a new one it is not known yet
	}) || !a.opt.Agent.Vacate(ctx) {
		free()
		return nil, errAtWork
	}
	return free, nil
}

// withKeeper does something with the keeper, while nobody works directly here.
func (a *App) withKeeper(do func(ctx context.Context, program string) error) error {
	x := &a.vaults
	if !x.turn.TryLock() {
		return errVaultBusy
	}
	defer x.turn.Unlock()
	if err := x.keepers.free(); err != nil {
		return err
	}
	defer x.does("")
	// Not that of the request: a page that goes away may not end this halfway.
	ctx, cancel := context.WithTimeout(context.Background(), fetchTime+2*keeperTime)
	defer cancel()
	x.does("fetching")
	get := a.keeperFile
	if x.run != nil {
		get = x.run
	}
	program, letGo, err := get(ctx)
	if err != nil {
		return err
	}
	defer letGo()
	free, err := a.aside(ctx)
	if err != nil {
		return err
	}
	defer free()
	x.does("trying")
	return do(ctx, program)
}

// ---- The program ----

func (k keeperRelease) address() string {
	return cmp.Or(k.at, "https://github.com/"+release.Repo+"/releases/download/"+k.version+"/"+keeperPack)
}

// keeperFile gives the keeper for one start, as holderFile does for the holder. It is fetched
// if it is not there, or is not that version.
func (a *App) keeperFile(ctx context.Context) (path string, letGo func(), err error) {
	k := keeperNow
	var want [sha256.Size]byte
	if b, err := hex.DecodeString(k.program.Sum); err != nil || copy(want[:], b) != len(want) {
		return "", nil, errNoKeeper
	}
	name := keeperName + k.program.Sum[:16] + ".exe"
	at := filepath.Join(a.opt.Dir, keeperDir, name)
	if path, letGo, err = pinned(at, want); err == nil {
		return path, letGo, nil
	}
	b, err := k.fetch(ctx)
	if err != nil {
		return "", nil, err
	}
	a.tidyKeeper(name)
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return "", nil, err
	}
	if err := store.WriteFile(at, b); err != nil {
		return "", nil, err
	}
	if path, letGo, err = pinned(at, want); err != nil {
		return "", nil, fmt.Errorf("the program that uses the vault cannot be started: %w", err)
	}
	return path, letGo, nil
}

func isContent(b []byte, c release.Content) bool {
	sum := sha256.Sum256(b)
	return int64(len(b)) == c.Size && hex.EncodeToString(sum[:]) == c.Sum
}

func (k keeperRelease) fetch(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	fail := func(why any) ([]byte, error) {
		return nil, fmt.Errorf("the program that uses the vault could not be fetched: %v", why)
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, k.address(), nil)
	if err != nil {
		return fail(err)
	}
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(resp.Status)
	}
	pack, err := io.ReadAll(io.LimitReader(resp.Body, k.pack.Size+1))
	if err != nil {
		return fail(err)
	}
	if !isContent(pack, k.pack) {
		return fail("it is not the file that this version of Workmate knows")
	}
	b, err := packed.OpenTo(pack, k.program.Size)
	if err != nil || !isContent(b, k.program) {
		return fail("what is in it is not the program that this version of Workmate knows")
	}
	return b, nil
}

// tidyKeeper removes the keepers that nobody uses, all but one.
func (a *App) tidyKeeper(but string) {
	dir := filepath.Join(a.opt.Dir, keeperDir)
	list, _ := os.ReadDir(dir)
	for _, f := range list {
		if f.Name() != but && (strings.HasPrefix(f.Name(), keeperName) || strings.HasPrefix(f.Name(), ".new-")) {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
	os.Remove(dir) // only if nothing is in it
}

// ---- Talking with it ----

// tryVault lets the keeper try one, and first remove what an earlier try left there.
func (a *App) tryVault(ctx context.Context, program, id, token string) error {
	v, ok := a.vault(id)
	if !ok {
		return errVaultGone
	}
	task := speak.Task{Do: speak.Try, Vault: speak.Vault{Kind: v.Kind, Name: v.Name, Reads: v.Reads, Token: speak.NewSecret(token)}}
	began := func(p proc) error {
		return a.vaults.keepers.add(keeperRun{ID: store.NewID(), Proc: p, Vault: v.Name, At: time.Now().UnixMilli()})
	}
	about := func(n speak.Note) error { return a.noteVault(id, func(v *Vault) { v.Note = &n }) }
	if v.Note != nil {
		first := task
		first.Do, first.Note = speak.Mend, v.Note
		end, why, err := ask(ctx, program, first, began, about)
		if err != nil {
			return err
		}
		if end.Left {
			return vaultSays(why)
		}
	}
	end, why, err := ask(ctx, program, task, began, about)
	if err != nil {
		return err
	}
	works := end.End == laiddown.AtWork && why == ""
	if err := a.noteVault(id, func(v *Vault) {
		if !end.Left {
			v.Note = nil
		}
		if works {
			v.Tried = time.Now().UnixMilli()
		}
	}); err != nil {
		return err
	}
	if !works {
		a.journal.write("a vault was tried and does not work: " + string(why))
		return vaultSays(why)
	}
	return nil
}

// vaultSays gives a reason of the keeper in words for a person.
func vaultSays(why speak.Reason) error {
	switch why {
	case speak.VaultAway:
		return errors.New("1Password cannot be reached now; look at the connection and try it again")
	case speak.VaultTooWide:
		return errors.New("this token reaches more vaults than you named, so Workmate does not use it; make a service account for only those")
	case speak.VaultUnknown:
		return errors.New("this token does not reach a vault with that name; look at the name and at the vaults of the service account")
	}
	return errors.New("1Password refuses it; the service account has to be able to read and write in this vault")
}

// passedKeeper is all that the keeper gets to know of the environment. So no variable makes it
// go by a proxy, trust other certificates or keep its memory.
var passedKeeper = []string{"SystemRoot"}

// onlyFor makes a command of the keeper: apart from the app, and with only those variables.
func onlyFor(c *exec.Cmd, program string) {
	alone(c)
	c.Dir, c.Env = filepath.Dir(program), []string{}
	for _, name := range passedKeeper {
		if v, ok := os.LookupEnv(name); ok {
			c.Env = append(c.Env, name+"="+v)
		}
	}
}

// ask starts a keeper for a task that can only try, and waits for its end. It has no key that
// could get lost, so it is ended when the time is over. The sign-in goes over its input, and
// only after began wrote down which keeper it is: without its task a keeper does nothing.
func ask(ctx context.Context, program string, task speak.Task, began func(proc) error, about func(speak.Note) error) (end speak.Say, why speak.Reason, err error) {
	ctx, cancel := context.WithTimeout(ctx, keeperTime)
	defer cancel()
	c := exec.CommandContext(ctx, program)
	onlyFor(c, program)
	c.WaitDelay = 5 * time.Second
	in, err := c.StdinPipe()
	if err != nil {
		return end, "", err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return end, "", err
	}
	if err := c.Start(); err != nil {
		return end, "", fmt.Errorf("the program that uses the vault does not start: %w", err)
	}
	defer func() {
		cancel() // after its end there is nothing that it still has to do
		c.Wait()
	}()
	if err := began(proc{PID: c.Process.Pid, Born: born(c.Process.Pid)}); err != nil {
		return end, "", err
	}
	say := json.NewEncoder(in)
	say.Encode(speak.Order{Do: speak.Start, Task: &task})
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var s speak.Say
		if json.Unmarshal(lines.Bytes(), &s) != nil {
			return end, "", errKeeper
		}
		switch s.Say {
		case speak.About:
			do := speak.Order{Do: speak.Go, To: s.N}
			if s.Note == nil {
				return end, "", errKeeper
			}
			if err = about(*s.Note); err != nil {
				do = speak.Order{Do: speak.Stop}
			}
			say.Encode(do)
		case speak.Ask: // the person hears why, and can try it again
			why = s.Why
			say.Encode(speak.Order{Do: speak.Stop})
		case speak.Refused:
			return end, "", errToken
		case speak.End:
			return s, cmp.Or(why, s.Why), err
		}
	}
	return end, "", errKeeper
}
