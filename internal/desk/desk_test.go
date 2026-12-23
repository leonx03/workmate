package desk

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const acts = "FAKE_DESKDIVE"

// TestMain makes this program a DeskDive of its own, if a test starts it so.
func TestMain(m *testing.M) {
	if mode, ok := os.LookupEnv(acts); ok {
		fake(mode)
		return
	}
	os.Exit(m.Run())
}

func fake(mode string) {
	log, _ := os.OpenFile(os.Getenv("TEMP")+"/calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(log, "env", os.Environ())
	in := bufio.NewScanner(os.Stdin)
	state := "running"
	for in.Scan() {
		var q struct {
			ID     *int
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		json.Unmarshal(in.Bytes(), &q)
		if q.ID == nil {
			continue
		}
		args, _ := json.Marshal(q.Params.Arguments)
		fmt.Fprintln(log, q.Method, q.Params.Name, string(args))
		content := []any{}
		say := func(v any) {
			b, _ := json.Marshal(v)
			content = append(content, map[string]any{"type": "text", "text": string(b)})
		}
		var fault any
		blocked := func(s string) {
			state = "paused"
			fault = map[string]any{"code": -32001, "message": "blocked", "data": map[string]any{"state": s}}
		}
		switch q.Params.Name {
		case "session_status":
			say(map[string]any{"state": state, "pause_cause": map[string]any{"stuck": "no_progress", "paused": "physical_takeover"}[mode]})
		case "desktop_observe":
			if mode == "hang" {
				time.Sleep(time.Hour)
			}
			b := Rect{-1920, 0, 3840, 1080}
			switch q.Params.Arguments["monitor_id"] {
			case "left":
				b = Rect{-1920, 0, 1920, 1080}
			case "right":
				b = Rect{0, 0, 1920, 1080}
			}
			say(map[string]any{"bounds": b, "width": 1280, "height": 720, "observation_id": 1,
				"monitors": []any{map[string]any{"id": "left", "bounds": Rect{-1920, 0, 1920, 1080}}, map[string]any{"id": "right", "bounds": Rect{0, 0, 1920, 1080}}}})
			content = append(content, map[string]any{"type": "image", "mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("a picture"))})
		case "desktop_act":
			switch mode {
			case "paused", "stuck":
				blocked("paused")
			case "stopped":
				blocked("terminated")
			case "busy":
				fault = map[string]any{"code": -32002, "message": "busy", "data": map[string]any{"state": "busy"}}
			case "reviewing", "nack":
				say(map[string]any{"status": mode, "reason": "too old"})
			default:
				say(map[string]any{"status": "executed"})
			}
		}
		out := map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": map[string]any{"content": content, "isError": mode == "nack" && q.Params.Name == "desktop_act"}}
		if fault != nil {
			out = map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": fault}
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	}
}

func begin(t *testing.T, mode string) (*Driver, func() string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("ANTHROPIC_API_KEY", "a secret")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self)
	c.Env = []string{acts + "=" + mode}
	d, err := start(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, func() string { b, _ := os.ReadFile(filepath.Join(dir, "calls")); return string(b) }
}

func TestLookAndDo(t *testing.T) {
	d, calls := begin(t, "good")
	p, err := d.Look(t.Context(), Rect{100, 100, 400, 300})
	if err != nil || string(p.JPEG) != "a picture" || p.Bounds != (Rect{0, 0, 1920, 1080}) {
		t.Fatalf("%+v %v", p, err)
	}
	x, y, ok := p.Pixel(1279, 719)
	if !ok || x != 1918 || y != 1078 {
		t.Errorf("%d %d %v", x, y, ok)
	}
	if _, _, ok := p.Pixel(1280, 10); ok {
		t.Error("a place beside the picture has a pixel")
	}
	for _, s := range []Step{{Do: Click, X: 1919, Y: 0, Button: "left", Count: 1}, {Do: Move, X: 1, Y: 1}, {Do: Drag, X: 0, Y: 0, ToX: 5, ToY: 5}, {Do: Scroll, X: 1, Y: 1, Delta: 3}, {Do: Type, Text: "hi"}, {Do: Key, Keys: []string{"ctrl", "a"}}} {
		if err := d.Do(t.Context(), s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	if err := d.Do(t.Context(), Step{Do: Click, X: -5, Y: 5, Button: "left", Count: 1}); err == nil {
		t.Error("a click on the other screen")
	}
	if s, err := d.State(t.Context()); err != nil || s != "running" {
		t.Error(s, err)
	}
	d.Close()
	log := calls()
	if !strings.Contains(log, `"click":{"button":"left","count":1,"target":{"point":{"x":1,"y":0}}}`) {
		t.Errorf("the click is not where it should be:\n%s", log)
	}
	if strings.Contains(log, "a secret") {
		t.Error("DeskDive got a key")
	}
	for l := range strings.Lines(log) {
		if f := strings.Fields(l); f[0] == "tools/call" && !slices.Contains([]string{"desktop_observe", "desktop_act", "session_status", "session_stop"}, f[1]) {
			t.Errorf("another tool: %s", l)
		}
	}
	if !strings.Contains(log, "session_stop") {
		t.Error("it did not let go")
	}
	if _, err := d.Look(t.Context(), Rect{}); err == nil {
		t.Error("it goes on after the end")
	}
}

func TestHalts(t *testing.T) {
	for mode, want := range map[string]string{"paused": Paused, "stuck": Stuck, "stopped": Stopped, "busy": Busy, "reviewing": Reviewing, "nack": ""} {
		d, _ := begin(t, mode)
		err := d.Do(t.Context(), Step{Do: Type, Text: "x"})
		h := (*Halt)(nil)
		if err == nil || errors.As(err, &h) != (want != "") || h != nil && h.State != want {
			t.Errorf("%s: %v", mode, err)
		}
	}
}

func TestCloseDoesNotWaitForOneThatHangs(t *testing.T) {
	d, _ := begin(t, "hang")
	out := make(chan error, 1)
	go func() { _, err := d.Look(context.Background(), Rect{}); out <- err }()
	time.Sleep(200 * time.Millisecond)
	at := time.Now()
	d.Close()
	if err := <-out; err == nil || time.Since(at) > 2*time.Second {
		t.Errorf("%v after %v", err, time.Since(at))
	}
}

func packed(t *testing.T, files map[string]string) ([]byte, release) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range files {
		w, _ := z.Create(name)
		w.Write([]byte(text))
	}
	z.Close()
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), release{size: int64(b.Len()), sum: hex.EncodeToString(sum[:])}
}

func TestFetch(t *testing.T) {
	good, r := packed(t, map[string]string{program: "the program", "../deskdive.exe": "outside", "sub/deskdive.exe": "another"})
	give := good
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(give) }))
	defer web.Close()
	r.url = web.URL
	up := t.TempDir()
	dir := filepath.Join(up, "desk")
	if _, err := r.program(dir); err == nil {
		t.Error("there is a program before it was fetched")
	}

	for at := range []int{0, len(good) / 2, len(good) - 1} { // one byte is another
		give = slices.Clone(good)
		give[at]++
		if err := r.fetch(t.Context(), dir, web.Client()); err == nil {
			t.Error("an archive that was changed was taken")
		}
	}
	give = make([]byte, maxArchive+100)
	if err := r.fetch(t.Context(), dir, web.Client()); err == nil {
		t.Error("an archive that is too large was taken")
	}
	if list, _ := os.ReadDir(dir); len(list) > 0 {
		t.Errorf("something was kept: %v", list)
	}

	give = good
	if err := r.fetch(t.Context(), dir, web.Client()); err != nil {
		t.Fatal(err)
	}
	give = nil // from now on it is there
	if err := r.fetch(t.Context(), dir, web.Client()); err != nil {
		t.Error(err)
	}
	for range 2 {
		path, err := r.program(dir)
		if err != nil || path != filepath.Join(dir, program) {
			t.Fatal(path, err)
		}
		if b, _ := os.ReadFile(path); string(b) != "the program" {
			t.Errorf("%q", b)
		}
		os.WriteFile(path, []byte("something else"), 0o700) // is put right the next time
	}
	if list, _ := os.ReadDir(up); len(list) != 1 {
		t.Errorf("something came outside its folder: %v", list)
	}
	b := slices.Clone(good)
	b[10]++
	os.WriteFile(r.archive(dir), b, 0o600)
	if _, err := r.program(dir); err == nil {
		t.Error("an archive that changed on the disk was used")
	}
}
