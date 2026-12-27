package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/wire"
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Client{URL: s.URL, Token: func(context.Context) (string, error) { return "made-up", nil }}
}

func TestStates(t *testing.T) {
	for want, answers := range map[string][]string{
		wire.Draft:  {`"state":"OPEN","isDraft":true,"reviewDecision":"REVIEW_REQUIRED"`},
		wire.Merged: {`"state":"MERGED","reviewDecision":"APPROVED"`},
		wire.Closed: {`"state":"CLOSED","isDraft":true`},
		wire.Review: {`"state":"OPEN","reviewDecision":"REVIEW_REQUIRED","latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}]}`,
			`"state":"OPEN","reviewDecision":null`, `"state":"OPEN","latestOpinionatedReviews":{"nodes":[{"state":"DISMISSED"}]}`},
		wire.Approved: {`"state":"OPEN","reviewDecision":"APPROVED"`, `"state":"OPEN","reviewDecision":null,"latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}]}`},
		wire.Changes: {`"state":"OPEN","reviewDecision":"CHANGES_REQUESTED"`,
			`"state":"OPEN","latestOpinionatedReviews":{"nodes":[{"state":"CHANGES_REQUESTED"},{"state":"APPROVED"}]}`},
	} {
		for _, a := range answers {
			var p pull
			if err := json.Unmarshal([]byte("{"+a+"}"), &p); err != nil {
				t.Fatal(err)
			}
			if got := p.state(); got != want {
				t.Errorf("%s: %s, want %s", a, got, want)
			}
		}
	}
}

func TestLook(t *testing.T) {
	refs := []Ref{{Repo: "me/thing", Branch: `x") { evil`, Owners: []string{"Me"}}, {Repo: "me/gone", Branch: "b"}, {Repo: "me/thing", Number: 7}}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Query     string
			Variables map[string]any
		}
		json.NewDecoder(r.Body).Decode(&q)
		if r.Header.Get("Authorization") != "Bearer made-up" || strings.Contains(q.Query, "evil") || q.Variables["b0"] != refs[0].Branch {
			t.Errorf("%s %v", q.Query, q.Variables)
		}
		w.Write([]byte(`{"errors":[{"message":"no such repository"}],"data":{"r1":null,
			"r0":{"pullRequests":{"nodes":[{"number":3,"title":"Mine","state":"OPEN","repository":{"nameWithOwner":"me/thing"},"headRepositoryOwner":{"login":"me"}},
				{"number":4,"title":"Of a stranger","state":"OPEN","repository":{"nameWithOwner":"me/thing"},"headRepositoryOwner":{"login":"stranger"}},
				{"number":5,"title":"Fork is gone","state":"OPEN","headRepositoryOwner":null}]}},
			"r2":{"pullRequest":{"number":7,"title":"Seven","state":"MERGED","repository":{"nameWithOwner":"me/thing"}}}}}`))
	})
	got, _, err := c.Look(t.Context(), refs)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	if !slices.EqualFunc(got[0], []wire.PR{{Repo: "me/thing", Number: 3, Title: "Mine", State: wire.Review}}, wire.PR.Same) || got[1] != nil || len(got[2]) != 1 || got[2][0].State != wire.Merged {
		t.Errorf("%+v", got)
	}
}

func TestAnOldSignInIsNotUsedAgain(t *testing.T) {
	asked := 0
	c := client(t, func(w http.ResponseWriter, _ *http.Request) { asked++; w.WriteHeader(http.StatusUnauthorized) })
	for range 3 {
		if _, _, err := c.Look(t.Context(), []Ref{{Repo: "a/b", Number: 1}}); !errors.Is(err, ErrNoSignIn) {
			t.Error(err)
		}
	}
	if asked != 2 { // the first time, and then whose sign-in it is
		t.Errorf("asked %d times", asked)
	}
}

