package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A coordinator lets a new lead take over by its name. Only its own tool has that, it goes with role
// lead and nothing else, and what the server does not know starts nothing.
func TestStartALeadThatTakesOver(t *testing.T) {
	has := func(role string) bool {
		for _, x := range roleTools(role) {
			if x.Name == "start_session" {
				_, is := x.Input["properties"].(map[string]any)["takes_over"]
				return is
			}
		}
		return false
	}
	if !has(wire.Coordinator) || has(wire.Lead) || has("") {
		t.Errorf("coordinator %v, lead %v, ordinary %v", has(wire.Coordinator), has(wire.Lead), has(""))
	}
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked []wire.SupervisorAsk
	code, says := http.StatusOK, ""
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		var q wire.SupervisorAsk
		json.NewDecoder(r.Body).Decode(&q)
		asked = append(asked, q)
		if code == 0 {
			return nil, errors.New("no answer")
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	const good = `{"task":"go on","title":"The hall","role":"lead","takes_over":" old "}`
	for _, x := range []struct {
		what, in string
		code     int
		says     string
		want     string
		ok       bool
		asks     string
	}{
		{"it goes", good, 200, `{"text":"Started as x."}`, "Started as x.", true, "takeover"},
		{"without a name", `{"task":"go on","title":"The hall","role":"lead","takes_over":" "}`, 200, `{"text":"Started as x."}`, "Started as x.", true, "manage"},
		{"without the role", `{"task":"go on","title":"The hall","takes_over":"old"}`, 200, `{"text":"Started as x."}`, "only a lead can take over", false, ""},
		{"an older server", good, 400, "there is no such session under this one\n", "The server is older", false, "takeover"},
		{"an even older one", good, 400, "unknown request\n", "The server is older", false, "takeover"},
		{"refused", good, 400, "that lead is still at work\n", "that lead is still at work", false, "takeover"},
		{"no answer", good, 0, "", "The server did not answer. It may have got this", false, "takeover"},
	} {
		asked, code, says = nil, x.code, x.says
		text, ok := a.supervise("s", "start_session", json.RawMessage(x.in))
		if ok != x.ok || !strings.HasPrefix(text, x.want) {
			t.Errorf("%s: %v %q", x.what, ok, text)
		}
		if x.asks == "" && len(asked) != 0 || x.asks != "" && (len(asked) != 1 || asked[0].Do != x.asks || asked[0].Text != "go on") {
			t.Errorf("%s: the server hears %+v", x.what, asked)
		}
		if x.asks == "takeover" && len(asked) == 1 && asked[0].To != "old" {
			t.Errorf("%s: from %q", x.what, asked[0].To)
		}
	}
}

// A lead may merge for the sessions that came along with a takeover too, and for no other. Both texts that
// it reads say so, as the server goes by.
func TestLeadHearsWhichSessionsItMergesFor(t *testing.T) {
	const which = "of a session that you started, or that came to you when you took over, "
	if !strings.Contains(roleNote(wire.Lead), which+"with merge_pull_request, and no other") {
		t.Error("the text on the role does not say it")
	}
	if text := ownMerging().Description; !strings.Contains(text, which+"and of no other") {
		t.Errorf("the tool does not say it: %s", text)
	}
}

// The text for a lead says when it builds itself and when it divides, and where a decision goes.
func TestLeadHearsWhenItBuildsItself(t *testing.T) {
	for _, x := range []string{"at most three tasks that touch the same part of the code", "build it yourself", "give each task to a session of its own, with start_session", "and not again in the plan"} {
		if !strings.Contains(leadNote, x) {
			t.Errorf("a lead does not hear %q", x)
		}
	}
	if strings.Contains(leadNote, "other sessions do the work") || strings.Contains(coordinatorNote, "build it yourself") {
		t.Error("the texts say two things, or a coordinator builds too")
	}
}
