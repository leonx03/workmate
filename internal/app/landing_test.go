package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/wire"
)

// hub is one pull request at a made-up GitHub.
type hub struct {
	State, SHA, Base, Checks, Review, Mergeable string // the first and the last three as GitHub spells them
	Draft                                       bool
	Failed                                      []string // names of checks
}

// dock is an app with a made-up GitHub, server and clock. Nothing opens a port.
type dock struct {
	t     *testing.T
	a     *App
	dir   string
	clock time.Time

	pulls  map[int]*hub
	down   bool                      // GitHub gives no answer
	part   string                    // what it says is wrong, beside an answer without the reviews
	deny   bool                      // it answers a look at one pull request with an error
	puts   []string                  // what it was asked to merge, as 7:abc:merge
	put    func(n int) (int, string) // in place of merging; code 0 is no answer
	early  func()                    // just before the server answers whether it may be merged
	may    func(wire.MayLand) (int, wire.Landable)
	asked  []wire.MayLand
	order  []string // what was asked of whom
	begun  int
	person func(wire.Event) (ok, answered bool)
	asks   []wire.Event // of the person
}

const greenAsk = `{"repo":"me/shop","number":7,"when":"green"}`

func landsBy(dir, to string) wire.Change {
	return wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: to}
}

func newDock(t *testing.T) *dock {
	t.Helper()
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, all(dir, "o")...)
	let(t, a, append(all(dir, "c"), landsBy(dir, wire.Yes))...)
	d := &dock{t: t, a: a, dir: dir, clock: time.Now(), pulls: map[int]*hub{}}
	for _, n := range []int{7, 8} {
		d.pulls[n] = &hub{State: "OPEN", SHA: "abc", Base: "main", Checks: "PENDING", Mergeable: "MERGEABLE"}
	}
	for _, id := range []string{"s", "other"} {
		a.works.change(id, func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct, Role: wire.Coordinator} })
	}
	was := http.DefaultClient.Transport
	http.DefaultClient.Transport = trip(d.answer) // the way to GitHub
	t.Cleanup(func() { http.DefaultClient.Transport = was })
	a.keep(func(c *Config) { c.Server = "server" })
	d.wire()
	return d
}

func (d *dock) wire() {
	d.a.opt.Client.Transport = trip(d.answer)
	d.a.opt.GitHub = &github.Client{URL: "http://github.test", Token: func(context.Context) (string, error) { return "x", nil }}
	d.a.lands.now = func() time.Time { return d.clock }
	d.a.lands.ask = func(_ string, ev wire.Event) (agent.Said, bool) {
		d.asks = append(d.asks, ev)
		if d.person == nil {
			d.t.Errorf("a question that nobody expects: %+v", ev)
			return agent.Said{}, false
		}
		ok, person := d.person(ev)
		return agent.Said{OK: ok}, person
	}
}

// restart is a new start of the app on the same folder, as after a crash.
func (d *dock) restart() {
	d.t.Helper()
	d.a.outbox.file.Close()
	a, err := Open(Options{Dir: d.a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
	d.a = a
	d.wire()
	a.landAgain()
}

func (d *dock) answer(r *http.Request) (*http.Response, error) {
	give := func(code int, says any) (*http.Response, error) {
		text, is := says.(string)
		if !is {
			b, _ := json.Marshal(says)
			text = string(b)
		}
		return &http.Response{StatusCode: code, Status: fmt.Sprint(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
	}
	n := 0
	switch {
	case r.URL.Path == "/api/app/lead":
		return give(200, wire.SupervisorAnswer{Folder: d.dir})
	case r.URL.Path == "/api/app/landing":
		d.order = append(d.order, "server")
		var q wire.MayLand
		json.NewDecoder(r.Body).Decode(&q)
		d.asked = append(d.asked, q)
		if q.ID != "" && d.early != nil {
			d.early()
		}
		if d.may != nil {
			if code, got := d.may(q); code == 0 {
				return nil, errors.New("no way to the server")
			} else if code != 200 {
				return give(code, "not here")
			} else if got.Do != "" {
				return give(200, got)
			}
		}
		got := wire.Landable{Do: wire.LandGo, Folder: d.dir, With: "kid"}
		if q.ID == "" {
			d.begun++
			got.ID, got.Since = fmt.Sprint("l", d.begun), 1000+int64(d.begun) // another clock
		}
		return give(200, got)
	case d.down:
		return nil, errors.New("no way to GitHub")
	case r.URL.Path == "/graphql":
		d.order = append(d.order, "look")
		var q struct{ Variables map[string]any }
		json.NewDecoder(r.Body).Decode(&q)
		p := d.pulls[int(q.Variables["k0"].(float64))]
		runs := []any{}
		for _, name := range p.Failed {
			runs = append(runs, map[string]any{"__typename": "CheckRun", "name": name, "status": "COMPLETED", "conclusion": "FAILURE"})
		}
		says := map[string]any{}
		if d.part != "" {
			says["errors"] = []any{map[string]any{"message": d.part, "path": []any{"r0", "pullRequest", "latestOpinionatedReviews"}}}
		}
		says["data"] = map[string]any{"r0": map[string]any{"pullRequest": map[string]any{
			"number": q.Variables["k0"], "title": "x", "state": p.State, "isDraft": p.Draft, "reviewDecision": p.Review, "mergeable": p.Mergeable,
			"repository": map[string]any{"nameWithOwner": "me/shop"},
			"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"oid": p.SHA,
				"statusCheckRollup": map[string]any{"state": p.Checks, "contexts": map[string]any{"totalCount": len(runs), "nodes": runs}}}}}}}}}
		return give(200, says)
	}
	if _, err := fmt.Sscanf(strings.ToLower(r.URL.Path), "/repos/me/shop/pulls/%d", &n); err != nil || d.pulls[n] == nil {
		return give(404, "{}")
	}
	p := d.pulls[n]
	if r.Method == http.MethodPut {
		d.order = append(d.order, "merge")
		var q map[string]string
		json.NewDecoder(r.Body).Decode(&q)
		d.puts = append(d.puts, fmt.Sprintf("%d:%s:%s", n, q["sha"], q["merge_method"]))
		if d.put != nil {
			code, says := d.put(n)
			if code == 0 {
				return nil, errors.New("the line broke")
			}
			return give(code, says)
		}
		p.State = "MERGED"
		return give(200, `{"merged":true}`)
	}
	d.order = append(d.order, "pull")
	if d.deny {
		return give(403, `{"message":"not for you"}`)
	}
	state := "open"
	if p.State != "OPEN" {
		state = "closed"
	}
	return give(200, map[string]any{"title": "x", "state": state, "merged": p.State == "MERGED", "draft": p.Draft, "head": map[string]any{"ref": "x", "sha": p.SHA}, "base": map[string]any{"ref": p.Base, "sha": fmt.Sprint("main moved ", len(d.order))}})
}

