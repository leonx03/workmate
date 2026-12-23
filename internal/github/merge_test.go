package github

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMerge(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			SHA    string `json:"sha"`
			Method string `json:"merge_method"`
		}
		json.NewDecoder(r.Body).Decode(&q)
		switch {
		case r.Header.Get("Authorization") != "Bearer made-up":
			t.Error("without the sign-in")
		case r.Method == "GET" && r.URL.Path == "/repos/me/thing/pulls/3":
			w.Write([]byte(`{"title":"Mine","state":"open","head":{"ref":"work","sha":"new"},"base":{"ref":"main","sha":"moves"}}`))
		case r.Method == "PUT" && r.URL.Path == "/repos/me/thing/pulls/3/merge" && q.SHA == "new" && q.Method == "squash":
			w.Write([]byte(`{"merged":true}`))
		default:
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message":"Head branch was modified"}`))
		}
	})
	p, err := c.Pull(t.Context(), "me/thing", 3)
	if err != nil || p.Head.SHA != "new" || p.Base != (End{Ref: "main"}) || p.State != "open" {
		t.Fatalf("%+v %v", p, err)
	}
	if err := c.Merge(t.Context(), "me/thing", 3, "old", "squash"); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Errorf("commits that nobody saw: %v", err)
	}
	if err := c.Merge(t.Context(), "me/thing", 3, p.Head.SHA, "squash"); err != nil {
		t.Error(err)
	}
}
