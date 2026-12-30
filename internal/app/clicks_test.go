//go:build !windows

package app

import (
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/desk"
)

func outcomes(a *App) (all []string) {
	a.clicks.mu.Lock()
	defer a.clicks.mu.Unlock()
	for _, p := range a.clicks.read() {
		all = append(all, p.Do+" "+p.Outcome)
	}
	return all
}

// TestClicksSayWhatCameOfThem goes through each outcome, and looks for what may
// not be in the file.
func TestClicksSayWhatCameOfThem(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	c.act(click(5, 5), map[string]any{"do": "type", "text": "typed-secret"}, map[string]any{"do": "key", "keys": []string{"ctrl", "a"}})
	c.m.set(func() { c.m.screen = func(*madeUp) []byte { return drawScreen(image.Rect(10, 40, 30, 60)) } })
	c.look(map[string]any{})
	c.act(click(50, 50))
	c.act(click(50, 50))
	c.look(map[string]any{"x": 50, "y": 50})
	c.act(map[string]any{"do": "scroll", "x": 5, "y": 5, "down": 1})
	c.act(click(150, 5))
	c.act(click(5, 101))
	c.m.set(func() { c.m.moved = 7 })
	c.act(click(20, 5))
	want := []string{"click changed", "click same", "click held", "closer done", "scroll done", "click other-program", "click refused", "click moved"}
	if got := outcomes(c.a); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	b, err := os.ReadFile(filepath.Join(c.home, "app", "clicks.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, no := range []string{"typed-secret", "fill in a field", "ctrl", "error", "place", screenText[3:], `C:\`} {
		if strings.Contains(string(b), no) {
			t.Errorf("%q is in what is kept:\n%s", no, b)
		}
	}
	if !strings.Contains(string(b), `"program":"Notes"`) || !strings.Contains(string(b), `"closer":true`) || !strings.Contains(string(b), `"screen":[50,50]`) {
		t.Errorf("%s", b)
	}

	ask := func(method string) (int, []clickSum) {
		w := httptest.NewRecorder()
		c.win.ServeHTTP(w, httptest.NewRequest(method, "/app/desk/clicks", nil))
		var out []clickSum
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if _, got := ask("GET"); len(got) != 1 || got[0].Clicks != 2 || got[0].Same != 1 || got[0].Closer != 1 || got[0].Program != "Notes" {
		t.Errorf("%+v", got)
	}
	var none []clickSum
	if code, _ := c.do(c.phone, "GET", "/app/desk/clicks", nil, &none); code == 200 && len(none) > 0 {
		t.Error("the server has it")
	}
	if code, _ := ask("DELETE"); code != http.StatusForbidden { // a model could press it
		t.Error("Clear during a task says", code)
	}
	get(t, c.use(c.id, map[string]any{"do": "stop"}))
	eventually(t, "the desktop is let go", func() bool { return c.m.running() == 0 && !c.a.guarded() })
	if code, _ := ask("DELETE"); code != http.StatusNoContent {
		t.Error("Clear says", code)
	}
	if _, err := os.Stat(c.a.clicks.path); err == nil {
		t.Error("after Clear it is still on the disk")
	}
	if code, _ := ask("DELETE"); code != http.StatusNoContent {
		t.Error("Clear of nothing says", code)
	}
	if _, got := ask("GET"); got == nil || len(got) != 0 {
		t.Errorf("after Clear: %+v", got)
	}
}

// TestTheWindowShowsWhyTasksWaited, and nobody else can ask for it.
func TestTheWindowShowsWhyTasksWaited(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	ask := func(method string) (int, []haltSum) {
		w := httptest.NewRecorder()
		c.win.ServeHTTP(w, httptest.NewRequest(method, "/app/desk/halts", nil))
		var out []haltSum
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if _, got := ask("GET"); len(got) != 1 || got[0].Why != haltAsked || got[0].Times != 1 {
		t.Errorf("%+v", got)
	}
	var none []haltSum
	if code, _ := c.do(c.phone, "GET", "/app/desk/halts", nil, &none); code == 200 && len(none) > 0 {
		t.Error("the server has it")
	}
	if code, _ := ask("DELETE"); code != http.StatusForbidden { // a model could press it
		t.Error("Clear during a task says", code)
	}
	get(t, c.use(c.id, map[string]any{"do": "stop"}))
	eventually(t, "the desktop is let go", func() bool { return c.m.running() == 0 && !c.a.guarded() })
	if code, _ := ask("DELETE"); code != http.StatusNoContent {
		t.Error("Clear says", code)
	}
	if _, got := ask("GET"); got == nil || len(got) != 0 {
		t.Errorf("after Clear: %+v", got)
	}
}

func TestClicksGoAfterAWhile(t *testing.T) {
	now := time.Now()
	c := &clicks{filed[point]{path: filepath.Join(t.TempDir(), "clicks.jsonl")}}
	c.sweep(now) // nothing there yet
	old := point{At: now.Add(-clicksFor - time.Minute).UnixMilli(), Model: "old", Program: "Old", Do: desk.Click, Outcome: pointSame}
	c.add(old)
	os.WriteFile(c.path, append(slices.Concat([]byte("{broken\n\n"), must(os.ReadFile(c.path))), []byte("half a li")...), 0o600)
	c.add(point{At: now.UnixMilli(), Model: "m", Program: "P", Do: desk.Click, Outcome: pointSame}) // behind the half line
	c.add(point{At: now.UnixMilli(), Model: "m", Program: "P", Do: desk.Click, Outcome: pointChanged})
	if s := c.sums(now); len(s) != 1 || s[0].Clicks != 1 || s[0].Model != "m" {
		t.Errorf("%+v", s)
	}
	c.sweep(now)
	if b := must(os.ReadFile(c.path)); strings.Contains(string(b), "old") || strings.Contains(string(b), "half") || strings.Count(string(b), "\n") != 1 || c.n != 1 {
		t.Errorf("%d %s", c.n, b)
	}

	var many strings.Builder
	line, _ := json.Marshal(point{At: now.UnixMilli(), Model: "m", Program: "P", Do: desk.Click, Outcome: pointSame})
	for range clicksMost + 5 {
		many.Write(append(line, '\n'))
	}
	os.WriteFile(c.path, []byte(many.String()), 0o600)
	c.sweep(now)
	if c.n != clicksMost {
		t.Errorf("%d lines", c.n)
	}
	if c.add(point{At: now.UnixMilli(), Model: "last", Do: desk.Click}); c.n != clicksMost-clicksMost/10+1 {
		t.Errorf("%d lines after one more", c.n)
	}

	broken := &clicks{filed[point]{path: filepath.Join(t.TempDir(), "no", "clicks.jsonl")}}
	broken.add(old) // a disk that does not work stops nothing
	broken.sweep(now)
	if s := broken.sums(now); s == nil || len(s) != 0 {
		t.Errorf("%+v", s)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
