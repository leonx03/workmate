package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestRepos(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/repos" || r.Header.Get("Authorization") != "Bearer made-up" {
			t.Errorf("%s", r.URL)
		}
		list := []map[string]any{}
		n := 100
		if r.URL.Query().Get("page") == "2" {
			n = 1
		}
		for i := range n {
			list = append(list, map[string]any{"full_name": fmt.Sprintf("me/%s-%d", r.URL.Query().Get("page"), i), "private": true, "description": nil})
		}
		json.NewEncoder(w).Encode(list)
	})
	got, err := c.Repos(t.Context())
	if err != nil || len(got) != 101 || got[100] != (Repo{Name: "me/2-0", Private: true}) {
		t.Errorf("%d %v", len(got), err)
	}
	c = client(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	if _, err := c.Repos(t.Context()); !errors.Is(err, ErrNoSignIn) {
		t.Error(err)
	}
}
