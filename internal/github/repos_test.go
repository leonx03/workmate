package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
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
	got, more, err := c.Repos(t.Context())
	if err != nil || more || len(got) != 101 || got[100] != (Repo{Name: "me/2-0", Private: true}) {
		t.Errorf("%d %v %v", len(got), more, err)
	}
	c = client(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	if _, _, err := c.Repos(t.Context()); !errors.Is(err, ErrNoSignIn) {
		t.Error(err)
	}
}

func TestWhatARepositoryTells(t *testing.T) {
	const first = "/user/repos?sort=pushed&per_page=100&page=1"
	const full = `{"full_name":"shop/site","description":"The site","private":true,"archived":true,"fork":true,"pushed_at":"2026-03-04T05:06:07Z","size":2048,"permissions":{"admin":false,"push":true,"pull":true}}`
	all := Repo{Name: "shop/site", About: "The site", Private: true, Old: true, Fork: true, Pushed: 1772600767000, Size: 2048, Push: true}
	c, _ := pretend(t, map[string]string{
		"GET " + first:         `200 [` + full + `,{"full_name":"me/new","description":null,"private":false,"pushed_at":null,"size":0,"permissions":{"push":false,"pull":true}}]`,
		"GET /repos/shop/site": `200 ` + full,
	})
	if got, more, err := c.Repos(t.Context()); err != nil || more || !slices.Equal(got, []Repo{all, {Name: "me/new"}}) {
		t.Errorf("%+v %v %v", got, more, err)
	}
	if got, found, err := c.Find(t.Context(), "shop/site"); err != nil || !found || got != all {
		t.Errorf("%+v %v %v", got, found, err)
	}
}

func TestMoreThanAThousandRepositories(t *testing.T) {
	for have, want := range map[int]bool{999: false, 1000: false, 1001: true, 2500: true} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			list := []map[string]any{}
			for i := (page - 1) * per; i < min(page*per, have); i++ {
				list = append(list, map[string]any{"full_name": fmt.Sprintf("me/%d", i)})
			}
			json.NewEncoder(w).Encode(list)
		})
		if got, more, err := c.Repos(t.Context()); err != nil || more != want || len(got) != min(have, 1000) || got[len(got)-1].Name != fmt.Sprintf("me/%d", len(got)-1) {
			t.Errorf("%d: %d %v %v", have, len(got), more, err)
		}
	}
}
