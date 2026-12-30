package server

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/inorder"
)

// How a text of a person hangs together, so that words are not kept without the "not"
// that they lean on. It knows no language: it goes by marks, lines and lists. In doubt
// two things belong together: then more words are kept, and none are lost.

// leftOut stands between two pieces of a text that do not follow each other.
const leftOut = "[…]"

// passage is a text in units: an item of a list, or all that stands between two items.
type passage struct {
	text   string
	units  []unit
	titles []title
	open   []int    // the items that a next one can be under
	heads  [][2]int // what the list of now hangs on, the nearest first
}

type unit struct {
	from, to int
	parts    [][2]int // its sentences
	list     int      // items of one list, and the text right under one, have the same number
	tight    bool     // it stands right under an item

	// Of an item:
	item   bool
	level  int    // how far to the right it begins
	kind   string // of its mark
	number string // in that mark, if no letter follows
	up     int    // the item that it is under, or -1
	heads  [][2]int

	// Of a text between items: where its first paragraph ends, and its last one begins.
	first, last int
}

type title struct{ level, from, to int }

var (
	// aMark begins an item: a sign, a number or a letter with a mark behind it, or an
	// answer such as "1a".
	aMark = regexp.MustCompile(`^(?:([-*+•–—·])\s|\(?(\d{1,3})([A-Za-z]?)[.)]\s|\(?([A-Za-z])[.)]\s|(\d{1,3})([A-Za-z]?)[\s,:])`)
	// aTitle is a title in Markdown.
	aTitle = regexp.MustCompile(`^(#{1,6})\s`)
	// noEnd is a word with a point behind it that seldom ends a sentence.
	noEnd = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:\p{L}\.(?:\p{L}\.)+|(?:mr|mrs|ms|dr|st|vs|etc|incl|excl|approx|bijv|ca|nr|mw|dhr|evt|resp)\.)$`)
)

func passageOf(text string) *passage {
	t := &passage{text: text}
	empty := true // an empty line stands above
	for at := 0; at < len(text); {
		end := len(text)
		if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
			end = at + i
		}
		from, to := at+len(text[at:end])-len(strings.TrimLeftFunc(text[at:end], unicode.IsSpace)), at+len(strings.TrimRightFunc(text[at:end], unicode.IsSpace))
		if from >= to {
			empty, at = true, end+1
			continue
		}
		// A quote has a sign before each of its lines.
		body, level := at, 0
		for _, r := range text[at:to] {
			if !unicode.IsSpace(r) && r != '>' {
				break
			}
			if body += utf8.RuneLen(r); r == '\t' {
				level += 3
			}
			level++
		}
		if m := aMark.FindStringSubmatch(text[body:to] + " "); m != nil {
			t.item(from, to, level, m)
		} else {
			t.line(from, body, to, level, empty)
		}
		if m := aTitle.FindStringSubmatch(text[body:to]); m != nil {
			t.titles = append(t.titles, title{len(m[1]), from, to})
		}
		empty, at = false, end+1
	}
	t.close()
	return t
}

// close cuts the last unit into sentences, now that all of it is there.
func (t *passage) close() {
	if n := len(t.units); n > 0 && t.units[n-1].parts == nil {
		t.units[n-1].parts = sentences(t.text, t.units[n-1].from, t.units[n-1].to)
	}
}

func (t *passage) item(from, to, level int, mark []string) {
	t.close()
	list := 0
	if n := len(t.units); n > 0 {
		x := &t.units[n-1]
		list = x.list
		if !x.item {
			// The paragraph above it, from the begin of a sentence, is what it hangs on.
			head := [2]int{x.parts[part(x.parts, x.last)][0], x.to}
			if head[0] = min(head[0], x.last); x.tight && head[0] == x.from {
				t.heads = append([][2]int{head}, t.heads[:min(len(t.heads), 200)]...) // that many never fit
			} else {
				t.heads, t.open, list = [][2]int{head}, nil, list+1
			}
		}
	}
	u := unit{from: from, to: to, item: true, level: level, up: -1, list: list, heads: t.heads}
	number, letter := mark[2]+mark[5], mark[3]+mark[6]
	switch {
	case mark[1] != "":
		u.kind = mark[1]
	case mark[4] != "":
		u.kind = "a"
	case mark[2] != "":
		u.kind = "1"
	default:
		u.kind = "1a"
	}
	for len(t.open) > 0 && t.units[t.open[len(t.open)-1]].level > level+1 {
		t.open = t.open[:len(t.open)-1]
	}
	if letter == "" {
		u.number = number
	} else if slices.ContainsFunc(t.open, func(i int) bool { x := t.units[i]; return x.number == number && x.level >= level-1 }) {
		u.kind += number // 1a is under 1
	}
	// It is next to an item with the same mark that begins at the same place. Else it is
	// under the last one, also if it does not begin further to the right.
	for i, at := range slices.Backward(t.open) {
		if x := t.units[at]; x.level < level-1 {
			break
		} else if x.kind == u.kind {
			t.open = t.open[:i]
			break
		}
	}
	if n := len(t.open); n > 0 {
		u.up = t.open[n-1]
	}
	t.open = append(t.open, len(t.units))
	t.units = append(t.units, u)
}

// line is a line without the mark of an item.
func (t *passage) line(from, body, to, level int, empty bool) {
	n := len(t.units)
	if n > 0 && !t.units[n-1].item {
		x := &t.units[n-1]
		if x.to = to; empty {
			x.last = from
		} else if x.last == x.from {
			x.first = to
		}
		return
	}
	u := unit{from: from, to: to, first: to, last: from, up: -1}
	if n > 0 {
		x := &t.units[n-1]
		if level >= x.level+2 {
			x.to = to
			return
		}
		r, _ := utf8.DecodeRuneInString(t.text[body:])
		u.tight, u.list = !empty || unicode.IsLower(r) && !ends(t.text[x.from:x.to]), x.list
		if !u.tight {
			u.list++
		}
		t.close()
	}
	t.units = append(t.units, u)
}

func ends(text string) bool { return strings.HasSuffix(text, ".") || strings.HasSuffix(text, "!") }

// sentences cuts a piece into sentences: up to a point or an exclamation mark with white
// space behind it. A question goes on in its answer, and nothing ends within quotes or
// brackets. A line without an end goes on in the next one. If that begins as a new
// sentence, all of the paragraph belongs to it: it can be what the rest hangs on.
func sentences(text string, from, to int) (all [][2]int) {
	start, open, deep := from, false, 0
	quoted, struck, wave := false, false, -1
	for at := from; at < to; {
		r, size := utf8.DecodeRuneInString(text[at:])
		if !unicode.IsSpace(r) {
			switch r {
			case '(', '“', '„', '«', '[':
				deep++
			case ')', '”', '»', ']':
				deep = max(0, deep-1)
			case '"':
				quoted = !quoted
			case '~':
				if wave == at-1 {
					struck, wave = !struck, -1
				} else {
					wave = at
				}
			}
			at += size
			continue
		}
		end, lines := at, 0
		for at < to {
			r, size := utf8.DecodeRuneInString(text[at:])
			if !unicode.IsSpace(r) {
				break
			}
			if at += size; r == '\n' {
				lines++
			}
		}
		if at >= to {
			break
		}
		if lines > 1 {
			deep, quoted, struck = 0, false, false
		}
		next, _ := utf8.DecodeRuneInString(text[at:])
		piece := text[start:end]
		tail := piece[max(0, len(piece)-20):]
		over := ends(piece) && deep == 0 && !quoted && !struck && (!open || lines > 1)
		if over && strings.HasSuffix(piece, ".") {
			mark := strings.TrimLeft(piece[:min(len(piece), 40)], "> \t")
			over = !noEnd.MatchString(tail) && !(len(piece) < 20 && len(aMark.FindString(mark+" ")) == len(mark)+1) && (lines > 0 || !unicode.IsLower(next) && !unicode.IsNumber(next))
		}
		if over || lines > 0 && aTitle.MatchString(text[at:min(to, at+8)]) {
			all, start, open = append(all, [2]int{start, end}), at, false
			deep, quoted, struck = 0, false, false
		} else if lines > 0 && !unicode.IsLower(next) { // else it is one sentence on two lines
			open = true
		}
	}
	return append(all, [2]int{start, to})
}

// part is the last of these pieces that begins at or before a place.
func part(all [][2]int, at int) int {
	return max(0, sort.Search(len(all), func(i int) bool { return all[i][0] > at })-1)
}

// around gives the place of words with their whole sentences, and then what they lean on.
// With cut not all of that fits.
func (t *passage) around(from, to int) (out [][2]int, cut bool) {
	i := max(0, sort.Search(len(t.units), func(i int) bool { return t.units[i].from > from })-1)
	j := max(i, sort.Search(len(t.units), func(i int) bool { return t.units[i].from >= to })-1)
	a, b := t.units[i], t.units[j]
	main := [2]int{min(from, a.parts[part(a.parts, from)][0]), max(to, b.parts[part(b.parts, to-1)][1])}

	var with [][2]int
	add := func(all ...[2]int) { with = append(with, all...) }
	above := func(at int) {
		u := t.units[at]
		for up := u.up; up >= 0; up = t.units[up].up {
			add([2]int{t.units[up].from, t.units[up].to})
		}
		add(u.heads...)
	}
	for at := i; at <= j; at++ {
		u := t.units[at]
		if u.item {
			above(at)
			t.below(at, add)
		} else if u.tight && main[0] <= u.from {
			// The item above it can go on here.
			if x := t.units[at-1]; !ends(t.text[x.from:x.to]) {
				add([2]int{x.from, x.to})
				above(at - 1)
			}
		}
		// What is under it, if it is the end of this that was said.
		if main[1] >= u.to {
			for n := at + 1; n < len(t.units) && t.units[n].item && (!u.item || t.under(n, at)); n++ {
				add([2]int{t.units[n].from, t.units[n].to})
			}
		}
	}
	level := 7
	for _, x := range slices.Backward(t.titles) {
		if x.from <= main[0] && x.level < level {
			level = x.level
			add([2]int{x.from, x.to})
		}
	}

	size := func(p [2]int) int { return utf8.RuneCountInString(t.text[p[0]:p[1]]) }
	if size(main) > maxWords {
		// Then the lines that they are in, or else only the words.
		cut = true
		line := [2]int{strings.LastIndexByte(t.text[:from], '\n') + 1, len(t.text)}
		if n := strings.IndexByte(t.text[to:], '\n'); n >= 0 {
			line[1] = to + n
		}
		line[0] += len(t.text[line[0]:line[1]]) - len(strings.TrimLeftFunc(t.text[line[0]:line[1]], unicode.IsSpace))
		line[1] = line[0] + len(strings.TrimRightFunc(t.text[line[0]:line[1]], unicode.IsSpace))
		if main = line; size(main) > maxWords {
			main = [2]int{from, to}
		}
	}
	out = [][2]int{main}
	room := maxWords - size(main)
	for _, p := range with {
		if slices.ContainsFunc(out, func(x [2]int) bool { return x[0] <= p[0] && x[1] >= p[1] }) {
			continue
		}
		if n := size(p) + utf8.RuneCountInString(leftOut) + 2; n <= room {
			out, room = append(out, p), room-n
		} else {
			cut = true
		}
	}
	return out, cut
}

// below adds the text right under a list, that can be about all of it, or about the item
// just above it.
func (t *passage) below(at int, add func(...[2]int)) {
	list := t.units[at].list
	for n := at + 1; n < len(t.units) && t.units[n].list == list; n++ {
		u := t.units[n]
		if u.item || !u.tight {
			continue
		}
		piece := [2]int{u.from, max(u.first, u.parts[part(u.parts, u.first-1)][1])}
		r, _ := utf8.DecodeRuneInString(t.text[u.from:])
		x := t.units[at]
		head := strings.HasSuffix(t.text[u.from:u.to], ":") && !unicode.IsLower(r) // of what comes
		if n == len(t.units)-1 || !t.units[n+1].item || n == at+1 && !head && !ends(t.text[x.from:x.to]) {
			add(piece)
		}
	}
}

func (t *passage) under(at, top int) bool {
	for at = t.units[at].up; at > top; {
		at = t.units[at].up
	}
	return at == top
}

// tell gives pieces of the text in their order, with a sign where something is left out.
func (t *passage) tell(pieces [][2]int) string {
	list := slices.Clone(pieces)
	inorder.Sort(list, func(a, b [2]int) int { return a[0] - b[0] })
	out, from, to := "", list[0][0], list[0][1]
	for _, p := range list[1:] {
		if p[0] > to && says(t.text[to:p[0]]) {
			out += t.text[from:to] + "\n" + leftOut + "\n"
			from = p[0]
		}
		to = max(to, p[1])
	}
	return out + t.text[from:to]
}