// use is the tool, for a session.
func (d *dock) use(session, in string) (string, bool) {
	return d.a.supervise(session, "merge_pull_request", json.RawMessage(in))
}

func (d *dock) begin(session, in string) {
	d.t.Helper()
	if text, ok := d.use(session, in); !ok || !strings.Contains(text, "waits") {
		d.t.Fatalf("it does not wait: %v %s", ok, text)
	}
}

// later looks once more, so much later.
func (d *dock) later(by time.Duration) {
	d.clock = d.clock.Add(by)
	d.a.lookAtLandings(d.t.Context())
}

func (d *dock) green(n int) { d.pulls[n].Checks = "SUCCESS" }

// steps are what the server hears of the waits of a session.
func (d *dock) steps(session string) (out []wire.Land) {
	d.a.outbox.mu.Lock()
	defer d.a.outbox.mu.Unlock()
	for _, p := range d.a.outbox.queue {
		if p.Session == session && p.Event.Kind == wire.Landing {
			out = append(out, *p.Event.Landing)
		}
	}
	return out
}

func (d *dock) sent() {
	d.a.outbox.batch()
	d.a.outbox.sent()
}

// is checks the last step of a session, how often it ended and what GitHub merged.
func (d *dock) is(session, state, why string, puts ...string) {
	d.t.Helper()
	got, ends := d.steps(session), 0
	for _, x := range got {
		if x.State != wire.LandWaits {
			ends++
		}
	}
	last := wire.Land{}
	if len(got) > 0 {
		last = got[len(got)-1]
	}
	want := 1
	if state == wire.LandWaits {
		want = 0
	}
	if last.State != state || !strings.Contains(last.Why, why) || ends != want {
		d.t.Errorf("the server hears %+v, not %s with %q", got, state, why)
	}
	if !slices.Equal(d.puts, puts) {
		d.t.Errorf("GitHub was asked to merge %q, not %q", d.puts, puts)
	}
	if left := len(d.a.works.get(session).Lands); (left > 0) != (state == wire.LandWaits) {
		d.t.Errorf("%d still wait here", left)
	}
}

