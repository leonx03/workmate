package app

import (
	"bytes"
	"cmp"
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
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	runTime   = 10 * time.Minute // for a command that gives its output
	runOutput = 32 << 10         // of that output; the end counts
	startTime = 2 * time.Second  // how long to see whether something starts
	lostTime  = 5 * time.Minute  // without the server
)

// ---- The computer that runs the session ----

var computerTool = agent.Tool{Name: "use_computer", Description: "Uses a computer of the user outside your own files: another one, or the one you run on. Only when the user wants something there. list: which computers can be used now. look: reads a text file or lists a folder. get: copies a file to the shared files, from where shared_files takes it. run: runs a command and gives its output, within 10 minutes. start: starts a program that goes on. The user approves each place that you look in once, and each run and start, unless they chose for this folder that you go on by yourself.",
	Input: map[string]any{"type": "object", "required": []string{"do"}, "properties": map[string]any{
		"do":       map[string]any{"type": "string", "enum": []string{"list", wire.FarLook, wire.FarGet, wire.FarRun, wire.FarStart}},
		"computer": str("Its name, as list gives it."),
		"path":     str("Full path there; ~ is the home folder. For run and start: the folder to work in, which is the home folder if you leave it out."),
		"command":  str("For run and start: PowerShell on windows, sh elsewhere."),
		"reason":   str("Why, in one sentence for the user."),
	}}}

// runsFar reports whether a session may ask for a command on another computer at all.
func (a *App) runsFar(w work) bool {
	f := rights.Around(a.rules(w), w.Folder)
	return f != nil && rights.Least(rights.Of(f, w.Account).Run, rights.Of(f, w.Account).Write) != wire.No
}

// freeFar reports whether a command goes on there as far as its own folder says, for a session that
// goes on by itself. For looks see pushesFar.
func (a *App) freeFar(w work, command string, looks bool) bool {
	return !(a.staysHere(w) && kinds.GitHub(command)) && (!looks || a.mayPush(w) == wire.Yes)
}

