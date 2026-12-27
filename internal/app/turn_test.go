package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// TestLooksThatWaitForEachOther: a look that waited for another one counts by what a
// person said meanwhile.
func TestLooksThatWaitForEachOther(t *testing.T) {
	type answer struct {
		text string
		err  error
	}
	// second begins a look in a place and comes back when that knows its rights.
	second := func(t *testing.T, s *asker, path string) chan answer {
		here, out, follow := make(chan bool, 9), make(chan answer, 1), follows
		follows = func(p string) (string, error) {
			if p == path {
				select {
				case here <- true:
				default:
				}
			}
			return follow(p)
		}
		t.Cleanup(func() { follows = follow })
		go func() {
			text, err := s.step(t, wire.Far{Do: wire.FarLook, Path: path, Kind: wire.Claude, Account: "Claude"})
			out <- answer{text, err}
		}()
		select {
		case <-here:
		case <-time.After(10 * time.Second):
			t.Error("the second look does not begin")
		}
		return out
	}
	t.Run("two at once in one place", func(t *testing.T) {
		s, home := visited(t)
		at := filepath.Join(home, "elsewhere")
		var got chan answer
		s.meanwhile = func() {
			s.meanwhile = nil
			got = second(t, s, filepath.Join(at, "x.txt"))
		}
		if _, err := s.step(t, wire.Far{Do: wire.FarLook, Path: at, Kind: wire.Claude, Account: "Claude"}); err != nil {
			t.Fatal(err)
		}
		if x := <-got; x.err != nil || x.text != "plum" {
			t.Errorf("%+v", x)
		}
		if asked := s.reasons(); len(asked) != 1 {
			t.Errorf("asked %q", asked)
		}
	})
	for name, again := range map[string]bool{"switched off": false, "switched off and on": true} {
		t.Run(name, func(t *testing.T) {
			s, home := visited(t)
			s.yes = false
			at := filepath.Join(home, "elsewhere")
			s.a.works.change("s", func(w *work) { w.Places = []string{at} })
			next := s.a.fars.one("s")
			got := second(t, s, filepath.Join(at, "x.txt"))
			s.a.SetFar(false)
			want, asks := errFarOff, 0
			if again {
				s.a.SetFar(true)
				want, asks = errRefused, 1
			}
			next()
			if x := <-got; x.err != want || strings.Contains(x.text, "plum") {
				t.Errorf("%+v", x)
			}
			if asked := s.reasons(); len(asked) != asks || slices.Contains(asked, "") {
				t.Errorf("asked %q", asked)
			}
		})
	}
}
