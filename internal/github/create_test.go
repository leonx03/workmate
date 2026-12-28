package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// answers stands in for GitHub, without a port: a text for each question.
type answers struct {
	t    *testing.T
	list map[string]string // "GET /user" to "200 {...}"
	head map[string]string // of each answer that is a no
	sent []string
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	what := r.Method + " " + r.URL.RequestURI()
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		a.sent = append(a.sent, what+" "+string(b))
	}
	text, ok := a.list[what]
	if !ok {
		a.t.Errorf("it asks %s", what)
		text = "500 {}"
	}
	if text == "" {
		return nil, errors.New("no connection")
	}
	code, _ := strconv.Atoi(text[:3])
	h := http.Header{}
	for k, v := range a.head {
		if code >= 400 {
			h.Set(k, v)
		}
	}
	return &http.Response{StatusCode: code, Status: text[:3], Body: io.NopCloser(strings.NewReader(text[4:])), Header: h, Request: r}, nil
}

func pretend(t *testing.T, list map[string]string) (*Client, *answers) {
	a := &answers{t: t, list: list}
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = a
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	return &Client{URL: "https://github.example", Token: func(context.Context) (string, error) { return "made-up", nil }}, a
}

const ofMe = "/user/repos?sort=pushed&per_page=100"

func TestOwners(t *testing.T) {
	for name, x := range map[string]struct {
		list map[string]string
		want []Owner
		err  error
	}{
		"organisations": {map[string]string{"GET /user": `200 {"login":"me"}`, "GET /user/orgs?per_page=100": `200 [{"login":"shop"},{"login":"studio"}]`}, []Owner{{"me", false}, {"shop", true}, {"studio", true}}, nil},
		"not allowed to see them": {map[string]string{"GET /user": `200 {"login":"me"}`, "GET /user/orgs?per_page=100": `403 {"message":"You need read:org"}`,
			"GET " + ofMe: `200 [{"owner":{"login":"Me","type":"User"}},{"owner":{"login":"friend","type":"User"}},{"owner":{"login":"shop","type":"Organization"}},{"owner":{"login":"Shop","type":"Organization"}}]`}, []Owner{{"me", false}, {"shop", true}}, nil},
		"nothing at all": {map[string]string{"GET /user": `200 {"login":"me"}`, "GET /user/orgs?per_page=100": `200 []`, "GET " + ofMe: "500 {}"}, []Owner{{"me", false}}, nil},
		"offline":        {map[string]string{"GET /user": ""}, nil, ErrUnreachable},
	} {
		c, _ := pretend(t, x.list)
		if got, err := c.Owners(t.Context()); !slices.Equal(got, x.want) || !errors.Is(err, x.err) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestCreate(t *testing.T) {
	const mine, org = "POST /user/repos", "POST /orgs/shop/repos"
	for name, x := range map[string]struct {
		owner, repo   string
		private       bool
		where, answer string
		err           string // empty: it is made
	}{
		"private":            {"me", "x", true, mine, `201 {"full_name":"me/x","private":true}`, ""},
		"public":             {"ME", "x", false, mine, `201 {"full_name":"me/x","private":false}`, ""},
		"an organisation":    {"shop", "x", true, org, `201 {"full_name":"shop/x","private":true}`, ""},
		"it exists":          {"me", "x", true, mine, `422 {"message":"Repository creation failed.","errors":[{"message":"name already exists on this account"}]}`, ErrExists.Error()},
		"not allowed":        {"shop", "x", true, org, `403 {"message":"no"}`, ErrNotAllowed.Error()},
		"no such owner":      {"shop", "x", true, org, `404 {"message":"Not Found"}`, ErrNotAllowed.Error()},
		"offline":            {"shop", "x", true, org, "", ErrUnreachable.Error()},
		"it became public":   {"me", "x", true, mine, `201 {"full_name":"me/x","private":false}`, "private"},
		"it does not say":    {"me", "x", true, mine, `201 {"full_name":"me/x"}`, "private"},
		"another name":       {"me", "x", true, mine, `201 {"full_name":"me/x-1","private":true}`, "not what was asked"},
		"a name that is not": {"me", "a b", true, "", "", "a name on GitHub"},
		"a way out":          {"me/../x", "y", true, "", "", "a name on GitHub"},
	} {
		c, a := pretend(t, map[string]string{"GET /user": `200 {"login":"me"}`, x.where: x.answer})
		got, err := c.Create(t.Context(), x.owner, x.repo, x.private)
		if x.err == "" && (err != nil || got.Private != x.private) || x.err != "" && (err == nil || !strings.Contains(err.Error(), x.err)) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
		if x.where == "" {
			continue
		}
		// GitHub makes it public if this is left out.
		var q map[string]any
		_, body, _ := strings.Cut(strings.TrimPrefix(a.sent[0], x.where), " ")
		if json.Unmarshal([]byte(body), &q); q["private"] != x.private || q["name"] != x.repo {
			t.Errorf("%s: it sent %s", name, a.sent)
		}
	}
}

// A no can also mean that GitHub wants to wait, or that an organisation wants a
// single sign-on. Then a person may well make one there.
func TestWhyGitHubRefuses(t *testing.T) {
	const no = `403 {"message":"no"}`
	at := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	soon := func(u time.Time) bool { d := time.Until(u); return d > 50*time.Second && d <= time.Minute }
	never := func(u time.Time) bool { return u.IsZero() }
	for name, x := range map[string]struct {
		answer string
		head   map[string]string
		limit  func(until time.Time) bool
		org    string // of the single sign-on
	}{
		"wait a minute":            {no, map[string]string{"Retry-After": "60"}, soon, ""},
		"wait, by another code":    {`429 {}`, map[string]string{"Retry-After": "60"}, soon, ""},
		"all requests are used":    {no, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(at.Unix(), 10)}, at.Equal, ""},
		"without a time":           {no, map[string]string{"X-RateLimit-Remaining": "0"}, never, ""},
		"a time that is none":      {no, map[string]string{"Retry-After": "later"}, never, ""},
		"only the code":            {`429 {}`, nil, never, ""},
		"only the words":           {`403 {"message":"You have exceeded a secondary rate limit"}`, map[string]string{"X-RateLimit-Remaining": "4000", "X-RateLimit-Reset": "1"}, never, ""},
		"a single sign-on":         {no, map[string]string{"X-GitHub-SSO": "required; url=https://github.com/orgs/the-shop/sso?authorization_request=made-up", "X-RateLimit-Remaining": "4000"}, nil, "the-shop"},
		"a sign-on without a name": {no, map[string]string{"X-GitHub-SSO": "required"}, nil, "an organisation"},
		"a real no":                {no, map[string]string{"X-RateLimit-Remaining": "4000", "X-RateLimit-Reset": "1"}, nil, ""},
	} {
		c, a := pretend(t, map[string]string{"GET /user": `200 {"login":"me"}`, "POST /orgs/shop/repos": x.answer, "GET /repos/shop/x": x.answer, "GET /user/repos?sort=pushed&per_page=100&page=1": x.answer})
		a.head = x.head
		_, made := c.Create(t.Context(), "shop", "x", true)
		_, found, looked := c.Find(t.Context(), "shop/x")
		_, _, listed := c.Repos(t.Context())
		if found {
			t.Errorf("%s: it is there", name)
		}
		for what, err := range map[string]error{"making": made, "looking": looked, "the list": listed} {
			l, s := (*Limited)(nil), (*SignOn)(nil)
			switch {
			case x.limit != nil:
				if !errors.As(err, &l) || !x.limit(l.Until) {
					t.Errorf("%s, %s: %v %+v", name, what, err, l)
				}
			case x.org != "":
				if !errors.As(err, &s) || !strings.Contains(err.Error(), x.org) || strings.Contains(err.Error(), "made-up") {
					t.Errorf("%s, %s: %v", name, what, err)
				}
			case errors.As(err, &l) || errors.As(err, &s) || (what == "making") != errors.Is(err, ErrNotAllowed) || err == nil:
				t.Errorf("%s, %s: %v", name, what, err)
			}
		}
	}
}

func TestFind(t *testing.T) {
	c, a := pretend(t, map[string]string{"GET /repos/me/x": `200 {"full_name":"Me/x","private":true}`, "GET /repos/me/gone": `404 {}`, "GET /repos/me/old": `200 {"full_name":"me/new"}`, "GET /repos/me/off": ""})
	if r, found, err := c.Find(t.Context(), "me/x"); !found || err != nil || !r.Private {
		t.Error(r, found, err)
	}
	for _, n := range []string{"me/gone", "me/old"} {
		if _, found, err := c.Find(t.Context(), n); found || err != nil {
			t.Error(n, found, err)
		}
	}
	if _, _, err := c.Find(t.Context(), "me/off"); err != ErrUnreachable {
		t.Error(err)
	}
	if len(a.sent) > 0 {
		t.Error("looking changes something", a.sent)
	}
}

func TestLookAgainForASignIn(t *testing.T) {
	token := ""
	c := &Client{Token: func(context.Context) (string, error) { return token, nil }}
	if c.SignedIn(t.Context()) {
		t.Fatal("the test proves nothing")
	}
	token = "made-up"
	if c.SignedIn(t.Context()) {
		t.Error("it looks each time")
	}
	c.Again()
	if !c.SignedIn(t.Context()) {
		t.Error("it did not look again")
	}
}

// GitHub can leave something out and say that beside the rest. What a merge goes by is
// then no answer. What only shows it keeps the rest, but not that it is ready.
func TestAnAnswerWithErrors(t *testing.T) {
	const pull = `{"pullRequest":{"number":7,"state":"OPEN","mergeable":"MERGEABLE","commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":{"state":"SUCCESS"}}}]}}}`
	for _, x := range []struct {
		what, errors string
		hit          bool // the first question; the second is never whole
	}{
		{"none", ``, false},
		{"an empty list", `"errors":[],`, false},
		{"about the other one", `"errors":[{"message":"no reviews","path":["r1","pullRequest"]}],`, false},
		{"about this one", `"errors":[{"message":"no reviews","path":["r0","pullRequest","commits","nodes",0]}],`, true},
		{"about nothing by name", `"errors":[{"message":"no reviews"}],`, true},
	} {
		c, _ := pretend(t, map[string]string{"POST /graphql": `200 {` + x.errors + `"data":{"r0":` + pull + `,"r1":` + pull + `}}`})
		refs := []Ref{{Repo: "me/thing", Number: 7}, {Repo: "me/other", Number: 7}}
		got, failed, err := c.Look(t.Context(), refs)
		want := wire.MergeReady
		if x.hit {
			want = MergeUnsure
		}
		if err != nil || failed[0] || len(got[0]) != 1 || got[0][0].Merge != want || got[0][0].Checks != wire.ChecksPassed {
			t.Errorf("%s: %+v %v", x.what, got, err)
		}
		refs[0].Whole = true
		_, _, err = c.Look(t.Context(), refs)
		if part := (*Partial)(nil); errors.As(err, &part) != x.hit || x.hit && part.Text != "no reviews" {
			t.Errorf("%s, for a merge: %v", x.what, err)
		}
	}
}
