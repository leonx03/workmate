package app

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Admin lets sessions run commands with the rights of an administrator of Windows. A
// person switches it on, for one session or for all. The commands go through a helper
// that a person set up once; see the package admin.

const (
	adminEvery = 5 * time.Second // how often to look whether a time is over
	adminPast  = 100             // switches that are kept
	adminGone  = 5 * time.Second // after a stop: the helper ends the command a moment later
)

// Admin is the helper of this computer. A test puts another one in its place.
type Admin interface {
	Here() bool
	Ready(key ed25519.PublicKey) error
	Setup(key ed25519.PublicKey) error // it asks the person at the computer
	Remove() error                     // the same
	Start(ctx context.Context, key ed25519.PrivateKey) (AdminHeld, error)
	Log(most int) ([]admin.Line, error)
	Folder() string // of the helper, with that log in it, so it stays closed for agents
}

// AdminHeld is a helper that runs until it is let go.
type AdminHeld interface {
	Run(ctx context.Context, t admin.Task) (string, error)
	Done() <-chan struct{}
	Close()
}

type realAdmin struct{}

func (realAdmin) Here() bool { return admin.Here }

func (realAdmin) Ready(key ed25519.PublicKey) error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	return admin.Ready(me, key)
}

func (realAdmin) Setup(key ed25519.PublicKey) error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	helper, err := helperBeside(me)
	if err != nil {
		return err
	}
	return admin.Setup(helper, me, key)
}

func (realAdmin) Remove() error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	helper, err := helperBeside(me)
	if err != nil {
		return err
	}
	return admin.Remove(helper)
}

func helperBeside(me string) (string, error) {
	file := filepath.Join(filepath.Dir(me), "workmate-admin.exe")
	if _, err := os.Stat(file); err != nil {
		return "", errors.New("workmate-admin.exe is not in the folder of Workmate. Put it there; it comes with each version")
	}
	return file, nil
}

func (realAdmin) Start(ctx context.Context, key ed25519.PrivateKey) (AdminHeld, error) {
	h, err := admin.Start(ctx, key)
	if err != nil {
		return nil, err
	}
	return h, nil
}

func (realAdmin) Folder() string { return admin.Folder() }

func (realAdmin) Log(most int) ([]admin.Line, error) { return admin.Log(most) }

// adminKept is what stands in admin.json.
type adminKept struct {
	Key      []byte                  `json:"key"` // the seed of the key that the helper knows
	All      *wire.AdminOn           `json:"all,omitempty"`
	Sessions map[string]wire.AdminOn `json:"sessions,omitempty"`
	Past     []AdminSwitch           `json:"past,omitempty"` // the newest last
}

// AdminSwitch is one time that somebody switched it.
type AdminSwitch struct {
	At      int64  `json:"at"` // Unix milliseconds
	Do      string `json:"do"`
	Session string `json:"session,omitempty"` // empty is all of them
	By      string `json:"by,omitempty"`
	Minutes int    `json:"minutes,omitempty"`
}

type admins struct {
	path string

	mu      sync.Mutex
	kept    adminKept
	busy    bool   // somebody is switching it on
	turning string // for which session; empty is all of them
	cut     bool   // and meanwhile somebody switched that off
	problem string
	runs    map[string]map[*adminRun]bool

	telling sync.Mutex

	prompt sync.Mutex // held while Windows asks a person; taken before helper
	helper sync.Mutex // held while the helper starts or stops; taken before mu
	held   AdminHeld
}

type adminRun struct{ stop context.CancelCauseFunc }

var (
	errAdminOff   = errors.New("a person switched Admin off, so the command was stopped")
	errAdminOver  = errors.New("the time of Admin was over, so the command was stopped")
	errAdminHalt  = errors.New("the session was stopped, and the command with it")
	errAdminBoxed = errors.New("on this computer agents only work in the sandbox, so Admin cannot be on")
	errAdminFirst = errors.New("the first time is at the computer itself: switch Admin on there, in the Workmate window, and choose Yes when Windows asks")
)

