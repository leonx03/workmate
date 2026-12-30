// Package github reads how pull requests are doing.
package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	perAsk   = 40 // questions in one request
	fewer    = 10 // the same, after GitHub could not do so many in time
	tryAgain = 5 * time.Minute

	maxAnswer = 32 << 20 // bytes; 40 questions about branches with ten pull requests and 100 checks each take 10 MB
	maxRuns   = 30       // checks of a pull request that are told by name
	maxName   = 80       // characters
)

// ErrNoSignIn says that this computer has no working sign-in to GitHub.
var ErrNoSignIn = errors.New("no sign-in to GitHub was found on this computer")

// errRefused is the ErrNoSignIn of a sign-in that is there, but does not work.
var errRefused error = refusal{}

type refusal struct{}

func (refusal) Error() string {
	return "GitHub refused the sign-in of this computer: it may have expired"
}
func (refusal) Is(other error) bool { return other == ErrNoSignIn }

// Client asks GitHub. The sign-in stays in its memory.
type Client struct {
	URL   string // of the API; empty is GitHub itself
	Web   string // where the repositories are; empty is GitHub itself
	Token func(context.Context) (string, error)

	mu    sync.Mutex
	token string
	tried time.Time // when there was none that works
	why   error     // what was wrong then
}

// Ref is a question: the pull requests of a branch, or the one with a number.
type Ref struct {
	Repo   string   // owner/name, where the pull request is
	Branch string   // that it comes from
	Owners []string // whose branch that may be; a stranger can use the same name
	Number int
	Whole  bool // an answer with something missing is none, but a Partial error
}

// Partial is the error of an answer that GitHub gave with errors in it. What is
// missing there looks the same as what is not so, such as a review that asks for
// changes.
type Partial struct{ Text string }

func (p *Partial) Error() string { return "GitHub gave no full answer: " + p.Text }

func (c *Client) signIn(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		return c.token, nil
	}
	if time.Since(c.tried) < tryAgain {
		return "", c.why
	}
	return c.find(ctx, "")
}

// find looks on this computer for a sign-in other than the refused one. It goes
// on when who asked has left, which says nothing about the sign-in. c.mu is held.
func (c *Client) find(ctx context.Context, refused string) (string, error) {
	t, err := c.Token(context.WithoutCancel(ctx))
	if err != nil || t == "" {
		return "", c.wait(ErrNoSignIn)
	}
	if t == refused {
		return "", c.wait(errRefused)
	}
	c.token = t
	return t, nil
}

// wait forgets the sign-in, and looks for no other one for a while. c.mu is held.
func (c *Client) wait(why error) error {
	c.token, c.tried, c.why = "", time.Now(), why
	return why
}

// another returns the sign-in to use after GitHub refused one. Who comes second
// with the same one gets what the first one found.
func (c *Client) another(ctx context.Context, refused string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.token {
	case refused:
		return c.find(ctx, refused)
	case "":
		return "", c.why
	}
	return c.token, nil
}

// refuses reports whether GitHub does not take this sign-in at all. Some addresses
// want another kind of sign-in and refuse each one, so it asks whose this is, which
// every sign-in may ask. Without a clear no the sign-in stays.
func (c *Client) refuses(ctx context.Context, token string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := "https://" + Host
	if c.URL != "" {
		url = c.URL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/user", nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "workmate")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized
}

// do sends a request with the sign-in. GitHub's own program refreshes that one
// from time to time, and then GitHub refuses the old one. So after a 401 the app
// looks for another one, once, and sends the request again with it. After
// anything else it does not: GitHub could have done it already. A 401 of only this
// address is an answer like others.
func (c *Client) do(client *http.Client, req *http.Request) (*http.Response, error) {
	token, err := c.signIn(req.Context())
	if err != nil {
		return nil, err
	}
	again := req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !c.refuses(req.Context(), token) {
		return resp, err
	}
	resp.Body.Close()
	if token, err = c.another(req.Context(), token); err != nil {
		return nil, err
	}
	if req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	again.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(again)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !c.refuses(req.Context(), token) {
		return resp, err
	}
	resp.Body.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.wait(errRefused)
	}
	return nil, errRefused
}

