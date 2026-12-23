package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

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
	got, err := c.Look(t.Context(), refs)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	if !slices.Equal(got[0], []wire.PR{{Repo: "me/thing", Number: 3, Title: "Mine", State: wire.Review}}) || got[1] != nil || len(got[2]) != 1 || got[2][0].State != wire.Merged {
		t.Errorf("%+v", got)
	}
}

func TestAnOldSignInIsNotUsedAgain(t *testing.T) {
	asked := 0
	c := client(t, func(w http.ResponseWriter, _ *http.Request) { asked++; w.WriteHeader(http.StatusUnauthorized) })
	for range 3 {
		if _, err := c.Look(t.Context(), []Ref{{Repo: "a/b", Number: 1}}); !errors.Is(err, ErrNoSignIn) {
			t.Error(err)
		}
	}
	if asked != 1 {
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
