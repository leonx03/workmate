package release

import (
	"fmt"
	"strings"
	"unicode"
)

// Line makes one line of a text of others, without what does not show or turns it around.
// The list of the night is made with it, and the owner signs only what it leaves as it is.
func Line(s string) string {
	var b strings.Builder
	before := ' '
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.Is(unicode.Z, r) {
			r = ' '
		}
		if shows(r, before) {
			b.WriteRune(r)
			before = r
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// blank are signs that are empty by themselves, and that Unicode counts as ordinary ones:
// of Braille, Khitan, hieroglyphs and music, and the place of an object.
var blank = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x2800, Hi: 0x2800, Stride: 1}, {Lo: 0xfffc, Hi: 0xfffc, Stride: 1}},
	R32: []unicode.Range32{{Lo: 0x13441, Hi: 0x13442, Stride: 1}, {Lo: 0x16fe4, Hi: 0x16fe4, Stride: 1}, {Lo: 0x1d159, Hi: 0x1d159, Stride: 1}},
}

// shows reports whether a person sees this letter behind the one before it. Of the spaces
// only the plain one does. The tables of Unicode here hold all of
// Default_Ignorable_Code_Point, which programs leave out when they show a text.
func shows(r, before rune) bool {
	switch {
	case r == ' ':
		return true
	case r == unicode.ReplacementChar, unicode.IsSpace(r), unicode.In(r, unicode.Z, unicode.C, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector, blank):
		return false
	case unicode.Is(unicode.M, r): // an accent goes on a letter, and else on what is no part of the text
		return unicode.In(before, unicode.L, unicode.N, unicode.M)
	}
	return true
}

// Page is the text of a release at GitHub. A line shows there as it was typed: behind a
// backslash GitHub still makes a person, an emoji, an issue, a box to tick or a formula of
// some signs, and not if a space without width stands there.
func Page(n News, last, commit string) string {
	const gap = '\u200b'
	var b strings.Builder
	for _, part := range []struct {
		head  string
		lines []string
	}{{"New", n.New}, {"Repaired", n.Fixed}} {
		if len(part.lines) == 0 {
			continue
		}
		fmt.Fprintf(&b, "**%s**\n\n", part.head)
		for _, line := range part.lines {
			b.WriteString("- ")
			for _, r := range line {
				if r == '$' {
					b.WriteRune(gap)
				}
				if r < unicode.MaxASCII && (unicode.IsPunct(r) || unicode.IsSymbol(r)) {
					b.WriteByte('\\')
				}
				b.WriteRune(r)
				if strings.ContainsRune("@:#[$", r) {
					b.WriteRune(gap)
				}
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	what := "commits/" + commit
	if last != "" {
		what = "compare/" + last + "..." + commit
	}
	fmt.Fprintf(&b, "[All changes](https://github.com/%s/%s)\n", Repo, what)
	return b.String()
}
