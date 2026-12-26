package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// answers stands in for GitHub, without a port: a text for each question.
type answers struct {
	t    *testing.T
	list map[string]string // "GET /user" to "200 {...}"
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
	code := map[string]int{"200": 200, "201": 201, "403": 403, "404": 404, "422": 422, "500": 500}[text[:3]]
	return &http.Response{StatusCode: code, Status: text[:3], Body: io.NopCloser(strings.NewReader(text[4:])), Header: http.Header{}, Request: r}, nil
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