// Each row of the table in the plan about what happens to a wait.
func TestWhatEndsAWait(t *testing.T) {
	const put = "7:abc:merge"
	for _, x := range []struct {
		what  string
		do    func(*dock, *hub)
		state string
		why   string
		puts  []string
	}{
		{"checks still run", func(d *dock, p *hub) {}, wire.LandWaits, "", nil},
		{"green", func(d *dock, p *hub) { p.Checks = "SUCCESS" }, wire.LandMerged, "", []string{put}},
		{"green, and main moved on", func(d *dock, p *hub) { p.Checks = "SUCCESS" }, wire.LandMerged, "", []string{put}},
		{"no checks yet", func(d *dock, p *hub) { p.Checks = "" }, wire.LandWaits, "", nil},
		{"no checks for ten minutes", func(d *dock, p *hub) { p.Checks = ""; d.clock = d.clock.Add(10 * time.Minute) }, wire.LandEnded, "no check", nil},
		{"a new commit", func(d *dock, p *hub) { p.Checks, p.SHA = "SUCCESS", "def" }, wire.LandEnded, "new commit", nil},
		{"another branch to go into", func(d *dock, p *hub) { p.Checks, p.Base = "SUCCESS", "live" }, wire.LandEnded, "another branch", nil},
		{"red checks", func(d *dock, p *hub) { p.Checks, p.Failed = "FAILURE", []string{"a", "b", "c", "d"} }, wire.LandEnded, "checks failed", nil},
		{"conflicts", func(d *dock, p *hub) { p.Checks, p.Mergeable = "SUCCESS", "CONFLICTING" }, wire.LandEnded, "conflicts", nil},
		{"a draft", func(d *dock, p *hub) { p.Checks, p.Draft = "SUCCESS", true }, wire.LandEnded, "draft", nil},
		{"changes requested", func(d *dock, p *hub) { p.Checks, p.Review = "SUCCESS", "CHANGES_REQUESTED" }, wire.LandEnded, "asked for changes", nil},
		{"green without a required review", func(d *dock, p *hub) { p.Checks, p.Review = "SUCCESS", "REVIEW_REQUIRED" }, wire.LandEnded, "requires a review", nil},
		{"running without a required review", func(d *dock, p *hub) { p.Review = "REVIEW_REQUIRED" }, wire.LandWaits, "", nil},
		{"somebody else merged it", func(d *dock, p *hub) { p.State = "MERGED" }, wire.LandMerged, "somebody else merged it", nil},
		{"somebody else merged a later commit", func(d *dock, p *hub) { p.State, p.SHA = "MERGED", "def" }, wire.LandEnded, "somebody else merged it", nil},
		{"somebody else closed it", func(d *dock, p *hub) { p.State = "CLOSED" }, wire.LandEnded, "closed", nil},
		{"GitHub does not know about conflicts", func(d *dock, p *hub) { p.Checks, p.Mergeable = "SUCCESS", "UNKNOWN" }, wire.LandWaits, "", nil},
		{"GitHub is away", func(d *dock, p *hub) { p.Checks, d.down = "SUCCESS", true }, wire.LandWaits, "", nil},
		{"GitHub is away for a day", func(d *dock, p *hub) { d.down, d.clock = true, d.clock.Add(24*time.Hour) }, wire.LandEnded, "24 hours", nil},
		{"GitHub answers in part", func(d *dock, p *hub) { p.Checks, d.part = "SUCCESS", "no reviews now" }, wire.LandWaits, "", nil},
		{"GitHub answers in part for a day", func(d *dock, p *hub) {
			p.Checks, d.part, d.clock = "SUCCESS", "no reviews now", d.clock.Add(24*time.Hour)
		}, wire.LandEnded, `24 hours, and GitHub gives no full answer: "no reviews now"`, nil},
		{"green after a day", func(d *dock, p *hub) { p.Checks, d.clock = "SUCCESS", d.clock.Add(24*time.Hour) }, wire.LandEnded, "24 hours", nil},
		{"a session is at work on it", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) { return 200, wire.Landable{Do: wire.LandHold, Why: "at work"} }
		}, wire.LandWaits, "", nil},
		{"the server is away", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) { return 0, wire.Landable{} }
		}, wire.LandWaits, "", nil},
		{"the server is wrong", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) { return 500, wire.Landable{} }
		}, wire.LandWaits, "", nil},
		{"the server says something new", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) { return 200, wire.Landable{Do: "perhaps"} }
		}, wire.LandWaits, "", nil},
		{"an older server came back", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) { return 404, wire.Landable{} }
		}, wire.LandWaits, "", nil},
		{"the user stopped it while this computer was off", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) {
				return 200, wire.Landable{Do: wire.LandOver, Why: "the user stopped it"}
			}
		}, wire.LandEnded, "the user stopped it", nil},
		{"the right to push is gone", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			let(d.t, d.a, wire.Change{Folder: d.dir, Account: "o", What: wire.Push, To: wire.No})
		}, wire.LandEnded, "may not push", nil},
		{"Always is gone", func(d *dock, p *hub) { p.Checks = "SUCCESS"; let(d.t, d.a, landsBy(d.dir, wire.No)) }, wire.LandEnded, "without a question", nil},
		{"its coordinator may not push", func(d *dock, p *hub) {
			p.Checks = "SUCCESS"
			d.may = func(wire.MayLand) (int, wire.Landable) {
				return 200, wire.Landable{Do: wire.LandGo, Folder: d.dir, Over: "nobody"}
			}
		}, wire.LandEnded, "coordinator", nil},
		{"Workmate is updated", func(d *dock, p *hub) { p.Checks = "SUCCESS"; d.a.update.close() }, wire.LandWaits, "", nil},
	} {
		t.Run(x.what, func(t *testing.T) {
			d := newDock(t)
			d.begin("s", greenAsk)
			x.do(d, d.pulls[7])
			for range 3 {
				d.later(30 * time.Second)
			}
			d.is("s", x.state, x.why, x.puts...)
			got := d.steps("s")
			last := got[len(got)-1]
			if fault := x.what == "red checks" || x.what == "conflicts"; last.Fault != fault {
				t.Errorf("a fault: %v", last.Fault)
			}
			if x.what == "red checks" && !slices.Equal(last.Failed, []string{"a", "b", "c"}) {
				t.Errorf("the failed checks: %q", last.Failed)
			}
			for _, y := range got { // all of it each time, with what the server gave
				if y.ID != "l1" || y.Since != 1001 || y.Repo != "me/shop" || y.Number != 7 || y.Commit != "abc" || y.Base != "main" {
					t.Errorf("a step without all that it is about: %+v", y)
				}
			}
			if len(d.asks) > 0 {
				t.Errorf("a question came up by itself: %+v", d.asks)
			}
		})
	}
}

// Green has to hold for half a minute, and red or running in between starts anew.
func TestGreenIsSeenTwice(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.later(0)
	d.later(29 * time.Second)
	d.is("s", wire.LandWaits, "")
	d.pulls[7].Checks = "PENDING" // a slower check began
	d.later(30 * time.Second)
	d.green(7)
	d.later(30 * time.Second)
	d.is("s", wire.LandWaits, "")
	d.later(30 * time.Second)
	d.is("s", wire.LandMerged, "", "7:abc:merge")
	d.later(30 * time.Second)
	d.is("s", wire.LandMerged, "", "7:abc:merge")
}

