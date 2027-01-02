//go:build check

package check

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// window reads the windows on this screen and presses their buttons, as a program for people
// who cannot see them does, over the bus that Linux has for that. It needs a screen and a
// D-Bus of its own, on which nothing else has a window.
type window struct {
	t     *testing.T
	conn  *dbus.Conn
	wrong error // why it last did not read all
}

// place is where one thing in a window is.
type place struct {
	Bus  string
	Path dbus.ObjectPath
}

const (
	a11y      = "org.a11y.atspi."
	a11yRoot  = dbus.ObjectPath("/org/a11y/atspi/accessible/root")
	sensitive = 24 // the number of that state: it can be pressed
)

func openWindow(t *testing.T) *window {
	t.Helper()
	session, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var at string
	if err := session.Object("org.a11y.Bus", "/org/a11y/bus").Call("org.a11y.Bus.GetAddress", 0).Store(&at); err != nil {
		t.Fatalf("there is no bus for reading windows: %v", err)
	}
	conn, err := dbus.Connect(at)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &window{t: t, conn: conn}
}

// reads gives all names and texts that the windows have now, and whether the first button
// with that name was pressed. What changes meanwhile is left out, and then wrong says so.
func (w *window) reads(press string) (names []string, pressed bool) {
	ctx, cancel := context.WithTimeout(w.t.Context(), 30*time.Second)
	defer cancel()
	w.wrong = nil
	var walk func(p place, deep int)
	walk = func(p place, deep int) {
		if deep > 100 || ctx.Err() != nil {
			return
		}
		o := w.conn.Object(p.Bus, p.Path)
		var name, text, role string
		var states []uint32
		var in []place
		var wrong error
		var wg sync.WaitGroup
		wg.Go(func() {
			var v dbus.Variant
			if o.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, a11y+"Accessible", "Name").Store(&v) == nil {
				name, _ = v.Value().(string)
			}
		})
		wg.Go(func() { o.CallWithContext(ctx, a11y+"Text.GetText", 0, int32(0), int32(-1)).Store(&text) }) // not all have one
		wg.Go(func() { o.CallWithContext(ctx, a11y+"Accessible.GetRoleName", 0).Store(&role) })
		wg.Go(func() { o.CallWithContext(ctx, a11y+"Accessible.GetState", 0).Store(&states) })
		wg.Go(func() { wrong = o.CallWithContext(ctx, a11y+"Accessible.GetChildren", 0).Store(&in) })
		wg.Wait()
		if wrong != nil {
			w.wrong = wrong
			return
		}
		for _, s := range []string{name, text} {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(names, s) {
				names = append(names, s)
			}
		}
		if press != "" && !pressed && strings.Contains(role, "button") && strings.TrimSpace(name) == press && len(states) > 0 && states[0]&(1<<sensitive) != 0 {
			var did bool
			pressed = o.CallWithContext(ctx, a11y+"Action.DoAction", 0, int32(0)).Store(&did) == nil && did
		}
		for _, x := range in {
			walk(x, deep+1)
		}
	}
	walk(place{a11y + "Registry", a11yRoot}, 0)
	return names, pressed
}

// leads presses what next gives, for as long as the windows do not show what there wants. A
// press can be lost, as the page can draw itself again at that moment.
func (w *window) leads(what string, there func(names []string) bool, next func(names []string) string) {
	w.t.Helper()
	var did []string
	for end := time.Now().Add(3 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		now, _ := w.reads("")
		if there(now) {
			w.t.Logf("  %s, after the presses %q", what, did)
			return
		}
		if b := next(now); b != "" {
			if _, ok := w.reads(b); ok {
				did = append(did, b)
			}
		}
		if time.Now().After(end) {
			w.t.Fatalf("not in time: %s. The presses were %q, the windows have %q, and last went wrong: %v", what, did, now, w.wrong)
		}
	}
}

// has looks for something that begins with these words.
func has(names []string, words string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, words) })
}