// useComputer passes a request on and waits for how it ends. This computer says
// whether the session may leave its sandbox, and asks that before it sends
// anything. The computer that it is for decides about the rest, and asks.
func (a *App) useComputer(session string, w work, input json.RawMessage) (string, bool) {
	var q struct{ Do, Computer, Path, Command, Reason string }
	if json.Unmarshal(input, &q) != nil {
		return "unreadable input", false
	}
	run := q.Do == wire.FarRun || q.Do == wire.FarStart
	if run {
		if !a.runsFar(w) {
			return "This account may not run commands in this folder, so it may not do that elsewhere either.", false
		}
	}
	it := wire.Far{Session: session, To: q.Computer, Do: q.Do, Path: q.Path, Command: q.Command, Reason: line(q.Reason), Real: w.Real}
	if q.Do != "list" {
		if a.boxedIn(w) {
			return errBoxed.Error(), false
		}
		looks := false
		if run {
			if why := a.neverFar(w, q.Computer, q.Command); why != "" {
				return why + ".", false
			}
			_, looks = a.pushesFar(w, q.Computer, q.Command)
		}
		if a.goesOut(w) {
			what := q.Do + ": " + cmp.Or(q.Command, q.Path) + "\non: " + q.Computer
			if run && q.Path != "" {
				what += "\nin: " + q.Path
			}
			// Two computers with one name that are both open get nothing from the server.
			cfg := a.Config()
			if err := a.leave(session, what, q.Reason, cfg.Far && strings.EqualFold(q.Computer, cfg.Name)); err != nil {
				return err.Error(), false
			}
			// What does not go on in its own folder does not elsewhere.
			it.Free = !run || a.freeFar(w, q.Command, looks)
			if it.Free {
				if err := a.wentOn(session, q.Do, what, "The computer that it is for can still ask, by its own setting and folders."); err != nil {
					return err.Error(), false
				}
			}
		}
	}
	b, err := json.Marshal(it)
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

// pushesFar reports whether a command for a computer surely pushes or merges, and
// whether it looks as if it could. Which shell another computer has is not known.
func (a *App) pushesFar(w work, computer, command string) (surely, looks bool) {
	for _, power := range a.shellsOf(computer) {
		surely = surely || len(kinds.Landings(command, startOf(w, agent.Action{Power: power}))) > 0
		looks = looks || kinds.Pushes(command, power) || kinds.Merges(command, power)
	}
	return surely, looks || surely
}

// shellsOf gives whether a command for a computer is for PowerShell, or both if that is not known.
func (a *App) shellsOf(computer string) []bool {
	if !strings.EqualFold(computer, a.Config().Name) {
		return []bool{false, true}
	}
	return []bool{runtime.GOOS == "windows"}
}

// neverFar says why a command may not run on a computer, by the right to push in the folder of the
// session, or nothing if it may.
func (a *App) neverFar(w work, computer, command string) string {
	if a.mayPush(w) != wire.No {
		return ""
	}
	if pushes, _ := a.pushesFar(w, computer, command); pushes {
		return whyNever
	}
	if slices.ContainsFunc(a.shellsOf(computer), func(power bool) bool {
		return len(kinds.Changes(command, startOf(w, agent.Action{Power: power}))) > 0
	}) {
		return whyHubNo
	}
	return ""
}

// ---- Leaving the sandbox ----

const toLeave = "Leave" // the tool of that question

var (
	errBoxed  = errors.New("On this computer agents only work in the sandbox, and nothing leaves it. Do it in the sandbox, or tell the user what you need.")
	errStays  = errors.New("The user did not let this session leave the sandbox. That counts for the whole session, with each tool and for each computer: do not try again, and do it in the sandbox or tell the user what you need. They can take this back by switching Use from sessions off and on again, in Workmate on this computer.")
	errOther  = errors.New("the rights of this session changed while the user was asked; nothing was done")
	errNoTurn = errors.New("there is no answer, because the turn ended or the answer could not be written down; nothing was done")
)

// boxedIn reports whether a session may never leave its sandbox.
func (a *App) boxedIn(w work) bool { return w.Place != wire.Direct && a.mode() == wire.ModeSandbox }

// goesOut reports whether a session goes on by itself outside its own files, once
// it is out of the sandbox: agents do so on this computer, and nothing in its folder
// says otherwise. Where they do not, each step outside asks.
func (a *App) goesOut(w work) bool {
	return a.mode() == wire.ModeAuto && a.hasAll(w) && may(a.rules(w), w) == nil
}

// leave asks once whether a session may leave its sandbox. The yes counts for all
// that it does outside: on this computer and on others, with each tool. It ends with
// the session, when its account or model changes, or when a person switches the use from
// sessions off here; see farChanged. A no counts as widely. A session that works
// directly on the computer has nothing to leave. The caller looked at goesOut before. A
// yes from before all this counts only for what it said then, which is the use of this
// computer: own.
func (a *App) leave(session, what, reason string, own bool) error {
	f := &a.fars
	defer f.one(session)() // so that two steps at once ask one question
	offs := a.works.asks(session)
	w := a.works.get(session)
	if w.Place == wire.Direct {
		return nil
	}
	who := w.Account + " " + w.Real
	if a.keptIn(session, w) {
		return errStays
	}
	if w.Wide == who || own && w.Out == who {
		return nil
	}
	asks := "It still asks for a release to production, for a folder with a rule of its own, and for a merge or a push to the main branch until you choose Always for that project. "
	if a.mayPush(w) != wire.Yes {
		asks = "It still asks for a release to production and for a folder with a rule of its own. Pushing and merging stay refused. "
	}
	cfg := a.Config()
	got, answered := a.opt.Agent.Answered(session, wire.Event{Tool: toLeave, Text: "leave the sandbox", Why: whyLeave, At: time.Now().UnixMilli(),
		Detail: "on: " + cfg.Name + "\nThere is no wall outside the sandbox: this session leaves it and works with all your rights.\n\nIt begins with\n" + what +
			"\n\nsession: " + a.accountName(w.Account) + " in " + w.Folder +
			"\n\nA yes counts for the whole session: after it, this session runs and starts commands, reads and sends files, and gives work to sessions outside the sandbox, without asking again. That is so on this computer, and on your other computers where agents go on by themselves too. It reaches everything there, and nobody looks first. " +
			asks + "The yes ends with the session, when its account or model changes, or when you switch Use from sessions off on this computer. After a no it does not ask this again." + because(reason)})
	if !answered {
		return errNoTurn
	} else if got.Nobody { // no answer for the whole session, as a no is
		return errMissed
	} else if !got.OK {
		f.mu.Lock()
		if f.stays == nil {
			f.stays = map[string]string{}
		}
		f.stays[session] = who
		f.mu.Unlock()
		a.works.change(session, func(w2 *work) { w2.Out, w2.Wide = "", "" })
		return errStays
	}
	now := a.works.change(session, func(w2 *work) {
		if a.works.offs == offs && w2.Account == w.Account && w2.Real == w.Real {
			w2.Out, w2.Wide = who, who
		}
	})
	if now.Wide != who || !a.goesOut(now) {
		return errOther
	}
	return nil
}

// keptIn reports whether a person said no to that.
func (a *App) keptIn(session string, w work) bool {
	a.fars.mu.Lock()
	defer a.fars.mu.Unlock()
	return a.fars.stays[session] == w.Account+" "+w.Real
}

// wentOn shows in the conversation that a step outside goes on without a question of
// its own, and why. What cannot be written down does not happen.
func (a *App) wentOn(session, do, what, more string) error {
	w := a.works.get(session)
	why := "Agents go on by themselves on this computer, also " + a.accountName(w.Account) + " in " + w.Folder + "."
	if w.Place != wire.Direct {
		why += " A person let this session leave the sandbox."
	}
	if more != "" {
		why += " " + more
	}
	return a.wentOnBecause(session, do, what, why)
}

func (a *App) wentOnBecause(session, do, what, why string) error {
	id, now := store.NewID(), time.Now().UnixMilli()
	if err := a.record(session, wire.Event{Kind: wire.Tool, ID: id, Tool: wire.Self, Text: "let this go on without a question: " + do, Detail: what, At: now}); err != nil {
		return err
	}
	return a.record(session, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: why, At: now})
}

