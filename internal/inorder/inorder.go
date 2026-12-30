// Package inorder puts lists of large values in order. It does what package slices does, but
// that puts a copy of all its sorting code in the program for each type, of 4 to 30 kB. Here
// pointers to the values are sorted, and all of those share one copy.
package inorder

import "slices"

// Sort gives the very same order as slices.SortFunc, also between equal values.
func Sort[T any](list []T, cmp func(a, b T) int) { by(slices.SortFunc, list, cmp) }

// SortStable is slices.SortStableFunc: equal values stay in the order that they had.
func SortStable[T any](list []T, cmp func(a, b T) int) { by(slices.SortStableFunc, list, cmp) }

func by[T any](sort func([]*T, func(a, b *T) int), list []T, cmp func(a, b T) int) {
	if len(list) < 2 {
		return
	}
	at := make([]*T, len(list))
	for i, x := range list {
		at[i] = &x // a copy, as the list itself is written below
	}
	sort(at, func(a, b *T) int { return cmp(*a, *b) })
	for i, x := range at {
		list[i] = *x
	}
}
