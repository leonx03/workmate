package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/kinds"
)

// Host is where a program asks GitHub something.
const Host = "api.github.com"

// Request is what an agent asks of GitHub. It passes only if the app knows
// what it does.
type Request struct {
	Repo  string // owner/name
	Reads bool
	// Speaks says that this tells others something as if you said it, or cannot
	// be undone. A person decides that, whatever the right to push.
	Speaks bool
	Does   string // in words
	// Kinds are what a person could approve at once for a next time. If it is
	// empty, this is asked each time.
	Kinds []string

	method, path, query string
	body                map[string]any
}

const (
	maxBody = 1 << 20

	// GitHub has no address for this one, so Workmate makes it.
	ready = `/pulls/\d+/ready`
)

var (
	inRepo = regexp.MustCompile(`^/repos/([A-Za-z0-9-]+/[\w.-]+)(/[\w.,~%@+:=/-]*)?$`)

	// Everything that is not in this list is refused: settings, secrets,
	// workflows, releases, merging and approving, and what GitHub adds later.
	writes = []struct {
		method, path, does string
		speaks             bool
		kind               string
	}{
		{"POST", `/pulls`, "open a pull request", false, kinds.Pulls},
		{"PATCH", `/pulls/\d+`, "change a pull request", false, kinds.Pulls},
		{"POST", ready, "mark a pull request as ready for review", false, kinds.Pulls},
		{"POST", `/issues`, "open an issue", false, kinds.Issues},
		{"PATCH", `/issues/\d+`, "change an issue", false, kinds.Issues},
		{"POST", `/issues/\d+/sub_issues`, "put an issue under another one", false, kinds.Issues},
		{"POST", `/issues/\d+/assignees`, "assign someone", true, kinds.People},
		{"POST", `/pulls/\d+/requested_reviewers`, "ask for a review", true, kinds.People},
		{"POST", `/issues/\d+/comments`, "write a comment", true, kinds.Comments},
		{"POST", `/pulls/\d+/comments/\d+/replies`, "answer a comment", true, kinds.Comments},
		{"POST", `/labels`, "make a label", false, kinds.Labels},
		{"POST", `/issues/\d+/labels`, "put a label on", true, kinds.Labels},
		{"DELETE", `/issues/\d+/labels/[^/]+`, "take a label off", true, kinds.Labels},
		{"DELETE", `/git/refs/heads/.+`, "delete a branch", true, ""},
	}
)

func init() {
	for i := range writes {
		writes[i].path = "^" + writes[i].path + "$"
	}
}

// Read works out what a request does. The error is for the agent.
func Read(r *http.Request) (Request, error) {
	path := r.URL.EscapedPath()
	m := inRepo.FindStringSubmatch(path)
	if m == nil || strings.HasPrefix(path, "/graphql") {
		return Request{}, fmt.Errorf("only the REST API of a repository can be used here, as in: gh api repos/OWNER/NAME/pulls")
	}
	for _, s := range strings.Split(r.URL.Path, "/")[1:] {
		if s == "." || s == ".." {
			return Request{}, fmt.Errorf("this path is not allowed")
		}
	}
	q := Request{Repo: m[1], method: r.Method, path: path, query: r.URL.RawQuery}
	if r.Method == http.MethodGet {
		q.Reads, q.Does = true, "read"
		return q, nil
	}
	for _, w := range writes {
		if w.method != r.Method || !regexp.MustCompile(w.path).MatchString(m[2]) {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || len(b) > maxBody {
			return Request{}, fmt.Errorf("this is too much at once")
		}
		// What a person gets to see is made from the same values that are sent.
		if len(bytes.TrimSpace(b)) > 0 {
			d := json.NewDecoder(bytes.NewReader(b))
			d.UseNumber()
			if err := d.Decode(&q.body); err != nil {
				return Request{}, fmt.Errorf("the body has to be a JSON object")
			}
		}
		q.Does, q.Speaks = w.does, w.speaks
		_, labels := q.body["labels"]
		if labels { // some start work elsewhere
			q.Speaks = true
		}
		if w.kind != "" {
			_, one := q.body["assignee"]
			_, more := q.body["assignees"]
			q.Kinds = []string{w.kind}
			if labels {
				q.Kinds = append(q.Kinds, kinds.Labels)
			}
			if one || more {
				q.Kinds = append(q.Kinds, kinds.People)
			}
			for i := range q.Kinds {
				q.Kinds[i] += strings.ToLower(q.Repo)
			}
			slices.Sort(q.Kinds)
			q.Kinds = slices.Compact(q.Kinds)
		}
		return q, nil
	}
	return Request{}, fmt.Errorf("%s %s is not something that a session can do at GitHub", r.Method, m[2])
}

// Text shows a person all that is sent.
func (q Request) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s in %s\n%s %s", q.Does, q.Repo, q.method, q.path)
	if q.query != "" {
		b.WriteString("?" + q.query)
	}
	for _, k := range slices.Sorted(maps.Keys(q.body)) {
		v, ok := q.body[k].(string)
		if !ok {
			j, _ := json.Marshal(q.body[k])
			v = string(j)
		}
		key, _ := json.Marshal(k)
		fmt.Fprintf(&b, "\n\n%s:\n    %s", strings.Trim(string(key), `"`), strings.ReplaceAll(v, "\n", "\n    "))
	}
	return b.String()
}

