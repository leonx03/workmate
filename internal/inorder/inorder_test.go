package inorder

import (
	"math/rand/v2"
	"slices"
	"testing"
)

type large struct {
	key, id int
	rest    [20]string
}

// Many of the values are equal, so that their order shows. The lengths go past those at
// which package slices takes another way to sort.
func TestTheOrderIsThatOfSlices(t *testing.T) {
	by := func(a, b large) int { return a.key - b.key }
	r := rand.New(rand.NewPCG(1, 2))
	moved := false
	for n := range 300 {
		for _, keys := range []int{1, 3, n + 1, 10 * (n + 1)} {
			list := make([]large, n)
			for i := range list {
				list[i] = large{key: r.IntN(keys), id: i}
			}
			if n%3 == 1 { // nearly in order already, which is a way of its own too
				slices.SortFunc(list, by)
				list[r.IntN(n)].key = r.IntN(keys)
			}
			for _, x := range []struct {
				name       string
				ours, real func([]large, func(a, b large) int)
			}{
				{"Sort", Sort[large], slices.SortFunc[[]large]},
				{"SortStable", SortStable[large], slices.SortStableFunc[[]large]},
			} {
				got, want := slices.Clone(list), slices.Clone(list)
				x.ours(got, by)
				x.real(want, by)
				if !slices.Equal(got, want) {
					t.Fatalf("%s of %d values with %d keys has another order than package slices", x.name, n, keys)
				}
				if x.name == "SortStable" && !slices.IsSortedFunc(got, func(a, b large) int { return by(a, b)*1000 + a.id - b.id }) && n%3 != 1 {
					t.Fatalf("equal values changed places in %d values with %d keys", n, keys)
				}
				moved = moved || !slices.Equal(got, list)
			}
		}
	}
	if !moved {
		t.Fatal("nothing was sorted")
	}
}

func TestASortKeepsTheListItself(t *testing.T) {
	list := []large{{key: 2}, {key: 1}, {key: 3}}
	same, first := list[:2], &list[0]
	Sort(list, func(a, b large) int { return a.key - b.key })
	if first.key != 1 || same[1].key != 2 || list[2].key != 3 {
		t.Fatalf("it is in another place now: %v", list)
	}
	Sort(nil, func(a, b large) int { panic("nothing to compare") })
	SortStable(list[:1], func(a, b large) int { panic("nothing to compare") })
}
