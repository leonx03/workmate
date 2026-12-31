package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// madeAdmin is a helper that runs nothing.
type madeAdmin struct {
	mu            sync.Mutex
	away          bool
	set           bool
	no, broken    error // of the prompt, and of the start
	setups        int
	folder        string // of the helper
	starts, stops int
	ran           []admin.Task
	waits         bool // a command goes on until it is stopped
	in            func()
	asks          func() // while Windows asks whether it may go
}

type madeHeld struct {
	*madeAdmin
	done chan struct{}
	once sync.Once
}

func (m *madeAdmin) Here() bool { return !m.away }
func (m *madeAdmin) Ready(ed25519.PublicKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.set {
		return admin.ErrNotSet
	}
	return nil
}
func (m *madeAdmin) Setup(ed25519.PublicKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setups++
	m.set = m.no == nil
	return m.no
}
func (m *madeAdmin) Remove() error {
	if m.asks != nil {
		m.asks()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.set = false
	return nil
}
func (m *madeAdmin) Start(context.Context, ed25519.PrivateKey) (AdminHeld, error) {
	if m.in != nil {
		m.in()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return nil, m.broken
	}
	m.starts++
	return &madeHeld{madeAdmin: m, done: make(chan struct{})}, nil
}
func (m *madeAdmin) Log(int) ([]admin.Line, error) { return nil, nil }
func (m *madeAdmin) Folder() string                { return m.folder }

func (h *madeHeld) Done() <-chan struct{} { return h.done }
func (h *madeHeld) Close() {
	h.once.Do(func() { close(h.done); h.mu.Lock(); h.stops++; h.mu.Unlock() })
}
func (h *madeHeld) Run(ctx context.Context, t admin.Task) (string, error) {
	h.mu.Lock()
	h.ran = append(h.ran, t)
	waits := h.waits
	h.mu.Unlock()
	if waits {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-h.done:
			return "", errors.New("the helper stopped")
		}
	}
	return "done", nil
}

func (m *madeAdmin) counts() (ran, starts, stops int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.ran), m.starts, m.stops
}

// withAdmin gives an app with three sessions: one direct, one in the sandbox, and one of
// an account that may run nothing.
func withAdmin(t *testing.T) (*App, *madeAdmin) {
	t.Helper()
	a, home := newApp(t)
	m := &madeAdmin{}
	a.opt.Admin = m
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	for id, w := range map[string]work{"direct": {Folder: dir, Account: "c", Place: wire.Direct}, "boxed": {Folder: dir, Account: "c", Place: wire.Sandbox}, "none": {Folder: dir, Account: "o", Place: wire.Direct}} {
		a.works.change(id, func(x *work) { *x = w })
	}
	return a, m
}

func asAdmin(a *App, session, command string) agent.Reply {
	b, _ := json.Marshal(map[string]string{"command": command, "reason": "a test"})
	return a.call(session, "", adminTool.Name, b)
}

func turn(do, session string, minutes ...int) wire.AdminWord {
	q := wire.AdminWord{Do: do, Session: session}
	if len(minutes) > 0 {
		q.Minutes = minutes[0]
	}
	return q
}

func (a *App) hasAdmin(session string) bool {
	a.admins.mu.Lock()
	defer a.admins.mu.Unlock()
	return a.admins.on(session)
}

