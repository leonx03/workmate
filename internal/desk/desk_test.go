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
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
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
		pic := []byte("a picture")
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
			if cause := causes[mode]; cause != "" && state == "paused" { // as DeskDive 0.4.2 writes it: ControlStatus in src/control/mod.rs
				content = append(content, map[string]any{"type": "text", "text": `{"state":"paused","session_id":"made-up","generation_id":2,"scene_revision":1,"observation_id":null,"next_seq":3,"review_id":null,"execution_epoch":1,"pause_cause":` + cause + `}`})
				break
			}
			say(map[string]any{"state": state, "pause_cause": map[string]any{"stuck": "no_progress", "paused": "physical_takeover"}[mode]})
		case "desktop_observe":
			if mode == "hang" {
				time.Sleep(time.Hour)
			}
			if state == "paused" && causes[mode] != "" {
				blocked("paused")
				break
			}
			if mode == "reviewing" { // it types what a person approved, and only then takes a picture
				time.Sleep(500 * time.Millisecond)
			}
			b := Rect{-1920, 0, 3840, 1080}
			switch q.Params.Arguments["monitor_id"] {
			case "left":
				b = Rect{-1920, 0, 1920, 1080}
			case "right":
				b = Rect{0, 0, 1920, 1080}
			}
			w, h := 1280, 720
			if part, ok := q.Params.Arguments["roi"].(map[string]any); ok { // as the real one: the bounds stay those of the screen
				n := func(k string) int { v, _ := part[k].(float64); return int(v) }
				r := Rect{n("x"), n("y"), n("width"), n("height")}
				if r.X < b.X || r.Y < b.Y || r.X+r.Width > b.X+b.Width || r.Y+r.Height > b.Y+b.Height {
					fault = map[string]any{"code": -32602, "message": "roi must fit inside the display bounds in virtual desktop pixels"}
					break
				}
				w, h, pic = r.Width, r.Height, []byte("a cut-out")
			}
			say(map[string]any{"bounds": b, "width": w, "height": h, "observation_id": 1,
				"monitors": []any{map[string]any{"id": "left", "bounds": Rect{-1920, 0, 1920, 1080}}, map[string]any{"id": "right", "bounds": Rect{0, 0, 1920, 1080}}}})
			content = append(content, map[string]any{"type": "image", "mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(pic)})
		case "desktop_act":
			switch mode {
			case "paused", "stuck":
				blocked("paused")
			case "stopped":
				blocked("terminated")
			case "busy":
				fault = map[string]any{"code": -32002, "message": "busy", "data": map[string]any{"state": "busy"}}
			case "mute", "types":
				if mode == "types" { // one letter after another, and it reads nothing meanwhile
					for {
						fmt.Fprintln(log, "typed")
						time.Sleep(10 * time.Millisecond)
					}
				}
				continue
			case "invalid":
				fault = map[string]any{"code": -32602, "message": "Text must not be empty"}
			case "fault":
				fault = map[string]any{"code": -32000, "message": "No display connected"}
			case "late": // the end of its time for a step, also halfway a text
				say(map[string]any{"status": "failed", "reason": "Model deadline exceeded"})
			case "letter": // Windows does not take a character, also halfway a text
				say(map[string]any{"status": "failed", "reason": "Desktop operation failed: SendInput (0/2)"})
			case "expired", "focus", "unheard of": // the card is there, and then it is not
				say(map[string]any{"status": "reviewing", "review_id": 1, "reason": "Awaiting confirmation on the desktop"})
				state = "paused"
			case "reviewing", "nack", "unknown":
				say(map[string]any{"status": mode, "reason": "too old"})
			default:
				act, _ := q.Params.Arguments["action"].(map[string]any)
				if act["click"] == nil && act["move"] == nil && act["scroll"] == nil && q.Params.Arguments["post_action"] != nil {
					fault = map[string]any{"code": -32602, "message": "Submission options require an MCP point move, click or scroll"}
					break
				}
				say(map[string]any{"status": "executed"})
			}
		}
		out := map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": map[string]any{"content": content, "isError": slices.Contains([]string{"nack", "late", "letter"}, mode) && q.Params.Name == "desktop_act"}}
		if fault != nil {
			out = map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": fault}
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	}
}

// causes are those of a pause after a card was there, by the mode of the made-up DeskDive.
var causes = map[string]string{"expired": `{"review":"expired"}`, "focus": `{"review":"focus_changed"}`, "unheard of": `{"another":{"kind":1}}`}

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

