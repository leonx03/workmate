// Package github reads how pull requests are doing.
package github

import (
	"bytes"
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

	"github.com/leonx03/workmate/internal/wire"
)

const (
	perAsk   = 40 // questions in one request
	tryAgain = 5 * time.Minute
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
}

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

// do sends a request with the sign-in. GitHub's own program refreshes that one
// from time to time, and then GitHub refuses the old one. So after a 401 the app
// looks for another one, once, and sends the request again with it. After
// anything else it does not: GitHub could have done it already.
func (c *Client) do(client *http.Client, req *http.Request) (*http.Response, error) {
	token, err := c.signIn(req.Context())
	if err != nil {
		return nil, err
	}
	again := req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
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
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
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
// GitHub could not tell, such as for a repository that this sign-in cannot see.
func (c *Client) Look(ctx context.Context, refs []Ref) ([][]wire.PR, error) {
	out := make([][]wire.PR, 0, len(refs))
	for part := range slices.Chunk(refs, perAsk) {
		got, err := c.look(ctx, part)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

const fields = `
fragment F on PullRequest {
  number title state isDraft reviewDecision
  repository { nameWithOwner }
  headRepositoryOwner { login }
  latestOpinionatedReviews(first: 50, writersOnly: true) { nodes { state } }
  commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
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

type pull struct {
	Number         int
	Title          string
	State          string
	IsDraft        bool
	ReviewDecision string
	Repository     struct{ NameWithOwner string }
	Head           struct{ Login string }                   `json:"headRepositoryOwner"`
	Reviews        struct{ Nodes []struct{ State string } } `json:"latestOpinionatedReviews"`
	Commits        struct {
		Nodes []struct {
			Commit struct{ StatusCheckRollup struct{ State string } }
		}
	}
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
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub: %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(answer)
}

func (c *Client) look(ctx context.Context, refs []Ref) ([][]wire.PR, error) {
	var a struct {
		Data map[string]*struct {
			PullRequest  *pull
			PullRequests *struct{ Nodes []pull }
		}
		Errors []struct{ Message string }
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
		d := a.Data[fmt.Sprint("r", i)]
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
	}
	return out, nil
}

func (p *pull) row() wire.PR {
	return wire.PR{Repo: p.Repository.NameWithOwner, Number: p.Number, Title: p.Title, State: p.state(), Checks: p.checks()}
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