func TestAdminRunsOnlyWhileItIsOn(t *testing.T) {
	a, m := withAdmin(t)
	if r := asAdmin(a, "direct", "echo x"); r.OK || r.Text != adminNot {
		t.Errorf("off: %+v", r)
	}
	if err := a.SetAdmin(turn("on", "direct"), "pc", true); err != nil {
		t.Fatal(err)
	}
	if r := asAdmin(a, "direct", "echo x"); !r.OK || r.Text != "done" {
		t.Errorf("on: %+v", r)
	}
	if r := asAdmin(a, "boxed", "echo x"); r.OK {
		t.Error("it counts for another session")
	}
	if err := a.SetAdmin(turn("on", ""), "phone", false); err != nil {
		t.Fatal(err)
	}
	if r := asAdmin(a, "boxed", "echo x"); !r.OK {
		t.Errorf("a session in the sandbox: %+v", r)
	}
	if r := asAdmin(a, "none", "echo x"); r.OK {
		t.Error("an account that may run nothing does it as administrator")
	}
	if err := a.SetAdmin(turn("off", "direct"), "pc", true); err != nil {
		t.Fatal(err)
	}
	if a.hasAdmin("direct") || !a.hasAdmin("boxed") || !a.hasAdmin("a new one") {
		t.Error("one that is off while all are on")
	}
	for _, c := range []string{"git push", "gh pr merge 3", "cd x; git push origin main"} {
		if r := asAdmin(a, "boxed", c); r.OK {
			t.Errorf("%s runs as administrator", c)
		}
	}
	a.SetAdmin(turn("on", ""), "pc", true)
	if !a.hasAdmin("direct") {
		t.Error("on for all again does not count for the one that was off")
	}
	if _, starts, stops := m.counts(); m.setups != 1 || starts != 1 || stops != 0 {
		t.Errorf("%d setups, %d starts, %d stops", m.setups, starts, stops)
	}
	if err := a.SetAdmin(turn("none", ""), "phone", false); err != nil {
		t.Fatal(err)
	}
	if ran, _, stops := m.counts(); a.hasAdmin("direct") || a.hasAdmin("boxed") || stops != 1 || ran != 2 {
		t.Errorf("after all off: %d ran, %d stops", ran, stops)
	}
}

func TestAdminIsFirstSwitchedOnAtTheComputer(t *testing.T) {
	a, m := withAdmin(t)
	if err := a.SetAdmin(turn("on", "direct"), "phone", false); !errors.Is(err, errAdminFirst) || m.setups != 0 {
		t.Errorf("from a phone: %v, %d prompts", err, m.setups)
	}
	m.no = admin.ErrRefused
	if err := a.SetAdmin(turn("on", "direct"), "pc", true); !errors.Is(err, admin.ErrRefused) || a.hasAdmin("direct") || a.AdminState().Problem == "" {
		t.Errorf("No at the prompt: %v", err)
	}
	m.no, m.broken = nil, errors.New("it does not start")
	if err := a.SetAdmin(turn("on", "direct"), "pc", true); err == nil || a.hasAdmin("direct") {
		t.Errorf("a helper that does not start: %v", err)
	}
	m.broken = nil
	if err := a.SetAdmin(turn("on", "direct"), "phone", false); err != nil || !a.hasAdmin("direct") || a.AdminState().Problem != "" {
		t.Errorf("from a phone, after the setup: %v", err)
	}
	if err := a.RemoveAdmin("pc"); err != nil || a.hasAdmin("direct") || m.set {
		t.Errorf("taking it away: %v", err)
	}
	for _, q := range []wire.AdminWord{turn("on", "direct", 7), turn("on", "not a session"), turn("what", "")} {
		if a.SetAdmin(q, "pc", true) == nil {
			t.Errorf("%+v is fine", q)
		}
	}
	m.away = true
	if a.SetAdmin(turn("on", ""), "pc", true) == nil || a.AdminState() != nil || asAdmin(a, "direct", "echo x").OK {
		t.Error("it is there without Windows")
	}
}

// There can be a password in a command, so no agent reads the log of the helper, also not
// after a yes. A place that is not there yet changes nothing.
func TestTheLogOfAdminStaysClosed(t *testing.T) {
	for _, all := range []bool{false, true} {
		a, home := newApp(t)
		dir := folder(t, home, "work")
		if err := a.LinkFolder(dir); err != nil {
			t.Fatal(err)
		}
		a.opt.Admin = &madeAdmin{folder: folder(t, home, "programs", "Workmate Admin")}
		atWork(a, dir, all)
		for _, name := range []string{"log.jsonl", "log.jsonl.old", "setup.json"} {
			path := filepath.Join(a.opt.Admin.Folder(), name)
			if err := os.WriteFile(path, []byte("a password"), 0o600); err != nil {
				t.Fatal(err)
			}
			staysClosed(t, a, name, path)
		}
	}
}