// All that can be seen at GitHub is seen before the server says go, and the server is
// asked with what GitHub says now.
func TestTheServerIsAskedLast(t *testing.T) {
	d := newDock(t)
	d.begin("s", strings.Replace(greenAsk, `"when"`, `"method":"squash","when"`, 1))
	d.green(7)
	d.later(0)
	d.order, d.asked = nil, nil
	d.later(30 * time.Second)
	if want := []string{"look", "pull", "server", "pull", "merge", "pull"}; !slices.Equal(d.order, want) {
		t.Errorf("in the order %q, not %q", d.order, want)
	}
	if want := (wire.MayLand{Session: "s", ID: "l1", Repo: "me/shop", Number: 7, Commit: "abc", Base: "main"}); len(d.asked) != 1 || d.asked[0] != want {
		t.Errorf("the server was asked %+v", d.asked)
	}
	d.is("s", wire.LandMerged, "", "7:abc:squash")
}

// The server hears that its step arrived only once that is so.
func TestTheServerHearsThatItHasTheStep(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.may = func(q wire.MayLand) (int, wire.Landable) { return 200, wire.Landable{Do: wire.LandHold} }
	d.green(7)
	d.later(0)
	d.asked = nil
	d.later(30 * time.Second)
	d.sent()
	d.later(30 * time.Second)
	if len(d.asked) != 2 || d.asked[0].Kept || !d.asked[1].Kept {
		t.Errorf("%+v", d.asked)
	}
	d.restart()
	if got := d.steps("s"); len(got) != 0 {
		t.Errorf("after a start it says once more what the server has: %+v", got)
	}
}

// What is refused at once, so that nothing waits.
func TestWhatDoesNotBeginToWait(t *testing.T) {
	for _, x := range []struct {
		what string
		do   func(*dock, *hub)
		says string
	}{
		{"a draft", func(d *dock, p *hub) { p.Draft = true }, "draft"},
		{"closed", func(d *dock, p *hub) { p.State = "CLOSED" }, "not open"},
		{"conflicts", func(d *dock, p *hub) { p.Mergeable = "CONFLICTING" }, "conflicts"},
		{"red checks", func(d *dock, p *hub) { p.Checks, p.Failed = "FAILURE", []string{"lint"} }, "checks failed"},
		{"changes requested", func(d *dock, p *hub) { p.Review = "CHANGES_REQUESTED" }, "asked for changes"},
		{"GitHub is away", func(d *dock, p *hub) { d.down = true }, ""},
		{"GitHub answers in part", func(d *dock, p *hub) { d.part = "no reviews now" }, "no reviews now"},
		{"a session is at work on it", func(d *dock, p *hub) {
			d.may = func(wire.MayLand) (int, wire.Landable) {
				return 200, wire.Landable{Do: wire.LandHold, Why: "the session is still at work"}
			}
		}, "still at work"},
		{"too many wait", func(d *dock, p *hub) {
			d.may = func(wire.MayLand) (int, wire.Landable) {
				return 200, wire.Landable{Do: wire.LandOver, Why: "20 wait already"}
			}
		}, "20 wait already"},
		{"the server is away", func(d *dock, p *hub) { d.may = func(wire.MayLand) (int, wire.Landable) { return 0, wire.Landable{} } }, "did not answer"},
		{"an older server", func(d *dock, p *hub) { d.may = func(wire.MayLand) (int, wire.Landable) { return 404, wire.Landable{} } }, "update the server"},
		{"an older server that knows the address", func(d *dock, p *hub) { d.may = func(wire.MayLand) (int, wire.Landable) { return 405, wire.Landable{} } }, "update the server"},
	} {
		for _, asks := range []bool{false, true} {
			t.Run(fmt.Sprint(x.what, ", with a question ", asks), func(t *testing.T) {
				d := newDock(t)
				if asks {
					let(t, d.a, landsBy(d.dir, wire.No))
				}
				x.do(d, d.pulls[7])
				text, ok := d.use("s", greenAsk)
				if ok || !strings.Contains(text, x.says) || len(d.asks) > 0 {
					t.Errorf("%v %q, and the person was asked %+v", ok, text, d.asks)
				}
				d.green(7)
				d.down, d.part, d.may = false, "", nil
				for range 3 {
					d.later(30 * time.Second)
				}
				if len(d.steps("s")) > 0 || len(d.puts) > 0 || len(d.a.works.get("s").Lands) > 0 {
					t.Errorf("something waits: %+v, merged %q", d.steps("s"), d.puts)
				}
			})
		}
	}
	d := newDock(t)
	if text, ok := d.use("s", `{"repo":"me/shop","number":7,"when":"soon"}`); ok || len(d.puts) > 0 || !strings.Contains(text, "when") {
		t.Errorf("an unknown word: %v %q", ok, text)
	}
}

// The question comes before the wait, and says what it is about. The beginning of the
// server that counts is the one after the yes.
func TestAYesCountsForOneWait(t *testing.T) {
	d := newDock(t)
	let(t, d.a, landsBy(d.dir, wire.No))
	d.person = func(ev wire.Event) (bool, bool) {
		if len(d.a.works.get("s").Lands) > 0 {
			t.Error("it waits before the yes")
		}
		return true, true
	}
	d.begin("s", greenAsk)
	if len(d.asks) != 1 || d.asks[0].Tool != "Merge" || d.asks[0].Text != "me/shop#7" || !strings.Contains(d.asks[0].Detail, "by itself, once its checks are green") || !strings.Contains(d.asks[0].Detail, "commit: abc") {
		t.Errorf("the question: %+v", d.asks)
	}
	if got := d.steps("s"); len(got) != 1 || got[0].ID != "l2" {
		t.Errorf("it waits as %+v", got)
	}
	d.green(7)
	d.later(0)
	d.later(30 * time.Second)
	d.is("s", wire.LandMerged, "", "7:abc:merge") // also without Always, because a person approved it
	if len(d.asks) != 1 {
		t.Errorf("%d questions", len(d.asks))
	}
}

