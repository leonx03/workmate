package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// signIns is a made-up GitHub that takes only one sign-in, and a computer that
// gives another one each time that the app looks, and then stays at the last.
type signIns struct {
	mu       sync.Mutex
	takes    string
	has      []string
	searched int
	asked    []string // the sign-in of each request
	plain    int      // questions whose sign-in this is, which do not count in asked
	merged   int
}

func (s *signIns) token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.has[min(s.searched, len(s.has)-1)]
	s.searched++
	return t, nil
}

func (s *signIns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.URL.Path == "/user" {
		s.plain++
	} else {
		s.asked = append(s.asked, t)
	}
	var body struct{ SHA, Query string }
	json.NewDecoder(r.Body).Decode(&body)
	switch {
	case t != s.takes, r.URL.Path == other:
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/graphql" && body.Query != "":
		w.Write([]byte(`{"data":{"done":{"pullRequest":{"isDraft":false}},"r0":{"pullRequest":{"number":3,"state":"OPEN","repository":{"nameWithOwner":"me/thing"}}}}}`))
	case r.Method == http.MethodPut && body.SHA == "abc":
		s.merged++
		w.Write([]byte(`{"merged":true}`))
	case r.Method == http.MethodGet:
		w.Write([]byte(`{"node_id":"x","state":"open"}`))
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// other is an address that wants another kind of sign-in, so it refuses each one.
const other = "/repos/me/thing/installation"

func (s *signIns) client(t *testing.T) *Client {
	c := client(t, s.ServeHTTP)
	c.Token = s.token
	return c
}

// ways are all the ways in which the app asks GitHub something.
var ways = map[string]func(context.Context, *Client) error{
	"look": func(ctx context.Context, c *Client) error {
		_, _, err := c.Look(ctx, []Ref{{Repo: "me/thing", Number: 3}})
		return err
	},
	"pull": func(ctx context.Context, c *Client) error {
		_, err := c.Pull(ctx, "me/thing", 3)
		return err
	},
	"merge": func(ctx context.Context, c *Client) error { return c.Merge(ctx, "me/thing", 3, "abc", "merge") },
	"a session reads": func(ctx context.Context, c *Client) error {
		w := httptest.NewRecorder()
		_, err := c.Send(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil), Request{Reads: true, method: "GET", path: "/repos/me/thing/pulls/3"})
		if err == nil && w.Code != http.StatusOK {
			err = errors.New(w.Body.String())
		}
		return err
	},
	"a session marks as ready": func(ctx context.Context, c *Client) error {
		_, err := c.Send(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "/", nil), Request{method: "POST", path: "/repos/me/thing/pulls/3/ready"})
		return err
	},
}

func TestARefusedSignInIsLookedForAgain(t *testing.T) {
	for name, ask := range ways {
		for _, x := range []struct {
			what     string
			has      []string
			requests string // that the first question costs
			searched int
			text     string
		}{
			{"refreshed", []string{"expired", "fresh"}, "expired fresh", 2, ""},
			{"the same", []string{"expired"}, "expired", 2, "refused"},
			{"none any more", []string{"expired", ""}, "expired", 2, "no sign-in"},
			{"none", []string{""}, "", 1, "no sign-in"},
			{"another that is refused too", []string{"expired", "expired-2", "expired-3"}, "expired expired-2", 2, "refused"},
		} {
			t.Run(name+", "+x.what, func(t *testing.T) {
				s := &signIns{takes: "fresh", has: x.has}
				c := s.client(t)
				err := ask(t.Context(), c)
				got := strings.Join(s.asked, " ")
				if name == "a session marks as ready" && x.text == "" {
					got = strings.TrimSuffix(got, " fresh") // it takes two questions
				}
				if got != x.requests || s.searched != x.searched {
					t.Errorf("asked with %q and searched %d times", got, s.searched)
				}
				if x.text == "" {
					if err != nil || !c.SignedIn(t.Context()) || s.searched != x.searched {
						t.Errorf("%v, searched %d times", err, s.searched)
					}
					return
				}
				// Now it waits: no request, no search, and the same answer.
				plain := s.plain
				for range 2 {
					if !errors.Is(err, ErrNoSignIn) || !strings.Contains(err.Error(), x.text) || strings.Contains(err.Error(), "expired-") {
						t.Errorf("it says: %v", err)
					}
					err = ask(t.Context(), c)
				}
				if len(s.asked) != len(strings.Fields(x.requests)) || s.plain != plain || s.searched != x.searched || c.SignedIn(t.Context()) {
					t.Errorf("while it waits: asked %d, searched %d", len(s.asked), s.searched)
				}
				s.has, c.tried = []string{"fresh"}, time.Now().Add(-tryAgain)
				if err := ask(t.Context(), c); err != nil {
					t.Error("after the wait:", err)
				}
			})
		}
	}
}

