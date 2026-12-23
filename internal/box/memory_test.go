package box

import "testing"

func TestSize(t *testing.T) {
	for s, want := range map[string]uint64{"0B": 0, "512KiB": 512 << 10, "113.5MiB": 113<<20 + 512<<10, "2GiB": 2 << 30, "--": 0, "": 0, "3": 0} {
		if got := size(s); got != want {
			t.Errorf("%s: %d, want %d", s, got, want)
		}
	}
}
