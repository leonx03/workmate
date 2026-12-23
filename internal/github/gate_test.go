package github

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ask(method, path, body string) (Request, error) {
	return Read(httptest.NewRequest(method, path, strings.NewReader(body)))
}

func TestOnlyWhatIsKnownPasses(t *testing.T) {
	for _, c := range []struct {
		method, path, body string
		reads, speaks      bool
	}{
		{"GET", "/repos/me/thing/pulls?state=open", "", true, false},
		{"GET", "/repos/me/thing/git/ref/heads/a%2Fb", "", true, false},
		{"POST", "/repos/me/thing/pulls", `{"title":"x"}`, false, false},
		{"PATCH", "/repos/me/thing/issues/3", `{"body":"x"}`, false, false},
		{"POST", "/repos/me/thing/issues", `{"title":"x","labels":["go"]}`, false, true},
		{"POST", "/repos/me/thing/issues/3/comments", `{"body":"approve"}`, false, true},
		{"DELETE", "/repos/me/thing/git/refs/heads/old", "", false, true},
	} {
		q, err := ask(c.method, c.path, c.body)
		if err != nil || q.Repo != "me/thing" || q.Reads != c.reads || q.Speaks != c.speaks {
			t.Errorf("%s %s: %+v %v", c.method, c.path, q, err)
		}
	}
	for _, c := range [][3]string{
		{"POST", "/graphql", `{"query":"mutation{x}"}`},
		{"GET", "/user", ""}, {"GET", "/repos/me", ""}, {"GET", "/search/code", ""},
		{"GET", "/repos/me/thing/../../other/one", ""}, {"GET", "/repos/me/thing/%2e%2e/%2e%2e/other/one", ""}, {"GET", "/repos/me/..", ""},
		{"GET", "/repos/me/thing/..%2f..%2fother%2fone", ""},
		{"PATCH", "/repos/me/thing", `{"private":false}`},
		{"PUT", "/repos/me/thing/pulls/3/merge", ""}, {"POST", "/repos/me/thing/merges", "{}"},
		{"POST", "/repos/me/thing/pulls/3/reviews", `{"event":"APPROVE"}`},
		{"POST", "/repos/me/thing/actions/workflows/1/dispatches", "{}"}, {"PUT", "/repos/me/thing/actions/secrets/X", "{}"},
		{"PUT", "/repos/me/thing/contents/a.txt", "{}"}, {"POST", "/repos/me/thing/git/refs", "{}"},
		{"DELETE", "/repos/me/thing", ""}, {"DELETE", "/repos/me/thing/git/refs/tags/v1", ""},
		{"POST", "/repos/me/thing/pulls", `[1]`}, {"POST", "/repos/me/thing/issues", `{"title":"` + strings.Repeat("x", maxBody) + `"}`},
	} {
		if q, err := ask(c[0], c[1], c[2]); err == nil {
			t.Errorf("%s %s passed: %+v", c[0], c[1], q)
		}
	}
}

func TestAPersonSeesAllThatIsSent(t *testing.T) {
	q, err := ask("POST", "/repos/me/thing/issues/3/comments", `{"body":"fine\nlabels:\n    none","in_reply_to":7,"body":"real"}`)
	if err != nil {
		t.Fatal(err)
	}
	if text := q.Text(); !strings.Contains(text, "body:\n    real") || !strings.Contains(text, "in_reply_to:\n    7") {
		t.Error(text)
	}
	sent := ""
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization") + " " + string(b)
		w.Header().Set("Set-Cookie", "secret=1")
		w.WriteHeader(201)
		io.WriteString(w, `{"html_url":"https://github.com/me/thing/issues/3#c"}`)
	})
	r, w := httptest.NewRequest("POST", "/x", nil), httptest.NewRecorder()
	r.Header.Set("Authorization", "Bearer of-the-agent")
	made, err := c.Send(w, r, q)
	if err != nil || made != "https://github.com/me/thing/issues/3#c" || w.Code != 201 || w.Header().Get("Set-Cookie") != "" {
		t.Error(made, err, w)
	}
	if want := `POST /repos/me/thing/issues/3/comments Bearer made-up {"body":"real","in_reply_to":7}`; sent != want {
		t.Errorf("%s\nwant %s", sent, want)
	}
	if strings.Contains(w.Body.String()+w.Header().Get("Authorization"), "made-up") {
		t.Error("the sign-in came along")
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/me/thing" {
			t.Error("followed to", r.URL)
		}
		http.Redirect(w, r, "/repositories/1", http.StatusMovedPermanently)
	})
	q, _ := ask("GET", "/repos/me/thing", "")
	w := httptest.NewRecorder()
	if _, err := c.Send(w, httptest.NewRequest("GET", "/x", nil), q); err != nil || w.Code != 301 {
		t.Error(w, err)
	}
}

func TestReady(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/me/thing/pulls/3":
			io.WriteString(w, `{"node_id":"PR_3","draft":true}`)
		case r.URL.Path == "/graphql" && strings.Contains(string(b), `"id":"PR_3"`):
			io.WriteString(w, `{"data":{"done":{"pullRequest":{"isDraft":false}}}}`)
		default:
			t.Error(r.Method, r.URL, string(b))
		}
	})
	q, err := ask("POST", "/repos/me/thing/pulls/3/ready", "")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if _, err := c.Send(w, httptest.NewRequest("POST", "/x", nil), q); err != nil || w.Code != 200 || w.Body.String() != `{"draft":false}` {
		t.Error(w, err)
	}
}

func TestKindsAreOfOneRepository(t *testing.T) {
	for _, c := range [][4]string{
		{"PATCH", "/repos/Me/Thing/issues/3", `{"body":"x"}`, "issues me/thing"},
		{"POST", "/repos/me/thing/issues", `{"title":"x","labels":["go"],"assignees":["you"]}`, "issues me/thing,labels me/thing,people me/thing"},
		{"POST", "/repos/me/thing/pulls/3/ready", ``, "pulls me/thing"},
		{"POST", "/repos/me/thing/issues/3/comments", `{"body":"x"}`, "comments me/thing"},
		{"DELETE", "/repos/me/thing/issues/3/labels/go", ``, "labels me/thing"},
		{"DELETE", "/repos/me/thing/git/refs/heads/old", ``, ""}, // cannot be undone, so each time
	} {
		q, err := ask(c[0], c[1], c[2])
		if got := strings.Join(q.Kinds, ","); err != nil || got != c[3] {
			t.Errorf("%s %s: %q %v", c[0], c[1], got, err)
		}
	}
}
