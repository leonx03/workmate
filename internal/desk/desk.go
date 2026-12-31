// Package desk lets a model see the screen of a computer and use its mouse and
// keyboard. Two drivers can do that work: Hands, which is part of Workmate, and
// DeskDive, a program of somebody else that this package fetches and talks to.
// It also knows in which program a step lands. Who may do what is up to package app.
package desk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxSide   = 1280 // of a picture, in pixels
	maxAnswer = 16 << 20
	partWide  = 640 // of a cut-out, in pixels of the screen
	partHigh  = 360
	leastDiff = 16                    // pixels of a picture that differ, for a change; a caret that blinks has less
	mostSame  = 24                    // of 255 between two pixels that count as the same
	typeTime  = 25 * time.Millisecond // for a character; DeskDive takes 15
	leaveTime = time.Second           // to let go of the mouse and keyboard
)

// CardTime is how long the card of DeskDive waits for a click. No setting changes it.
const CardTime = 10 * time.Second

var callTime = 30 * time.Second // for an answer

// Rect is a part of the screen, in pixels of the whole desktop.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Holds reports whether a point is in the part.
func (r Rect) Holds(x, y int) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.Width && y < r.Y+r.Height
}

// Picture is what is on one screen.
type Picture struct {
	JPEG          []byte
	Width, Height int  // of the picture
	Bounds        Rect // what it shows
}

// Pixel returns the place on the desktop of a place in the picture.
func (p Picture) Pixel(x, y float64) (int, int, bool) {
	if p.Width < 1 || p.Height < 1 || !(x >= 0 && y >= 0 && x < float64(p.Width) && y < float64(p.Height)) {
		return 0, 0, false
	}
	return p.Bounds.X + int(x*float64(p.Bounds.Width)/float64(p.Width)), p.Bounds.Y + int(y*float64(p.Bounds.Height)/float64(p.Height)), true
}

// Kinds of Step.
const (
	Click  = "click"
	Move   = "move"
	Drag   = "drag"
	Scroll = "scroll"
	Type   = "type"
	Key    = "key"
)

// Step is one thing to do. The places are pixels of the desktop.
type Step struct {
	Do       string
	X, Y     int
	ToX, ToY int // of a drag
	Button   string
	Count    int
	Delta    int // of a scroll: how many notches up; below zero is down
	Text     string
	Keys     []string // that go down together
}

// Same reports whether two steps do the same.
func (s Step) Same(x Step) bool {
	keys := slices.EqualFunc(s.Keys, x.Keys, strings.EqualFold)
	s.Keys, x.Keys = nil, nil
	return keys && reflect.DeepEqual(s, x)
}

// States in which DeskDive does nothing.
const (
	Paused    = "paused"     // somebody used the mouse or keyboard
	Stuck     = "stuck"      // steps changed nothing, so it paused itself
	Stopped   = "terminated" // Escape twice, or Stop
	Reviewing = "reviewing"  // it wants a click on its own card at the computer
	Expired   = "expired"    // nobody clicked there in time, so nothing of the step was done, and it paused itself
	CalledOff = "called off" // it ended a step that waited there for another reason, and paused itself
	Busy      = "busy"
)

// Halts reports whether DeskDive does nothing in a state until a person did something.
func Halts(state string) bool {
	return slices.Contains([]string{Paused, Stuck, Stopped, Reviewing, Expired, CalledOff}, state)
}

// Halt says that DeskDive does not go on by itself.
type Halt struct{ State string }

func (h *Halt) Error() string {
	switch h.State {
	case Paused:
		return "paused, because somebody uses the mouse or keyboard"
	case Stuck:
		return "paused, because the last steps changed nothing"
	case Stopped:
		return "stopped at the computer"
	case Reviewing:
		return "waiting for a click at the computer itself"
	case Expired:
		return "paused, because nobody clicked its card in time"
	case CalledOff:
		return "paused, because it called off the step that waited for a click"
	}
	return "busy with something else"
}

// Refused says that DeskDive turned a step down before it did any of it.
type Refused struct{ Why string }

func (r *Refused) Error() string { return r.Why }