func TestItHoldsStillDuringTheQuestion(t *testing.T) {
	d := newDock(t)
	let(t, d.a, landsBy(d.dir, wire.No))
	d.person = func(wire.Event) (bool, bool) { d.pulls[7].SHA = "def"; return true, true }
	if text, ok := d.use("s", greenAsk); ok || !strings.Contains(text, "changed in the meantime") || len(d.steps("s")) > 0 {
		t.Errorf("%v %q %+v", ok, text, d.steps("s"))
	}
}

// A no ends every wait for that pull request on this computer, and no other.
func TestANoEndsAllWaitsForIt(t *testing.T) {
	for _, when := range []string{"now", "green"} {
		d := newDock(t)
		d.begin("s", greenAsk)
		d.begin("other", greenAsk)
		d.begin("other", strings.Replace(greenAsk, "7", "8", 1))
		let(t, d.a, landsBy(d.dir, wire.No))
		d.person = func(wire.Event) (bool, bool) { return false, true }
		// Another way to merge, or it waits already and asks nothing.
		text, ok := d.use("s", `{"repo":"Me/Shop","number":7,"method":"squash","when":"`+when+`"}`)
		if ok || !strings.Contains(text, "did not approve") || !strings.Contains(text, "Nothing waits") {
			t.Errorf("%s: %v %q", when, ok, text)
		}
		d.is("s", wire.LandCancelled, "refused")
		got := d.a.works.get("other").Lands
		if len(got) != 1 || got[0].Number != 8 {
			t.Errorf("%s: of the other one still wait %+v", when, got)
		}
		if last := d.steps("other"); last[len(last)-1].State != wire.LandEnded || last[len(last)-1].Number != 7 {
			t.Errorf("%s: the other one hears %+v", when, last)
		}
		d.green(7)
		d.later(0)
		d.later(30 * time.Second)
		if len(d.puts) > 0 {
			t.Errorf("%s: merged after a no: %q", when, d.puts)
		}
	}
}

// A question that nobody answered is no to that merge only.
func TestAQuestionThatWasLostEndsNoWait(t *testing.T) {
	d := newDock(t)
	d.begin("other", greenAsk)
	let(t, d.a, landsBy(d.dir, wire.No))
	d.person = func(wire.Event) (bool, bool) { return false, false }
	if text, ok := d.use("s", greenAsk); ok || strings.Contains(text, "Nothing waits") {
		t.Errorf("%v %q", ok, text)
	}
	d.is("other", wire.LandWaits, "")
	if len(d.steps("s")) > 0 {
		t.Errorf("%+v", d.steps("s"))
	}
}

func TestASessionCancels(t *testing.T) {
	const cancel = `{"repo":"me/shop","number":7,"when":"cancel"}`
	d := newDock(t)
	if text, ok := d.use("s", cancel); !ok || !strings.Contains(text, "Nothing of yours waited") {
		t.Errorf("without a wait: %v %q", ok, text)
	}
	d.begin("s", greenAsk)
	d.begin("other", greenAsk)
	if text, ok := d.use("s", cancel); !ok || !strings.Contains(text, "does not wait any more") {
		t.Errorf("%v %q", ok, text)
	}
	d.is("s", wire.LandCancelled, "")
	d.is("other", wire.LandWaits, "") // that is not its own
	if text, ok := d.use("", cancel); ok {
		t.Errorf("a session that leads nothing: %q", text)
	}
}

// Asked twice it waits once. Another way to merge, or a new commit, takes its place.
func TestAskedOnceMore(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	if text, ok := d.use("s", greenAsk); !ok || !strings.Contains(text, "already") || len(d.steps("s")) != 1 {
		t.Errorf("%v %q %+v", ok, text, d.steps("s"))
	}
	d.pulls[7].SHA = "def"
	d.begin("s", greenAsk)
	if got := d.a.works.get("s").Lands; len(got) != 1 || got[0].Commit != "def" || got[0].ID != "l2" {
		t.Errorf("it waits for %+v", got)
	}
	d.green(7)
	d.later(0)
	d.later(30 * time.Second)
	d.is2("s", "l1", wire.LandCancelled)
	d.is2("s", "l2", wire.LandMerged)
	if !slices.Equal(d.puts, []string{"7:def:merge"}) {
		t.Errorf("merged %q", d.puts)
	}
}

// A person stopped it while this computer had no link, so the app did not hear that. Then
// they want it after all: a new wait begins, and the old one does not stand in its way.
func TestAskedAgainAfterAStopThatWasLost(t *testing.T) {
	for _, asks := range []bool{false, true} {
		d := newDock(t)
		d.begin("s", greenAsk)
		if asks {
			let(t, d.a, landsBy(d.dir, wire.No))
			d.person = func(wire.Event) (bool, bool) { return true, true }
		}
		d.may = func(q wire.MayLand) (int, wire.Landable) {
			if q.ID == "l1" {
				return 200, wire.Landable{Do: wire.LandOver, Why: "the user stopped it"}
			}
			return 200, wire.Landable{} // as usual
		}
		text, ok := d.use("s", greenAsk)
		if !ok || strings.Contains(text, "already") || (len(d.asks) == 1) != asks {
			t.Errorf("with a question %v: %v %q, asked %+v", asks, ok, text, d.asks)
		}
		id := "l2"
		if asks {
			id = "l3" // the server was asked before the question too
		}
		if got := d.a.works.get("s").Lands; len(got) != 1 || got[0].ID != id {
			t.Errorf("with a question %v it waits for %+v", asks, got)
		}
		d.green(7)
		d.later(0)
		d.later(30 * time.Second)
		d.later(30 * time.Second)
		d.is2("s", "l1", wire.LandCancelled)
		d.is2("s", id, wire.LandMerged)
		if !slices.Equal(d.puts, []string{"7:abc:merge"}) {
			t.Errorf("with a question %v merged %q", asks, d.puts)
		}
	}
}