// ---- The computer that it is for ----

// fars is what sessions asked of this computer.
type fars struct {
	mu    sync.Mutex
	all   map[string]*far
	stays map[string]string // by session, the account and model that a person did not let out of the sandbox
	turn  map[string]*sync.Mutex
}

type far struct {
	wire.Far
	stop   context.CancelFunc
	asks   bool
	answer chan bool
	nobody bool // it was refused because nobody answered; set before that
	began  time.Time
}

func (f *fars) doing() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, slices.Collect(maps.Keys(f.all))...)
}

// one lets the requests of a session go one by one, so that two at once ask
// one question.
func (f *fars) one(session string) (next func()) {
	f.mu.Lock()
	if f.turn == nil {
		f.turn = map[string]*sync.Mutex{}
	}
	if f.turn[session] == nil {
		f.turn[session] = &sync.Mutex{}
	}
	turn := f.turn[session]
	f.mu.Unlock()
	turn.Lock()
	return turn.Unlock
}

// SetFar lets sessions ask things of this computer, or not any more.
func (a *App) SetFar(on bool) error {
	if on && a.mode() == wire.ModeSandbox {
		return errors.New("on this computer agents only work in the sandbox; that is the first choice in Settings")
	}
	err := a.change(func(c *Config) { c.Far = on })
	if err == nil {
		a.farChanged(on)
	}
	return err
}

// farChanged stops what is busy when sessions may not use this computer any more, and
// takes back what a person said about that, for all sessions that are known here.
func (a *App) farChanged(on bool) {
	f := &a.fars
	f.mu.Lock()
	defer f.mu.Unlock()
	if !on {
		for _, x := range f.all {
			x.stop()
		}
		f.stays = nil
	}
	a.works.unread(!on) // also when it goes on: Workmate can have stopped just before this
}