func (x *admins) open(path string) error {
	x.path, x.runs = path, map[string]map[*adminRun]bool{}
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &x.kept)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Then it is off, and the helper has to be set up again. That is safe.
		log.Printf("what is known of Admin cannot be read, so it is off: %v", err)
		x.kept = adminKept{}
	}
	if len(x.kept.Key) != ed25519.SeedSize {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		x.kept = adminKept{Key: key.Seed()}
	}
	if x.kept.Sessions == nil {
		x.kept.Sessions = map[string]wire.AdminOn{}
	}
	return nil
}

func (x *admins) key() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(x.kept.Key) }

func (x *admins) public() ed25519.PublicKey { return x.key().Public().(ed25519.PublicKey) }

// save writes it down. The caller holds x.mu.
func (x *admins) save() error {
	b, err := json.Marshal(x.kept)
	if err != nil {
		return err
	}
	return store.WriteFile(x.path, b)
}

func counts(x wire.AdminOn, now int64) bool { return !x.Off && (x.Until == 0 || x.Until > now) }

// on says whether a session has it now. The caller holds x.mu.
func (x *admins) on(session string) bool {
	now := time.Now().UnixMilli()
	own, has := x.kept.Sessions[session]
	return !own.Off && (has && counts(own, now) || x.kept.All != nil && counts(*x.kept.All, now))
}

// any says whether a session could have it. The caller holds x.mu.
func (x *admins) any() bool {
	now := time.Now().UnixMilli()
	if x.kept.All != nil && counts(*x.kept.All, now) {
		return true
	}
	for _, own := range x.kept.Sessions {
		if counts(own, now) {
			return true
		}
	}
	return false
}

// end stops the commands of sessions that do not have it any more. The caller holds x.mu.
func (x *admins) end(why error) {
	for session, runs := range x.runs {
		if !x.on(session) {
			for r := range runs {
				r.stop(why)
			}
		}
	}
}

// AdminState is how it is on this computer, for the page. It is nothing where it cannot be.
func (a *App) AdminState() *wire.Admin {
	if !a.opt.Admin.Here() {
		return nil
	}
	x := &a.admins
	x.mu.Lock()
	defer x.mu.Unlock()
	out := &wire.Admin{Ready: a.opt.Admin.Ready(x.public()) == nil, Busy: x.busy, Problem: x.problem, Sessions: map[string]wire.AdminOn{}}
	if a.mode() == wire.ModeSandbox {
		out.Never = errAdminBoxed.Error()
	}
	now := time.Now().UnixMilli()
	if x.kept.All != nil && counts(*x.kept.All, now) {
		all := *x.kept.All
		out.All = &all
	}
	for id, own := range x.kept.Sessions {
		if own.Off && out.All != nil || counts(own, now) {
			out.Sessions[id] = own
		}
	}
	return out
}

// tellAdmin lets the server, and so every page, know. It does not wait for that: the
// switch counts here. One tells at a time, so the last word is how it is now.
func (a *App) tellAdmin() { go a.tellsAdmin() }

func (a *App) tellsAdmin() {
	a.admins.telling.Lock()
	defer a.admins.telling.Unlock()
	b, err := json.Marshal(a.AdminState())
	if err == nil {
		err = a.post(context.Background(), "/api/app/admin", b)
	}
	if err != nil { // the next link tells it
		log.Printf("the server does not know how Admin is: %v", err)
	}
}

// SetAdmin is what a person says about it. here is the window of this computer: only
// there Windows can ask, so only there the helper is set up.
func (a *App) SetAdmin(q wire.AdminWord, by string, here bool) error {
	return a.takeAdmin(q, by, here)()
}

