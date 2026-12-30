package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// rowIn asks the window of an app with this row, and gives what it shows of it.
func rowIn(t *testing.T, a *App, x *Installs) (press func() (int, string), shows func() string) {
	t.Helper()
	h := a.Window(Desktop{LoginURL: func() string { return "" }, Installs: x})
	ask := func(method, path string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	return func() (int, string) { return ask(http.MethodPost, "/app/place") }, func() string {
		_, text := ask(http.MethodGet, "/app/status")
		var out struct{ Install json.RawMessage }
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		return string(out.Install)
	}
}

func TestInstallsFromTheWindow(t *testing.T) {
	a, _ := newApp(t)
	var there atomic.Bool
	var fails error
	did, begun, goOn := 0, make(chan struct{}), make(chan struct{})
	x := &Installs{From: "/downloads/workmate.exe", Place: "/programs/Workmate", There: there.Load, Install: func() error {
		did++
		begun <- struct{}{}
		<-goOn
		there.Store(fails == nil)
		return fails
	}}
	press, shows := rowIn(t, a, x)
	is := func(when, want string) {
		t.Helper()
		if now := shows(); now != want {
			t.Errorf("%s it shows %s, and not %s", when, now, want)
		}
	}
	const row = `{"from":"/downloads/workmate.exe","place":"/programs/Workmate"`
	is("before", row+"}")

	fails = errors.New("the disk is full")
	type answer struct {
		code int
		text string
	}
	went := make(chan answer, 2)
	go func() { code, text := press(); went <- answer{code, text} }()
	<-begun
	is("meanwhile", row+`,"busy":true}`)
	goOn <- struct{}{}
	if got := <-went; got != (answer{http.StatusConflict, "the disk is full"}) {
		t.Errorf("it answers %v", got)
	}
	is("after it went wrong", row+"}")

	fails = nil
	for range 2 { // a second press waits, and finds it done
		go func() { code, text := press(); went <- answer{code, text} }()
	}
	<-begun
	goOn <- struct{}{}
	for range 2 {
		if got := <-went; got.code != http.StatusNoContent {
			t.Errorf("it answers %v", got)
		}
	}
	is("after it", row+`,"done":true}`)
	if did != 2 {
		t.Errorf("it installed %d times", did)
	}

	// The next start of the same download finds one that is installed.
	press, shows = rowIn(t, a, &Installs{There: there.Load, Install: func() error { did++; return nil }})
	is("once it is installed", "null")
	if code, text := press(); code != http.StatusConflict || did != 2 {
		t.Errorf("once it is installed: %d %s", code, text)
	}
}

// Where it cannot be, the route is closed too. That is so on Linux, in its place and with WORKMATE_DIR.
func TestInstallsNothingWhereItCannot(t *testing.T) {
	a, _ := newApp(t)
	press, shows := rowIn(t, a, nil)
	if now := shows(); now != "null" {
		t.Errorf("it shows %s", now)
	}
	if code, text := press(); code != http.StatusNotFound {
		t.Errorf("it answers %d %s", code, text)
	}
}

// Only a person at this computer installs. An agent can have the mouse, and a server or another
// device can only send a command, of which there is none for this.
func TestInstallsOnlyForWhoSitsHere(t *testing.T) {
	a, _ := newApp(t)
	did := 0
	x := &Installs{There: func() bool { return false }, Install: func() error { did++; return nil }}
	press, _ := rowIn(t, a, x)
	a.guard(1)
	if code, text := press(); code != http.StatusForbidden || !strings.Contains(text, "could press this itself") {
		t.Errorf("while a session has the mouse: %d %s", code, text)
	}
	a.guard(-1)
	for _, kind := range []string{"place", "install", "app/place", "/app/place"} {
		a.do(t.Context(), wire.Command{Type: kind, Session: "s"})
		a.call("s", "", kind, json.RawMessage(`{"install":true}`))
	}
	_, phone := newNetwork(t)
	for _, path := range []string{"/app/place", "/api/place", "/api/app/place"} {
		resp, err := phone.Post("http://workmate"+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Body.Close(); resp.StatusCode < 400 {
			t.Errorf("the server has %s: %d", path, resp.StatusCode)
		}
	}
	if did > 0 {
		t.Error("it was installed")
	}
	if code, text := press(); code != http.StatusNoContent || did != 1 {
		t.Errorf("a person: %d %s", code, text)
	}
}
