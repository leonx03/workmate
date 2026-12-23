//go:build check

package check

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestSubagentModel asks the real agents for a subagent with another model than
// that of the session. The rights are per model, so none may be used.
func TestSubagentModel(t *testing.T) {
	folder := t.TempDir()
	model, _ := url.Parse(fakeModel(t, folder))
	var mu sync.Mutex
	used, part := map[string]int{}, false
	to := httputil.NewSingleHostReverseProxy(model)
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var q struct{ Model string }
		if json.Unmarshal(body, &q) == nil && q.Model != "" {
			mu.Lock()
			used[q.Model]++
			part = part || bytes.Contains(body, []byte("plum")) && !bytes.Contains(body, []byte("agent with: "))
			mu.Unlock()
		}
		to.ServeHTTP(w, r)
	}))
	defer between.Close()
	claude := agent.Account{ID: "claude", Kind: wire.Claude, Dir: t.TempDir()}
	for _, k := range []struct {
		account     agent.Account
		model, next string
		other       string
		subagent    bool
	}{
		{claude, "claude-opus-5-6", "claude-sonnet-5-6", "haiku", true},
		{openAI(t, between.URL), "gpt-6-sol", "gpt-5.6", "gpt-6-luna", false},
	} {
		t.Run(k.account.ID, func(t *testing.T) {
			done, seen := make(chan wire.Event, 1000), []string{}
			h := &agent.Host{Env: []string{"ANTHROPIC_BASE_URL=" + between.URL, "ANTHROPIC_API_KEY=check", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"},
				Emit: func(_ string, ev wire.Event) {
					mu.Lock()
					seen = append(seen, ev.Kind+" "+ev.Tool+" "+ev.Text)
					mu.Unlock()
					if ev.Kind == wire.Done {
						done <- ev
					}
				}}
			defer h.Close()
			for _, m := range []string{k.model, k.next} { // also after a change of model halfway
				mu.Lock()
				clear(used)
				part = false
				mu.Unlock()
				if err := h.Send(agent.Job{Session: "s", Folder: folder, Account: k.account, Model: m}, "agent with: "+k.other+" the word is plum"); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-time.After(40 * time.Second):
					mu.Lock()
					defer mu.Unlock()
					t.Fatalf("waited in vain with %s, requests %v, events %q", m, used, seen)
				}
				time.Sleep(time.Second) // for one that goes on by itself
				mu.Lock()
				if used[m] == 0 || len(used) != 1 {
					t.Errorf("a session with %s used %v", m, used)
				}
				if part != k.subagent {
					t.Errorf("with %s a subagent was there: %v", m, part)
				}
				mu.Unlock()
			}
		})
	}
	if !t.Failed() {
		t.Log("✓ a subagent never gets another model than the session")
	}
}