// takeAdmin takes a word at once, and gives what is left to do, which can take long. So
// words count in the order in which they came: an off that follows an on always wins.
func (a *App) takeAdmin(q wire.AdminWord, by string, here bool) (rest func() error) {
	no := func(err error) func() error { return func() error { return err } }
	if !a.opt.Admin.Here() {
		return no(admin.ErrSystem)
	}
	switch q.Do {
	case wire.AdminTurnOn:
		if err := a.adminMay(q); err != nil {
			return no(err)
		}
		return func() error { return a.adminOn(q, by, here) }
	case wire.AdminTurnOff, wire.AdminNone, wire.AdminDrop:
		return a.adminOff(q, by)
	}
	return no(errors.New("unreadable request"))
}

// adminMay looks whether it can be switched on, and says that somebody is at it.
func (a *App) adminMay(q wire.AdminWord) error {
	x := &a.admins
	if !slices.Contains(wire.AdminMinutes, q.Minutes) {
		return errors.New("Admin cannot be on for that long")
	}
	if q.Session != "" && a.works.get(q.Session).Folder == "" {
		return errors.New("this session did not begin on this computer yet; send it a message first")
	}
	if a.mode() == wire.ModeSandbox {
		return errAdminBoxed
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy {
		return errors.New("Admin is being switched on already")
	}
	x.busy, x.turning, x.cut, x.problem = true, q.Session, false, ""
	return nil
}

func (a *App) adminOn(q wire.AdminWord, by string, here bool) error {
	x := &a.admins
	a.tellAdmin()
	err := a.adminStart(here)
	x.mu.Lock()
	x.busy = false
	if err == nil && x.cut {
		err = errors.New("Admin was switched off while it was being switched on")
	}
	if err == nil {
		old := x.copy()
		on := wire.AdminOn{By: by}
		if q.Minutes > 0 {
			on.Until = time.Now().Add(time.Duration(q.Minutes) * time.Minute).UnixMilli()
		}
		if q.Session == "" {
			x.kept.All, x.kept.Sessions = &on, map[string]wire.AdminOn{}
		} else {
			x.kept.Sessions[q.Session] = on
		}
		x.past(q, by)
		if err = x.save(); err != nil {
			x.kept = old
			err = fmt.Errorf("Admin stays off, because this cannot be written down: %w", err)
		}
	}
	if err != nil {
		x.problem = err.Error()
	}
	x.mu.Unlock()
	a.adminLook(errAdminOff)
	a.tellAdmin()
	if err == nil && q.Session != "" {
		a.adminTold(q.Session, "Admin is on", q, by)
	}
	return err
}

// adminFailed shows on every page why something from elsewhere did not work.
func (a *App) adminFailed(err error) {
	a.admins.mu.Lock()
	a.admins.problem = err.Error()
	a.admins.mu.Unlock()
	a.tellAdmin()
}

func (x *admins) copy() adminKept {
	k := x.kept
	k.Sessions = map[string]wire.AdminOn{}
	for id, own := range x.kept.Sessions {
		k.Sessions[id] = own
	}
	k.Past = slices.Clone(k.Past)
	return k
}

func (x *admins) past(q wire.AdminWord, by string) {
	x.kept.Past = append(x.kept.Past, AdminSwitch{time.Now().UnixMilli(), q.Do, q.Session, by, q.Minutes})
	if n := len(x.kept.Past) - adminPast; n > 0 {
		x.kept.Past = slices.Clone(x.kept.Past[n:])
	}
}

// adminStart makes sure that the helper runs, so that a switch that is on also works.
func (a *App) adminStart(here bool) error {
	x := &a.admins
	switch err := a.opt.Admin.Ready(x.public()); {
	case err == nil:
	case !here && errors.Is(err, admin.ErrNotSet):
		return errAdminFirst
	case !here:
		return fmt.Errorf("%w. That is at the computer itself: switch Admin on there, in the Workmate window", err)
	default:
		// The key first, or a restart would need the setup once more.
		x.mu.Lock()
		err := x.save()
		x.mu.Unlock()
		if err != nil {
			return fmt.Errorf("Admin stays off, because its key cannot be written down: %w", err)
		}
		x.helper.Lock()
		x.letGo()
		x.helper.Unlock()
		x.prompt.Lock()
		err = a.opt.Admin.Setup(x.public())
		x.prompt.Unlock()
		if err != nil {
			return err
		}
	}
	_, err := a.adminHelper(context.Background())
	return err
}

// adminHelper gives the helper that runs, or starts it.
func (a *App) adminHelper(ctx context.Context) (AdminHeld, error) {
	x := &a.admins
	x.helper.Lock()
	defer x.helper.Unlock()
	if x.held != nil {
		select {
		case <-x.held.Done():
			x.letGo()
		default:
			return x.held, nil
		}
	}
	h, err := a.opt.Admin.Start(ctx, x.key())
	if err != nil {
		return nil, err
	}
	x.held = h
	return h, nil
}

// letGo ends the helper. The caller holds x.helper.
func (x *admins) letGo() {
	if x.held != nil {
		x.held.Close()
		x.held = nil
	}
}

// adminOff switches it off at once. What is left is to tell that, and to end the helper.
func (a *App) adminOff(q wire.AdminWord, by string) (rest func() error) {
	x := &a.admins
	x.mu.Lock()
	defer x.mu.Unlock()
	was := x.any()
	if q.Do == wire.AdminNone || q.Session == x.turning || q.Do == wire.AdminTurnOff && x.turning == "" {
		x.cut = true
	}
	if own, known := x.kept.Sessions[q.Session]; q.Do == wire.AdminDrop && (!known || own.Off && x.kept.All != nil) {
		// Off stays off: somebody can take the session back while it is on for all.
		for r := range x.runs[q.Session] {
			r.stop(errAdminHalt)
		}
		return func() error { return nil }
	}
	x.problem = ""
	switch {
	case q.Do == wire.AdminNone:
		x.kept.All, x.kept.Sessions = nil, map[string]wire.AdminOn{}
	case q.Do == wire.AdminDrop:
		delete(x.kept.Sessions, q.Session)
	case q.Session == "":
		x.kept.All = nil
		for id, own := range x.kept.Sessions {
			if own.Off {
				delete(x.kept.Sessions, id)
			}
		}
	case x.kept.All != nil:
		x.kept.Sessions[q.Session] = wire.AdminOn{Off: true, By: by}
	default:
		delete(x.kept.Sessions, q.Session)
	}
	if was {
		x.past(q, by)
	}
	x.end(errAdminOff)
	err := x.save() // off counts at once, whatever the disk does
	return func() error {
		a.adminLook(errAdminOff)
		a.tellAdmin()
		if q.Do == wire.AdminTurnOff && q.Session != "" {
			a.adminTold(q.Session, "Admin is off", q, by)
		}
		if err != nil {
			return fmt.Errorf("Admin is off, but that cannot be written down, so it can be on again after a restart: %w", err)
		}
		return nil
	}
}

// adminTold puts a switch in the conversation, for who reads it later.
func (a *App) adminTold(session, what string, q wire.AdminWord, by string) {
	if a.works.get(session).Folder == "" {
		return
	}
	id, now := store.NewID(), time.Now().UnixMilli()
	how := "Switched by " + cmp.Or(by, "somebody") + "."
	if q.Minutes > 0 {
		how += fmt.Sprintf(" It ends by itself after %d hour%s.", q.Minutes/60, map[bool]string{true: "s"}[q.Minutes > 60])
	}
	a.record(session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: what, At: now})
	a.record(session, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: how, At: now})
}

