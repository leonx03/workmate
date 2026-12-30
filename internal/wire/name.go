package wire

import (
	"slices"
	"strings"
	"unicode"
)

// Readable reports whether a person can read a name and see which one it is: there is a sign in it
// with a picture, and none that turns the direction of the text around it. The page has the same in
// badName.
func Readable(name string) bool {
	return strings.ContainsFunc(name, pictured) && !strings.ContainsFunc(name, func(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) })
}

// pictured is so for each letter, digit, sign of reading and symbol, but for the few that show nothing.
func pictured(r rune) bool {
	return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && !slices.Contains([]rune{0x115f, 0x1160, 0x2800, 0x3164, 0xffa0}, r)
}
