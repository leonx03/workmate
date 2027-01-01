package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/wire"
)

// A Stop can come while a merge is being asked: while the question is open, and while GitHub is looked
// at for the last time. The server knows of it first, so it has the last word.
func TestAStopWhileAMergeIsAsked(t *testing.T) {
	was := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = was })
	for _, when := range []string{"no Stop", "while the question is open", "at the last look"} {
		a, dir := hasAll(t)
		a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct, Role: wire.Lead} })
		let(t, a, all(dir, "o")...)
		stopped, looks, merged := false, 0, 0
		answer := trip(func(r *http.Request) (*http.Response, error) {
			code, says := http.StatusOK, `{}`
			switch {
			case r.URL.Path == "/api/app/lead":
				b, _ := json.Marshal(wire.SupervisorAnswer{Folder: dir})
				if says = string(b); stopped {
					code, says = http.StatusBadRequest, "this session was stopped"
				}
			case r.Method == http.MethodPut && r.URL.Path == "/repos/me/shop/pulls/7/merge":
				merged++
				says = `{"merged":true}`
			case r.URL.Path == "/repos/me/shop/pulls/7":
				looks++
				stopped = stopped || looks == 2 && when == "at the last look"
				says = `{"title":"x","state":"open","head":{"ref":"x","sha":"abc"},"base":{"ref":"main"}}`
			}
			return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
		})
		http.DefaultClient.Transport = answer // the way to GitHub
		a.opt.Client.Transport = answer
		a.keep(func(c *Config) { c.Server = "server" })
		a.opt.GitHub = &github.Client{URL: "http://github.test", Token: func(context.Context) (string, error) { return "x", nil }}
		a.lands.ask = func(string, wire.Event) (agent.Said, bool) {
			stopped = when == "while the question is open"
			return agent.Said{OK: true}, true
		}
		text, ok := a.merge("s", json.RawMessage(`{"repo":"me/shop","number":7}`))
		if goes := when == "no Stop"; ok != goes || (merged == 1) != goes || !goes && !strings.Contains(text, "was stopped") {
			t.Errorf("%s: %s, merged %d", when, text, merged)
		}
	}
}