// One address that refuses says nothing about the sign-in, so the rest goes on.
func TestOneAddressThatRefusesPausesNothing(t *testing.T) {
	for name, x := range map[string]struct {
		has      []string
		plain    int // what GitHub says to the plain question, if not what it thinks
		requests string
		searched int
	}{
		"a good sign-in":            {[]string{"fresh", "too many"}, 0, "fresh", 1},
		"a refreshed one":           {[]string{"expired", "fresh", "too many"}, 0, "expired fresh", 2},
		"GitHub does not tell":      {[]string{"fresh", "too many"}, http.StatusBadGateway, "fresh", 1},
		"one that has no such page": {[]string{"fresh", "too many"}, http.StatusForbidden, "fresh", 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := &signIns{takes: "fresh", has: x.has}
			c := client(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/user" && x.plain != 0 {
					w.WriteHeader(x.plain)
					return
				}
				s.ServeHTTP(w, r)
			})
			c.Token = s.token
			w := httptest.NewRecorder()
			_, err := c.Send(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), Request{Reads: true, method: "GET", path: other})
			if err != nil || w.Code != http.StatusUnauthorized {
				t.Errorf("the session hears %d %v", w.Code, err)
			}
			if got := strings.Join(s.asked, " "); got != x.requests || s.searched != x.searched || !c.SignedIn(t.Context()) {
				t.Errorf("asked with %q, searched %d times", got, s.searched)
			}
			for way, ask := range ways {
				if err := ask(t.Context(), c); err != nil {
					t.Errorf("%s, after it: %v", way, err)
				}
			}
		})
	}
}

// Both are on their way with the old sign-in when GitHub refuses it.
func TestTwoRefusedAtTheSameTimeSearchOnce(t *testing.T) {
	for want, has := range map[string][]string{"": {"expired", "fresh", "too many"}, "refused": {"expired"}} {
		s := &signIns{takes: "fresh", has: has}
		var both sync.WaitGroup
		both.Add(2)
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.Header.Get("Authorization"), "expired") && r.URL.Path != "/user" {
				both.Done()
				both.Wait()
			}
			s.ServeHTTP(w, r)
		})
		c.Token = s.token
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- ways["pull"](t.Context(), c) }()
		}
		for range 2 {
			if err := <-errs; (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
				t.Errorf("%v, want %q", err, want)
			}
		}
		if s.searched != 2 {
			t.Errorf("searched %d times, with the first", s.searched)
		}
	}
}

// Only a refused sign-in says for certain that nothing was merged.
func TestAMergeIsNeverSentTwice(t *testing.T) {
	s := &signIns{takes: "fresh", has: []string{"expired", "fresh"}}
	if err := ways["merge"](t.Context(), s.client(t)); err != nil || s.merged != 1 {
		t.Errorf("merged %d times: %v", s.merged, err)
	}
	for name, answer := range map[string]func(http.ResponseWriter){
		"the connection breaks": func(w http.ResponseWriter) {
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				c.Close()
			}
		},
		"half an answer": func(w http.ResponseWriter) { w.Header().Set("Content-Length", "99"); w.Write([]byte("{")) },
		"forbidden":      func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"not found":      func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
		"broken":         func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
	} {
		s := &signIns{has: []string{"one", "two"}}
		var mu sync.Mutex
		sent := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			sent++
			mu.Unlock()
			answer(w)
		})
		c.Token = s.token
		err := ways["merge"](t.Context(), c)
		mu.Lock()
		if err == nil || sent != 1 || s.searched != 1 {
			t.Errorf("%s: sent %d times, searched %d times: %v", name, sent, s.searched, err)
		}
		mu.Unlock()
	}
}

// Who asked can leave during the search. That says nothing about the sign-in.
func TestASearchGoesOnWhenWhoAskedLeaves(t *testing.T) {
	s := &signIns{takes: "fresh", has: []string{"expired", "fresh"}}
	c := s.client(t)
	ctx, leave := context.WithCancel(t.Context())
	c.Token = func(ctx context.Context) (string, error) {
		found, err := s.token(ctx)
		if s.searched == 2 {
			leave()
		}
		return found, errors.Join(err, ctx.Err())
	}
	if err := ways["merge"](ctx, c); err == nil || s.merged != 0 {
		t.Errorf("merged %d times for nobody: %v", s.merged, err)
	}
	if err := ways["merge"](t.Context(), c); err != nil || s.merged != 1 || s.searched != 2 {
		t.Errorf("merged %d times, searched %d times: %v", s.merged, s.searched, err)
	}
}
