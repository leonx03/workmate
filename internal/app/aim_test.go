//go:build !windows

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
)

// pointer is the server of a made-up model that sees the drawn buttons.
type pointer struct {
	asked, most, now atomic.Int32
	down             atomic.Bool
	wait             time.Duration
	at               func(x, y float64, how string) (float64, float64) // from a place on the drawn screen, as parts of 1
}

func (p *pointer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/messages" {
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "m"}, map[string]any{"id": "n"}}})
		return
	}
	p.asked.Add(1)
	p.most.Store(max(p.most.Load(), p.now.Add(1)))
	defer p.now.Add(-1)
	time.Sleep(p.wait)
	if p.down.Load() {
		w.WriteHeader(503)
		return
	}
	var q struct {
		Tools []struct{ Description string }
	}
	json.NewDecoder(r.Body).Decode(&q)
	steps := []any{}
	for _, b := range aimButtons {
		x, y := p.at(b.x/aimWide, b.y/aimHigh, q.Tools[0].Description)
		steps = append(steps, map[string]any{"do": "click", "x": x, "y": y})
	}
	json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "tool_use", "input": map[string]any{"steps": steps}}}})
}

func onScale(x, y float64, _ string) (float64, float64)  { return x * 1000, y * 1000 }
func inPixels(x, y float64, _ string) (float64, float64) { return x * 1280, y * 720 }
func mixed(x, y float64, _ string) (float64, float64)    { return x * 1000, y * 720 }

// ownPointer gives the app of a case a server with that model.
func ownPointer(t *testing.T, a *App, p *pointer, sees ...string) {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	if err := a.keep(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		c.Accounts[1].URL, c.Accounts[1].Key, c.Accounts[1].Sees = srv.URL, "a-secret", sees
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAimFindsTheWay(t *testing.T) {
	for name, c := range map[string]struct {
		at    func(x, y float64, _ string) (float64, float64)
		way   string
		asked int32
	}{
		"on the scale":         {onScale, agent.Scale, 1},
		"in pixels":            {inPixels, agent.Pixels, 2},
		"one of each":          {mixed, "", 2},
		"the same place":       {func(float64, float64, string) (float64, float64) { return 500, 500 }, "", 2},
		"a little to the side": {func(x, y float64, _ string) (float64, float64) { return x*1000 + 3, y * 1000 }, agent.Scale, 1},
	} {
		c0 := newDesk(t)
		p := &pointer{at: c.at}
		ownPointer(t, c0.a, p, "m")
		if err := c0.a.aim("o", "m"); err != nil {
			t.Fatal(name, err)
		}
		x, _ := c0.a.accountOf("o")
		o, ok := outcome(x, "m")
		if !ok || o.Way != c.way || p.asked.Load() != c.asked || (o.Hits >= aimPass) != (c.way != "") || o.Of != 24 || o.At == 0 {
			t.Errorf("%s: %+v after %d questions", name, o, p.asked.Load())
		}
		if name == "a little to the side" && (o.Off < 7 || o.Off > 9) {
			t.Errorf("%s: %d off", name, o.Off)
		}
	}
}

func TestAimIsKeptAndStaysHere(t *testing.T) {
	c := newDesk(t)
	p := &pointer{at: onScale, wait: 50 * time.Millisecond}
	ownPointer(t, c.a, p, "m", "n")
	c.a.aimAll()
	c.a.aimAll() // the same ones again
	eventually(t, "both are tested", func() bool {
		x, _ := c.a.accountOf("o")
		return len(x.Aims) == 2
	})
	if p.asked.Load() != 2 || p.most.Load() != 1 {
		t.Errorf("%d questions, %d at once", p.asked.Load(), p.most.Load())
	}
	p.down.Store(true)
	if err := c.a.aim("o", "m"); err == nil {
		t.Error("no answer is no error")
	}
	s := c.a.aimState()
	if len(s) != 2 || s[0]["silent"] != true || s[0]["way"] != agent.Scale || s[0]["busy"] != false || s[1]["silent"] != false {
		t.Errorf("no answer took the outcome away: %+v", s)
	}
	if b, _ := json.Marshal(c.a.accounts()); strings.Contains(string(b), "scale") || strings.Contains(string(b), "aims") {
		t.Errorf("the server hears of it: %s", b)
	}
	again, err := Open(Options{Dir: filepath.Join(c.home, "app"), Client: http.DefaultClient, Agent: &agent.Host{}, Desk: c.m})
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := again.accountOf("o"); len(x.Aims) != 2 {
		t.Errorf("after a restart: %+v", x.Aims)
	}
	c.a.SetSees("o", "m", false)
	if x, _ := c.a.accountOf("o"); len(x.Aims) != 1 || x.Aims[0].Model != "n" {
		t.Errorf("it does not read images any more: %+v", x.Aims)
	}
	for _, k := range []aimed{{"o", "m"}, {"c", "m"}, {"x", "m"}} {
		if err := c.a.aim(k.account, k.model); err == nil {
			t.Errorf("%+v was tested", k)
		}
	}
}
