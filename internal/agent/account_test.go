package agent

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestReadClaude(t *testing.T) {
	var a wire.Account
	if !readClaude([]byte(`{"type":"control_response","response":{"request_id":"get_usage","response":{"subscription_type":"team",`+
		`"rate_limits":{"seven_day":{"utilization":12.5,"resets_at":"2030-01-05T00:00:00Z"},"five_hour":{"utilization":40,"resets_at":null},"seven_day_other":null,"note":"x"}}}}`), &a) ||
		a.Plan != "team" || len(a.Limits) != 2 || a.Limits[0].Name != "five_hour" || a.Limits[0].Used != 40 || a.Limits[1].Resets == "" {
		t.Fatal(a)
	}
	if !readClaude([]byte(`{"type":"control_response","response":{"request_id":"initialize","response":{"models":[{"value":"default","displayName":"Default"},{"value":"opus","displayName":"Opus","resolvedModel":"claude-opus-9-1","supportedEffortLevels":["low","high"]}]}}}`), &a) ||
		len(a.Models) != 1+len(olderClaude) || !reflect.DeepEqual(a.Models[0], wire.Model{ID: "opus", Name: "Opus 9.1", Real: "claude-opus-9-1", Efforts: []string{"low", "high"}}) {
		t.Fatal(a)
	}
	var none wire.Account
	if !readClaude([]byte(`{"type":"control_response","response":{"request_id":"get_usage","response":{"subscription_type":null,"rate_limits":null}}}`), &none) || len(none.Limits) != 0 {
		t.Fatal("an account without limits: ", none)
	}
	if readClaude([]byte("some warning"), &none) {
		t.Fatal("a warning passed for an answer")
	}
}

func TestReadCodex(t *testing.T) {
	var a wire.Account
	for _, l := range []string{
		`{"id":"account","result":{"account":{"type":"chatgpt","planType":"plus"},"requiresOpenaiAuth":true}}`,
		`{"id":"models","result":{"data":[{"model":"m-1","displayName":"M 1","hidden":false,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"medium"}],"defaultReasoningEffort":"medium","inputModalities":["text"]},{"model":"m-0","displayName":"M 0","hidden":true}]}}`,
		`{"id":"limits","result":{"rateLimits":{"primary":{"usedPercent":31,"windowDurationMins":300,"resetsAt":1900000000},"secondary":null}}}`,
	} {
		if !readCodex([]byte(l), &a) {
			t.Fatal(l)
		}
	}
	if !a.SignedIn || a.Plan != "plus" || len(a.Models) != 1 || !reflect.DeepEqual(a.Models[0], wire.Model{ID: "m-1", Name: "M 1", Efforts: []string{"low", "medium"}, Effort: "medium", Images: wire.No}) || len(a.Limits) != 1 || a.Limits[0] != (wire.Limit{Name: "five_hour", Used: 31, Resets: "2030-03-17T17:46:40Z"}) {
		t.Fatalf("%+v", a)
	}
	var out wire.Account
	readCodex([]byte(`{"id":"account","result":{"account":null,"requiresOpenaiAuth":true}}`), &out)
	readCodex([]byte(`{"id":"limits","error":{"message":"sign in"}}`), &out)
	if out.SignedIn || len(out.Limits) != 0 {
		t.Fatalf("%+v", out)
	}
}

