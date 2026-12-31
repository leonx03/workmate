package toolbox

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/toolbox/made"
)

func TestSignIn(t *testing.T) {
	k := newKit(t)
	v := k.add("Notes")
	if v.State != SignedOut || len(v.Actions) != 0 {
		t.Fatalf("%+v", v)
	}
	v = k.signIn(v.ID)
	if v.State != Look || len(v.Actions) != 2 || v.Actions[0].Use != Off || !v.Actions[0].Fresh {
		t.Fatalf("%+v", v)
	}
	names := k.s.Names()
	if len(names) != 1 || !strings.Contains(names[0], `"client_name":"Workmate"`) || strings.Contains(names[0], "Desk") || strings.Contains(names[0], "pc") {
		t.Error(names)
	}
	// Again with the same return address: Workmate is known there.
	k.signIn(v.ID)
	if len(k.s.Names()) != 1 {
		t.Error("it registers each time")
	}
	k.agree(v.ID, back) // and never finishes, so the next one begins anew
	k.agree(v.ID, "http://127.0.0.1:34568/tools/back")
	if len(k.s.Names()) != 2 {
		t.Error(len(k.s.Names()))
	}
}

func TestSignInThatDoesNotCount(t *testing.T) {
	k := newKit(t)
	v := k.add("Notes")
	finish := func(by By, a Answer) error { _, err := k.b.Finish(t.Context(), by, a); return err }
	for _, to := range []string{"", "http://127.0.0.1/tools/back", "http://localhost:34567/tools/back", "https://127.0.0.1:34567/tools/back", "http://10.0.0.1:34567/tools/back", "http://127.0.0.1:34567/other", "http://127.0.0.1:99999/tools/back", "http://127.0.0.1:34567/tools/back?x=1", "http://127.0.0.1:34567@evil.example/tools/back"} {
		if _, err := k.b.Begin(t.Context(), v.ID, pc, to); err != ErrBack {
			t.Errorf("%q: %v", to, err)
		}
	}
	a := k.agree(v.ID, back)
	wrong := a
	wrong.Code = Code{secret("made-up-code")}
	if err := finish(pc, wrong); err != ErrNotYou {
		t.Error("a wrong code:", err)
	}
	if err := finish(pc, a); err != ErrTry {
		t.Error("the right code after a wrong one:", err)
	}
	a = k.agree(v.ID, back)
	if err := finish(By{"laptop", "Laptop"}, a); err != ErrTry {
		t.Error("another computer:", err)
	}
	other := a
	other.State = "made-up-state"
	if finish(pc, other) != ErrTry || finish(pc, Answer{}) != ErrTry {
		t.Error("another try counts")
	}
	next := k.agree(v.ID, back)
	if finish(pc, a) != ErrTry {
		t.Error("the one before the last one counts")
	}
	mixed := next
	mixed.Iss = "https://" + made.Other
	if finish(pc, mixed) != ErrTry {
		t.Error("the answer of another sign-in server counts")
	}
	a = k.agree(v.ID, back)
	a.Iss = ""
	if finish(pc, a) != ErrTry {
		t.Error("the service says who it is, and this answer does not")
	}
	a = k.agree(v.ID, back)
	k.at.goes(tryTakes + time.Second)
	if finish(pc, a) != ErrTry {
		t.Error("it counts after 5 minutes")
	}
	if k.state(v.ID) != SignedOut || k.b.locked.Locked[v.ID] != nil {
		t.Error("something was kept")
	}
	a = k.agree(v.ID, back)
	if finish(pc, a) != nil || finish(pc, a) != ErrTry {
		t.Error("the same answer counts twice")
	}
	k.s.Set(func(s *made.Service) { s.NoRegister = true })
	if _, err := k.b.Begin(t.Context(), k.add("Other").ID, pc, back); err != ErrOwnApp || err.Error()[:41] != "This service wants an app of your own. Wo" {
		t.Error(err)
	}
}

