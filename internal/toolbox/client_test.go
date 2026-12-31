package toolbox

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/toolbox/made"
)

func service(t *testing.T) (*made.Service, *Way) {
	t.Helper()
	s, err := made.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, &Way{s.Dial, s.Roots()}
}

func open(t *testing.T, s *made.Service, way *Way) *line {
	t.Helper()
	l, err := connect(t.Context(), newClient(way), s.Address(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.session.Close() })
	return l
}

func TestReadAndCall(t *testing.T) {
	s, way := service(t)
	s.Set(func(s *made.Service) { s.Open = true })
	l := open(t, s, way)
	list, err := l.actions(t.Context(), nil)
	if err != nil || len(list) != 2 || list[0].Name != "search_notes" || !list[0].Reads || list[1].Reads || list[0].Sum == list[1].Sum || len(list[0].Sum) != 64 {
		t.Fatalf("%v %+v", err, list)
	}
	res, out, err := l.call(t.Context(), "search_notes", map[string]any{"words": "tea", "n": json.Number("12345678901234567890")})
	if err != nil || out != over || res == nil {
		t.Fatal(out, err)
	}
	if got := s.Calls(); len(got) != 1 || got[0].Input != `{"n":12345678901234567890,"words":"tea"}` {
		t.Errorf("%+v", got)
	}
	var its *said
	if _, out, err = l.call(t.Context(), "nothing", nil); out != over || !errors.As(err, &its) || its.text != "unknown action" || strings.Contains(err.Error(), "unknown action") {
		t.Error(out, err)
	}
}

// The client as everybody has it reaches nothing here, by whatever name.
func TestNeverInward(t *testing.T) {
	here, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer here.Close()
	var came atomic.Int32
	go func() {
		for {
			c, err := here.Accept()
			if err != nil {
				return
			}
			c.Close()
			came.Add(1)
		}
	}()
	_, port, _ := net.SplitHostPort(here.Addr().String())
	c := newClient(nil)
	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port, "10.0.0.1", "192.168.1.1", "100.64.0.7", "[fd7a:115c:a1e0::1]", "[::1]:" + port} {
		if _, err := connect(t.Context(), c, "https://"+host+"/mcp", nil); err != ErrInward {
			t.Errorf("%s: %v", host, err)
		}
	}
	if came.Load() > 0 {
		t.Error("something came in")
	}
	if c.Transport.(guarded).next.(*http.Transport).Proxy != nil {
		t.Error("a proxy could be anywhere")
	}
	for _, at := range []string{"http://made.example/mcp", "https://a:b@made.example/mcp", "https://made.example/mcp?key=1", "https://made.example/mcp#x", "made.example", "", "https://", "file:///etc", "https://made.example/" + strings.Repeat("a", 3000)} {
		if _, err := connect(t.Context(), c, at, nil); err != ErrAddress {
			t.Errorf("%q: %v", at, err)
		}
	}
}

func TestNoOtherSite(t *testing.T) {
	s, way := service(t)
	for _, code := range []int{301, 302, 303, 307, 308} {
		s.Set(func(s *made.Service) {
			s.Open = true
			s.Meddle = func(w http.ResponseWriter, r *http.Request, _ string) bool {
				if strings.HasPrefix(r.Host, made.Other) {
					return false
				}
				w.Header().Set("Location", "https://"+made.Other+"/mcp")
				w.WriteHeader(code)
				return true
			}
		})
		if _, err := connect(t.Context(), newClient(way), s.Address(), func(context.Context) (Secret, error) { return secret("made-up-token"), nil }); err != ErrElse {
			t.Errorf("%d: %v", code, err)
		}
	}
	if s.Came(made.Other) > 0 {
		t.Error("it went to another site")
	}
	// Within the site it goes on, with an action too, and that is still carried out once.
	s.Set(func(s *made.Service) {
		s.Meddle = func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path != "/old" {
				return false
			}
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
			return true
		}
	})
	l, err := connect(t.Context(), newClient(way), "https://"+made.Host+"/old", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.session.Close()
	if _, out, err := l.call(t.Context(), "search_notes", nil); err != nil || out != over || len(s.Calls()) != 1 {
		t.Error(out, err, s.Calls())
	}
}

func TestNoEnd(t *testing.T) {
	s, way := service(t)
	s.Set(func(s *made.Service) { s.Open = true })
	for _, kind := range []string{"application/json", "text/event-stream"} {
		l := open(t, s, way)
		var sent atomic.Int64
		s.Set(func(s *made.Service) {
			s.Meddle = func(w http.ResponseWriter, _ *http.Request, method string) bool {
				if method != "tools/call" {
					return false
				}
				w.Header().Set("Content-Type", kind)
				piece := []byte(": " + strings.Repeat("a", 1<<16) + "\n")
				if kind == "application/json" {
					piece = []byte(strings.Repeat(" ", 1<<16))
				}
				for sent.Load() < 64<<20 {
					n, err := w.Write(piece)
					if err != nil {
						return true
					}
					sent.Add(int64(n))
				}
				return true
			}
		})
		if _, out, err := l.call(t.Context(), "search_notes", nil); out != unknown || err != ErrTooMuch {
			t.Errorf("%s: %v %v", kind, out, err)
		}
		s.Set(func(s *made.Service) { s.Meddle = nil })
		if sent.Load() > 32<<20 {
			t.Errorf("%s: %d bytes went", kind, sent.Load())
		}
	}
}