// A Stop can come late. If its message is over, the command is of a later one and goes on.
func TestALateStopLeavesACommandOfALaterMessage(t *testing.T) {
	a, m := withAdmin(t)
	m.waits = true
	if err := a.SetAdmin(turn("on", "direct", 0), "pc", true); err != nil {
		t.Fatal(err)
	}
	end := make(chan agent.Reply, 1)
	go func() { end <- asAdmin(a, "direct", "echo x") }()
	eventually(t, "it runs", func() bool { ran, _, _ := m.counts(); return ran == 1 })
	a.interrupt("direct", "a message that is over")
	select {
	case r := <-end:
		t.Fatalf("it was stopped: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	a.interrupt("direct")
	if r := <-end; r.Text != errAdminHalt.Error() {
		t.Errorf("%+v", r)
	}
}

func TestAdminStopsWhatRuns(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(*App)
		says error
	}{
		"off":       {func(a *App) { a.SetAdmin(turn("off", "direct"), "phone", false) }, errAdminOff},
		"all off":   {func(a *App) { a.SetAdmin(turn("none", ""), "phone", false) }, errAdminOff},
		"the end":   {func(a *App) { a.notice("direct", wire.Event{Kind: wire.Done}) }, errAdminHalt},
		"stop":      {func(a *App) { a.interrupt("direct") }, errAdminHalt},
		"put away":  {func(a *App) { a.SetAdmin(turn("drop", "direct"), "", false) }, errAdminOff},
		"the clock": {func(a *App) { timesOver(a); a.adminOver() }, errAdminOver},
	} {
		t.Run(name, func(t *testing.T) {
			a, m := withAdmin(t)
			m.waits = true
			if err := a.SetAdmin(turn("on", "direct", 60), "pc", true); err != nil {
				t.Fatal(err)
			}
			end := make(chan agent.Reply, 1)
			go func() { end <- asAdmin(a, "direct", "echo x") }()
			eventually(t, "it runs", func() bool { ran, _, _ := m.counts(); return ran == 1 })
			c.do(a)
			select {
			case r := <-end:
				if r.OK || r.Text != c.says.Error() {
					t.Errorf("%+v", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("it goes on")
			}
		})
	}
}

// timesOver lets every time be over.
func timesOver(a *App) {
	a.admins.mu.Lock()
	defer a.admins.mu.Unlock()
	for id, x := range a.admins.kept.Sessions {
		x.Until = 1
		a.admins.kept.Sessions[id] = x
	}
}

func TestAdminTimeIsOver(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", "direct", 60), "pc", true)
	timesOver(a)
	if r := asAdmin(a, "direct", "echo x"); r.OK || r.Text != adminNot { // also before anybody looked
		t.Errorf("%+v", r)
	}
	a.adminOver()
	if _, _, stops := m.counts(); stops != 1 || len(a.AdminState().Sessions) != 0 {
		t.Errorf("the helper stays: %d", stops)
	}
}

// readsAdmin reads what is on disk, as an app that starts. The word to the server about a change
// before it can still be on its way, and that reads the same: so nobody sees it half read.
func (a *App) readsAdmin() error {
	a.admins.mu.Lock()
	defer a.admins.mu.Unlock()
	a.admins.kept = adminKept{}
	return a.admins.open(a.admins.path)
}

func TestAdminAfterARestart(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", "direct", 60), "pc", true)
	a.SetAdmin(turn("on", "boxed"), "pc", true)
	timesOver(a)
	a.admins.mu.Lock()
	a.admins.save()
	key := string(a.admins.kept.Key)
	a.admins.mu.Unlock()
	a.closeAdmin()
	if err := a.readsAdmin(); err != nil {
		t.Fatal(err)
	}
	if string(a.admins.kept.Key) != key {
		t.Error("another key: the helper would not know it")
	}
	if a.hasAdmin("direct") || a.hasAdmin("boxed") { // timesOver made both old
		t.Error("a time that is over counts after a restart")
	}
	a.SetAdmin(turn("on", "boxed"), "pc", true)
	a.closeAdmin()
	if err := a.readsAdmin(); err != nil || !a.hasAdmin("boxed") {
		t.Errorf("without a time it is off after a restart: %v", err)
	}
	if r := asAdmin(a, "boxed", "echo x"); !r.OK {
		t.Errorf("%+v", r)
	}
	if _, starts, _ := m.counts(); starts != 3 {
		t.Errorf("%d starts", starts)
	}
	os.WriteFile(a.admins.path, []byte("{"), 0o600)
	a.admins.mu.Lock()
	err := a.admins.open(a.admins.path) // on top of what it knows, so nothing of that may stay
	a.admins.mu.Unlock()
	if err != nil || a.hasAdmin("boxed") {
		t.Errorf("a file that is broken: %v", err)
	}
}

// Who switches it off while it is being switched on, gets that.
func TestAdminOffWins(t *testing.T) {
	a, m := withAdmin(t)
	m.in = func() { a.SetAdmin(turn("none", ""), "phone", false) }
	if err := a.SetAdmin(turn("on", "direct"), "pc", true); err == nil || a.hasAdmin("direct") {
		t.Errorf("%v", err)
	}
	if _, starts, stops := m.counts(); starts != stops {
		t.Errorf("%d starts, %d stops", starts, stops)
	}
}

func TestAdminWhereOnlyTheSandboxIs(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", ""), "pc", true)
	a.keep(func(c *Config) { c.Mode = wire.ModeSandbox })
	if r := asAdmin(a, "boxed", "echo x"); r.OK || r.Text != errAdminBoxed.Error() {
		t.Errorf("%+v", r)
	}
	if err := a.SetAdmin(turn("on", ""), "pc", true); !errors.Is(err, errAdminBoxed) || a.AdminState().Never == "" {
		t.Errorf("%v", err)
	}
	if ran, _, _ := m.counts(); ran != 0 {
		t.Error("it ran")
	}
}

// What cannot be written down does not run.
func TestAdminNeedsItsRecord(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", ""), "pc", true)
	a.outbox.file.Close()
	if r := asAdmin(a, "direct", "echo x"); r.OK {
		t.Errorf("%+v", r)
	}
	if ran, _, _ := m.counts(); ran != 0 {
		t.Error("it ran")
	}
}

// Nothing that an agent can ask of Workmate switches it on.
func TestNoToolSwitchesAdminOn(t *testing.T) {
	a, _ := withAdmin(t)
	for _, x := range tools {
		b, _ := json.Marshal(x)
		if s := string(b); x.Name != adminTool.Name && (strings.Contains(s, "administrator") || strings.Contains(s, `"admin"`)) {
			t.Errorf("%s knows of it", x.Name)
		}
	}
	for _, in := range []string{`{"command":"on"}`, `{"do":"on"}`, `{"do":"on","command":"x","session":"direct"}`} {
		a.call("direct", "", adminTool.Name, json.RawMessage(in))
	}
	a.call("direct", "", "propose_setup", json.RawMessage(`{"reason":"x","changes":[{"what":"admin","to":"yes"}]}`))
	if a.hasAdmin("direct") {
		t.Error("it is on")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(a.admins.path), "admin.json")); err == nil {
		t.Error("something was written")
	}
}

func TestTheWindowSwitchesAdmin(t *testing.T) {
	a, _ := withAdmin(t)
	h := a.Window(Desktop{})
	post := func(path, body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return w.Code
	}
	if got := post("/app/admin", `{"do":"on","session":"direct","minutes":60}`); got != 204 || !a.hasAdmin("direct") {
		t.Errorf("on: %d", got)
	}
	if got := post("/app/admin", `{"do":"off","session":"direct"}`); got != 204 || a.hasAdmin("direct") {
		t.Errorf("off: %d", got)
	}
	if got := post("/app/admin", `{"do":"on"}{`); got != 204 {
		t.Errorf("all: %d", got)
	}
	// An agent with the mouse can press it. It can only take away.
	a.guard(1)
	defer a.guard(-1)
	if got := post("/app/admin", `{"do":"on","session":"direct"}`); got != 403 {
		t.Errorf("on while a session has the mouse: %d", got)
	}
	if got := post("/app/admin/remove", ``); got != 403 {
		t.Errorf("remove while a session has the mouse: %d", got)
	}
	if got := post("/app/admin", `{"do":"none"}`); got != 204 || a.hasAdmin("direct") {
		t.Errorf("off while a session has the mouse: %d", got)
	}
}

// The last word counts, in whatever order the slow part of each is done.
func TestAdminWordsKeepTheirOrder(t *testing.T) {
	a, m := withAdmin(t)
	m.set = true
	on := a.takeAdmin(turn("on", "direct"), "phone", false)
	off := a.takeAdmin(turn("off", "direct"), "phone", false)
	off()
	if err := on(); err == nil || a.hasAdmin("direct") {
		t.Errorf("on, and then off: %v", err)
	}
	a.SetAdmin(turn("on", "direct"), "phone", false)
	off = a.takeAdmin(turn("off", "direct"), "phone", false)
	on = a.takeAdmin(turn("on", "direct"), "phone", false)
	if err := on(); err != nil {
		t.Error(err)
	}
	if off(); !a.hasAdmin("direct") {
		t.Error("off, and then on: it is off")
	}
	// One that is about another session is no reason to stop.
	on = a.takeAdmin(turn("on", "boxed"), "phone", false)
	a.SetAdmin(turn("drop", "direct"), "", false)
	if err := on(); err != nil || !a.hasAdmin("boxed") || a.hasAdmin("direct") {
		t.Errorf("beside a session that is put away: %v", err)
	}
	// Off for one is lost when it goes on for all after that, so then it does not go on.
	on = a.takeAdmin(turn("on", ""), "phone", false)
	a.SetAdmin(turn("off", "direct"), "phone", false)
	if err := on(); err == nil || a.hasAdmin("direct") {
		t.Errorf("on for all, and then off for one: %v", err)
	}
}

// A session that a person switched off stays off when it is put away and taken back.
func TestAdminStaysOffAfterTheArchive(t *testing.T) {
	a, _ := withAdmin(t)
	a.SetAdmin(turn("on", ""), "pc", true)
	a.SetAdmin(turn("off", "direct"), "phone", false)
	a.SetAdmin(turn("drop", "direct"), "", false)
	if a.hasAdmin("direct") || !a.hasAdmin("boxed") {
		t.Error("putting it away gave it back")
	}
}

// Without the archive in between, deleting a session ends the helper too.
func TestDeletingEndsAdmin(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", "direct"), "pc", true)
	a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: "direct", ID: "f"})
	soon(t, "the helper stops", func() bool { _, starts, stops := m.counts(); return starts == 1 && stops == 1 })
	a.works.pending.Wait() // until then it still writes in the folder of the app
	if a.hasAdmin("direct") {
		t.Error("it still has it")
	}
}