// SignedIn reports whether there is a sign-in to use.
func (c *Client) SignedIn(ctx context.Context) bool {
	_, err := c.signIn(ctx)
	return err == nil
}

// Look answers each question with its pull requests. An answer is nil where
// GitHub could not tell, such as for a repository that this sign-in cannot see. A
// request that fails does the same for its own questions, and failed says of which
// questions that is so. There is only an error if there is no answer at all. With
// something missing in its answer, a pull request is never said to be ready to merge.
func (c *Client) Look(ctx context.Context, refs []Ref) (out [][]wire.PR, failed []bool, err error) {
	out, failed = make([][]wire.PR, len(refs)), slices.Repeat([]bool{true}, len(refs))
	var wrong error
	answered, times := false, 0
	// ask says whether it helps to ask more.
	var ask func(from, to, size int) bool
	ask = func(from, to, size int) bool {
		for end := from; from < to; from = end {
			n := size
			if !answered && times > 0 { // first see whether it answers anything
				n = fewer
			}
			end = min(from+n, to)
			got, err := c.look(ctx, refs[from:end])
			if err == nil {
				answered = true
				copy(out[from:end], got)
				clear(failed[from:end])
				continue
			}
			// All of the first group and one after that is enough to say that it is down.
			wrong, times = err, times+1
			if !errors.As(err, new(tooLate)) || !answered && times > perAsk/fewer+1 {
				return false
			}
			if end-from > fewer && !ask(from, end, fewer) {
				return false
			}
		}
		return true
	}
	ask(0, len(refs), perAsk)
	if !answered && wrong != nil {
		return nil, nil, wrong
	}
	return out, failed, nil
}

// tooLate is the error of a question that takes GitHub too long. That it is down
// looks the same.
type tooLate struct{ error }

func late(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return tooLate{err}
	}
	return err
}

const fields = `
fragment F on PullRequest {
  number title state isDraft reviewDecision mergeable
  repository { nameWithOwner }
  headRepositoryOwner { login }
  latestOpinionatedReviews(first: 50, writersOnly: true) { nodes { state } }
  commits(last: 1) { nodes { commit { oid statusCheckRollup { state contexts(first: 100) { totalCount nodes {
    __typename
    ... on CheckRun { name status conclusion startedAt checkSuite { workflowRun { event workflow { name } } } }
    ... on StatusContext { context state createdAt }
  } } } } } }
}`

// question writes the request. All that comes from a repository goes in as a
// variable, never as part of the question itself.
func question(refs []Ref) (string, map[string]any) {
	var names, body strings.Builder
	vars := map[string]any{}
	for i, r := range refs {
		owner, name, _ := strings.Cut(r.Repo, "/")
		vars[fmt.Sprint("o", i)], vars[fmt.Sprint("n", i)] = owner, name
		fmt.Fprintf(&names, "$o%d: String!, $n%d: String!, ", i, i)
		fmt.Fprintf(&body, "  r%d: repository(owner: $o%d, name: $n%d) { ", i, i, i)
		if r.Number > 0 {
			vars[fmt.Sprint("k", i)] = r.Number
			fmt.Fprintf(&names, "$k%d: Int!, ", i)
			fmt.Fprintf(&body, "pullRequest(number: $k%d) { ...F }", i)
		} else {
			vars[fmt.Sprint("b", i)] = r.Branch
			fmt.Fprintf(&names, "$b%d: String!, ", i)
			fmt.Fprintf(&body, "pullRequests(headRefName: $b%d, first: 10, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { ...F } }", i)
		}
		body.WriteString(" }\n")
	}
	return "query(" + strings.TrimSuffix(names.String(), ", ") + ") {\n" + body.String() + "}" + fields, vars
}

// MergeUnsure is the Merge of a PR about which GitHub does not know it now. It
// is not for the server: who asked keeps what it knew.
const MergeUnsure = "unsure"