// Whether it waits already is for the server to say. Without a clear answer nothing changes.
func TestAskedAgainWithoutAnAnswer(t *testing.T) {
	for what, x := range map[string]struct {
		code int
		got  wire.Landable
		says string
		ok   bool
	}{
		"no answer":     {0, wire.Landable{}, "did not answer", false},
		"a wrong one":   {500, wire.Landable{}, "did not answer", false},
		"something new": {200, wire.Landable{Do: "perhaps"}, "did not answer", false},
		"hold":          {200, wire.Landable{Do: wire.LandHold}, "waits already", true},
	} {
		d := newDock(t)
		d.begin("s", greenAsk)
		d.may = func(wire.MayLand) (int, wire.Landable) { return x.code, x.got }
		if text, ok := d.use("s", greenAsk); ok != x.ok || !strings.Contains(text, x.says) {
			t.Errorf("%s: %v %q", what, ok, text)
		}
		d.is("s", wire.LandWaits, "")
		d.may = nil
		d.green(7)
		d.later(0)
		d.later(30 * time.Second)
		d.is("s", wire.LandMerged, "", "7:abc:merge")
	}
}

// Without its name the server takes the question before a merge for one to begin, and
// says go. So such a wait, of a damaged file, never merges.
func TestAWaitWithoutANameMergesNothing(t *testing.T) {
	for _, disk := range []bool{true, false} {
		d := newDock(t)
		d.begin("s", greenAsk)
		if disk {
			b, err := os.ReadFile(d.a.works.path)
			bad := strings.Replace(string(b), `"id":"l1"`, `"id":""`, 1)
			if err != nil || bad == string(b) {
				t.Fatalf("%v %s", err, b)
			}
			os.WriteFile(d.a.works.path, []byte(bad), 0o600)
			d.restart()
			if got := d.a.works.get("s").Lands; len(got) > 0 {
				t.Errorf("it still waits: %+v", got)
			}
		} else {
			d.a.works.landing("s", "l1", func(x *toLand) { x.ID = "" })
		}
		d.green(7)
		d.asked = nil
		for range 3 {
			d.later(30 * time.Second)
		}
		if len(d.puts) > 0 || len(d.asked) > 0 {
			t.Errorf("on disk %v: merged %q, asked %+v", disk, d.puts, d.asked)
		}
	}
}

// is2 checks how one wait of a session ended.
func (d *dock) is2(session, id, state string) {
	d.t.Helper()
	last := ""
	for _, x := range d.steps(session) {
		if x.ID == id {
			last = x.State
		}
	}
	if last != state {
		d.t.Errorf("%s ended as %q, not %s", id, last, state)
	}
}

// Its own merge settles a wait, and the answer of the tool says that already. Another
// session that waits for the same hears it.
func TestMergingNowSettlesAWait(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.begin("other", greenAsk)
	if text, ok := d.use("s", `{"repo":"me/shop","number":7}`); !ok || !strings.HasPrefix(text, "Merged") {
		t.Fatalf("%v %q", ok, text)
	}
	d.is("s", wire.LandCancelled, "", "7:abc:merge")
	d.later(0)
	d.is("other", wire.LandMerged, "somebody else merged it", "7:abc:merge")
}

// Two sessions want the same: it is merged once.
func TestTwoWaitsAtOnce(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.begin("other", greenAsk)
	d.begin("s", strings.Replace(greenAsk, "7", "8", 1))
	d.green(7)
	d.green(8)
	d.later(0)
	done := make(chan bool)
	d.clock = d.clock.Add(30 * time.Second)
	for range 2 { // also if two look at the same time
		go func() { d.a.lookAtLandings(context.Background()); done <- true }()
	}
	<-done
	<-done
	if got := slices.Sorted(slices.Values(d.puts)); !slices.Equal(got, []string{"7:abc:merge", "8:abc:merge"}) {
		t.Errorf("merged %q", d.puts)
	}
	for _, x := range append(d.steps("s"), d.steps("other")...) {
		if x.State != wire.LandWaits && x.State != wire.LandMerged {
			t.Errorf("%+v", x)
		}
	}
	if n := len(d.a.works.get("s").Lands) + len(d.a.works.get("other").Lands); n > 0 {
		t.Errorf("%d still wait", n)
	}
}

// GitHub refuses the merge itself: three times, and then the session hears why.
func TestGitHubRefusesTheMerge(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.put = func(int) (int, string) { return 405, `{"message":"The branch is protected"}` }
	d.later(0)
	d.later(30 * time.Second)
	d.later(30 * time.Second)
	d.is("s", wire.LandWaits, "", "7:abc:merge", "7:abc:merge")
	d.restart() // it still knows how often
	d.later(0)
	d.later(30 * time.Second)
	d.is("s", wire.LandEnded, `"The branch is protected"`, "7:abc:merge", "7:abc:merge", "7:abc:merge")
	if n := len(slices.DeleteFunc(d.asked, func(q wire.MayLand) bool { return q.ID == "" })); n != 3 {
		t.Errorf("the server was asked %d times for three tries", n)
	}
}

