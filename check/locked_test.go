//go:build check

package check

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person answers a card about a lead that is locked, its coordinator sends it a message, and it starts a
// session again: in a real browser, with a real agent and a made-up model. The account is no local one,
// because this does not count there. It needs no Docker.
func TestLockedLead(t *testing.T) {
	if exec.Command("node", "-e", "require('playwright')").Run() != nil {
		t.Skip("Playwright is not installed")
	}
	folder, phone, _, again := smallWith(t, server.NobodyTimes{}, func(model string) (agent.Account, *agent.Host) {
		home := t.TempDir()
		return agent.Account{ID: "seat", Name: "Seat", Kind: wire.Claude, Dir: home}, &agent.Host{Env: []string{"HOME=" + home, "USERPROFILE=" + home, "ANTHROPIC_BASE_URL=" + model,
			"ANTHROPIC_API_KEY=check", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_OAUTH_TOKEN=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}}
	})
	locks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lead, boss, _ := strings.Cut(strings.Trim(r.URL.Path, "/"), "/")
		var err error
		again(func(data string) { err = fills(data, lead, boss) })
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	t.Cleanup(locks.Close)
	c := exec.Command("node", ours("page.js"), phone, "lock", locks.URL, "", folder)
	c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
	said, err := c.CombinedOutput()
	t.Logf("%s", said)
	if err != nil {
		t.Fatal(err)
	}
}

// fills gives a lead at rest 40 messages of its coordinator, each with its answer, in the data of a server
// that does not run.
func fills(data, lead, boss string) error {
	st, err := store.Open(filepath.Join(data, "sessions"))
	if err != nil {
		return err
	}
	x, err := st.Session(lead)
	if err != nil {
		return err
	}
	if x.Role != wire.Lead || x.Parent != boss || x.State != wire.Idle {
		return fmt.Errorf("this is no lead at rest under that coordinator: %s, %s", x.Role, x.State)
	}
	for range 40 {
		m := wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: boss, By: "Workmate", Account: x.Account, Model: x.Model}
		if _, err := st.Append(lead, m, wire.Event{Kind: wire.Got, ID: store.CommandID(m), OK: true}, wire.Event{Kind: wire.Text, Text: "it is so"}, wire.Event{Kind: wire.Done}); err != nil {
			return err
		}
	}
	return nil
}