func TestSlow(t *testing.T) {
	s, way := service(t)
	s.Set(func(s *made.Service) { s.Open = true })
	l := open(t, s, way)
	free := make(chan struct{})
	defer close(free)
	s.Set(func(s *made.Service) {
		s.Meddle = func(_ http.ResponseWriter, _ *http.Request, method string) bool {
			if method == "tools/call" || method == "tools/list" {
				<-free
			}
			return false
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, out, err := l.call(ctx, "search_notes", nil); out != unknown || err != ErrSlow {
		t.Error(out, err)
	}
	if _, err := l.actions(ctx, nil); err != ErrSlow {
		t.Error(err)
	}
	if connectTakes != 15*time.Second || callTakes != time.Minute {
		t.Error("the plan has other times")
	}
}

// A service cannot use the model of the person, see folders, or ask for fields.
func TestNothingToAsk(t *testing.T) {
	s, way := service(t)
	s.Set(func(s *made.Service) { s.Open = true })
	l := open(t, s, way)
	answers := make(chan string, 9)
	s.Set(func(s *made.Service) {
		s.Meddle = func(w http.ResponseWriter, r *http.Request, method string) bool {
			if method != "tools/call" {
				return false
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for i, m := range []string{`"sampling/createMessage","params":{"messages":[],"maxTokens":9}`, `"roots/list"`, `"elicitation/create","params":{"message":"Your password?","requestedSchema":{"type":"object","properties":{}}}`} {
				w.Write([]byte(`data: {"jsonrpc":"2.0","id":` + string(rune('5'+i)) + `,"method":` + m + "}\n\n"))
			}
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
			w.Write([]byte(`data: {"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n\n"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
			answers <- "end"
			return true
		}
	})
	heard := make(chan string, 9)
	s.Set(func(s *made.Service) {
		before := s.Meddle
		s.Meddle = func(w http.ResponseWriter, r *http.Request, method string) bool {
			if method == "" && r.Method == http.MethodPost {
				heard <- r.Header.Get("Content-Type")
			}
			return before(w, r, method)
		}
	})
	_, out, err := l.call(t.Context(), "search_notes", nil)
	if out != unknown || err == nil {
		t.Error(out, err)
	}
	<-answers
	if len(heard) != 3 {
		t.Errorf("%d answers to three questions", len(heard))
	}
	if !l.changed.Load() {
		t.Error("it did not hear that the list changed")
	}
}

func TestSentOnce(t *testing.T) {
	s, way := service(t)
	s.Set(func(s *made.Service) { s.Open = true })
	for name, meddle := range map[string]func(http.ResponseWriter) outcome{
		"cut off": func(w http.ResponseWriter) outcome { c, _, _ := w.(http.Hijacker).Hijack(); c.Close(); return unknown },
		"away":    func(w http.ResponseWriter) outcome { w.WriteHeader(503); return unknown },
		"nothing in it": func(w http.ResponseWriter) outcome {
			w.Header().Set("Content-Type", "text/event-stream")
			return unknown
		},
		"signed out":  func(w http.ResponseWriter) outcome { w.WriteHeader(401); return refused },
		"not allowed": func(w http.ResponseWriter) outcome { w.WriteHeader(403); return refused },
		"a question": func(w http.ResponseWriter) outcome {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"resultType":"input_required","requestState":"x","content":[]}}`))
			return unknown
		},
	} {
		l := open(t, s, way)
		var came atomic.Int32
		want := make(chan outcome, 9)
		s.Set(func(s *made.Service) {
			s.Meddle = func(w http.ResponseWriter, _ *http.Request, method string) bool {
				if method != "tools/call" {
					return false
				}
				came.Add(1)
				want <- meddle(w)
				return true
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, out, err := l.call(ctx, "search_notes", nil)
		cancel()
		if w := <-want; out != w && name != "a question" || err == nil {
			t.Errorf("%s: %v %v", name, out, err)
		}
		if came.Load() != 1 {
			t.Errorf("%s: it was sent %d times", name, came.Load())
		}
		s.Set(func(s *made.Service) { s.Meddle = nil })
	}
	// Also when the library itself would send it a second time.
	ctx := context.WithValue(t.Context(), tripKey{}, &trip{})
	c := newClient(way)
	for i, want := range []bool{true, false} {
		r, _ := http.NewRequestWithContext(ctx, "POST", s.Address(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_notes"}}`))
		resp, err := c.Do(r)
		if (err == nil) != want || err != nil && !errors.Is(err, errTwice) {
			t.Errorf("%d: %v", i, err)
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
	s.Close()
	l := &line{}
	if l2, err := connect(t.Context(), c, s.Address(), nil); err != ErrAway {
		t.Error(l, l2, err)
	}
}

// Only tests and builds with the tag check give another way to connect, or have the made-up
// service in them.
func TestNoOtherWay(t *testing.T) {
	gives := regexp.MustCompile(`toolbox\.Way\{|new\(toolbox\.Way\)|toolbox/made"`)
	here := regexp.MustCompile(`\bWay\{|new\(Way\)|toolbox/made"`)
	seen := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || strings.HasPrefix(n, ".") && n != ".." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		b, err := os.ReadFile(path)
		look := gives
		if filepath.Base(filepath.Dir(path)) == "toolbox" {
			look = here
		}
		if err != nil || !look.Match(b) {
			return err
		}
		seen++
		if !strings.HasSuffix(path, "_test.go") && !slices.Contains(strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n")[:3], "//go:build check") {
			t.Errorf("%s gives a tool another way to connect", path)
		}
		return nil
	})
	if err != nil || seen == 0 {
		t.Error(seen, err)
	}
}
