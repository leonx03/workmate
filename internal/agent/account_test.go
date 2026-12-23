package agent

import (
	"reflect"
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
		len(a.Models) != 1 || !reflect.DeepEqual(a.Models[0], wire.Model{ID: "opus", Name: "Opus 9.1", Efforts: []string{"low", "high"}}) {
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
		`{"id":"models","result":{"data":[{"model":"m-1","displayName":"M 1","hidden":false,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"medium"}],"defaultReasoningEffort":"medium"},{"model":"m-0","displayName":"M 0","hidden":true}]}}`,
		`{"id":"limits","result":{"rateLimits":{"primary":{"usedPercent":31,"windowDurationMins":300,"resetsAt":1900000000},"secondary":null}}}`,
	} {
		if !readCodex([]byte(l), &a) {
			t.Fatal(l)
		}
	}
	if !a.SignedIn || a.Plan != "plus" || len(a.Models) != 1 || !reflect.DeepEqual(a.Models[0], wire.Model{ID: "m-1", Name: "M 1", Efforts: []string{"low", "medium"}, Effort: "medium"}) || len(a.Limits) != 1 || a.Limits[0] != (wire.Limit{Name: "five_hour", Used: 31, Resets: "2030-03-17T17:46:40Z"}) {
		t.Fatalf("%+v", a)
	}
	var out wire.Account
	readCodex([]byte(`{"id":"account","result":{"account":null,"requiresOpenaiAuth":true}}`), &out)
	readCodex([]byte(`{"id":"limits","error":{"message":"sign in"}}`), &out)
	if out.SignedIn || len(out.Limits) != 0 {
		t.Fatalf("%+v", out)
	}
}