// adminLook ends what has no right to go on: commands of who has it no more, and the
// helper when nobody has it.
func (a *App) adminLook(why error) {
	x := &a.admins
	x.mu.Lock()
	x.end(why)
	any := x.any() || x.busy
	x.mu.Unlock()
	if any {
		return
	}
	x.helper.Lock()
	defer x.helper.Unlock()
	x.mu.Lock()
	any = x.any() || x.busy
	x.mu.Unlock()
	if !any {
		x.letGo()
	}
}

// watchAdmin ends it when a time is over.
func (a *App) watchAdmin(ctx context.Context) {
	if !a.opt.Admin.Here() {
		return
	}
	for ctx.Err() == nil {
		pause(ctx, adminEvery)
		a.adminOver()
	}
}

func (a *App) adminOver() {
	x := &a.admins
	now := time.Now().UnixMilli()
	over := func(on wire.AdminOn) bool { return !on.Off && on.Until != 0 && on.Until <= now }
	x.mu.Lock()
	ended := false
	if x.kept.All != nil && over(*x.kept.All) {
		x.kept.All, ended = nil, true
		for id, own := range x.kept.Sessions {
			if own.Off {
				delete(x.kept.Sessions, id)
			}
		}
	}
	for id, own := range x.kept.Sessions {
		if over(own) {
			delete(x.kept.Sessions, id)
			ended = true
		}
	}
	if ended {
		x.save() // the time in it counts, whatever the disk does
	}
	x.mu.Unlock()
	if ended {
		a.adminLook(errAdminOver)
		a.tellAdmin()
	}
}

