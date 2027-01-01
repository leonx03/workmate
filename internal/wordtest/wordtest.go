// Package wordtest looks for a word in a text with random names in it, for tests.
package wordtest

import (
	"regexp"
	"strings"
)

// randomName is what store.NewID gives. One of 26 characters has a given word of three
// letters about once in 1,400 times, and one of four once in 46,000.
var randomName = regexp.MustCompile(`\b[a-z2-7]{26}\b`)

// In reports whether a text has a word, and not only by chance in a random name. Use it
// where a short word of small letters may not be there, and the text can have such names.
// Only whole names are left out, so a word right against one still counts, and a word that
// has a name in it is looked for in all of the text.
func In(text, word string) bool {
	if randomName.MatchString(word) {
		return strings.Contains(text, word)
	}
	return strings.Contains(randomName.ReplaceAllString(text, "(name)"), word)
}