// Untouched reports whether it is certain that nothing of a step happened. Any
// other error can also come halfway: a pause and the end of the time of a step
// read the same before the first letter of a text and after it.
func Untouched(err error) bool {
	r, h, b := (*Refused)(nil), (*Halt)(nil), before{}
	return errors.As(err, &r) || errors.As(err, &b) || errors.As(err, &h) && h.State == Busy
}

// Driver is a DeskDive that runs.
type Driver struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	gone chan struct{}
	why  error  // after gone
	free func() // lets go of what ties it to this program

	calls sync.Mutex // one call at a time, apart from stop
	pipe  sync.Mutex // held while one is written; a program that hangs does not read

	mu     sync.Mutex
	pid    uint32 // of its process, or 0 once that is gone
	next   int
	waits  map[int]chan answer
	bounds Rect // of the last picture
	list   []monitor
	owed   time.Duration // that a text can take which waited for a click
}

type monitor struct {
	ID     string `json:"id"`
	Bounds Rect   `json:"bounds"`
}

type answer struct {
	Result struct {
		Content []struct{ Type, Text, Data string }
		IsError bool
	}
	Error *struct {
		Code    int
		Message string
		Data    struct{ State string }
	}
}

// Start runs DeskDive from dir, after a check that it is the right program.
func Start(ctx context.Context, dir string) (*Driver, error) {
	if !handsOn.TryLock() {
		return nil, errHandsUsed
	}
	defer handsOn.Unlock() // from here on it is resident, and then no Hands start
	if resident() {
		return nil, errors.New("a DeskDive that Workmate did not start runs on this computer. Quit that one first")
	}
	path, err := pinned.program(dir)
	if err != nil {
		return nil, err
	}
	settings := filepath.Join(dir, "deskdive.toml")
	if err := replace(settings, []byte("version = 1\n"), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(path, "--config", settings, "mcp")
	cmd.Dir = filepath.Dir(path)
	return start(ctx, cmd)
}

// passed is all that DeskDive gets to know of the environment: no keys.
var passed = []string{"SystemRoot", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "PATH"}

func start(ctx context.Context, cmd *exec.Cmd) (*Driver, error) {
	cmd.Env = append([]string{}, cmd.Env...)
	for _, name := range passed {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	quiet(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("DeskDive does not start: %w", err)
	}
	free, err := tie(cmd)
	if err != nil { // it could stay behind with the mouse
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("DeskDive does not start: %w", err)
	}
	d := &Driver{cmd: cmd, pid: uint32(cmd.Process.Pid), in: in, gone: make(chan struct{}), free: free, waits: map[int]chan answer{}}
	go d.read(out)
	if _, err := d.call(ctx, callTime, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "workmate", "version": "1"}}); err != nil {
		d.Close()
		return nil, fmt.Errorf("DeskDive does not start: %w", err)
	}
	d.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return d, nil
}

func (d *Driver) read(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, maxAnswer)
	for sc.Scan() {
		var l struct {
			ID *int
			answer
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.ID == nil {
			continue
		}
		d.mu.Lock()
		if w := d.waits[*l.ID]; w != nil {
			w <- l.answer
			delete(d.waits, *l.ID)
		}
		d.mu.Unlock()
	}
	d.cmd.Process.Kill() // it said something unreadable, or is gone already
	d.cmd.Wait()
	d.mu.Lock()
	d.pid = 0 // from free on it can be the number of another process
	d.mu.Unlock()
	d.free()
	d.why = errors.New("DeskDive stopped")
	close(d.gone)
}

func (d *Driver) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.pipe.Lock()
	defer d.pipe.Unlock()
	_, err = d.in.Write(append(b, '\n'))
	return err
}

var errSilent = errors.New("DeskDive did not answer in time, so it was closed. Its last step may have happened")

// call asks something and waits for the answer. Without one in time DeskDive is
// closed, so that what was asked cannot still happen later.
func (d *Driver) call(ctx context.Context, limit time.Duration, method string, params any) (answer, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errSilent)
	defer cancel()
	a, err := d.ask(ctx, method, params)
	if errors.Is(err, errSilent) {
		d.Close()
	}
	return a, err
}

