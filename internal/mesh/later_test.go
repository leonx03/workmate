package mesh

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type madeUp struct{ closed int }

func (*madeUp) Login() string   { return "https://login.example" }
func (*madeUp) State() string   { return "Running" }
func (*madeUp) Addrs() []string { return []string{"addr"} }
func (m *madeUp) Close() error  { m.closed++; return nil }
func (*madeUp) Client() *http.Client {
	return &http.Client{Transport: answers(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.WriteString("hi " + r.Host)
		return w.Result(), nil
	})}
}

type answers func(*http.Request) (*http.Response, error)

func (f answers) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestStartsAtTheFirstRequest(t *testing.T) {
	began, fails := 0, true
	m := &madeUp{}
	l := newLater(func() (node, error) {
		if began++; fails {
			return nil, errors.New("no")
		}
		return m, nil
	})
	if l.State() != "" || l.Login() != "" || l.Addrs() != nil || l.Client() == nil || began != 0 {
		t.Errorf("it began without a request: %d, state %q", began, l.State())
	}
	for range 2 {
		if _, err := l.Client().Post("http://workmate/", "", strings.NewReader("x")); err == nil || l.State() != NoStart {
			t.Errorf("when it does not start: %v, state %q", err, l.State())
		}
	}
	if began != 2 {
		t.Errorf("it tried %d times for two requests", began)
	}
	fails = false
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if resp, err := l.Client().Get("http://workmate/"); err != nil || resp.StatusCode != 200 {
				t.Error(resp, err)
			}
		})
	}
	wg.Wait()
	if began != 3 || l.State() != "Running" || l.Login() == "" || len(l.Addrs()) != 1 {
		t.Errorf("it began %d times, state %q", began, l.State())
	}
	if l.Close(); m.closed != 1 {
		t.Errorf("closed %d times", m.closed)
	}
}

func TestNeverStartsAfterClose(t *testing.T) {
	l := newLater(func() (node, error) { t.Error("it starts"); return &madeUp{}, nil })
	if err := l.Close(); err != nil {
		t.Error(err)
	}
	if _, err := l.Client().Get("http://workmate/"); err == nil {
		t.Error("it answers")
	}
}