// A page to sign in, or a place for the tokens, that is not on the internet or not HTTPS.
func TestSignInElsewhere(t *testing.T) {
	k := newKit(t)
	v := k.add("Notes")
	for _, part := range []string{"authorization_endpoint", "token_endpoint", "registration_endpoint"} {
		for _, to := range []string{"http://made.example/x", "https://192.168.1.1/x", "javascript:alert(1)", "file:///x"} {
			k.s.Set(func(s *made.Service) {
				s.Meddle = func(w http.ResponseWriter, r *http.Request, _ string) bool {
					if r.URL.Path != "/.well-known/oauth-authorization-server" {
						return false
					}
					about := map[string]string{"authorization_endpoint": "https://made.example/authorize", "token_endpoint": "https://made.example/token", "registration_endpoint": "https://made.example/register"}
					about[part] = to
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`{"issuer":"https://made.example","response_types_supported":["code"],"code_challenge_methods_supported":["S256"]`))
					for k, v := range about {
						w.Write([]byte(`,"` + k + `":"` + v + `"`))
					}
					w.Write([]byte("}"))
					return true
				}
			})
			if page, err := k.b.Begin(t.Context(), v.ID, pc, back); err == nil {
				t.Errorf("%s at %s: %s", part, to, page)
			}
		}
	}
}

func TestRenew(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	k.at.goes(59*time.Minute + 30*time.Second) // nearly over by the time that the service gave
	k.s.Expire()
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if _, err := k.b.token(t.Context(), v.ID); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if n := k.s.Renewals(); n != 1 {
		t.Errorf("%d renewals at once", n)
	}
	// Three in a row, with a new token each time.
	for i := range 3 {
		k.at.goes(time.Hour)
		k.s.Expire()
		if _, err := k.b.ready(t.Context(), v.ID); err != nil || k.s.Renewals() != i+2 {
			t.Fatal(err, k.s.Renewals())
		}
	}
	// The service forgets a token before its time. That is one renewal, and no question.
	k.s.Expire()
	k.at.goes(2 * time.Minute)
	if _, err := k.b.ready(t.Context(), v.ID); err != nil || k.s.Renewals() != 5 {
		t.Error(err, k.s.Renewals())
	}
	k.again()
	if k.state(v.ID) != Works {
		t.Error(k.state(v.ID))
	}
	// Without an answer it stays signed in.
	k.s.Set(func(s *made.Service) {
		s.Meddle = func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/token" {
				w.WriteHeader(502)
			}
			return r.URL.Path == "/token"
		}
	})
	k.at.goes(time.Hour)
	if _, err := k.b.token(t.Context(), v.ID); err != ErrAway || k.state(v.ID) == SignedOut {
		t.Error(err, k.state(v.ID))
	}
	k.s.Set(func(s *made.Service) { s.Meddle = nil })
	// And with a no it is over, for all.
	k.s.Forget()
	if _, err := k.b.token(t.Context(), v.ID); err != ErrSignIn || k.state(v.ID) != SignedOut {
		t.Error(err, k.state(v.ID))
	}
}

// A server that closes waits for a renewal: the service refuses the old token from then on.
func TestStopDuringRenewal(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	in, free := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	k.s.Set(func(s *made.Service) {
		s.Meddle = func(_ http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/token" && once.CompareAndSwap(false, true) {
				close(in)
				<-free
			}
			return false
		}
	})
	k.at.goes(time.Hour)
	go k.b.token(t.Context(), v.ID)
	<-in
	closed := make(chan struct{})
	go func() { k.b.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("it closed in the middle of a renewal")
	case <-time.After(200 * time.Millisecond):
	}
	close(free)
	<-closed
	k.b = Open(k.opt)
	if _, err := k.b.token(t.Context(), v.ID); err != nil || k.s.Renewals() != 1 {
		t.Error("the new token was lost:", err)
	}
}