// stop ends the commands of one session, because that was stopped.
func (x *admins) stop(session string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for r := range x.runs[session] {
		r.stop(errAdminHalt)
	}
}

// closeAdmin ends all of it, when the app closes. Who has it stays written down.
func (a *App) closeAdmin() {
	x := &a.admins
	x.helper.Lock()
	defer x.helper.Unlock()
	x.letGo()
}

// RemoveAdmin switches it off for all, and takes the helper off this computer.
func (a *App) RemoveAdmin(by string) error {
	if !a.opt.Admin.Here() {
		return admin.ErrSystem
	}
	if err := a.SetAdmin(wire.AdminWord{Do: wire.AdminNone}, by, true); err != nil {
		return err
	}
	x := &a.admins
	x.helper.Lock()
	x.letGo()
	x.helper.Unlock()
	x.prompt.Lock()
	err := a.opt.Admin.Remove()
	x.prompt.Unlock()
	if err == nil { // somebody can have switched it on while Windows asked
		err = a.SetAdmin(wire.AdminWord{Do: wire.AdminNone}, by, true)
	}
	a.tellAdmin()
	return err
}

// AdminPast is the log for the window: what ran, and who switched it.
func (a *App) AdminPast() (map[string]any, error) {
	list, err := a.opt.Admin.Log(adminPast)
	x := &a.admins
	x.mu.Lock()
	defer x.mu.Unlock()
	past := slices.Clone(x.kept.Past)
	slices.Reverse(past)
	return map[string]any{"ran": list, "switched": past}, err
}

// ---- The tool ----

var adminTool = agent.Tool{Name: "run_as_admin", Description: "Runs one PowerShell command with administrator rights on the user's Windows computer, without a prompt. It runs on the computer itself, also if you work in a sandbox. Only for a step that really needs those rights: first look for a way without them. It works while the user has Admin switched on for this session. If it is off, do not wait and do not cause a prompt of Windows: go on with what can be done without it, and tell the user which step waits for Admin. It gives the output, within 10 minutes. A program that needs clicks does not work.",
	Input: map[string]any{"type": "object", "required": []string{"command", "reason"}, "properties": map[string]any{
		"command": str("PowerShell, complete. Nothing of an earlier command stays."),
		"folder":  str("Full path on the computer of the folder to run in. Leave out for the home folder of the user."),
		"reason":  str("Why this needs administrator rights, in one sentence for the user."),
	}}}

func init() {
	if admin.Here { // on another system it could never work
		tools = append(tools, adminTool)
	}
}

const adminNot = "Admin is off for this session, so nothing ran. Go on with what can be done without it, and tell the user which step waits: they can switch Admin on in the bar below the conversation."