// asks notes that a session asks to leave its sandbox, and gives how often the use
// from sessions was switched off until now.
func (w *works) asks(session string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.asked == nil {
		w.asked = map[string]int{}
	}
	w.asked[session] = w.offs
	return w.offs
}

// unread takes back where sessions may read. With off they may not leave the sandbox
// any more either, and an answer to a question about that from before does not count,
// also not to one that outlives an update: a next step asks again.
func (w *works) unread(off bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if off {
		w.offs++
	}
	for _, x := range w.all {
		x.Places = nil
		if !off {
			continue
		}
		x.Out, x.Wide, x.Kept = "", "", slices.Clone(x.Kept)
		for i, q := range x.Kept {
			if q.Tool == toLeave || q.Tool == "" && !q.First { // an older version did not say which tool
				x.Kept[i].Hash = ""
			}
		}
	}
	b, err := json.Marshal(w.all)
	if err == nil {
		err = store.WriteFile(w.path, b)
	}
	w.behind = err != nil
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
		x = &far{Far: *c.Far, stop: stop, answer: make(chan bool, 1), began: time.Now()}
		if f.all == nil {
			f.all = map[string]*far{}
		}
		f.all[c.ID] = x
		go a.carryOut(ctx, x)
	case wire.FarAnswer:
		if x != nil {
			if x.nobody = x.asks && c.Nobody; x.nobody {
				a.late("far-" + x.ID + "-1")
			}
			x.give(c.OK && !c.Nobody)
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
	errMissed   = errors.New(wire.NobodyText)
	errNotThat  = errors.New("this is not there, or it is not what the user was asked about")
	errClosed   = errors.New("this holds sign-ins or keys, and stays closed")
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
	var w work
	real, held := "", false
	asks := func() (why string, err error) {
		goes := false
		w, goes = a.visit(x)
		real, err = a.realOf(w, path)
		held = err == errUnopened
		if err != nil && !held {
			real = filepath.Clean(path)
		}
		switch {
		case a.shutIn(w, real):
			return "", errClosed
		case a.farNever(x, real), a.neverReads(w, real):
			return "", errFarNever
		case !goes:
			return a.whyFar(x), nil
		}
		if f := a.ruled(w, real); f != nil {
			return a.whyInto(w, f), nil
		} else if unsure(real, false) {
			return whyUnclear, nil
		}
		return "", nil
	}
	if why, err := asks(); err != nil || why == "" {
		return real, err
	}
	f := &a.fars
	defer f.one(x.Session)()
	// Meanwhile a person can have said yes to the same, or taken it all back.
	if !a.Config().Far {
		return "", errFarOff
	}
	why, err := asks()
	if err != nil || why == "" {
		return real, err
	}
	same := func() bool {
		now, err := a.opened(w, path)
		if held && err == nil && sameName(now, real) {
			real = now
		}
		return err == nil && now == real && !a.shutIn(w, now) && !a.farNever(x, now) && !a.neverReads(w, now)
	}
	if slices.ContainsFunc(w.Places, func(p string) bool { return within(p, real) }) {
		if !same() { // also what is below a place counts by where it really is
			return "", errNotThat
		}
		return real, nil
	}
	if err := a.farAsk(ctx, x, why, "Read", real, "read: "+real, "After a yes this session may read this, and all that is below it, and copy files from it to its shared files, until you switch Use from sessions off on this computer. Sign-ins and keys stay closed. The model, and who runs it, sees what it reads."); err != nil {
		return "", err
	}
	there := same()
	f.mu.Lock() // so that it is not switched off just between these two
	defer f.mu.Unlock()
	if !there || !a.Config().Far {
		return "", errNotThat
	}
	a.works.change(x.Session, func(w *work) { w.Places = append(slices.Clone(w.Places), real) })
	return real, nil
}

// farNever reports whether the model that asks may never work in a linked
// folder of this computer. The accounts of the computers go by their names. One that
// is not known here has the rights of an account that is new.
func (a *App) farNever(x *far, real string) bool {
	w, _ := a.visit(x)
	return never(a.rules(w), real, w.Account, w.Real)
}

// stranger is the account of who has none on this computer.
const stranger = "from another computer"

// visit gives the session that asks something of this computer, with the rights that
// count for it here, and whether that goes on without a question of its own: agents go
// on by themselves on the computer where it runs, and on this one. The rights are
// those of this moment. A session at work here is known by its agent and not by its
// name, because it can have moved to another computer.
func (a *App) visit(x *far) (w work, goes bool) {
	cfg := a.Config()
	free := x.Free && known(cfg.Mode) == wire.ModeAuto
	if w = a.works.get(x.Session); w.Folder != "" && a.opt.Agent.Working(x.Session) {
		goes = free && a.goesOut(w)
		w = w.outside()
		w.waits = !goes
		return w, goes
	}
	w = work{Account: stranger, Real: x.Model, Place: wire.Direct, Places: w.Places}
	for _, y := range a.accounts() {
		if y.Kind == x.Kind && strings.EqualFold(y.Name, x.Account) {
			if w.Account, w.Real = y.ID, rights.Real(&y, x.Model); x.Model == "" && slices.Contains(a.models(y.ID), x.Real) {
				w.Real = x.Real // the session names none, and that computer knows which one works
			}
			break
		}
	}
	if w.list = rights.Clone(cfg.Folders); w.Account == stranger {
		s := a.setting()
		s.Accounts[stranger] = x.Kind == wire.Own
		w.list = rights.Fill(w.list, s)
	}
	// Where the session runs, a short name can mean another model than here. An older app
	// there does not tell which one it is.
	if w.Real != cmp.Or(x.Real, x.Model) {
		w.list = rights.Untick(w.list, w.Account)
	}
	w.list = a.asNamed(w.list, w)
	// Until a person confirms how agents work here, sessions elsewhere ask as they did.
	w.waits = !free || !cfg.Chosen
	return w, !w.waits
}

// ruled gives the linked folder that a path is in, if that is not the one of the
// session and it asks who comes in from elsewhere. In the session's own copy that goes by
// the same place in what was copied.
func (a *App) ruled(w work, real string) *wire.Folder {
	rules := rulerOf(a.rules(w))
	list := rules.others(w, real)
	for _, t := range a.twins(w, rules, real) {
		list = append(list, t.rules...)
	}
	for _, f := range list {
		if rights.Level(f, w.Account, w.Real) == wire.Asks && !a.letInto(w, f) {
			return f
		}
	}
	return nil
}

// whyFar says why each step of a session asks here.
func (a *App) whyFar(x *far) string {
	cfg := a.Config()
	switch {
	case known(cfg.Mode) != wire.ModeAuto:
		return whyFirst
	case x.Free && !cfg.Chosen:
		return whyNotYet
	}
	return "Where this session runs, it does not go on by itself with this"
}

// farAsk asks a person, in the session, and waits. Without a yes it returns
// errRefused, or another error if nobody answered. All words but the reason are
// those of this computer and the server. A request can ask only once.
func (a *App) farAsk(ctx context.Context, x *far, why, tool, text, what, about string) error {
	detail := "on: " + a.Config().Name + "\n" + what + "\n\n" + x.For + "\n\n" + about
	detail += because(x.Reason)
	a.fars.mu.Lock()
	x.asks = true
	a.fars.mu.Unlock()
	if err := a.step(ctx, x.ID, wire.FarStep{Do: "ask", ID: "1", Tool: tool, Text: text, Detail: detail, Why: why}); err != nil {
		return err
	}
	select {
	case ok := <-x.answer:
		if !ok && x.nobody {
			return errMissed
		} else if !ok {
			return errRefused
		}
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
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

// farHolds says why a command of a session asks here, or nothing if it goes on. It
// goes as for a command directly on this computer, and the folder where it runs counts
// as one that it names. An error is something that is never allowed.
func (a *App) farHolds(x *far, act agent.Action) (why string, err error) {
	if a.farNever(x, act.Dir) {
		return "", errFarNever
	}
	w, goes := a.visit(x)
	to, folders := a.named(w, act)
	for _, f := range rulerOf(a.rules(w)).others(w, act.Dir) {
		if in := a.inFolder(w, f, true); to != wire.No && in != wire.Yes {
			to, folders = rights.Least(to, in), []*wire.Folder{f}
		}
	}
	switch {
	case to == wire.No && rights.Reach(folders[0], w.Account, w.Real) == wire.No:
		return "", errFarNever
	case to == wire.No:
		return "", errors.New("This account may not do that in " + folders[0].Path + ".")
	case a.pushThere(w, act) == wire.No:
		return "", errors.New(a.whyNoPush(w, act) + ".")
	case a.changesThere(w, act) == wire.No:
		return "", errors.New(whyHubNo + ".")
	case !goes:
		return a.whyFar(x), nil
	}
	if why, _ = a.holds(x.Session, w, act); why == "" && to == wire.Asks {
		why = a.whyInto(w, folders...)
	}
	return why, nil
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
	real := "" // where it runs, as far as that is known
	holds := func() (string, error) {
		if shuts(a.closed(), real) {
			return "", errClosed
		}
		return a.farHolds(x, agent.Action{What: wire.Run, Command: x.Command, Power: runtime.GOOS == "windows", Dir: real})
	}
	w, _ := a.visit(x)
	real, err = a.realOf(w, dir)
	held := err == errUnopened
	if err != nil && !held {
		real = filepath.Clean(dir)
	}
	why, err := holds()
	if err != nil {
		return "", err
	}
	tool, about := "Run", "This runs with all your rights on this computer and reaches everything there. The session gets the output."
	if x.Do == wire.FarStart {
		tool, about = "Start", "This runs with all your rights on this computer and reaches everything there. It goes on when the session ends; stop it there yourself."
	}
	if why != "" {
		if err := a.farAsk(ctx, x, why, tool, x.Command, strings.ToLower(tool)+": "+x.Command+"\nin: "+dir, about); err != nil {
			return "", err
		}
		shown := real
		if now, err := a.opened(w, dir); err == nil {
			if name := saidName(now); held && name != "" {
				now = name
			}
			real = now
		} else if held {
			return "", errNotThat
		}
		if _, err := holds(); err != nil { // the rights can have changed meanwhile
			return "", err
		}
		if held && !samePlace(shown, real) {
			return "", errors.New("this folder is really " + real + ", and that is not what the user was asked about; ask for that one")
		}
	} else if held { // nothing is opened by itself that way
		return "", errNotThat
	}
	if !a.Config().Far {
		return "", errFarOff
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", errors.New("there is no folder " + dir + " on that computer")
	}
	short, cancel := context.WithTimeout(ctx, farGate)
	leave, err := a.vaults.enter(short)
	cancel()
	if err != nil {
		return "", cmp.Or(ctx.Err(), errGate)
	}
	defer leave()
	return carry(ctx, x.Do, x.Command, dir)
}

// carry carries out a command that nothing holds.
func carry(ctx context.Context, do, command, dir string) (string, error) {
	if do == wire.FarStart {
		c := shell(context.WithoutCancel(ctx), command)
		c.Dir = dir
		alone(c)
		started := agent.Elsewhere(c)
		err := c.Start()
		if started(); err != nil {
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
	c := shell(ctx, command)
	c.Dir = dir
	alone(c)
	c.Cancel = func() error { stopAll(c); return nil }
	c.WaitDelay = 5 * time.Second
	out := &lastOf{most: runOutput}
	c.Stdout, c.Stderr = out, out
	started := agent.Elsewhere(c)
	err := c.Start()
	if started(); err == nil {
		err = c.Wait()
	}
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