func TestSignInAgain(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	now := k.signIn(v.ID)
	if now.State != Same || now.Round != v.Round+1 {
		t.Fatalf("%+v", now)
	}
	if _, why := k.b.For(k.session()); len(why) != 0 {
		t.Error(why)
	}
	if got, _ := k.b.For(k.session()); len(got) != 0 {
		t.Error("a session has it before the person said which account it is")
	}
	if now, err := k.b.SameAccount(v.ID, pc, now.Seq, true); err != nil || now.State != Works || now.Actions[0].Use != Once {
		t.Error(now, err)
	}
	now = k.signIn(v.ID)
	now, err := k.b.SameAccount(v.ID, pc, now.Seq, false)
	if err != nil || now.State != Look || now.Actions[0].Use != Off || !now.Actions[0].Fresh {
		t.Error(now, err)
	}
	if _, err := k.b.SameAccount(v.ID, pc, now.Seq, true); err != ErrOld {
		t.Error("it is asked once:", err)
	}
}

func TestSignOut(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	if out, err := k.b.Remove(t.Context(), v.ID, pc); err != nil || out != GoneThere || k.s.Good() != 0 {
		t.Error(out, err, k.s.Good())
	}
	for name, change := range map[string]func(*made.Service){
		"no way for it": func(s *made.Service) { s.NoRevoke = true },
		"it fails": func(s *made.Service) {
			s.Meddle = func(w http.ResponseWriter, r *http.Request, _ string) bool {
				if r.URL.Path == "/revoke" {
					w.WriteHeader(500)
				}
				return r.URL.Path == "/revoke"
			}
		},
	} {
		k.s.Set(change)
		v := k.ready("Notes")
		if out, err := k.b.Remove(t.Context(), v.ID, pc); err != nil || out != GoneHere {
			t.Error(name, out, err)
		}
		if _, err := k.b.View(v.ID); !errors.Is(err, ErrNoTool) || k.b.locked.Locked[v.ID] != nil {
			t.Error(name, "leaves something here")
		}
		k.s.Set(func(s *made.Service) { s.NoRevoke, s.Meddle = false, nil })
	}
	k.s.Set(func(s *made.Service) { s.Open = true })
	v = k.add("Open")
	if v.State != Look || len(v.Actions) != 2 {
		t.Errorf("%+v", v)
	}
	if out, err := k.b.Remove(t.Context(), v.ID, pc); err != nil || out != GoneOpen || !k.b.Empty() {
		t.Error(out, err)
	}
}

func TestNothingToAdd(t *testing.T) {
	k := newKit(t)
	for at, want := range map[string]error{"http://made.example/mcp": ErrAddress, "https://made.example/nothing": ErrNoTools, "https://nowhere.example/mcp": ErrAway} {
		if _, err := k.b.Add(t.Context(), pc, at, "Notes"); err != want {
			t.Errorf("%s: %v", at, err)
		}
	}
	for _, name := range []string{"", "  ", strings.Repeat("a", 61)} {
		if _, err := k.b.Add(t.Context(), pc, k.s.Address(), name); err != ErrName {
			t.Errorf("%q: %v", name, err)
		}
	}
	if !k.b.Empty() {
		t.Error("something was kept")
	}
}

func TestAwayForAWhile(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	k.s.Set(func(s *made.Service) {
		s.Meddle = func(w http.ResponseWriter, _ *http.Request, _ string) bool { w.WriteHeader(503); return true }
	})
	for _, wait := range []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		if _, err := k.b.ready(t.Context(), v.ID); err != ErrAway || k.state(v.ID) != Away {
			t.Fatal(err, k.state(v.ID))
		}
		came := k.s.Came(made.Host)
		k.at.goes(wait - time.Second)
		if _, err := k.b.ready(t.Context(), v.ID); err != ErrAway || k.s.Came(made.Host) != came {
			t.Errorf("it tries again within %s", wait)
		}
		k.at.goes(2 * time.Second)
	}
	k.s.Set(func(s *made.Service) { s.Meddle = nil })
	if _, err := k.b.ready(t.Context(), v.ID); err != nil || k.state(v.ID) != Works {
		t.Error(err, k.state(v.ID))
	}
}