// TestQuestion writes the question to a file, to hold it against the schema of
// GitHub by hand: WORKMATE_QUESTION=file go test ./internal/github
func TestQuestion(t *testing.T) {
	q, vars := question([]Ref{{Repo: "a/b", Branch: "c"}, {Repo: "a/b", Number: 1}})
	if len(vars) != 6 {
		t.Error(vars)
	}
	if f := os.Getenv("WORKMATE_QUESTION"); f != "" {
		os.WriteFile(f, []byte(q), 0o600)
	}
}

func TestChecks(t *testing.T) {
	last := func(state string) string {
		return `"commits":{"nodes":[{"commit":{"statusCheckRollup":` + state + `}}]}`
	}
	for a, want := range map[string]string{
		`"state":"OPEN",` + last(`{"state":"PENDING"}`):   wire.ChecksRunning,
		`"state":"OPEN",` + last(`{"state":"EXPECTED"}`):  wire.ChecksRunning,
		`"state":"OPEN",` + last(`{"state":"SUCCESS"}`):   wire.ChecksPassed,
		`"state":"OPEN",` + last(`{"state":"FAILURE"}`):   wire.ChecksFailed,
		`"state":"OPEN",` + last(`{"state":"ERROR"}`):     wire.ChecksFailed,
		`"state":"OPEN",` + last(`null`):                  "",
		`"state":"OPEN"`:                                  "",
		`"state":"MERGED",` + last(`{"state":"PENDING"}`): "",
	} {
		var p pull
		if err := json.Unmarshal([]byte("{"+a+"}"), &p); err != nil {
			t.Fatal(err)
		}
		if got := p.checks(); got != want {
			t.Errorf("%s: %q, want %q", a, got, want)
		}
	}
}

// open is an open pull request with these checks, as GitHub tells it.
func open(t *testing.T, more, total string, count int, checks ...string) wire.PR {
	t.Helper()
	var p pull
	if err := json.Unmarshal(fmt.Appendf(nil, `{"state":"OPEN",%s"commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":{"state":%q,"contexts":{"totalCount":%d,"nodes":[%s]}}}}]}}`,
		more, total, count, strings.Join(checks, ",")), &p); err != nil {
		t.Fatal(err)
	}
	return p.row()
}

func run(name, status, conclusion, started, event string) string {
	return fmt.Sprintf(`{"__typename":"CheckRun","name":%q,"status":%q,"conclusion":%q,"startedAt":%q,"checkSuite":{"workflowRun":{"event":%q,"workflow":{"name":"build"}}}}`, name, status, conclusion, started, event)
}

func TestTheStateOfEachCheck(t *testing.T) {
	for want, answers := range map[string][]string{
		wire.ChecksPassed:  {run("x", "COMPLETED", "SUCCESS", "", ""), `{"__typename":"StatusContext","context":"x","state":"SUCCESS"}`},
		wire.ChecksSkipped: {run("x", "COMPLETED", "NEUTRAL", "", ""), run("x", "COMPLETED", "SKIPPED", "", "")},
		wire.ChecksFailed: {run("x", "COMPLETED", "FAILURE", "", ""), run("x", "COMPLETED", "TIMED_OUT", "", ""), run("x", "COMPLETED", "CANCELLED", "", ""),
			run("x", "COMPLETED", "ACTION_REQUIRED", "", ""), run("x", "COMPLETED", "STARTUP_FAILURE", "", ""),
			`{"__typename":"StatusContext","context":"x","state":"FAILURE"}`, `{"__typename":"StatusContext","context":"x","state":"ERROR"}`},
		wire.ChecksRunning: {run("x", "IN_PROGRESS", "", "", ""), `{"__typename":"StatusContext","context":"x","state":"PENDING"}`, `{"__typename":"StatusContext","context":"x","state":"EXPECTED"}`},
		wire.ChecksWaiting: {run("x", "QUEUED", "", "", ""), run("x", "WAITING", "", "", ""), run("x", "PENDING", "", "", ""), run("x", "COMPLETED", "STALE", "", ""), run("x", "BRAND_NEW", "", "", ""), run("x", "COMPLETED", "BRAND_NEW", "", ""),
			`{"__typename":"StatusContext","context":"x","state":"BRAND_NEW"}`, `{"__typename":"CheckRun","name":"x","status":"QUEUED","conclusion":null,"startedAt":null,"checkSuite":{"workflowRun":null}}`},
	} {
		for _, a := range answers {
			if got := open(t, "", "PENDING", 1, a).Runs; !slices.Equal(got, []wire.Check{{Name: "x", State: want}}) {
				t.Errorf("%s: %+v, want %s", a, got, want)
			}
		}
	}
}