func (d *Driver) ask(ctx context.Context, method string, params any) (answer, error) {
	w, failed := make(chan answer, 1), make(chan error, 1)
	d.mu.Lock()
	d.next++
	id := d.next
	d.waits[id] = w
	d.mu.Unlock()
	go func() {
		if err := d.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			failed <- errors.New("DeskDive stopped")
		}
	}()
	select {
	case a := <-w:
		return a, a.err()
	case err := <-failed:
		return answer{}, err
	case <-d.gone:
		return answer{}, d.why
	case <-ctx.Done():
		return answer{}, context.Cause(ctx)
	}
}

func (a answer) err() error {
	if a.Error == nil {
		return nil
	}
	switch {
	case a.Error.Code == -32002:
		return &Halt{Busy}
	case a.Error.Code == -32001:
		return &Halt{a.Error.Data.State}
	case a.Error.Code == -32602: // it looks at what is asked before it begins
		return &Refused{"DeskDive says: " + a.Error.Message}
	}
	return errors.New("DeskDive says: " + a.Error.Message)
}

// text gives the data of an answer to a tool.
func (a answer) text(v any) error {
	for _, c := range a.Result.Content {
		if c.Type == "text" {
			return json.Unmarshal([]byte(c.Text), v)
		}
	}
	return errors.New("DeskDive gave no answer")
}

func (d *Driver) tool(ctx context.Context, limit time.Duration, name string, args map[string]any) (answer, error) {
	d.calls.Lock()
	defer d.calls.Unlock()
	return d.toolNow(ctx, limit, name, args)
}

func (d *Driver) toolNow(ctx context.Context, limit time.Duration, name string, args map[string]any) (answer, error) {
	a, err := d.call(ctx, limit, "tools/call", map[string]any{"name": name, "arguments": args})
	if h := (*Halt)(nil); errors.As(err, &h) && h.State == Paused && name != "session_status" {
		if now, e := d.toolState(ctx); e == nil && slices.Contains([]string{Stuck, Expired, CalledOff}, now) {
			h.State = now
		}
	}
	return a, err
}

func (d *Driver) toolState(ctx context.Context) (string, error) {
	a, err := d.toolNow(ctx, callTime, "session_status", map[string]any{})
	if err != nil {
		return "", err
	}
	var s struct {
		State string          `json:"state"`
		Cause json.RawMessage `json:"pause_cause"`
	}
	if err := a.text(&s); err != nil {
		return "", err
	}
	if s.State == Paused {
		return pausedBy(s.Cause), nil
	}
	return s.State, nil
}

// pausedBy tells a pause by its cause. That is a word, or for a card an object with one word
// in it. A cause that nobody here knows is still a pause.
func pausedBy(cause json.RawMessage) string {
	var word string
	var card struct{ Review string }
	switch {
	case json.Unmarshal(cause, &word) == nil && word == "no_progress":
		return Stuck
	case json.Unmarshal(cause, &card) != nil || card.Review == "":
		return Paused
	case card.Review == "expired":
		return Expired
	}
	return CalledOff
}

// Owns reports whether a window that is there now is one of this DeskDive, such as
// the card on which it wants a click. DeskDive draws that in the process that Start
// began, and in no other. What Windows does not tell is not its own.
func (d *Driver) Owns(w Window) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return w.Process != 0 && w.Process == d.pid
}

// State tells what DeskDive is at: one of the states above, or else it goes on.
func (d *Driver) State(ctx context.Context) (string, error) {
	d.calls.Lock()
	defer d.calls.Unlock()
	return d.toolState(ctx)
}

// Look takes a picture of the screen that has the middle of a part of the
// desktop, or of all screens if that is not known. DeskDive takes it once the
// step that it is at is over, also a text that waited for a click.
func (d *Driver) Look(ctx context.Context, part Rect) (Picture, error) {
	d.mu.Lock()
	screen := d.on(part)
	d.mu.Unlock()
	p, err := d.look(ctx, screen)
	if err != nil {
		return p, err
	}
	d.mu.Lock()
	now := d.on(part)
	d.mu.Unlock()
	if now != screen && now != "" { // the first time, or the screens changed
		return d.look(ctx, now)
	}
	return p, nil
}

