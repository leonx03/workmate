package server

import "testing"

// The name of a release comes from the build, and its number from that name.
func TestBuildOfARelease(t *testing.T) {
	defer func(old string) { Release = old }(Release)
	for name, want := range map[string]int64{"": 0, "2026.12.28": 2026122801, "2026.12.28.2": 2026122802, "mine": 0} {
		Release = name
		if got := Build(); got.Number != want {
			t.Errorf("%q: got %d, want %d", name, got.Number, want)
		}
	}
}