func TestOnlyTheNewestOfACheckCounts(t *testing.T) {
	const early, late = "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"
	bad, good := run("x", "COMPLETED", "FAILURE", early, "push"), run("x", "COMPLETED", "SUCCESS", late, "push")
	for _, list := range [][]string{{bad, good}, {good, bad}} {
		if got := open(t, "", "SUCCESS", 2, list...); !slices.Equal(got.Runs, []wire.Check{{Name: "x", State: wire.ChecksPassed}}) || got.More != 0 {
			t.Errorf("%+v", got)
		}
	}
	// Without a time it did not begin yet, so it is the newest.
	if got := open(t, "", "PENDING", 2, run("x", "QUEUED", "", "", "push"), good).Runs; !slices.Equal(got, []wire.Check{{Name: "x", State: wire.ChecksWaiting}}) {
		t.Errorf("%+v", got)
	}
	// For another event it is another check.
	if got := open(t, "", "FAILURE", 2, run("x", "COMPLETED", "SUCCESS", late, "pull_request"), bad).Runs; !slices.Equal(got, []wire.Check{{Name: "x", State: wire.ChecksFailed}, {Name: "x", State: wire.ChecksPassed}}) {
		t.Errorf("%+v", got)
	}
}

func TestManyChecks(t *testing.T) {
	list := []string{run("skipped", "COMPLETED", "SKIPPED", "", ""), run("queued", "QUEUED", "", "", ""), run("runs", "IN_PROGRESS", "", "", "")}
	for i := range 35 {
		list = append(list, run(fmt.Sprintf("good %02d", 34-i), "COMPLETED", "SUCCESS", "", ""))
	}
	list = append(list, run("bad b", "COMPLETED", "FAILURE", "", ""), run("bad a", "COMPLETED", "FAILURE", "", ""))
	got := open(t, "", "FAILURE", 140, list...) // GitHub gave 40 of them
	names := []string{}
	for _, c := range got.Runs {
		names = append(names, c.Name)
	}
	if len(names) != 30 || got.More != 110 || !slices.Equal(names[:6], []string{"bad a", "bad b", "runs", "queued", "good 00", "good 01"}) {
		t.Errorf("%d and %d more: %q", len(names), got.More, names)
	}

	long := open(t, "", "SUCCESS", 1, run("a\nb\u202e\u2028"+strings.Repeat("é", 5000), "COMPLETED", "SUCCESS", "", "")).Runs[0].Name
	if !strings.HasPrefix(long, "a b é") || utf8.RuneCountInString(long) != 80 || !strings.HasSuffix(long, "…") {
		t.Errorf("%q", long)
	}

	var p pull
	json.Unmarshal([]byte(`{"state":"MERGED","mergeable":"CONFLICTING","commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":{"state":"SUCCESS","contexts":{"totalCount":1,"nodes":[`+list[0]+`]}}}}]}}`), &p)
	if got := p.row(); !got.Same(wire.PR{State: wire.Merged}) {
		t.Errorf("after its end: %+v", got)
	}
}