type pull struct {
	Number         int
	Title          string
	State          string
	IsDraft        bool
	ReviewDecision string
	Mergeable      string
	Repository     struct{ NameWithOwner string }
	Head           struct{ Login string }                   `json:"headRepositoryOwner"`
	Reviews        struct{ Nodes []struct{ State string } } `json:"latestOpinionatedReviews"`
	Commits        struct {
		Nodes []struct {
			Commit struct {
				OID               string
				StatusCheckRollup struct {
					State    string
					Contexts struct {
						TotalCount int
						Nodes      []check
					}
				}
			}
		}
	}
}

// check is a CheckRun, such as those of GitHub Actions, or a StatusContext, which
// is how other services tell the same.
type check struct {
	Type       string `json:"__typename"`
	Name       string
	Status     string
	Conclusion string
	StartedAt  string
	CheckSuite struct {
		WorkflowRun struct {
			Event    string
			Workflow struct{ Name string }
		}
	}

	Context   string
	State     string
	CreatedAt string
}

// graphQL asks a question in GitHub's own language, and reads the answer.
func (c *Client) graphQL(ctx context.Context, query string, vars map[string]any, answer any) error {
	b, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := "https://" + Host
	if c.URL != "" {
		url = c.URL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/graphql", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "workmate")
	resp, err := c.do(http.DefaultClient, req)
	if err != nil {
		return late(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError {
		return tooLate{fmt.Errorf("GitHub: %s", resp.Status)}
	} else if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub: %s", resp.Status)
	}
	return late(json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(answer))
}

// trouble is an error that GitHub gives beside its answer. The path begins with the
// name of the question that it is about.
type trouble struct {
	Message string
	Path    []any
}

// about reports whether the answer to a question can miss something by this. One that
// does not say where it is can be about each of them.
func (t trouble) about(name string) bool { return len(t.Path) == 0 || t.Path[0] == name }

func (c *Client) look(ctx context.Context, refs []Ref) ([][]wire.PR, error) {
	var a struct {
		Data map[string]*struct {
			PullRequest  *pull
			PullRequests *struct{ Nodes []pull }
		}
		Errors []trouble
	}
	query, vars := question(refs)
	if err := c.graphQL(ctx, query, vars, &a); err != nil {
		return nil, err
	}
	if a.Data == nil {
		if len(a.Errors) > 0 {
			return nil, errors.New("GitHub: " + a.Errors[0].Message)
		}
		return nil, errors.New("GitHub gave no answer")
	}
	out := make([][]wire.PR, len(refs))
	for i, r := range refs {
		name := fmt.Sprint("r", i)
		part := slices.IndexFunc(a.Errors, func(t trouble) bool { return t.about(name) })
		if part >= 0 && r.Whole {
			return nil, &Partial{a.Errors[part].Message}
		}
		d := a.Data[name]
		switch {
		case d == nil:
		case r.Number > 0 && d.PullRequest != nil:
			out[i] = []wire.PR{d.PullRequest.row()}
		case d.PullRequests != nil:
			out[i] = []wire.PR{}
			for _, p := range d.PullRequests.Nodes {
				if slices.ContainsFunc(r.Owners, func(o string) bool { return strings.EqualFold(o, p.Head.Login) }) {
					out[i] = append(out[i], p.row())
				}
			}
		}
		for j := range out[i] {
			if part >= 0 && out[i][j].Merge == wire.MergeReady {
				out[i][j].Merge = MergeUnsure
			}
		}
	}
	return out, nil
}

func (p *pull) row() wire.PR {
	out := wire.PR{Repo: p.Repository.NameWithOwner, Number: p.Number, Title: p.Title, State: p.state(), Checks: p.checks(), Merge: p.merge()}
	if p.State == "OPEN" && len(p.Commits.Nodes) > 0 {
		last := p.Commits.Nodes[0].Commit
		out.Commit = last.OID
		out.Runs, out.More = runs(last.StatusCheckRollup.Contexts.Nodes)
		out.More += max(last.StatusCheckRollup.Contexts.TotalCount-len(last.StatusCheckRollup.Contexts.Nodes), 0)
	}
	return out
}

// merge says whether the pull request can be merged now.
func (p *pull) merge() string {
	switch {
	case p.State != "OPEN":
	case p.Mergeable == "CONFLICTING":
		return wire.MergeConflicts
	case p.Mergeable == "UNKNOWN":
		return MergeUnsure
	case p.Mergeable == "MERGEABLE" && p.checks() == wire.ChecksPassed && !p.IsDraft && p.ReviewDecision != "REVIEW_REQUIRED" && p.state() != wire.Changes:
		return wire.MergeReady
	}
	return ""
}

// order is that of the checks in the list: what needs attention comes first.
var order = []string{wire.ChecksFailed, wire.ChecksRunning, wire.ChecksWaiting, wire.ChecksPassed, wire.ChecksSkipped}

// runs gives the checks by name, and how many did not fit.
func runs(list []check) (out []wire.Check, more int) {
	type key struct{ name, workflow, event string }
	newest := map[key]check{}
	for _, c := range list {
		if c.Type == "StatusContext" {
			c.Name, c.StartedAt = c.Context, c.CreatedAt
		} else if c.Type != "CheckRun" {
			continue // GitHub gave nothing here, or something new
		}
		run := c.CheckSuite.WorkflowRun
		k := key{c.Name, run.Workflow.Name, run.Event}
		// One without a time did not begin yet. The times of GitHub sort as text.
		if was, twice := newest[k]; !twice || c.StartedAt == "" || was.StartedAt != "" && c.StartedAt >= was.StartedAt {
			newest[k] = c
		}
	}
	for _, c := range newest {
		out = append(out, wire.Check{Name: oneLine(c.Name), State: c.state()})
	}
	inorder.Sort(out, func(a, b wire.Check) int {
		return cmp.Or(slices.Index(order, a.State)-slices.Index(order, b.State), strings.Compare(a.Name, b.Name))
	})
	if len(out) > maxRuns {
		out, more = out[:maxRuns:maxRuns], len(out)-maxRuns
	}
	return out, more
}

func (c *check) state() string {
	how := c.Conclusion
	if c.Type == "StatusContext" {
		how = c.State
	} else if c.Status == "IN_PROGRESS" {
		return wire.ChecksRunning
	} else if c.Status != "COMPLETED" {
		return wire.ChecksWaiting
	}
	switch how {
	case "SUCCESS":
		return wire.ChecksPassed
	case "NEUTRAL", "SKIPPED":
		return wire.ChecksSkipped
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return wire.ChecksFailed
	case "PENDING", "EXPECTED":
		return wire.ChecksRunning
	}
	return wire.ChecksWaiting
}

// oneLine is the name of a check as it can be shown: whoever writes in the
// repository chose it.
func oneLine(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		} else if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name)), " ")
	if r := []rune(name); len(r) > maxName {
		return string(r[:maxName-1]) + "…"
	}
	return name
}

