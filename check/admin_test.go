//go:build check

package check

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/wire"
)

// notAdmin is a helper that only says what it was asked. The real one needs a person
// at the prompt of Windows; see the tests of internal/admin.
type notAdmin struct {
	mu  sync.Mutex
	ran []admin.Task
}

type notHeld struct {
	*notAdmin
	done chan struct{}
	stop func()
}

func (*notAdmin) Here() bool                    { return true }
func (*notAdmin) Ready(ed25519.PublicKey) error { return nil }
func (*notAdmin) Setup(ed25519.PublicKey) error { return nil }
func (*notAdmin) Remove() error                 { return nil }
func (*notAdmin) Log(int) ([]admin.Line, error) { return nil, nil }
func (*notAdmin) Folder() string                { return "" }
func (n *notAdmin) Start(context.Context, ed25519.PrivateKey) (app.AdminHeld, error) {
	done := make(chan struct{})
	return notHeld{n, done, sync.OnceFunc(func() { close(done) })}, nil
}
func (h notHeld) Done() <-chan struct{} { return h.done }
func (h notHeld) Close()                { h.stop() }
func (h notHeld) Run(_ context.Context, t admin.Task) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ran = append(h.ran, t)
	return "it ran as administrator", nil
}

// TestAdmin lets the real Claude Code and the real Codex call the tool, with Admin off,
// switched on from a phone, and off again.
func TestAdmin(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has the tool")
	}
	model := fakeModel(t, t.TempDir()) // before the home folder changes, as Go keeps its own things there
	home, err := os.MkdirTemp("", "workmate-check-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // last of all. On Windows something can still hold a file
		for range 20 {
			if os.RemoveAll(home) == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	})
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	helper, accounts := &notAdmin{}, []agent.Account{ownModels(t, model), openAI(t, model)}
	r := &room{t: t, folder: filepath.Join(home, "code")}
	os.MkdirAll(r.folder, 0o700)
	r.link(home, accounts, app.Options{Agent: &agent.Host{}, Admin: helper})
	status := httptest.NewRecorder()
	r.window.ServeHTTP(status, httptest.NewRequest("GET", "/app/status", nil))
	var said struct{ Opening json.RawMessage }
	json.Unmarshal(status.Body.Bytes(), &said)
	if code := r.atWindow("/app/mode", map[string]any{"mode": wire.ModeAsk, "direct": said.Opening}); code != 204 {
		t.Fatalf("the window says %d", code)
	}
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	for _, c := range accounts {
		t.Run(c.Name, func(t *testing.T) {
			in := *r
			in.t = t
			in.set(c.ID, "run", wire.Asks)
			in.set(c.ID, "write", wire.Asks)
			name := map[string]string{wire.Own: "own-model"}[c.Kind]
			var made struct{ ID string }
			why := ""
			in.until("a session", func() (ok bool) { // the server hears of a change a moment later
				var code int
				code, why = in.phone("POST", "/api/sessions", map[string]string{"computer": in.pc, "folder": in.folder, "account": c.ID, "model": name, "place": wire.Direct, "text": "hello"}, &made)
				return code == 200
			})
			s := &talk{room: &in, id: made.ID}
			if ev := s.wait(wire.Ask); s.answer(ev.ID, true) != 204 { // whether it may start
				t.Fatalf("no answer to %+v", ev)
			}
			s.wait(wire.Done)
			ran := func() int { helper.mu.Lock(); defer helper.mu.Unlock(); return len(helper.ran) }
			switches := func(do string) {
				t.Helper()
				if code, why := in.phone("POST", "/api/computers/"+in.pc+"/admin", wire.AdminWord{Do: do, Session: s.id}, nil); code >= 300 {
					t.Fatal(code, why)
				}
				in.until("Admin is "+do, func() bool {
					a := in.seen().Computers[0].Admin
					_, on := a.Sessions[s.id]
					return !a.Busy && on == (do == wire.AdminTurnOn)
				})
			}
			call := `call: run_as_admin {"command":"whoami /groups","reason":"to look"}`
			was := ran()
			if out := s.all(call); ran() != was || !strings.Contains(out, "Admin is off") {
				t.Errorf("with Admin off: %q (%s)", out, why)
			}
			switches(wire.AdminTurnOn)
			if out := s.all(call); ran() != was+1 || !strings.Contains(out, "it ran as administrator") {
				t.Errorf("with Admin on: %q", out)
			} else if x := helper.ran[was]; x.Command != "whoami /groups" || x.Session != s.id {
				t.Errorf("it ran %+v", x)
			}
			switches(wire.AdminTurnOff)
			if out := s.all(call); ran() != was+1 {
				t.Errorf("off again: %q", out)
			}
		})
	}
}