func TestReadyToMerge(t *testing.T) {
	const can = `"mergeable":"MERGEABLE",`
	for _, x := range []struct{ more, total, want string }{
		{can, "SUCCESS", wire.MergeReady},
		{can + `"reviewDecision":"APPROVED",`, "SUCCESS", wire.MergeReady},
		{can + `"isDraft":true,`, "SUCCESS", ""},
		{can, "PENDING", ""},
		{can, "FAILURE", ""},
		{can, "", ""},
		{can + `"reviewDecision":"REVIEW_REQUIRED",`, "SUCCESS", ""},
		{can + `"reviewDecision":"CHANGES_REQUESTED",`, "SUCCESS", ""},
		{can + `"latestOpinionatedReviews":{"nodes":[{"state":"CHANGES_REQUESTED"}]},`, "SUCCESS", ""},
		{`"mergeable":"CONFLICTING",`, "SUCCESS", wire.MergeConflicts},
		{`"mergeable":"CONFLICTING","isDraft":true,`, "FAILURE", wire.MergeConflicts},
		{`"mergeable":"UNKNOWN",`, "SUCCESS", MergeUnsure},
		{`"mergeable":"BRAND_NEW",`, "SUCCESS", ""},
		{"", "SUCCESS", ""},
	} {
		if got := open(t, x.more, x.total, 0); got.Merge != x.want || got.Commit != "abc" {
			t.Errorf("%s %s: %+v, want %q", x.more, x.total, got, x.want)
		}
	}
}

// One request that fails takes only its own answers along.
func TestAFailedRequestIsAlone(t *testing.T) {
	refs := make([]Ref, 100)
	for i := range refs {
		refs[i] = Ref{Repo: "me/thing", Number: i + 1}
	}
	for name, x := range map[string]struct {
		wrong func(first, count int) int // the status for a request that begins with this number
		none  func(number int) bool      // of which nothing is known then
		asked int
		fails bool
	}{
		"nothing": {func(int, int) int { return 200 }, func(int) bool { return false }, 3, false},
		"too much at once": {func(first, count int) int {
			if first == 41 && count > 10 {
				return 504
			}
			return 200
		}, func(int) bool { return false }, 7, false},
		"a part that never works": {func(first, count int) int {
			if first <= 41 && first+count > 41 {
				return 502
			}
			return 200
		}, func(n int) bool { return n > 40 && n <= 50 }, 7, false},
		"no more is allowed": {func(first, _ int) int {
			if first > 40 {
				return 403
			}
			return 200
		}, func(n int) bool { return n > 40 }, 2, false},
		"each part of the first group": {func(first, _ int) int {
			if first <= 40 {
				return 504
			}
			return 200
		}, func(n int) bool { return n <= 40 }, 8, false},
		"nothing is allowed": {func(int, int) int { return 403 }, nil, 1, true},
		"GitHub is down":     {func(int, int) int { return 503 }, nil, 6, true},
	} {
		asked := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			asked++
			var q struct{ Variables map[string]any }
			json.NewDecoder(r.Body).Decode(&q)
			first, count := int(q.Variables["k0"].(float64)), len(q.Variables)/3
			if status := x.wrong(first, count); status != 200 {
				w.WriteHeader(status)
				return
			}
			list := []string{}
			for i := range count {
				list = append(list, fmt.Sprintf(`"r%d":{"pullRequest":{"number":%d,"state":"OPEN"}}`, i, first+i))
			}
			fmt.Fprintf(w, `{"data":{%s}}`, strings.Join(list, ","))
		})
		got, failed, err := c.Look(t.Context(), refs)
		if (err != nil) != x.fails || asked != x.asked {
			t.Errorf("%s: asked %d times, want %d: %v", name, asked, x.asked, err)
		}
		if x.fails {
			continue
		} else if len(got) != len(refs) {
			t.Errorf("%s: %d answers", name, len(got))
			continue
		}
		for i, list := range got {
			if none := x.none(i + 1); none != failed[i] || none != (list == nil) || !none && (len(list) != 1 || list[0].Number != i+1) {
				t.Errorf("%s: number %d gives %+v", name, i+1, list)
			}
		}
	}
}