// checks says how the checks of the last commit are doing. Without checks, and
// after the end of a pull request, there is nothing to say.
func (p *pull) checks() string {
	if p.State != "OPEN" || len(p.Commits.Nodes) == 0 {
		return ""
	}
	switch p.Commits.Nodes[0].Commit.StatusCheckRollup.State {
	case "PENDING", "EXPECTED":
		return wire.ChecksRunning
	case "SUCCESS":
		return wire.ChecksPassed
	case "FAILURE", "ERROR":
		return wire.ChecksFailed
	}
	return ""
}

func (p *pull) state() string {
	switch {
	case p.State == "MERGED":
		return wire.Merged
	case p.State == "CLOSED":
		return wire.Closed
	case p.IsDraft:
		return wire.Draft
	case p.ReviewDecision == "CHANGES_REQUESTED":
		return wire.Changes
	case p.ReviewDecision == "APPROVED":
		return wire.Approved
	case p.ReviewDecision == "REVIEW_REQUIRED":
		return wire.Review
	}
	// Without a rule that asks for reviews GitHub draws no conclusion, so it is
	// drawn here: the last word of each reviewer who may write counts.
	state := wire.Review
	for _, r := range p.Reviews.Nodes {
		switch r.State {
		case "CHANGES_REQUESTED":
			return wire.Changes
		case "APPROVED":
			state = wire.Approved
		}
	}
	return state
}
