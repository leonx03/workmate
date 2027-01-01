package toolbox

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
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
	// Again with the same return address, once the service refused it: Workmate is known there.
	k.s.Forget()
	k.b.signedOut(v.ID)
	k.signIn(v.ID)
	if len(k.s.Names()) != 1 {
		t.Error("it registers each time")
	}
	k.b.signedOut(v.ID)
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
	if out, err := k.b.Remove(t.Context(), v.ID, pc); err != nil || out != GoneOpen || !v.Open || !k.b.Empty() {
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

// old gives the sign-in that a tool has now, as the service gave it.
func (k *kit) old(id string) (access, renewal string) {
	k.Helper()
	k.b.mu.Lock()
	defer k.b.mu.Unlock()
	in, err := k.b.unlock(k.b.tool(id))
	if err != nil {
		k.Fatal(err)
	}
	return in.access.show(), in.renewal.show()
}

func (k *kit) view(id string) View {
	k.Helper()
	v, err := k.b.View(id)
	if err != nil {
		k.Fatal(err)
	}
	return v
}

// answers has the made-up service do something else at one path. What says whether that is the whole answer.
func (k *kit) answers(path string, what func(w http.ResponseWriter) bool) {
	k.s.Set(func(s *made.Service) {
		s.Meddle = func(w http.ResponseWriter, r *http.Request, method string) bool {
			return (r.URL.Path == path || method == path) && what(w)
		}
	})
}

func (k *kit) works(why, id string) {
	k.Helper()
	if _, err := k.b.ready(k.Context(), id); err != nil {
		k.Errorf("%s: %v", why, err)
	}
}

// As soon as a new sign-in works, the old one is out at the service.
func TestTheOldSignInIsSignedOut(t *testing.T) {
	for _, same := range []bool{true, false} {
		k := newKit(t)
		v := k.ready("Notes")
		access, renewal := k.old(v.ID)
		now := k.signIn(v.ID)
		if k.s.Takes(access) || k.s.Takes(renewal) || k.s.Good() != 1 || now.Old || now.Ended || now.State != Same {
			t.Fatalf("%d good ones, %+v", k.s.Good(), now)
		}
		if len(k.s.Names()) != 2 {
			t.Error("the two are of one client, and a service can end all of that")
		}
		if now, err := k.b.SameAccount(v.ID, pc, now.Seq, same); err != nil || now.Old || (now.State == Works) != same {
			t.Errorf("%+v %v", now, err)
		}
		k.works("the new one", v.ID)
		k.again()
		if k.works("after a start", v.ID); k.view(v.ID).Old {
			t.Error("the mark came back")
		}
	}
}

// Until the new one is there, the old one goes on working, and nothing warns of it.
func TestTheOldSignInStaysUntilTheNewOneWorks(t *testing.T) {
	refuses := func(code int) func(http.ResponseWriter) bool {
		return func(w http.ResponseWriter) bool { w.WriteHeader(code); return true }
	}
	for name, try := range map[string]func(k *kit, id string) error{
		"nobody finishes it": func(k *kit, id string) error { k.agree(id, back); return ErrTry },
		"a wrong code": func(k *kit, id string) error {
			a := k.agree(id, back)
			a.Code = Code{secret("made-up-code")}
			_, err := k.b.Finish(k.Context(), pc, a)
			return err
		},
		"the service refuses it": func(k *kit, id string) error {
			a := k.agree(id, back)
			k.answers("/token", refuses(400))
			_, err := k.b.Finish(k.Context(), pc, a)
			return err
		},
		"the list cannot be read": func(k *kit, id string) error {
			a := k.agree(id, back)
			k.answers("tools/list", refuses(500))
			_, err := k.b.Finish(k.Context(), pc, a)
			return err
		},
		"the person stops it": func(k *kit, id string) error {
			a := k.agree(id, back)
			ctx, stop := context.WithCancel(k.Context())
			k.answers("tools/list", func(http.ResponseWriter) bool { stop(); return true })
			_, err := k.b.Finish(ctx, pc, a)
			return err
		},
		"the disk is full": func(k *kit, id string) error {
			a := k.agree(id, back)
			if err := os.Rename(k.file(lockedName), k.file("aside")); err != nil {
				k.Fatal(err)
			}
			os.MkdirAll(filepath.Join(k.file(lockedName), "x"), 0o700) // nothing can take its place
			_, err := k.b.Finish(k.Context(), pc, a)
			os.RemoveAll(k.file(lockedName))
			os.Rename(k.file("aside"), k.file(lockedName))
			return err
		},
	} {
		k := newKit(t)
		v := k.ready("Notes")
		access, renewal := k.old(v.ID)
		if v.Open {
			t.Fatal("it has a sign-in, and says that it is open")
		}
		if err := try(k, v.ID); err == nil {
			t.Errorf("%s: it went well", name)
		}
		k.s.Set(func(s *made.Service) { s.Meddle = nil })
		for _, when := range []string{"", " after a start"} {
			if now := k.view(v.ID); now.State != Works || now.Old || now.Round != v.Round || !k.s.Takes(access) || !k.s.Takes(renewal) {
				t.Errorf("%s%s: %+v", name, when, now)
			}
			k.works(name+when, v.ID)
			k.again()
		}
	}
}

// Where the service does not say that the old one is out, the tool says so until a person ended it.
func TestTheOldAccessMayBeOpen(t *testing.T) {
	for name, x := range map[string]func(k *kit){
		"no way for it": func(k *kit) { k.s.Set(func(s *made.Service) { s.NoRevoke = true }) },
		"a refusal": func(k *kit) {
			k.answers("/revoke", func(w http.ResponseWriter) bool { w.WriteHeader(403); return true })
		},
		"no answer": func(k *kit) { k.answers("/revoke", func(http.ResponseWriter) bool { panic(http.ErrAbortHandler) }) },
		"a sign-in that cannot be opened": func(k *kit) {
			k.b.mu.Lock()
			defer k.b.mu.Unlock()
			k.b.locked.Locked[k.b.rules.Tools[0].ID] = []byte("of another key")
		},
		"a renewal without an answer before it": func(k *kit) {
			k.at.goes(time.Hour)
			k.answers("/token", func(w http.ResponseWriter) bool { w.WriteHeader(502); return true })
			k.b.token(k.Context(), k.b.Views()[0].ID)
			k.s.Set(func(s *made.Service) { s.Meddle = nil })
		},
	} {
		k := newKit(t)
		k.s.Set(func(s *made.Service) { s.NoRevoke = name == "no way for it" })
		v := k.ready("Notes")
		x(k)
		var said strings.Builder
		log.SetOutput(&said)
		now := k.signIn(v.ID)
		log.SetOutput(os.Stderr)
		if k.leaks("the log", said.String()); !now.Old || now.State != Same {
			t.Errorf("%s: %+v", name, now)
		}
		now, err := k.b.SameAccount(v.ID, pc, now.Seq, true)
		if err != nil || !now.Old || now.State != Works {
			t.Errorf("%s: %+v %v", name, now, err)
		}
		k.works(name, v.ID)
		k.again()
		rules, _ := os.ReadFile(k.file(rulesName))
		changes, _ := os.ReadFile(k.file(changesName))
		k.leaks("the mark", string(rules)+string(changes))
		if !k.view(v.ID).Old {
			t.Errorf("%s: the mark is gone after a start", name)
		}
		// The next one signs its own old one out, and that says nothing of the one before it.
		k.s.Set(func(s *made.Service) { s.NoRevoke, s.Meddle = false, nil })
		if k.signIn(v.ID); !k.view(v.ID).Old {
			t.Errorf("%s: another sign-in takes the mark away", name)
		}
		if _, err := k.b.OldEnded(v.ID, pc, now.Round); err != ErrOld || !k.view(v.ID).Old {
			t.Errorf("%s: a word about the sign-in before counts for this one: %v", name, err)
		}
		if now, err := k.b.OldEnded(v.ID, pc, k.view(v.ID).Round); err != nil || now.Old || now.Last[0].What != "ended the old access at the service" {
			t.Errorf("%s: %+v %v", name, now, err)
		}
	}
}

// A renewal whose answer is not here leaves a sign-in at the service that nobody here knows. What is on disk says
// so from before the service hears of it, so neither a start nor a crash takes the warning away.
func TestADoubtOutlivesAStart(t *testing.T) {
	doubts := func(k *kit) bool {
		b, err := os.ReadFile(k.file(rulesName))
		if err != nil {
			k.Fatal(err)
		}
		return strings.Contains(string(b), `"doubt":true`)
	}
	for name, x := range map[string]struct {
		does func(k *kit, id string)
		want bool // the mark
		good int  // sign-ins that the service then still takes
	}{
		"its answer got lost": {func(k *kit, id string) {
			k.s.Set(func(s *made.Service) { s.Loses = true })
			if _, err := k.b.token(k.Context(), id); err != ErrAway || !doubts(k) {
				k.Errorf("%v, and a doubt on disk: %v", err, doubts(k))
			}
			k.again()
		}, true, 2},
		"a crash in the middle of it": {func(k *kit, id string) {
			then := filepath.Join(k.TempDir(), "then") // the disk as it was when the service heard of it
			k.answers("/token", func(http.ResponseWriter) bool {
				if err := os.CopyFS(then, os.DirFS(k.opt.Dir)); err != nil {
					k.Error(err)
				}
				return false
			})
			k.b.token(k.Context(), id)
			k.b.Close()
			k.opt.Dir = then
			k.b = Open(k.opt)
		}, true, 2},
		"it came, but was not on disk before a crash": {func(k *kit, id string) {
			away := filepath.Join(k.opt.Dir, lockedName)
			if os.Rename(away, away+".was") != nil || os.Mkdir(away, 0o700) != nil {
				k.Fatal("the file is still there")
			}
			if _, err := k.b.token(k.Context(), id); err != ErrAway || !doubts(k) {
				k.Errorf("%v, and a doubt on disk: %v", err, doubts(k))
			}
			if os.Remove(away) != nil || os.Rename(away+".was", away) != nil {
				k.Fatal("the file is not back")
			}
			k.again()
		}, true, 2},
		"it went well": {func(k *kit, id string) {
			if _, err := k.b.token(k.Context(), id); err != nil || doubts(k) {
				k.Errorf("%v, and a doubt on disk: %v", err, doubts(k))
			}
			k.again()
		}, false, 1},
		"the next one went well": {func(k *kit, id string) {
			k.answers("/token", func(w http.ResponseWriter) bool { w.WriteHeader(502); return true })
			k.b.token(k.Context(), id)
			k.again()
			k.s.Set(func(s *made.Service) { s.Meddle = nil })
			if _, err := k.b.token(k.Context(), id); err != nil || doubts(k) {
				k.Errorf("%v, and a doubt on disk: %v", err, doubts(k))
			}
			k.again()
		}, false, 1},
	} {
		k := newKit(t)
		v := k.ready("Notes")
		k.at.goes(time.Hour)
		x.does(k, v.ID)
		k.s.Set(func(s *made.Service) { s.Loses, s.Meddle = false, nil })
		now := k.signIn(v.ID)
		if now.Old != x.want || k.s.Good() != x.good {
			t.Errorf("%s: the mark is %v, and the service takes %d", name, now.Old, k.s.Good())
		}
		if k.again(); k.view(v.ID).Old != x.want || doubts(k) {
			t.Errorf("%s, after one more start: the mark is %v, a doubt %v", name, k.view(v.ID).Old, doubts(k))
		}
		rules, _ := os.ReadFile(k.file(rulesName))
		k.leaks("what is kept of it", string(rules))
	}
}

// Without the doubt on disk the service is not asked at all: then nothing can be there that nobody knows.
func TestNoRenewalWithoutADoubtOnDisk(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	k.at.goes(time.Hour)
	rules := k.file(rulesName)
	if os.Rename(rules, rules+".was") != nil || os.Mkdir(rules, 0o700) != nil {
		t.Fatal("the file is still there")
	}
	if _, err := k.b.token(t.Context(), v.ID); err != ErrAway || k.s.Renewals() != 0 {
		t.Errorf("%v, and %d renewals", err, k.s.Renewals())
	}
	if os.Remove(rules) != nil || os.Rename(rules+".was", rules) != nil {
		t.Fatal("the file is not back")
	}
	if _, err := k.b.token(t.Context(), v.ID); err != nil || k.s.Renewals() != 1 {
		t.Errorf("%v, and %d renewals", err, k.s.Renewals())
	}
}

// A stop between each two steps: one of the two sign-ins works after the next start, never one that the
// rules are not of, and the mark says that the other one may be open.
func TestAStopWhileTheSignInChanges(t *testing.T) {
	for step, isNew := range map[string]bool{"marked": false, "locked": true, "taken": true, "out": true, "told": true} {
		k := newKit(t)
		v := k.ready("Notes")
		access, _ := k.old(v.ID)
		a := k.agree(v.ID, back)
		stop := errors.New("the power is gone")
		k.b.step = func(at string) error {
			if at == step {
				return stop
			}
			return nil
		}
		if _, err := k.b.Finish(t.Context(), pc, a); err != stop {
			t.Fatal(step, err)
		}
		if got, _ := k.b.For(k.session()); step == "locked" && len(got) != 0 {
			t.Error("a session has the new sign-in with the rules of the old one")
		}
		k.again()
		now := k.view(v.ID)
		if got, _ := k.old(v.ID); (got != access) != isNew {
			t.Errorf("after %q the new one is there: %v", step, got != access)
		}
		if want := map[bool]string{true: Same, false: Works}[isNew]; now.State != want || now.Round != v.Round+map[bool]int{true: 1}[isNew] {
			t.Errorf("after %q: %+v", step, now)
		}
		if now.Old != (step != "told") {
			t.Errorf("after %q the mark is %v", step, now.Old)
		}
		k.works("after "+step, v.ID)
		// And the next one goes as ever.
		k.signIn(v.ID)
		if k.works("the next one after "+step, v.ID); k.view(v.ID).Old != (step != "told") {
			t.Errorf("after %q and another sign-in the mark is %v", step, k.view(v.ID).Old)
		}
	}
}

// What the service refused is over there. Nothing is signed out, and nothing warns.
func TestAnOldSignInThatIsOver(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	k.s.Forget()
	if _, err := k.b.ready(t.Context(), v.ID); err != ErrSignIn || k.state(v.ID) != SignedOut {
		t.Fatal(err, k.state(v.ID))
	}
	k.answers("/revoke", func(http.ResponseWriter) bool { t.Error("it is signed out once more"); return false })
	if now := k.signIn(v.ID); now.Old || now.State != Same {
		t.Errorf("%+v", now)
	}
	if len(k.s.Names()) != 1 {
		t.Error("Workmate registers again, and it was known there")
	}
	k.works("the new one", v.ID)
}

// A service that only knows one client for Workmate still gets a new sign-in.
func TestSigningInAgainWithoutRegistering(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	access, _ := k.old(v.ID)
	k.s.Set(func(s *made.Service) { s.NoRegister = true })
	if now := k.signIn(v.ID); now.State != Same || now.Old || k.s.Takes(access) || len(k.s.Names()) != 1 {
		t.Errorf("%+v", now)
	}
	k.works("with the client of before", v.ID)
}

// Some services end the new sign-in with the old one. Then the person signs in once more, and hears why.
func TestTheNewSignInEndsToo(t *testing.T) {
	for name, x := range map[string]func(*made.Service){
		"all of Workmate":    func(s *made.Service) { s.Ends = "all" },
		"all of that client": func(s *made.Service) { s.Ends, s.NoRegister = "client", true },
	} {
		k := newKit(t)
		v := k.ready("Notes")
		k.s.Set(x)
		now := k.signIn(v.ID)
		if now.State != SignedOut || !now.Ended || now.Old {
			t.Errorf("%s: %+v", name, now)
		}
		if k.again(); !k.view(v.ID).Ended {
			t.Errorf("%s: nothing says why after a start", name)
		}
		if now = k.signIn(v.ID); now.State != Same || now.Ended || now.Old {
			t.Errorf("%s, once more: %+v", name, now)
		}
		k.works(name, v.ID)
	}
	// With a client of its own the new one stays.
	k := newKit(t)
	k.s.Set(func(s *made.Service) { s.Ends = "client" })
	if now := k.signIn(k.ready("Notes").ID); now.State != Same || now.Ended {
		t.Errorf("%+v", now)
	}
}

// A renewal at the same moment gives another old one, and that one goes out.
func TestARenewalWhileSomebodySignsInAgain(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	a := k.agree(v.ID, back)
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
	k.b.mu.Lock()
	k.b.desks[v.ID].stale = true
	k.b.mu.Unlock()
	go k.b.token(t.Context(), v.ID)
	<-in
	done := make(chan error)
	go func() { _, err := k.b.Finish(context.Background(), pc, a); done <- err }()
	select {
	case <-done:
		t.Fatal("it does not wait for the renewal")
	case <-time.After(200 * time.Millisecond):
	}
	close(free)
	if err := <-done; err != nil || k.s.Good() != 1 || k.s.Renewals() != 1 || k.view(v.ID).Old {
		t.Errorf("%v, %d good ones, %+v", err, k.s.Good(), k.view(v.ID))
	}
	k.works("the new one", v.ID)
}

// A call that is under way is cut off before the old one is signed out, and that also goes to its end if
// the window closes. Until then a server that closes waits for it.
func TestACallWhileTheSignInChanges(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	a := k.agree(v.ID, back)
	in, cut := make(chan struct{}), make(chan struct{})
	ctx, closes := context.WithCancel(context.Background())
	var ends atomic.Bool
	k.s.Set(func(s *made.Service) {
		s.Meddle = func(_ http.ResponseWriter, r *http.Request, method string) bool {
			switch {
			case method == "tools/call":
				close(in)
				<-r.Context().Done()
				close(cut)
			case r.URL.Path == "/revoke" && ends.CompareAndSwap(false, true):
				select {
				case <-cut:
				case <-time.After(5 * time.Second):
					t.Error("the call goes on while the old one is signed out")
				}
				closes()
				go k.b.Close()
				time.Sleep(100 * time.Millisecond)
			}
			return false
		}
	})
	ask := Ask{Tool: v.ID, Action: "search_notes", Sum: v.Actions[0].Sum, Session: k.session().ID, Input: []byte(`{"words":"x"}`)}
	out := make(chan Result)
	go func() { out <- k.b.Call(context.Background(), k.permit(ask), ask, still(k.session())) }()
	<-in
	_, err := k.b.Finish(ctx, pc, a)
	if r := <-out; r.End != Unsure || !strings.Contains(r.Text, nobodyKnows) {
		t.Errorf("%+v", r)
	}
	if err != nil || k.s.Good() != 1 {
		t.Errorf("%v, %d good ones", err, k.s.Good())
	}
	k.again()
	if now := k.view(v.ID); now.Old || now.State != Same {
		t.Errorf("%+v", now)
	}
	k.s.Set(func(s *made.Service) { s.Meddle = nil })
	k.works("the new one", v.ID)
}

// With the mark nobody says that all is out.
func TestRemovingAToolWithAnOldAccess(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	k.answers("/revoke", func(w http.ResponseWriter) bool { w.WriteHeader(403); return true })
	k.signIn(v.ID)
	k.s.Set(func(s *made.Service) { s.Meddle = nil })
	if out, err := k.b.Remove(t.Context(), v.ID, pc); err != nil || out != GoneHere {
		t.Error(out, err)
	}
}