// Which model works if nobody names one, by the name that the rights know it by.
func TestTheUsualModel(t *testing.T) {
	claude := func(real, more string) string {
		return `{"type":"control_response","response":{"request_id":"initialize","response":{"models":[{"value":"default","displayName":"Default"` + real + `},` +
			`{"value":"opus","displayName":"Opus","resolvedModel":"claude-opus-9-1"}` + more + `]}}}`
	}
	for line, want := range map[string]string{
		claude(`,"resolvedModel":"claude-opus-9-1"`, ""):                       "claude-opus-9-1",
		claude(`,"resolvedModel":"claude-opus-9-1[1m]"`, ""):                   "", // that is another one, and none in the list
		claude(`,"resolvedModel":"claude-odd-1"`, `,{"value":"claude-odd-1"}`): "claude-odd-1",
		claude(`,"resolvedModel":"claude-opus-4-6"`, ""):                       "claude-opus-4-6", // an older one
		claude("", ""): "",
		claude("", `,{"value":"","displayName":"Without a name"}`): "",
	} {
		var a wire.Account
		if !readClaude([]byte(line), &a) || a.Usual != want || slices.ContainsFunc(a.Models, func(m wire.Model) bool { return m.ID == "default" }) {
			t.Errorf("%q, and not %q: %s", a.Usual, want, line)
		}
	}
	for line, want := range map[string]string{
		`{"id":"models","result":{"data":[{"model":"m-2"},{"model":"m-1","isDefault":true}]}}`:               "m-1",
		`{"id":"models","result":{"data":[{"model":"m-2"},{"model":"m-1","isDefault":true,"hidden":true}]}}`: "",
		`{"id":"models","result":{"data":[{"model":"m-2"}]}}`:                                                "",
	} {
		var a wire.Account
		if !readCodex([]byte(line), &a) || a.Usual != want {
			t.Errorf("%q, and not %q: %s", a.Usual, want, line)
		}
	}
}

func TestOlder(t *testing.T) {
	list := func(all []wire.Model) (now, older []string) {
		for _, m := range all {
			if m.Older {
				older = append(older, m.Name)
			} else {
				now = append(now, m.Name)
			}
		}
		return now, older
	}
	var a wire.Account
	readClaude([]byte(`{"type":"control_response","response":{"request_id":"initialize","response":{"models":[{"value":"opus","displayName":"Opus","resolvedModel":"claude-opus-5-5"},{"value":"fable","displayName":"Fable","resolvedModel":"claude-fable-5-2"},{"value":"claude-fable-5-1","displayName":"Fable 5.1"},{"value":"haiku","displayName":"Haiku","resolvedModel":"claude-haiku-4-5-20251001"},{"value":"new","displayName":"New","resolvedModel":"claude-new-1"}]}}}`), &a)
	now, older := list(a.Models)
	if !reflect.DeepEqual(now, []string{"Opus 5.5", "Fable 5.2", "Haiku 4.5", "New 1", "Sonnet 5.5"}) ||
		!reflect.DeepEqual(older, []string{"Fable 5.1", "Opus 5", "Opus 4.8", "Opus 4.7", "Opus 4.6", "Fable 5", "Sonnet 5", "Sonnet 4.6"}) {
		t.Errorf("%q, older %q", now, older)
	}
	var b wire.Account
	readCodex([]byte(`{"id":"models","result":{"data":[{"model":"gpt-6.3-astra","displayName":"A 6.3"},{"model":"gpt-6.2-astra","displayName":"A 6.2"},{"model":"gpt-6-luna","displayName":"L 6"},{"model":"gpt-6.10-luna","displayName":"L 6.10"},{"model":"gpt-5.5","displayName":"5.5","upgrade":"gpt-6-luna"}]}}`), &b)
	now, older = list(b.Models)
	if !reflect.DeepEqual(now, []string{"A 6.3", "L 6.10"}) || !reflect.DeepEqual(older, []string{"A 6.2", "L 6", "5.5"}) {
		t.Errorf("%q, older %q", now, older)
	}
}

func TestWhichOwnModelsSeeImages(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"models":[{"name":"sees","capabilities":["completion","multimodal"]},{"name":"blind","capabilities":["completion"]}],"data":[{"id":"sees"},{"id":"blind"},{"id":"unknown"}]}`))
	}))
	defer s.Close()
	_, list, err := ownModels(t.Context(), Account{URL: s.URL})
	if err != nil || len(list) != 3 || list[0].Images != wire.Yes || list[1].Images != wire.No || list[2].Images != "" {
		t.Errorf("%+v %v", list, err)
	}
}