// Somebody can switch it on from a phone while Windows asks whether the helper may go.
func TestRemovingSwitchesAdminOff(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", "direct"), "pc", true)
	m.asks = func() { a.SetAdmin(turn("on", "boxed"), "phone", false) }
	if err := a.RemoveAdmin("pc"); err != nil {
		t.Fatal(err)
	}
	if a.hasAdmin("boxed") || a.hasAdmin("direct") {
		t.Error("it is on without a helper")
	}
}

func TestOnlyTheSandboxSwitchesAdminOff(t *testing.T) {
	a, _ := withAdmin(t)
	a.SetAdmin(turn("on", ""), "pc", true)
	a.SetAdmin(turn("on", "direct"), "pc", true)
	if err := a.SetMode(wire.ModeSandbox, nil); err != nil {
		t.Fatal(err)
	}
	if a.hasAdmin("direct") || a.hasAdmin("boxed") {
		t.Error("it is still on")
	}
}

func TestNoUpdateAsAdministrator(t *testing.T) {
	a, m := withAdmin(t)
	a.SetAdmin(turn("on", ""), "pc", true)
	for _, c := range []string{`C:\x\workmate-update.exe -app a -new b`, "docker compose exec server workmate-server approve abc"} {
		if r := asAdmin(a, "direct", c); r.OK {
			t.Errorf("%s runs", c)
		}
	}
	if ran, _, _ := m.counts(); ran != 0 {
		t.Error("it ran")
	}
}

