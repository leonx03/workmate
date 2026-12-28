package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAim(t *testing.T) {
	const use = `{"content":[{"type":"thinking","thinking":"hm"},{"type":"tool_use","name":"use_desktop","input":`
	for name, c := range map[string]struct {
		code   int
		answer string
		want   []Spot
		silent bool // nothing is known of the model
	}{
		"after thinking":  {200, use + `{"steps":[{"do":"click","x":1.5,"y":0},{"do":"click","x":3,"y":4}]}}]}`, []Spot{{1.5, 0}, {3, 4}}, false},
		"only words":      {200, `{"content":[{"type":"text","text":"I see them"}]}`, nil, false},
		"too few":         {200, use + `{"steps":[{"do":"click","x":1,"y":2}]}}]}`, nil, false},
		"no number":       {200, use + `{"steps":[{"x":"left","y":2},{"x":3,"y":4}]}}]}`, nil, false},
		"half a place":    {200, use + `{"steps":[{"x":1},{"x":3,"y":4}]}}]}`, nil, false},
		"no JSON":         {200, `<html>`, nil, false},
		"a server's no":   {500, `the key is a-secret`, nil, true},
		"the wrong key":   {401, `a-secret is wrong`, nil, true},
		"an empty answer": {200, ``, nil, false},
	} {
		var got, key, path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got, key, path = string(b), r.Header.Get("Authorization"), r.URL.Path
			w.WriteHeader(c.code)
			io.WriteString(w, c.answer)
		}))
		spots, err := Aim(t.Context(), Account{URL: srv.URL + "/", Key: "a-secret"}, "own", []byte("jpg"), []string{"Copy", "Save"}, "Point so.")
		srv.Close()
		if !slices.Equal(spots, c.want) || (err == nil) != (c.want != nil) || errors.Is(err, ErrNoAnswer) != c.silent {
			t.Errorf("%s: %v %v", name, spots, err)
		}
		if err != nil && strings.Contains(err.Error(), "a-secret") {
			t.Errorf("%s: the key is in %v", name, err)
		}
		if key != "Bearer a-secret" || path != "/v1/messages" || strings.Count(got, "Point so.") != 2 || !strings.Contains(got, "Copy, Save") || !strings.Contains(got, `"data":"anBn"`) {
			t.Errorf("%s: %s %s", name, path, got)
		}
	}
}

func TestAimWithoutAnAnswerInTime(t *testing.T) {
	end := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-end }))
	defer srv.Close()
	defer close(end)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := Aim(ctx, Account{URL: srv.URL}, "own", nil, []string{"Copy"}, ""); !errors.Is(err, ErrNoAnswer) {
		t.Error(err)
	}
}