// Closer takes a picture of the part around a place, with each pixel of the
// screen. The place has to be on the screen of the last picture. Steps still
// count from that whole screen.
func (d *Driver) Closer(ctx context.Context, x, y int) (Picture, error) {
	d.mu.Lock()
	b, screen := d.bounds, d.on(Rect{x, y, 1, 1})
	d.mu.Unlock()
	if !b.Holds(x, y) {
		return Picture{}, errors.New("this place is not in the last picture")
	}
	part := around(b, x, y)
	p, err := d.observe(ctx, screen, &part)
	if err == nil && p.Bounds != b { // DeskDive tells the whole screen here
		err = errors.New("the screens changed. Look again")
	}
	p.Bounds = part
	return p, err
}

// around is the part of a screen to look closer at.
func around(b Rect, x, y int) Rect {
	part := Rect{Width: min(partWide, b.Width), Height: min(partHigh, b.Height)}
	part.X = min(max(x-part.Width/2, b.X), b.X+b.Width-part.Width)
	part.Y = min(max(y-part.Height/2, b.Y), b.Y+b.Height-part.Height)
	return part
}

// Changed reports whether a part of the desktop looks different in the second
// picture. What cannot be compared counts as different.
func Changed(before, after Picture, part Rect) bool {
	a, errA := jpeg.Decode(bytes.NewReader(before.JPEG))
	b, errB := jpeg.Decode(bytes.NewReader(after.JPEG))
	if errA != nil || errB != nil || a.Bounds() != b.Bounds() || before.Bounds != after.Bounds || before.Bounds.Width < 1 || before.Bounds.Height < 1 {
		return true
	}
	s, r := before.Bounds, a.Bounds()
	r = r.Intersect(image.Rect((part.X-s.X)*r.Dx()/s.Width, (part.Y-s.Y)*r.Dy()/s.Height,
		(part.X+part.Width-s.X)*r.Dx()/s.Width, (part.Y+part.Height-s.Y)*r.Dy()/s.Height))
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			if apart(r1, r2) || apart(g1, g2) || apart(b1, b2) {
				if n++; n >= leastDiff {
					return true
				}
			}
		}
	}
	return false
}

func apart(a, b uint32) bool { return max(a, b)>>8-min(a, b)>>8 > mostSame }

// on returns the screen that has the middle of a part.
func (d *Driver) on(part Rect) string {
	for _, m := range d.list {
		if part.Width > 0 && m.Bounds.Holds(part.X+part.Width/2, part.Y+part.Height/2) {
			return m.ID
		}
	}
	return ""
}

func (d *Driver) look(ctx context.Context, screen string) (Picture, error) {
	p, err := d.observe(ctx, screen, nil)
	if err == nil {
		d.mu.Lock()
		d.bounds = p.Bounds
		d.mu.Unlock()
	}
	return p, err
}

// observe asks for a picture of a screen, or of a part of it.
func (d *Driver) observe(ctx context.Context, screen string, part *Rect) (p Picture, err error) {
	args := map[string]any{"max_size": []int{maxSide, maxSide}}
	if screen != "" {
		args["monitor_id"] = screen
	}
	if part != nil {
		args["roi"] = part
	}
	d.mu.Lock()
	limit := callTime + d.owed
	d.owed = 0
	d.mu.Unlock()
	a, err := d.tool(ctx, limit, "desktop_observe", args)
	if err != nil {
		return p, err
	}
	var m struct {
		Bounds        Rect
		Monitors      []monitor
		Width, Height int
	}
	if err := a.text(&m); err != nil || a.Result.IsError {
		return p, errors.New("DeskDive gave no picture")
	}
	for _, c := range a.Result.Content {
		if c.Type == "image" {
			p.JPEG, err = base64.StdEncoding.DecodeString(c.Data)
		}
	}
	if err != nil || len(p.JPEG) == 0 || m.Bounds.Width < 2 || m.Bounds.Height < 2 {
		return p, errors.New("DeskDive gave no picture")
	}
	p.Width, p.Height, p.Bounds = m.Width, m.Height, m.Bounds
	d.mu.Lock()
	d.list = m.Monitors
	d.mu.Unlock()
	return p, nil
}

