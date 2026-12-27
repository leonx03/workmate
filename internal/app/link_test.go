package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
)

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTheCauseIsWhatTheAppKnows(t *testing.T) {
	for _, x := range []struct {
		err           error
		network, want string
	}{
		{&net.DNSError{Err: "no such host", Name: "box", IsNotFound: true}, "Running", `"box" is not found`},
		{&net.DNSError{Err: "server misbehaving", Name: "box"}, "Running", "could not be looked up"},
		{&net.DNSError{Err: "i/o timeout", Name: "box", IsTimeout: true}, "", "could not be looked up"},
		{&net.OpError{Op: "dial", Err: errors.New("connection was refused")}, "Running", "refuses the connection"},
		{&net.OpError{Op: "dial", Err: errors.New("operation timed out")}, "Running", "does not answer"},
		{context.DeadlineExceeded, "Running", "does not answer"},
		{context.DeadlineExceeded, "NeedsLogin", "not signed in"},
		{context.DeadlineExceeded, "NeedsMachineAuth", "waits for approval"},
		{context.DeadlineExceeded, "Starting", "not on your Tailscale network yet"},
		{badStatus(502), "Running", "with an error (502)"},
		{badStatus(404), "Running", `at "box" does not know what Workmate asks for (404)`},
		{badStatus(403), "Running", `at "box" refuses this computer (403)`},
		{json.Unmarshal([]byte("<html>"), &struct{}{}), "Running", "not as a Workmate server"},
		{io.ErrUnexpectedEOF, "Running", "The connection to the server failed"},
	} {
		err := fmt.Errorf("wrapped: %w", &url.Error{Op: "Get", URL: "http://box/api/app/link?hello=SECRET", Err: x.err})
		if got := cause(err, x.network, "box"); !strings.Contains(got, x.want) || strings.Contains(got, "SECRET") {
			t.Errorf("%v on %q: %s", x.err, x.network, got)
		}
	}
	// A port where nothing listens, on the network of this system.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	// Windows says it in another way, but the app never asks Windows: it goes
	// through Tailscale's library.
	if _, err := http.Get("http://" + l.Addr().String()); runtime.GOOS != "windows" && (err == nil || !strings.Contains(cause(err, "", "box"), "refuses")) {
		t.Errorf("nothing listens: %v", err)
	}
}

func TestTheLastErrorIsKeptUntilThereIsALink(t *testing.T) {
	var a *App
	broken := make(chan error, 1)
	broken <- &net.DNSError{Err: "no such host", Name: "box", IsNotFound: true}
	up := false
	a, err := Open(Options{Dir: t.TempDir(), Version: "9.9", Agent: &agent.Host{}, Client: &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		if err := <-broken; err != nil {
			broken <- err
			return nil, err
		}
		broken <- nil
		answer := httptest.NewRecorder()
		if r.URL.Path == "/api/me" {
			io.WriteString(answer, `{}`)
		}
		resp := answer.Result()
		if r.URL.Path == "/api/app/link" {
			body, w := io.Pipe()
			context.AfterFunc(r.Context(), func() { w.CloseWithError(r.Context().Err()) })
			resp.Body, up = body, true
		}
		return resp, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	begin := time.Now().UnixMilli()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("waited in vain: " + what)
			}
		}
	}
	until("an error", func() bool { return a.LinkProblem() != nil })
	first := a.LinkProblem()
	if first.At < begin || first.Since > first.At || !strings.Contains(first.Text, "is not found") {
		t.Errorf("%+v", first)
	}
	until("a later try", func() bool { return a.LinkProblem().At > first.At })
	if a.LinkProblem().Since != first.Since {
		t.Error("each try begins the time without a link anew")
	}
	w := httptest.NewRecorder()
	a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/status", nil))
	var status struct{ Problem *Problem }
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Problem == nil || status.Problem.Text != first.Text {
		t.Errorf("the status has %+v", status.Problem)
	}

	<-broken
	broken <- nil
	until("a link", func() bool { return a.LinkState() == Linked })
	if a.LinkProblem() != nil || !up {
		t.Error("the error stays while there is a link")
	}
	stop()
	<-done
	b, err := os.ReadFile(filepath.Join(a.opt.Dir, "workmate.log"))
	if err != nil {
		t.Fatal(err)
	}
	words := []string{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		at, text, _ := strings.Cut(l, " ")
		if _, err := time.Parse(time.RFC3339, at); err != nil {
			t.Error(err)
		}
		words = append(words, strings.SplitN(text, ":", 2)[0])
	}
	// The same error is there once, however often it was tried.
	if got := strings.Join(words, ", "); got != "start 9.9, error, link up, link down, stop" {
		t.Errorf("the log says: %s", got)
	}
	if strings.Contains(string(b), a.Config().Key) || strings.Contains(string(b), "hello") {
		t.Error("the log holds a key or what was sent")
	}
}

func TestTheLogStaysSmall(t *testing.T) {
	dir := t.TempDir()
	j := journal{path: filepath.Join(dir, "workmate.log")}
	line := strings.Repeat("x", 1000)
	for range 5 * logSize / len(line) {
		j.write(line)
	}
	j.write("the last\nline")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if st, _ := f.Info(); st.Size() > logSize {
			t.Errorf("%s has %d bytes", f.Name(), st.Size())
		}
	}
	if b, _ := os.ReadFile(j.path); len(files) != 2 || !strings.HasSuffix(string(b), " the last line\n") {
		t.Errorf("%d files, and the newest line is not at the end", len(files))
	}
}

// Without a silent agent the ping says that too, so the server takes back what it
// was told before.
func TestAPingSaysWhichAgentsAreSilent(t *testing.T) {
	said := ""
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		said = r.URL.Path + " " + string(b)
		return httptest.NewRecorder().Result(), nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	if err := a.ping(t.Context()); err != nil || said != `/api/app/ping {"silent":{}}` {
		t.Errorf("%q, %v", said, err)
	}
}

// TestAnAppWaitsForApproval: until a person approves it there is no link, and
// after that it links without a new start.
func TestAnAppWaitsForApproval(t *testing.T) {
	n, _ := newNetwork(t)
	a, err := Open(Options{Dir: t.TempDir(), Client: &http.Client{Transport: peer{"pc", n.url}}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	a.boxes.ready = true // no Docker
	n.start(a)
	eventually(t, "it waits for approval", func() bool { return a.LinkState() == Waiting })
	n.approveAll()
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
}
