package wordtest

import "testing"

func TestIn(t *testing.T) {
	const name, other = "fbqkxrhem7s3all3xuztylaagl", "kmi5xqwsho77mlrizsplumurfy" // these made tests fail
	for _, c := range []struct {
		text, word string
		want       bool
	}{
		{`{"` + name + `":{"about":7}}`, "all", false},
		{"user:" + other + " workmate-" + other, "plum", false},
		{name + "\n" + other, "all", false},
		{"", "all", false},
		{`{"` + name + `":{"text":"all"}}`, "all", true},
		{"all", "all", true},
		{"the plum door of " + other, "plum", true},
		{other + "plum", "plum", true},
		{"plum" + other, "plum", true},
		{"aplumb", "plum", true},
		{name[1:], "all", true}, // too short for a name
		{name + "a", "all", true},
		{"at " + name, name, true},
		{`"id":"` + name + `"`, `"id":"` + name, true},
		{"at " + other, name, false},
	} {
		if got := In(c.text, c.word); got != c.want {
			t.Errorf("%q in %q: %v", c.word, c.text, got)
		}
	}
}
