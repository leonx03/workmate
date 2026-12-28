package rights

import (
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A model that nobody knows gets No in a strict folder, whoever asks and however.
func TestAStrictFolder(t *testing.T) {
	f := func(use string, models map[string]string) wire.Folder {
		return wire.Folder{Path: "/w", Who: map[string]wire.Rule{"a": {Use: use}}, Models: map[string]map[string]string{"a": models, "b": {"m-1": wire.Yes}}}
	}
	for name, x := range map[string]struct {
		f    wire.Folder
		want bool
	}{
		"kept for one":           {f(wire.No, map[string]string{"m-1": wire.Yes}), true},
		"kept for one that asks": {f(wire.No, map[string]string{"m-1": wire.Asks}), true},
		"closed":                 {f(wire.No, nil), true},
		"open":                   {f(wire.Yes, nil), false},
		"asks":                   {f(wire.Asks, map[string]string{"m-1": wire.Yes}), false},
		"one never may":          {f(wire.Yes, map[string]string{"m-1": wire.No}), false},
		"nobody set it":          {wire.Folder{Path: "/w"}, false},
	} {
		if got := Strict(&x.f, "a"); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
		if x.want && (Level(&x.f, "a", "") != wire.No || Reach(&x.f, "a", "") != wire.No || Level(&x.f, "a", "m-9") != wire.No || Reach(&x.f, "a", "m-9") != wire.No) {
			t.Errorf("%s: a model that nobody knows gets in", name)
		}
		was := Level(&x.f, "a", "m-1")
		got := Untick([]wire.Folder{x.f}, "a")
		if now := Level(&got[0], "a", "m-1"); x.want && now != wire.No || !x.want && now != was {
			t.Errorf("%s: without a tick it is %s, and was %s", name, now, was)
		}
		if Level(&x.f, "a", "m-1") != was || Level(&got[0], "b", "m-1") != Level(&x.f, "b", "m-1") || len(got[0].Models["b"]) != len(x.f.Models["b"]) {
			t.Errorf("%s: more changed than that", name)
		}
	}
}

func TestAFullName(t *testing.T) {
	for _, x := range []struct {
		kind, model string
		want        bool
	}{
		{wire.Claude, "claude-opus-4-6", true}, {wire.Claude, "claude-opus-4-6[1m]", true},
		{wire.Claude, "opus", false}, {wire.Claude, "opus[1m]", false}, {wire.Claude, "", false},
		{wire.Own, "opus", true}, {wire.Own, "", false}, {wire.OpenAI, "gpt-6", true}, {wire.OpenAI, "codex", true},
	} {
		if got := Full(x.kind, x.model); got != x.want {
			t.Errorf("%s %q: %v", x.kind, x.model, got)
		}
	}
}