// Do carries out one step. The places must be on the screen of the last
// picture. A Halt with Reviewing means that it waits for a click. When ctx ends
// while it types, DeskDive is killed: it types on by itself, and holds nothing
// down that it would have to let go.
func (d *Driver) Do(ctx context.Context, s Step) error {
	d.mu.Lock()
	b := d.bounds
	d.mu.Unlock()
	var bad error
	// DeskDive counts from 0 on the first pixel to 1 on the last, and rounds.
	at := func(x, y int) map[string]any {
		if !b.Holds(x, y) {
			bad = errors.New("this place is not in the last picture")
			return nil
		}
		return map[string]any{"point": map[string]any{"x": float64(x-b.X) / float64(b.Width-1), "y": float64(y-b.Y) / float64(b.Height-1)}}
	}
	var act map[string]any
	switch s.Do {
	case Click:
		act = map[string]any{"click": map[string]any{"target": at(s.X, s.Y), "button": s.Button, "count": s.Count}}
	case Move:
		act = map[string]any{"move": map[string]any{"target": at(s.X, s.Y)}}
	case Drag:
		act = map[string]any{"drag": map[string]any{"from": at(s.X, s.Y), "to": at(s.ToX, s.ToY)}}
	case Scroll:
		act = map[string]any{"scroll": map[string]any{"target": at(s.X, s.Y), "delta": s.Delta}}
	case Type:
		act = map[string]any{"text": s.Text}
	case Key:
		act = map[string]any{"key": map[string]any{"chord": s.Keys}}
	default:
		bad = errors.New("unknown step")
	}
	if bad != nil {
		return bad
	}
	limit := callTime
	if s.Do == Type {
		limit += time.Duration(len(s.Text)) * typeTime
	}
	args := map[string]any{"action": act}
	if s.Do == Click || s.Do == Move || s.Do == Scroll { // DeskDive refuses it with anything else
		args["post_action"] = "client_managed"
	}
	a, err := d.tool(ctx, limit, "desktop_act", args)
	if s.Do == Type && ctx.Err() != nil {
		d.Kill()
	}
	if err != nil {
		return err
	}
	var got struct{ Status, Reason string }
	if err := a.text(&got); err != nil {
		return err
	}
	if got.Status == Reviewing {
		if s.Do == Type {
			d.mu.Lock()
			d.owed = limit - callTime
			d.mu.Unlock()
		}
		return &Halt{Reviewing}
	}
	if !a.Result.IsError && slices.Contains([]string{"executed", "verified", "applied_unverified"}, got.Status) {
		return nil
	}
	why := strings.TrimSpace(got.Status + " " + got.Reason)
	if got.Status == "nack" { // only before it begins
		return &Refused{"DeskDive did not do this: " + why}
	}
	// "failed" is a refusal too, but also the end of its time for a step and a
	// character that Windows does not take, and those come halfway a text.
	return errors.New("DeskDive did not finish this: " + why)
}

// Kill ends DeskDive at once. That is for a text only: anything else can hold
// down what it then does not let go.
func (d *Driver) Kill() {
	d.cmd.Process.Kill()
	<-d.gone
}

// Close lets go of the mouse and keyboard and ends DeskDive. It may be called
// more than once, also while a step runs.
func (d *Driver) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), leaveTime)
	defer cancel()
	said := make(chan bool)
	go func() { // a program that hangs may not even read
		d.ask(ctx, "tools/call", map[string]any{"name": "session_stop", "arguments": map[string]any{}})
		d.in.Close()
		close(said)
	}()
	select {
	case <-said:
	case <-ctx.Done():
	}
	select { // it starts nothing else that could stay behind
	case <-d.gone:
	case <-ctx.Done():
		d.cmd.Process.Kill()
		<-d.gone
	}
}