// The line broke just as GitHub merged, or the app ended there. It never asks twice.
func TestACrashBetweenTheMergeAndTellingIt(t *testing.T) {
	for _, crash := range []bool{false, true} {
		d := newDock(t)
		d.begin("s", greenAsk)
		d.green(7)
		d.put = func(n int) (int, string) { d.pulls[n].State = "MERGED"; return 0, "" }
		d.later(0)
		d.later(30 * time.Second)
		if crash {
			d.restart()
		}
		d.is("s", wire.LandWaits, "", "7:abc:merge")
		d.down = true
		d.later(25 * time.Hour) // what is not known is not told either
		d.is("s", wire.LandWaits, "", "7:abc:merge")
		d.down = false
		d.later(30 * time.Second)
		d.is("s", wire.LandMerged, "", "7:abc:merge")
		if got := d.steps("s"); got[len(got)-1].Why != "" {
			t.Errorf("it was not somebody else: %+v", got)
		}
	}
}

// Somebody lets the pull request go into another branch at the last moment. Before the
// merge that ends the wait. GitHub does not look at it, so what is too late is told.
func TestAnotherBranchAtTheLastMoment(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.early = func() { d.pulls[7].Base = "live" }
	for range 3 {
		d.later(30 * time.Second)
	}
	d.is("s", wire.LandEnded, "it goes into another branch now")

	for what, x := range map[string]struct {
		code int
		deny bool
		why  string
	}{
		"too late":                        {200, false, `into the branch "live", while "main" was asked about`},
		"too late, and no answer":         {0, false, `into the branch "live", while "main" was asked about`},
		"nobody can say where it went to": {200, true, "could not see afterwards into which branch"},
	} {
		t.Run(what, func(t *testing.T) {
			d := newDock(t)
			d.begin("s", greenAsk)
			d.green(7)
			d.put = func(n int) (int, string) {
				d.pulls[n].Base, d.pulls[n].State, d.deny = "live", "MERGED", x.deny
				return x.code, `{"merged":true}`
			}
			for range 3 {
				d.later(30 * time.Second)
			}
			d.is("s", wire.LandMerged, x.why, "7:abc:merge")
		})
	}
}

// GitHub was asked to merge it, that failed or its answer was lost, and from then on what
// it says has errors in it. The wait has an end all the same, and tells only what is known.
func TestATryAndThenOnlyErrors(t *testing.T) {
	const day = 24 * time.Hour
	for _, x := range []struct {
		what   string
		merged bool
		deny   bool // it does not say of the pull request itself how it is either
		cancel bool
		soon   bool // it is known before the day is over
		state  string
		why    string
		unsure bool
	}{
		{"it was merged", true, false, false, true, wire.LandMerged, "", false},
		{"it was not", false, false, false, false, wire.LandEnded, "24 hours", false},
		{"merged, and nobody knows", true, true, false, false, wire.LandEnded, `does not know whether that happened, because GitHub only answers with "403 not for you"`, true},
		{"not merged, and nobody knows", false, true, false, false, wire.LandEnded, "does not know whether that happened", true},
		{"cancelled, and it was merged", true, false, true, true, wire.LandMerged, "", false},
		{"cancelled, and it was not", false, false, true, true, wire.LandCancelled, "", false},
		{"cancelled, and nobody knows", true, true, true, false, wire.LandEnded, "does not know whether that happened", true},
	} {
		t.Run(x.what, func(t *testing.T) {
			d := newDock(t)
			d.begin("s", greenAsk)
			d.green(7)
			d.put = func(n int) (int, string) {
				if x.merged {
					d.pulls[n].State = "MERGED"
				}
				d.part, d.deny = "no reviews now", x.deny
				return 0, ""
			}
			d.later(0)
			d.later(30 * time.Second)
			if x.cancel {
				d.use("s", `{"repo":"me/shop","number":7,"when":"cancel"}`)
			}
			for range 3 {
				d.later(30 * time.Second)
			}
			if got := d.steps("s"); (len(got) == 2) != x.soon {
				t.Errorf("within the day the server hears %+v", got)
			}
			d.later(day)
			d.later(day)
			d.is("s", x.state, x.why, "7:abc:merge")
			if got := d.steps("s"); got[len(got)-1].Unsure != x.unsure {
				t.Errorf("%+v", got)
			}
		})
	}
}

// A person stops it between the last look and the merge.
func TestAStopJustBeforeTheMerge(t *testing.T) {
	stop := func(d *dock) func() {
		return func() { d.a.do(d.t.Context(), wire.Command{Type: wire.Landing, Session: "s", ID: "l1"}) }
	}
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.early = stop(d)
	d.later(0)
	d.later(30 * time.Second)
	d.later(30 * time.Second)
	d.is("s", wire.LandEnded, "")

	// Too late: then it is merged, and that is told.
	d = newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.put = func(n int) (int, string) { stop(d)(); d.pulls[n].State = "MERGED"; return 200, `{"merged":true}` }
	d.later(0)
	d.later(30 * time.Second)
	d.later(30 * time.Second)
	if got := d.steps("s"); got[len(got)-1].State != wire.LandMerged || len(d.puts) != 1 || len(d.a.works.get("s").Lands) > 0 {
		t.Errorf("%+v, merged %q", got, d.puts)
	}

	// The try failed, and after the stop there is no other.
	d = newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.put = func(int) (int, string) { stop(d)(); return 0, "" }
	d.later(0)
	for range 4 {
		d.later(30 * time.Second)
	}
	d.is("s", wire.LandEnded, "", "7:abc:merge")
}