// A command as administrator works directly on this computer, also for a session in the
// sandbox. So it waits while a vault is in use, and none is used while it runs.
func TestAdminAndAVaultKeepApart(t *testing.T) {
	a, m := withAdmin(t)
	dir := withVaults(t, a)
	mode(t, a, wire.ModeAsk)
	for _, id := range []string{"boxed", "direct"} {
		if err := a.SetAdmin(turn("on", id), "pc", true); err != nil {
			t.Fatal(err)
		}
	}
	wait := filepath.Join(dir, "wait")
	os.WriteFile(wait, nil, 0o600)
	added := make(chan string, 1)
	go func() {
		_, text := addVault(a, goodToken, vaultWord)
		added <- text
	}()
	eventually(t, "it is tried", func() bool { return vaultsIn(t, a).Busy == "trying" })
	ask := func(session string) chan agent.Reply {
		end := make(chan agent.Reply, 1)
		go func() { end <- asAdmin(a, session, "echo x") }()
		eventually(t, "it waits", func() bool {
			a.admins.mu.Lock()
			defer a.admins.mu.Unlock()
			return len(a.admins.runs[session]) == 1
		})
		return end
	}
	boxed, direct := ask("boxed"), ask("direct")
	time.Sleep(200 * time.Millisecond)
	if ran, _, _ := m.counts(); ran != 0 {
		t.Errorf("%d ran while a vault was in use", ran)
	}
	a.SetAdmin(turn("off", "direct"), "pc", true)
	if r := <-direct; r.OK || r.Text != errAdminOff.Error() {
		t.Errorf("switched off while it waited: %+v", r)
	}
	// What the account may counts again after the wait.
	a.works.change("boxed", func(w *work) { w.Account = "o" })
	os.Remove(wait)
	if text := <-added; text != "" {
		t.Fatal(text)
	}
	if r := <-boxed; r.OK {
		t.Errorf("it may not any more: %+v", r)
	}
	a.works.change("boxed", func(w *work) { w.Account = "c" })
	if ran, _, _ := m.counts(); ran != 0 {
		t.Errorf("%d ran", ran)
	}
	// Its time ended while it waited, and nobody looked at the clock yet.
	id := a.Config().Vaults[0].ID
	free, err := a.aside(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	boxed = ask("boxed")
	timesOver(a)
	free()
	if r := <-boxed; r.OK || r.Text != errAdminOver.Error() {
		t.Errorf("after its time: %+v", r)
	}
	if err := a.SetAdmin(turn("on", "boxed"), "pc", true); err != nil {
		t.Fatal(err)
	}
	// The keeper can live for long, so the agent hears it after a while.
	was := farGate
	farGate = 200 * time.Millisecond
	if free, err = a.aside(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r := asAdmin(a, "boxed", "echo x"); r.OK || r.Text != errGate.Error() {
		t.Errorf("when it takes long: %+v", r)
	}
	free()
	farGate = was
	if ran, _, _ := m.counts(); ran != 0 {
		t.Errorf("%d ran", ran)
	}
	if r := asAdmin(a, "boxed", "echo x"); !r.OK {
		t.Errorf("%+v", r)
	}
	if err := a.TryVault(id, vaultWord); err != nil {
		t.Errorf("after a command: %v", err)
	}
	m.mu.Lock()
	m.waits = true
	m.mu.Unlock()
	end := ask("boxed")
	eventually(t, "it runs", func() bool { ran, _, _ := m.counts(); return ran == 2 })
	if err := a.TryVault(id, vaultWord); err != errAtWork {
		t.Errorf("while a command runs: %v", err)
	}
	a.interrupt("boxed")
	<-end
	if err := a.TryVault(id, vaultWord); err != errAtWork {
		t.Errorf("just after a stop, when the helper can still be ending it: %v", err)
	}
}

// Nobody knows which folders a command as administrator reaches, so no folder gets another
// name while one runs, whatever folder its session works in.
func TestNoFolderMovesWhileACommandRunsAsAdministrator(t *testing.T) {
	a, m := withAdmin(t)
	home, _ := os.UserHomeDir()
	other := folder(t, home, "other")
	if err := a.LinkFolder(other); err != nil {
		t.Fatal(err)
	}
	inWay := func() bool {
		return slices.ContainsFunc(a.LookAtMove(t.Context(), other, "", "new", false).InWay, func(h Hurdle) bool { return h.What == wire.WayFar && h.ID == "boxed" })
	}
	if err := a.SetAdmin(turn("on", "boxed"), "pc", true); err != nil {
		t.Fatal(err)
	}
	if inWay() {
		t.Error("it is in the way before a command runs")
	}
	m.waits = true
	end := make(chan agent.Reply, 1)
	go func() { end <- asAdmin(a, "boxed", "echo x") }()
	eventually(t, "it runs", func() bool { ran, _, _ := m.counts(); return ran == 1 })
	if !inWay() {
		t.Error("a command runs and is not in the way")
	}
	a.interrupt("boxed")
	<-end
	if inWay() {
		t.Error("it is still in the way after its end")
	}
}