// mayAdmin says why a session may not run a command as administrator, if it may not,
// apart from the switch.
func (a *App) mayAdmin(w work, command, dir string) error {
	list := a.rules(w)
	f := rights.Around(list, w.Folder)
	act := agent.Action{What: wire.Run, Command: command, Dir: dir, Power: true}
	switch {
	case !a.opt.Admin.Here():
		return admin.ErrSystem
	case a.outbox.broken(): // what cannot be written down does not happen
		return errors.New("this computer cannot write down what an agent does, so it runs nothing as administrator")
	case a.mode() == wire.ModeSandbox:
		return errAdminBoxed
	case f == nil || may(list, w) != nil:
		return errors.New("this account may not work in this folder")
	case rights.Least(rights.Of(f, w.Account).Run, rights.Of(f, w.Account).Write) == wire.No:
		return errors.New("this account may not run commands in this folder, so not as administrator either")
	case stays(list, w) && kinds.GitHub(command), a.refused(w, act) != "", kinds.Pushes(command, true), kinds.Merges(command, true), len(kinds.Landings(command, startOf(w, act))) > 0:
		return errors.New("a push, a merge or something else at GitHub needs no administrator rights; do that in the usual way")
	case kinds.Serves(command, true):
		return errors.New("only a person links devices or replaces Workmate, so that does not run as administrator")
	}
	return nil
}

func (a *App) runAsAdmin(session string, input json.RawMessage) (string, bool) {
	var q struct{ Command, Folder, Reason string }
	if json.Unmarshal(input, &q) != nil || strings.TrimSpace(q.Command) == "" {
		return "unreadable input", false
	}
	if q.Folder == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err.Error(), false
		}
		q.Folder = home
	}
	if !filepath.IsAbs(q.Folder) {
		return "folder has to be a full path on the computer", false
	}
	if err := a.mayAdmin(a.judging(session), q.Command, q.Folder); err != nil {
		return err.Error(), false
	}
	// From here switching it off, or stopping the session, stops this.
	x := &a.admins
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	r := &adminRun{stop}
	x.mu.Lock()
	if !x.on(session) {
		x.mu.Unlock()
		return adminNot, false
	}
	if x.runs[session] == nil {
		x.runs[session] = map[*adminRun]bool{}
	}
	x.runs[session][r] = true
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		if delete(x.runs[session], r); len(x.runs[session]) == 0 {
			delete(x.runs, session)
		}
	}()
	// It works directly on this computer, also for a session in the sandbox. So it waits for a
	// vault that is in use, and what the session may can have changed meanwhile.
	short, cancel := context.WithTimeout(ctx, farGate)
	leave, err := a.vaults.enter(short)
	cancel()
	if err != nil {
		return cmp.Or(context.Cause(ctx), errGate).Error(), false
	}
	defer func() {
		if ctx.Err() != nil {
			time.AfterFunc(adminGone, leave)
			return
		}
		leave()
	}()
	x.mu.Lock()
	on := x.on(session)
	x.mu.Unlock()
	if !on { // its time ended meanwhile, and nobody looked yet
		return errAdminOver.Error(), false
	}
	if err := a.mayAdmin(a.judging(session), q.Command, q.Folder); err != nil {
		return err.Error(), false
	}
	what := q.Command + "\nin: " + q.Folder
	if q.Reason != "" {
		what += "\nwhy: " + line(q.Reason)
	}
	if err := a.wentOnBecause(session, "run as administrator", what, "A person switched Admin on for this session, or for all sessions on this computer."); err != nil {
		return err.Error(), false
	}
	h, err := a.adminHelper(ctx)
	if err == nil {
		var text string
		if text, err = h.Run(ctx, admin.Task{Session: session, Command: q.Command, Dir: q.Folder}); err == nil {
			return cmp.Or(text, "(no output)"), true
		}
		if ctx.Err() == nil {
			return strings.TrimSpace(text + "\n" + err.Error()), false
		}
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	a.adminLook(errAdminOff) // it can have started just when nobody had it any more
	return err.Error(), false
}