// What only holds it up goes over: a session that is finished, a server or GitHub that
// is back, an update that is done.
func TestItGoesOnAfterAHold(t *testing.T) {
	hold := func(d *dock) func() {
		d.may = func(wire.MayLand) (int, wire.Landable) { return 200, wire.Landable{Do: wire.LandHold} }
		return func() { d.may = nil }
	}
	for what, halt := range map[string]func(d *dock) (over func()){
		"a session at work": hold,
		"no server": func(d *dock) func() {
			d.may = func(wire.MayLand) (int, wire.Landable) { return 0, wire.Landable{} }
			return func() { d.may = nil }
		},
		"no GitHub":           func(d *dock) func() { d.down = true; return func() { d.down = false } },
		"half an answer":      func(d *dock) func() { d.part = "no reviews now"; return func() { d.part = "" } },
		"an update":           func(d *dock) func() { d.a.update.close(); return d.a.reopen },
		"an update just then": func(d *dock) func() { d.early = d.a.update.close; return func() { d.early = nil; d.a.update.reopen() } },
		"GitHub does not know it": func(d *dock) func() {
			d.pulls[7].Mergeable = "UNKNOWN"
			return func() { d.pulls[7].Mergeable = "MERGEABLE" }
		},
	} {
		t.Run(what, func(t *testing.T) {
			d := newDock(t)
			d.begin("s", greenAsk)
			d.green(7)
			over := halt(d)
			for range 3 {
				d.later(30 * time.Second)
			}
			d.is("s", wire.LandWaits, "")
			over()
			d.later(30 * time.Second)
			d.later(30 * time.Second)
			d.is("s", wire.LandMerged, "", "7:abc:merge")
		})
	}
}

// The stop comes when an earlier try is known to have failed, just before the next one.
func TestAStopBeforeTheNextTry(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.put = func(int) (int, string) { return 405, `{"message":"try again"}` }
	d.later(0)
	d.later(30 * time.Second)
	d.put = nil
	d.early = func() { d.a.do(t.Context(), wire.Command{Type: wire.Landing, Session: "s", ID: "l1"}) }
	d.later(30 * time.Second)
	d.later(30 * time.Second)
	d.is("s", wire.LandEnded, "", "7:abc:merge")
}

// It was merged, but the line broke before the app heard that, and then a person stopped
// it. What is so is told, and not that nothing was merged.
func TestAStopAfterAMergeThatNobodyHeardOf(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.put = func(n int) (int, string) { d.pulls[n].State = "MERGED"; return 0, "" }
	d.later(0)
	d.later(30 * time.Second)
	if text, ok := d.use("s", `{"repo":"me/shop","number":7,"when":"cancel"}`); !ok || !strings.Contains(text, "you get a message if that went through") {
		t.Errorf("%v %q", ok, text)
	}
	if got := d.steps("s"); len(got) != 1 { // it is not told that nothing was merged
		t.Errorf("%+v", got)
	}
	d.later(30 * time.Second)
	d.is("s", wire.LandMerged, "", "7:abc:merge")
}

// A wait outlives a restart, and is looked at anew before it is merged.
func TestAWaitOutlivesARestart(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.later(0)
	d.restart()
	d.later(30 * time.Second)
	if len(d.puts) > 0 {
		t.Error("merged on what was seen before the restart")
	}
	d.later(30 * time.Second)
	d.sent()
	if len(d.puts) != 1 || len(d.a.works.get("s").Lands) > 0 {
		t.Errorf("merged %q", d.puts)
	}
	d.restart()
	d.later(30 * time.Second)
	if got := d.steps("s"); len(got) > 0 || len(d.puts) != 1 {
		t.Errorf("told once more: %+v", got)
	}

	// The app ended after the wait was on disk, and before the server could hear of it.
	d = newDock(t)
	d.begin("s", greenAsk)
	d.sent()
	d.restart()
	if got := d.steps("s"); len(got) != 1 || got[0].State != wire.LandWaits || got[0].ID != "l1" {
		t.Errorf("the server hears %+v", got)
	}
}

func TestADeletedSessionMergesNothing(t *testing.T) {
	d := newDock(t)
	d.begin("s", greenAsk)
	d.green(7)
	d.later(0)
	d.a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: "s", ID: "x"})
	d.later(30 * time.Second)
	d.a.works.pending.Wait()
	d.later(30 * time.Second)
	if len(d.puts) > 0 {
		t.Errorf("merged %q", d.puts)
	}
}

// What cannot be written down is not begun, and not merged.
func TestAWaitThatCannotBeKept(t *testing.T) {
	d := newDock(t)
	path := d.a.works.path
	d.a.works.path = d.dir // a folder
	if text, ok := d.use("s", greenAsk); ok || len(d.steps("s")) > 0 || len(d.a.works.get("s").Lands) > 0 {
		t.Errorf("%v %q %+v", ok, text, d.steps("s"))
	}
	d.a.works.path = path
	d.begin("s", greenAsk)
	d.green(7)
	d.later(0)
	d.a.works.path = d.dir
	d.later(30 * time.Second)
	if len(d.puts) > 0 {
		t.Errorf("merged %q without writing down that it tries", d.puts)
	}
	d.a.works.path = path
	d.later(30 * time.Second)
	d.is("s", wire.LandMerged, "", "7:abc:merge")
}