// TestOwns: the card is known by the process that was started for this task, and by
// nothing else.
func TestOwns(t *testing.T) {
	d, _ := begin(t, "good")
	other, _ := begin(t, "good") // the same program
	of := func(d *Driver) Window {
		return Window{ID: 1, Program: Program{Path: d.cmd.Path, Name: "DeskDive"}, Process: uint32(d.cmd.Process.Pid)}
	}
	card, theirs := of(d), of(other)
	if !d.Owns(card) || !other.Owns(theirs) {
		t.Error("it does not know its own card")
	}
	if d.Owns(theirs) || other.Owns(card) {
		t.Error("the card of another one counts")
	}
	unknown := card
	unknown.Process = 0
	if d.Owns(unknown) || (&Driver{}).Owns(unknown) {
		t.Error("a window counts of which nobody knows the process")
	}
	d.Close()
	if d.Owns(card) || d.Owns(unknown) {
		t.Error("a card counts after the end of its DeskDive")
	}
	if !other.Owns(theirs) {
		t.Error("the end of one is the end of the other")
	}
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
	if n := strings.Count(log, `"post_action":"client_managed"`); n != 3 {
		t.Errorf("%d steps leave the check to Workmate, not the click, the move and the scroll:\n%s", n, log)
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

// TestCloser: a place in a cut-out is the same place of the screen.
func TestCloser(t *testing.T) {
	d, calls := begin(t, "good")
	if _, err := d.Closer(t.Context(), 10, 10); err == nil {
		t.Error("a cut-out of a screen that nobody saw")
	}
	if _, err := d.Look(t.Context(), Rect{-1800, 100, 400, 300}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ x, y, left, top int }{{-1000, 500, -1320, 320}, {-1920, 0, -1920, 0}, {-1, 1079, -640, 720}, {-1920, 1079, -1920, 720}, {-1, 0, -640, 0}} {
		p, err := d.Closer(t.Context(), c.x, c.y)
		if err != nil || string(p.JPEG) != "a cut-out" || p.Bounds != (Rect{c.left, c.top, 640, 360}) {
			t.Fatalf("%+v: %+v %v", c, p, err)
		}
		if x, y, ok := p.Pixel(float64(c.x-c.left), float64(c.y-c.top)); !ok || x != c.x || y != c.y {
			t.Errorf("%+v: %d %d %v", c, x, y, ok)
		}
		if err := d.Do(t.Context(), Step{Do: Move, X: c.x, Y: c.y}); err != nil { // it still counts from the whole screen
			t.Errorf("%+v: %v", c, err)
		}
	}
	if _, err := d.Closer(t.Context(), 5, 5); err == nil {
		t.Error("a cut-out of another screen")
	}
	d.Close()
	if log := calls(); !strings.Contains(log, `"move":{"target":{"point":{"x":0,"y":1}}}`) {
		t.Errorf("the corner is not where it should be:\n%s", log)
	}
}

func TestChanged(t *testing.T) {
	paint := func(w, h int, marks ...image.Rectangle) Picture {
		m := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(m, m.Bounds(), image.NewUniform(color.Gray{40}), image.Point{}, draw.Src)
		for _, r := range marks {
			draw.Draw(m, r, image.NewUniform(color.Gray{110}), image.Point{}, draw.Src)
		}
		var b bytes.Buffer
		jpeg.Encode(&b, m, &jpeg.Options{Quality: 85})
		return Picture{JPEG: b.Bytes(), Width: w, Height: h, Bounds: Rect{-200, 0, w * 2, h * 2}}
	}
	all, plain := Rect{-200, 0, 600, 400}, paint(300, 200)
	button := paint(300, 200, image.Rect(100, 50, 140, 62))
	for name, c := range map[string]struct {
		after Picture
		part  Rect
		want  bool
	}{
		"nothing":                 {paint(300, 200), all, false},
		"a caret":                 {paint(300, 200, image.Rect(100, 50, 101, 60)), all, false},
		"a button that lights up": {button, all, true},
		"that is in the window":   {button, Rect{0, 100, 100, 50}, true},
		"and beside the window":   {button, Rect{200, 100, 100, 50}, false},
		"another size":            {paint(310, 200), all, true},
		"no picture":              {Picture{JPEG: []byte("x")}, all, true},
	} {
		if got := Changed(plain, c.after, c.part); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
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

// TestACardThatIsGone: DeskDive tells that with an object where another pause has a
// word. It is an answer like any other, and says that the step was not done.
func TestACardThatIsGone(t *testing.T) {
	for mode, want := range map[string]string{"expired": Expired, "focus": CalledOff, "unheard of": Paused} {
		d, _ := begin(t, mode)
		h := (*Halt)(nil)
		if err := d.Do(t.Context(), Step{Do: Key, Keys: []string{"enter"}}); !errors.As(err, &h) || h.State != Reviewing {
			t.Fatalf("%s: %v", mode, err)
		}
		if now, err := d.State(t.Context()); err != nil || now != want || !Halts(now) {
			t.Errorf("%s: it is at %q, %v", mode, now, err)
		}
		if _, err := d.Look(t.Context(), Rect{}); !errors.As(err, &h) || h.State != want {
			t.Errorf("%s: a picture gives %v", mode, err)
		}
	}
}

// TestWhatIsCertainlyNotDone: after any other error a part of a text can be
// there, and who types it again types it twice.
func TestWhatIsCertainlyNotDone(t *testing.T) {
	for mode, want := range map[string]bool{"nack": true, "invalid": true, "busy": true, "late": false, "letter": false, "fault": false, "paused": false, "stuck": false, "stopped": false, "reviewing": false, "unknown": false} {
		d, _ := begin(t, mode)
		if err := d.Do(t.Context(), Step{Do: Type, Text: "x"}); err == nil || Untouched(err) != want {
			t.Errorf("%s: %v, certain: %v", mode, err, !want)
		}
	}
	if Untouched(errSilent) || Untouched(nil) {
		t.Error("no answer is no refusal")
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

// TestNoAnswerInTimeCloses: a step without an answer could still happen later.
func TestNoAnswerInTimeCloses(t *testing.T) {
	for _, s := range []Step{{Do: Key, Keys: []string{"a"}}, {Do: Type, Text: "x"}} {
		d, _ := begin(t, "mute")
		was := callTime
		callTime = 200 * time.Millisecond
		err := d.Do(context.Background(), s)
		callTime = was
		if !errors.Is(err, errSilent) {
			t.Errorf("%s: %v", s.Do, err)
		}
		select {
		case <-d.gone:
		default:
			t.Errorf("%s: it still runs", s.Do)
		}
	}
	// Nor may one that does not even read hold up a call: this is more than fits
	// in a pipe.
	d, _ := begin(t, "types")
	go d.Do(context.Background(), Step{Do: Key, Keys: []string{"a"}})
	time.Sleep(100 * time.Millisecond)
	ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	out := make(chan error, 1)
	go func() { _, err := d.ask(ctx, "x", strings.Repeat("x", 1<<20)); out <- err }()
	select {
	case err := <-out:
		if err == nil {
			t.Error("an answer of one that does not read")
		}
	case <-time.After(5 * time.Second):
		t.Error("the call waits for good")
	}
}

// TestAPictureWaitsForTheText: DeskDive gives one after it typed what waited for
// a click, and a long text takes longer than an answer may.
func TestAPictureWaitsForTheText(t *testing.T) {
	d, _ := begin(t, "reviewing")
	was := callTime
	callTime = 200 * time.Millisecond
	defer func() { callTime = was }()
	h := (*Halt)(nil)
	if err := d.Do(t.Context(), Step{Do: Type, Text: strings.Repeat("x", 400)}); !errors.As(err, &h) || h.State != Reviewing {
		t.Fatal(err)
	}
	if _, err := d.Look(t.Context(), Rect{}); err != nil {
		t.Errorf("the picture after the text: %v", err)
	}
	if _, err := d.Look(t.Context(), Rect{}); !errors.Is(err, errSilent) {
		t.Errorf("one without a text before it: %v", err)
	}
	if tick := time.Second / 64; typeTime+30*time.Second/1500 < 2*tick { // the longest text, where each character takes two ticks of a coarse clock
		t.Errorf("%v for a character is too short", typeTime)
	}
}

// TestTypingStopsAtOnce: what came to the front would get the rest.
func TestTypingStopsAtOnce(t *testing.T) {
	d, calls := begin(t, "types")
	ctx, stop := context.WithCancel(t.Context())
	out := make(chan error, 1)
	go func() { out <- d.Do(ctx, Step{Do: Type, Text: strings.Repeat("x", 1000)}) }()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(calls(), "typed") && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	at := time.Now()
	stop()
	if err := <-out; err == nil || time.Since(at) > leaveTime/2 {
		t.Errorf("%v after %v", err, time.Since(at))
	}
	n := strings.Count(calls(), "typed")
	time.Sleep(100 * time.Millisecond)
	if now := strings.Count(calls(), "typed"); n == 0 || now != n {
		t.Errorf("%d letters, and later %d", n, now)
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
		if err != nil || path != filepath.Join(dir, alone, program) {
			t.Fatal(path, err)
		}
		if list, _ := os.ReadDir(filepath.Dir(path)); len(list) != 1 {
			t.Errorf("something stands beside the program: %v", list)
		}
		if b, _ := os.ReadFile(path); string(b) != "the program" {
			t.Errorf("%q", b)
		}
		// All of this is gone the next time.
		os.WriteFile(path, []byte("something else"), 0o700)
		os.WriteFile(filepath.Join(filepath.Dir(path), "version.dll"), []byte("not ours"), 0o700)
		os.MkdirAll(filepath.Join(filepath.Dir(path), "deskdive.exe.local"), 0o700)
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