// passed are the headers of an answer that an agent gets.
var passed = []string{"Content-Type", "Link", "Location", "Etag", "Retry-After", "X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset", "X-Github-Request-Id"}

// Send does a request with the sign-in of this computer, and passes the answer
// on. It returns the address of what was made, if anything was.
func (c *Client) Send(w http.ResponseWriter, r *http.Request, q Request) (string, error) {
	if strings.HasSuffix(q.path, "/ready") && !q.Reads {
		return "", c.ready(w, r, q)
	}
	token, err := c.signIn(r.Context())
	if err != nil {
		return "", err
	}
	base := "https://" + Host
	if c.URL != "" {
		base = c.URL
	}
	var body io.Reader
	if q.body != nil {
		b, err := json.Marshal(q.body)
		if err != nil {
			return "", err
		}
		body = bytes.NewReader(b)
	}
	url := base + q.path
	if q.query != "" {
		url += "?" + q.query
	}
	req, err := http.NewRequestWithContext(r.Context(), q.method, url, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "workmate")
	req.Header.Set("Accept", "application/vnd.github+json")
	if a := r.Header.Get("Accept"); strings.HasPrefix(a, "application/vnd.github") {
		req.Header.Set("Accept", a)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Not further than GitHub itself: a repository that moved could be one that
	// this session may not see.
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		c.refused(token)
		return "", ErrNoSignIn
	}
	for _, h := range passed {
		if v := resp.Header.Values(h); len(v) > 0 {
			w.Header()[h] = v
		}
	}
	w.WriteHeader(resp.StatusCode)
	var start bytes.Buffer
	io.Copy(w, io.TeeReader(resp.Body, &capped{&start}))
	var made struct {
		URL string `json:"html_url"`
	}
	if !q.Reads && resp.StatusCode == http.StatusCreated {
		json.Unmarshal(start.Bytes(), &made)
	}
	return made.URL, nil
}

// ready takes a pull request out of draft.
func (c *Client) ready(w http.ResponseWriter, r *http.Request, q Request) error {
	at := kept{head: http.Header{}}
	q.path, q.method, q.Reads, q.body = strings.TrimSuffix(q.path, "/ready"), http.MethodGet, true, nil
	if _, err := c.Send(&at, r, q); err != nil {
		return err
	}
	var pull struct {
		ID string `json:"node_id"`
	}
	if json.Unmarshal(at.Bytes(), &pull); at.code != http.StatusOK || pull.ID == "" {
		return fmt.Errorf("GitHub does not show this pull request")
	}
	var a struct {
		Data struct {
			Done *struct{ PullRequest struct{ IsDraft bool } }
		}
	}
	err := c.graphQL(r.Context(), "mutation($id: ID!) { done: markPullRequestReadyForReview(input: {pullRequestId: $id}) { pullRequest { isDraft } } }", map[string]any{"id": pull.ID}, &a)
	if err != nil {
		return err
	}
	if a.Data.Done == nil || a.Data.Done.PullRequest.IsDraft {
		return fmt.Errorf("GitHub did not mark it as ready")
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = io.WriteString(w, `{"draft":false}`)
	return err
}

// kept is an answer that goes no further.
type kept struct {
	bytes.Buffer
	head http.Header
	code int
}

func (k *kept) Header() http.Header  { return k.head }
func (k *kept) WriteHeader(code int) { k.code = code }

// capped keeps no more than an answer about one thing.
type capped struct{ *bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if c.Len() < maxBody {
		c.Buffer.Write(p)
	}
	return len(p), nil
}
