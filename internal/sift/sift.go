// Package sift is the check on the way out of a private thread: it looks in a
// text for private keys, tokens, numbers of cards and numbers of bank accounts.
// It says what kind, how many and on which line, and never the value, also not
// in an error.
//
// It knows values by their form, so it does not find all that is secret. Whoever
// says something about a text after this has to say that too. It misses:
//
//   - what has no form of its own: passwords, the secret keys of AWS (the ID in
//     front of one is found), and tokens of Cloudflare from before those had a
//     prefix;
//   - values in an encoding, such as base64, hex or a packed file in a mail. Only
//     the escapes that coded names are read, and those once;
//   - a token or bank account with a letter or digit of something else right
//     before it, and a card with a digit there or right behind its letters, such
//     as in 4111...EUR1;
//   - tokens of services that are not in forms, and some that are broken at more
//     than one place and have few digits, such as 6 in 100 of the IDs of AWS.
//
// It finds too much as well: one in ten other numbers of the right length can be
// a card, and so can a list of dates in a form that dated does not know.
//
// It could not look at a text of more than 16 MB, a PDF, PostScript, an RTF, and
// all that is not UTF-8.
package sift

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Kind is what was found.
type Kind int

const (
	PrivateKey Kind = iota + 1
	Token
	Card
	IBAN
)

// String is empty for a kind that does not exist.
func (k Kind) String() string {
	switch k {
	case PrivateKey:
		return "private key"
	case Token:
		return "token"
	case Card:
		return "card number"
	case IBAN:
		return "bank account number"
	}
	return ""
}

// Found says how many of one kind begin on one line. The first line is 1.
type Found struct {
	Kind   Kind `json:"kind"`
	Number int  `json:"number"`
	Line   int  `json:"line"`
}

const (
	most    = 16 << 20 // bytes in one text
	mostGap = 32       // characters between two pieces of one value
)

// The errors of Look are fixed texts. What the reader gave as its error can have
// the name of a file in it, so that is left out.
var (
	errRead = errors.New("could not look: it cannot be read")
	errSize = errors.New("could not look: it is larger than 16 MB")
	errText = errors.New("could not look: it is not plain text in UTF-8")
)

// Look reads a text to its end and says what is in it. No find means that it saw no
// form that it knows, and not that nothing secret is in there. An error means that
// it could not look, and says nothing about what is in there. So both a find and an
// error mean stop.
func Look(r io.Reader) ([]Found, error) {
	b, err := io.ReadAll(io.LimitReader(r, most+1))
	if err != nil {
		return nil, errRead
	}
	if len(b) > most {
		return nil, errSize
	}
	// An order to a terminal that is cut off seems to go on in what comes behind it.
	// So look once more with all orders left in. One that is written with plain
	// characters is mostly only text, so look also with only those left in.
	var ways []stays
	if slices.ContainsFunc(escapes, func(s string) bool { return bytes.Contains(b, []byte(s)) }) {
		ways = append(ways, writtenStay)
	}
	if bytes.ContainsRune(b, escape) || bytes.ContainsRune(b, escape8) {
		ways = append(ways, allStay)
	}
	var found []Found
	for _, way := range append(ways, noneStay) {
		in := b
		if way != noneStay { // the last one may write over it
			in = bytes.Clone(b)
		}
		t, ok := clean(in, way)
		if !ok {
			return nil, errText
		}
		found = both(t.all(), found)
	}
	return found, nil
}

// stays says which orders to a terminal stay in a text.
type stays int

const (
	noneStay stays = iota
	writtenStay
	allStay
)

// both puts what was found in two looks at one text together. What is in both
// counts once.
func both(a, b []Found) []Found {
	if len(b) == 0 {
		return a
	}
	all := make([]Found, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 { // each of them is in the order of its lines
		from := &a
		if b[0].Line < a[0].Line {
			from = &b
		}
		all, *from = append(all, (*from)[0]), (*from)[1:]
	}
	all = append(append(all, a...), b...)
	n := 0
next:
	for _, f := range all {
		for i := n - 1; i >= 0 && all[i].Line == f.Line; i-- {
			if all[i].Kind == f.Kind {
				all[i].Number = max(all[i].Number, f.Number)
				continue next
			}
		}
		all[n] = f
		n++
	}
	return all[:n]
}

// Orders to a terminal, such as a colour, begin with one of these.
const (
	escape  = 0x1b
	escape8 = 0x9b // the same as escape and [
	bell    = 0x07 // ends a title or a link
)

// escapes are ways to write the first of those with plain characters.
var escapes = []string{`\u001b`, `\u001B`, `\x1b`, `\x1B`, `\u009b`, `\u009B`, `\x9b`, `\x9B`, "%1B", "%1b", "=1B", "=1b"}

// coded reads a character that stands at i as an escape of plain ones: \u003d or
// \x3d as in JSON and code, %3D as in an address, =3D as in a saved mail. It gives
// its length, or 0. After = and % a value can also begin at once, such as
// =4111 or =DE89. Then none is read, and a value can begin behind it too: at cut.
// From %80 on it is a byte of a letter and no character, so that is a zero.
func coded(b []byte, i int) (c rune, size, cut int) {
	number := func(from, n int) rune {
		if len(b)-from < n {
			return -1
		}
		v := rune(0)
		for _, c := range b[from : from+n] {
			if !is(c, hex) {
				return -1
			}
			if v = v<<4 | rune(c&15); c >= 'A' {
				v += 9
			}
		}
		return v
	}
	switch {
	case b[i] == '\\' && i+1 < len(b) && b[i+1] == 'u':
		if c = number(i+2, 4); c >= 0 {
			return c, 6, 0
		}
	case b[i] == '\\' && i+1 < len(b) && b[i+1] == 'x':
		if c = number(i+2, 2); c >= 0 {
			return c, 4, 0
		}
	case b[i] == '%' || b[i] == '=':
		if c = number(i+1, 2); c < 0 {
			return 0, 0, 0
		}
		if c == ' ' || digit(b[i+1]) && !digit(b[i+2]) { // no value begins like this
			if c >= utf8.RuneSelf {
				c = 0
			}
			return c, 3, 0
		}
		if !digit(b[i+1]) || b[i] == '%' && (c > ' ' && c < '0' || c == '@' || c == '`') {
			return 0, 0, i + 3
		}
	}
	return 0, 0, 0
}

// order gives where the order ends of which the text goes on at i, after escape.
// One that is cut off ends before the first character that does not fit. If it
// has a text of its own, such as a title, a cut one ends before that text.
func order(b []byte, i int) (end int, title bool) {
	if i == len(b) {
		return i, false
	}
	switch b[i] {
	case '[':
		return numbered(b, i+1), false
	case ']', 'P', 'X', '^', '_':
		i++
		for j := i; j < len(b); j++ {
			switch {
			case b[j] == bell:
				return j + 1, true
			case b[j] == escape && j+1 < len(b) && b[j+1] == '\\':
				return j + 2, true
			case b[j] < ' ' || b[j] == 0x7f:
				return i, true
			}
		}
		return i, true
	}
	start := i
	for i < len(b) && ' ' <= b[i] && b[i] <= '/' {
		i++
	}
	if i < len(b) && '0' <= b[i] && b[i] <= '~' {
		return i + 1, false
	}
	return start, false
}

// numbered gives where an order ends that goes on with numbers at i.
func numbered(b []byte, i int) int {
	for i < len(b) && '0' <= b[i] && b[i] <= '?' {
		i++
	}
	end := i
	for i < len(b) && ' ' <= b[i] && b[i] <= '/' {
		i++
	}
	if i < len(b) && '@' <= b[i] && b[i] <= '~' {
		return i + 1
	}
	return end
}

// A text after clean has one form for each separator: a space, a dash or a line
// end. A line of a saved mail that goes on ends with softEnd, and a separator that
// was written as an escape is a softSpace. A character outside ASCII that is none
// of these is a zero.
type text struct {
	b []byte
	// A bit for each character before which an order to a terminal was, and for
	// each letter or digit that was written as an escape. A value can begin or end
	// there, and can also go on.
	seams []byte
}

const (
	softEnd   = '\r'
	softSpace = '\t'
)

func (t text) seam(i int) bool { return t.seams[i/8]>>(i%8)&1 != 0 }

// clean writes over b. It says no if b is not text that can be looked at. Orders
// to a terminal are taken out, or stay in as text.
func clean(b []byte, stay stays) (text, bool) {
	// These have only plain characters, but what one reads in them is packed.
	for _, p := range []string{"%PDF-", "%!PS", `{\rtf`} {
		if bytes.HasPrefix(b, []byte(p)) {
			return text{}, false
		}
	}
	t := b[:0]
	seams := make([]byte, len(b)/8+1)
	loose := -1 // up to here each character can be the first after a cut order
	ring := -1  // a bell that belongs to an order
	split := -1 // here a value can begin behind what may be an escape
	for i := 0; i < len(b); {
		if i <= loose || i == split {
			seams[len(t)/8] |= 1 << (len(t) % 8)
		}
		c, size := rune(b[i]), 1
		if c >= utf8.RuneSelf {
			if c, size = utf8.DecodeRune(b[i:]); c == utf8.RuneError && size == 1 {
				return text{}, false
			}
		}
		written := false                                      // as an escape
		if (c == '\\' || c == '%' || c == '=') && i > loose { // before that it can be of the order
			x, n, cut := coded(b, i)
			if n > 0 {
				c, size, written = x, n, true
			} else if cut > 0 {
				split = cut
			}
			if written && c < utf8.RuneSelf && is(byte(c), plain) {
				seams[len(t)/8] |= 1 << (len(t) % 8)
			}
		}
		next := byte(0)
		if i+size < len(b) {
			next = b[i+size]
		}
		i += size
		switch {
		case written && (c == ' ' || '\t' <= c && c <= '\r'):
			t = append(t, softSpace) // it is no line of this text
		case written && (c < ' ' || c == 0x7f) && c != escape:
			t = append(t, 0)
		case c == '=' && !written && (next == '\n' || next == '\r'):
			t = append(t, softEnd)
			if i++; next == '\r' && i < len(b) && b[i] == '\n' {
				i++
			}
		case c == '\r' && next == '\n':
		case c == '\r' || c == '\n':
			t = append(t, '\n')
		case c == '\\' && (next == 'n' || next == 'r' || next == 't'):
			// A line end as JSON and code write it. It is no line of this text.
			t = append(t, ' ', ' ')
			i++
		case c == '\t' || c == '\v' || c == '\f':
			t = append(t, ' ')
		case written && c == escape && i < len(b) && strings.IndexByte("]PX^_", b[i]) >= 0:
			t = append(t, 0) // a title: its end is written too, so that is not looked for, and all of it stays
		case c == escape || c == escape8:
			end, title := 0, false
			if c == escape {
				end, title = order(b, i)
			} else {
				end = numbered(b, i)
			}
			if stay == noneStay || stay == writtenStay && !written {
				i = end
				seams[len(t)/8] |= 1 << (len(t) % 8)
				continue
			}
			t = append(t, 0)
			loose = end
			if title {
				loose = i + 1
				if b[end-1] == bell {
					ring = end - 1
				}
			}
		case c == bell && i-1 == ring:
			t = append(t, 0)
		case c < ' ' || c == 0x7f:
			return text{}, false
		case c < utf8.RuneSelf:
			t = append(t, byte(c))
		case unicode.Is(unicode.Cf, c): // invisible
		case unicode.IsSpace(c):
			t = append(t, ' ')
		case unicode.Is(unicode.Pd, c) || c == '\u2212': // a minus
			t = append(t, '-')
		default:
			t = append(t, 0)
		}
	}
	return text{t, seams}, true
}

// all goes from one piece of letters and digits to the next. What begins at a
// piece is looked at only so far as a value can be long, so the time grows with
// the size and with nothing else.
func (t text) all() []Found {
	var all []Found
	line := 1
	open := false // a private key began and did not end yet
	digits := -1  // where the piece before ended, if that was a number
	for i := 0; i < len(t.b); {
		if !is(t.b[i], plain) {
			line += lines(t.b[i : i+1])
			i++
			continue
		}
		kind, end := PrivateKey, t.marker(i, "BEGIN")
		if end > 0 {
			open = true
		} else if end = t.marker(i, "END"); end > 0 && open {
			kind, open = 0, false
		}
		if end == 0 {
			kind, end = t.token(i)
		}
		if end == 0 {
			kind, end = IBAN, t.iban(i)
		}
		if end == 0 {
			kind, end = Card, t.card(i, digits)
		}
		if end == 0 { // it can stand right behind a word, such as VISA4111
			j := i
			for j < len(t.b) && is(t.b[j], plain) && !digit(t.b[j]) && (j == i || !t.seam(j)) {
				j++
			}
			if j > i && j < len(t.b) && digit(t.b[j]) {
				end = t.card(j, behindWord)
			}
		}
		if end == 0 {
			kind, end = 0, i
		}
		for end < len(t.b) && is(t.b[end], plain) && (end == i || !t.seam(end)) {
			end++
		}
		if kind != 0 {
			all = add(all, kind, line)
		}
		digits = -1
		if kind == 0 && digit(t.b[end-1]) {
			digits = end
		}
		line += lines(t.b[i:end])
		i = end
	}
	return all
}

func lines(b []byte) (n int) {
	for _, c := range b {
		if c == '\n' || c == softEnd {
			n++
		}
	}
	return n
}

func add(all []Found, kind Kind, line int) []Found {
	for i := len(all) - 1; i >= 0 && all[i].Line == line; i-- {
		if all[i].Kind == kind {
			all[i].Number++
			return all
		}
	}
	return append(all, Found{kind, 1, line})
}

// gap gives where the next piece begins, if only separators are between, and
// whether a line ends there. Without a next piece it is -1.
func (t text) gap(i int) (next int, line bool) {
	for j := i; j < len(t.b) && j-i <= mostGap; j++ {
		switch t.b[j] {
		case '\n', softEnd:
			line = true
		case ' ', '-', softSpace:
		default:
			if j == i {
				return -1, false
			}
			return j, line
		}
	}
	return -1, false
}

// soft says whether one of the soft separators is between these two. What stands
// there can be one value, and as easily two.
func (t text) soft(i, next int) bool { return bytes.IndexAny(t.b[i:next], "\r\t") >= 0 }

// word says whether only letters come from i on until the piece ends.
func (t text) word(i int) bool {
	for ; i < len(t.b) && is(t.b[i], plain) && !t.seam(i); i++ {
		if digit(t.b[i]) {
			return false
		}
	}
	return true
}

func (t text) has(i int, s string) bool {
	return len(t.b)-i >= len(s) && string(t.b[i:i+len(s)]) == s
}

// marker finds the line before or after a private key, such as BEGIN RSA
// PRIVATE KEY with dashes around it. The functions from here on give where the
// value ends, or 0.
func (t text) marker(i int, word string) int {
	if !t.has(i, word) {
		return 0
	}
	before := i - 1
	for before > 0 && i-before < mostGap && (t.b[before] == ' ' || t.b[before] == softSpace) {
		before--
	}
	if before < 0 || t.b[before] != '-' {
		return 0
	}
	private := false
	i += len(word)
	for range 5 { // words, with PRIVATE and KEY
		if i, _ = t.gap(i); i < 0 {
			return 0
		}
		if private && t.has(i, "KEY") {
			return i + len("KEY")
		}
		private = t.has(i, "PRIVATE")
		for n := 0; i < len(t.b) && is(t.b[i], plain); n++ {
			if n == len("ENCRYPTED") {
				return 0
			}
			i++
		}
	}
	return 0
}

// The sets of characters that tokens are made of.
const (
	hex uint8 = 1 << iota
	upper
	plain
	base64
	dashed // upper with a dash
	wide   // plain with a dash and _
	dotted // wide with a dot
)

var class = func() (class [256]uint8) {
	for c := range class {
		c := byte(c)
		switch {
		case '0' <= c && c <= '9':
			class[c] = hex | upper | plain | base64 | dashed | wide | dotted
		case 'A' <= c && c <= 'Z':
			class[c] = upper | plain | base64 | dashed | wide | dotted
		case 'a' <= c && c <= 'z':
			class[c] = plain | base64 | wide | dotted
		case c == '+' || c == '/':
			class[c] = base64
		case c == '-':
			class[c] = dashed | wide | dotted
		case c == '_':
			class[c] = wide | dotted
		case c == '.':
			class[c] = dotted
		}
		if 'A' <= c && c <= 'F' || 'a' <= c && c <= 'f' {
			class[c] |= hex
		}
	}
	return class
}()

func is(c byte, set uint8) bool { return class[c]&set != 0 }

func digit(c byte) bool { return '0' <= c && c <= '9' }

// A form is how some tokens look: one of the prefixes, and after it at least so
// many characters of a set. Services make their tokens longer now and then, so
// there is no most.
type form struct {
	kind     Kind
	set      uint8
	least    int
	prefixes string
	after    byte // has to be before the prefix
	whole    bool // the prefix is a word too, so separators in it do not count
}

var forms = []form{
	{kind: PrivateKey, set: upper, least: 58, prefixes: "AGE-SECRET-KEY-1 AGE-SECRET-KEY-PQ-1"},
	{kind: PrivateKey, set: upper, least: 1, prefixes: "PuTTY-User-Key-File-", whole: true},
	{kind: Token, set: plain, least: 36, prefixes: "ghp_ gho_ ghu_ ghr_ npm_"},
	{kind: Token, set: dotted, least: 36, prefixes: "ghs_"},
	{kind: Token, set: wide, least: 82, prefixes: "github_pat_"},
	{kind: Token, set: wide, least: 20, prefixes: "glpat- gldt- glrt- glft- glimt- glagent- glsoat- gloas- glffct- glcbt- glptt- tskey-"},
	{kind: Token, set: wide, least: 80, prefixes: "sk-ant-"},
	{kind: Token, set: wide, least: 40, prefixes: "sk-proj- sk-svcacct- sk-admin- sk-or-v1-"},
	{kind: Token, set: plain, least: 32, prefixes: "sk-"},
	{kind: Token, set: plain, least: 24, prefixes: "sk_live_ sk_test_ rk_live_ rk_test_"},
	{kind: Token, set: base64, least: 32, prefixes: "whsec_ glc_"},
	{kind: Token, set: plain, least: 30, prefixes: "live_"},
	{kind: Token, set: dotted, least: 66, prefixes: "SG."},
	{kind: Token, set: plain, least: 48, prefixes: "cfk_ cfut_ cfat_ cfast_ pplx-"},
	{kind: Token, set: upper, least: 16, prefixes: "AKIA"},
	{kind: Token, set: upper, least: 16, prefixes: "ASIA", whole: true},
	{kind: Token, set: base64, least: 100, prefixes: "ABSK ops_"},
	{kind: Token, set: dashed, least: 37, prefixes: "A3-"},
	{kind: Token, set: wide, least: 35, prefixes: "AIza"},
	{kind: Token, set: wide, least: 28, prefixes: "GOCSPX-"},
	{kind: Token, set: dotted, least: 40, prefixes: "ya29."},
	{kind: Token, set: wide, least: 24, prefixes: "xoxa- xoxb- xoxc- xoxe- xoxo- xoxp- xoxr- xoxs- xapp- hvs. hvb."},
	{kind: Token, set: base64, least: 40, prefixes: "hooks.slack.com/services/"},
	{kind: Token, set: wide, least: 27, prefixes: "dckr_pat_ dckr_oat_"},
	{kind: Token, set: plain, least: 34, prefixes: "hf_ api_org_"},
	{kind: Token, set: hex, least: 64, prefixes: "dop_v1_ doo_v1_ dor_v1_ sntryu_ xkeysib-"},
	{kind: Token, set: hex, least: 32, prefixes: "shpat_ shpca_ shppa_ shpss_ dapi"},
	{kind: Token, set: hex, least: 40, prefixes: "pul- sbp_"},
	{kind: Token, set: wide, least: 50, prefixes: "pypi- PMAK-"},
	{kind: Token, set: plain, least: 40, prefixes: "lin_api_ ntn_ gsk_ xai- dp.pt."},
	{kind: Token, set: wide, least: 41, prefixes: "glsa_"},
	{kind: Token, set: upper, least: 27, prefixes: "NRAK-"},
	{kind: Token, set: wide, least: 100, prefixes: "ATATT3"},
	// The middle of a signed token (JWT). Its first part has the same beginning,
	// but any length.
	{kind: Token, set: dotted, least: 40, prefixes: "eyJ", after: '.'},
}

type prefix struct {
	text string
	form *form
}

var prefixes = func() (by [256][]prefix) {
	for i := range forms {
		for _, p := range strings.Fields(forms[i].prefixes) {
			by[p[0]] = append(by[p[0]], prefix{p, &forms[i]})
		}
	}
	return by
}()

func (t text) token(i int) (Kind, int) {
	for _, p := range prefixes[t.b[i]] {
		if !t.has(i, p.text) || p.form.after != 0 && (i == 0 || t.b[i-1] != p.form.after) {
			continue
		}
		if end := t.body(i+len(p.text), p.form); end > 0 {
			return p.form.kind, end
		}
	}
	return 0, 0
}

// body looks at what comes after a prefix. If separators are in it, it could also
// be a sentence about the prefix. So then it has to look drawn by lot: digits and
// capitals in the middle of the letters, much more than words have. A form of only
// capitals can be without a digit, so that one may be broken at one place anyway.
func (t text) body(i int, f *form) int {
	n, changes, breaks := 0, 0, 0
	last := byte(' ')
	for n < f.least {
		if i < len(t.b) && is(t.b[i], f.set) {
			c := t.b[i]
			if is(c, plain) && is(last, plain) &&
				(digit(c) != digit(last) || 'a' <= last && last <= 'z' && 'A' <= c && c <= 'Z') {
				changes++
			}
			last = c
			n++
			i++
			continue
		}
		if i, _ = t.gap(i); i < 0 || f.whole {
			return 0
		}
		breaks++
	}
	if (breaks > 1 || breaks == 1 && f.set != upper) && changes*8 < n {
		return 0
	}
	for i < len(t.b) && is(t.b[i], f.set) && !t.seam(i) {
		i++
	}
	return i
}

// The countries that have an IBAN, each with its length, from the registry of
// SWIFT.
const lengths = "AD24AE23AL28AT20AZ28BA20BE16BG22BH22BI27BR29BY28CH21CR22CY28CZ24DE22DJ27DK18DO28" +
	"EE20EG29ES24FI18FK18FO18FR27GB22GE22GI23GL18GR27GT28HN28HR21HU28IE22IL23IQ23IS26IT27" +
	"JO30KW30KZ20LB28LC32LI21LT20LU20LV21LY25MC27MD24ME22MK19MN20MR27MT31MU30NI28NL18NO15" +
	"OM23PK24PL28PS29PT25QA29RO24RS22RU33SA24SC31SD18SE24SI19SK24SM27SO23ST25SV28TL23TN24" +
	"TR26UA29VA22VG24XK20YE30"

const longest = 33 // of these

func length(country string) int {
	for i := 0; i < len(lengths); i += 4 {
		if lengths[i:i+2] == country {
			return int(lengths[i+2]-'0')*10 + int(lengths[i+3]-'0')
		}
	}
	return 0
}

func (t text) iban(i int) int {
	var b [longest]byte
	var room [longest]int
	sizes := room[:0]
	n, digits, want := 0, 0, longest
	for {
		start := n
		for ; i < len(t.b) && is(t.b[i], plain) && !(n == want && t.seam(i)); i++ {
			if n == want {
				return 0
			}
			c := t.b[i]
			if digit(c) {
				digits++
			} else if c >= 'a' {
				c -= 'a' - 'A'
			}
			if digit(c) != (n == 2 || n == 3) && n < 4 {
				return 0
			}
			b[n] = c
			if n++; n == 4 {
				if want = length(string(b[:2])); want == 0 {
					return 0
				}
			}
		}
		if n == start {
			return 0
		}
		sizes = append(sizes, n-start)
		if n == want {
			break
		}
		if i, _ = t.gap(i); i < 0 {
			return 0
		}
	}
	// In other groups than usual it could be words, so then half has to be digits.
	if len(sizes) > 1 && !fours(sizes) && digits*2 < n {
		return 0
	}
	if check := string(b[2:4]); check < "02" || check > "98" {
		return 0
	}
	rest := 0
	for j := range n {
		if c := b[(j+4)%n]; digit(c) {
			rest = (rest*10 + int(c-'0')) % 97
		} else {
			rest = (rest*100 + int(c-'A') + 10) % 97
		}
	}
	if rest != 1 {
		return 0
	}
	return i
}

// fours is how cards and accounts are written: groups of four, and what is left.
func fours(sizes []int) bool {
	for i, n := range sizes {
		if n > 4 || n < 4 && i < len(sizes)-1 {
			return false
		}
	}
	return true
}

// behindWord is for card: letters stand right before it.
const behindWord = -2

// card needs to know where a number just before this one ended, or -1. One in ten
// rows of digits passes Luhn, so digits in odd groups only count if no other
// numbers are beside them, no word is right at them, and no date is in them.
func (t text) card(i, before int) int {
	if i > 1 && t.b[i-1] == '.' && digit(t.b[i-2]) && !t.seam(i) {
		return 0 // the end of a fraction
	}
	alone := before != behindWord
	first := alone // nothing before it, at all or on its line
	if before >= 0 {
		if next, line := t.gap(before); next == i {
			alone, first = t.soft(before, i), line
		}
	}
	var b [19]byte
	var room [len(b)]int
	sizes := room[:0]
	n, lines := 0, false
	for {
		start := n
		for ; i < len(t.b) && digit(t.b[i]); i++ {
			if n > start && t.seam(i) && issued(b[:n]) && luhn(b[:n]) {
				break
			}
			if n == len(b) {
				return 0
			}
			b[n] = t.b[i] - '0'
			n++
		}
		// What comes after a point does not count: a table with an empty cell
		// has .0 behind each whole number.
		if n == start || !t.word(i) {
			return 0
		}
		sizes = append(sizes, n-start)
		next, line := t.gap(i)
		more := next >= 0 && digit(t.b[next])
		if issued(b[:n]) && luhn(b[:n]) {
			usual := fours(sizes) || len(sizes) == 3 && sizes[0] == 4 && sizes[1] == 6
			odd := alone && (!more || t.soft(i, next)) || !lines && first && (!more || line)
			if i < len(t.b) && is(t.b[i], plain) && !t.seam(i) { // such as 12kg
				odd = false
			}
			if len(sizes) == 1 || (usual || odd) && !dated(b[:n], sizes) {
				return i
			}
		}
		if !more {
			return 0
		}
		lines = lines || line
		i = next
	}
}

// dated says whether a date with a whole year is in these groups, such as those of
// 24-12-2026 - 30-12-2026, or whether each group is of a date: 24122026, 2412 2026
// or 24-12-26.
func dated(b []byte, sizes []int) bool {
	size := func(i int) int {
		if i < len(sizes) {
			return sizes[i]
		}
		return 0
	}
	all := true
	for i, at := 0, 0; i < len(sizes); i++ {
		n, two, three := sizes[i], size(i+1), size(i+2)
		switch {
		case three == 4 && date(b[at:], n, two, 4):
			return true
		case n == 8 && date(b[at:], 2, 2, 4):
		case n == 4 && two == 4 && date(b[at:], 2, 2, 4):
			i, n = i+1, 8
		case three == 2 && date(b[at:], n, two, 2):
			i, n = i+2, n+two+2
		default:
			all = false
		}
		at += n
	}
	return all
}

// date looks at a day, a month and a year of so many digits. In some countries the
// month comes first.
func date(b []byte, day, month, year int) bool {
	if day > 2 || month > 2 {
		return false
	}
	number := func(b []byte) (n int) {
		for _, d := range b {
			n = n*10 + int(d)
		}
		return n
	}
	d, m, y := number(b[:day]), number(b[day:day+month]), number(b[day+month:day+month+year])
	return min(d, m) > 0 && min(d, m) <= 12 && max(d, m) <= 31 && (year == 2 || y >= 1900 && y < 2100)
}

// issued says whether cards of this length begin like this.
func issued(b []byte) bool {
	if len(b) < 14 {
		return false
	}
	four := int(b[0])*1000 + int(b[1])*100 + int(b[2])*10 + int(b[3])
	in := func(from, to int) bool { return from <= four && four <= to }
	switch len(b) {
	case 14: // Diners
		return in(3000, 3059) || in(3090, 3099) || in(3600, 3699) || in(3800, 3999)
	case 15: // American Express
		return in(3400, 3499) || in(3700, 3799)
	case 16: // Mir, Mastercard, JCB, Visa, Maestro, Discover, UnionPay, RuPay, Troy
		return in(2200, 2204) || in(2221, 2720) || in(3528, 3589) || in(4000, 5899) || in(6000, 6999) || in(8100, 8299) || four == 9792
	}
	return in(2200, 2204) || in(3528, 3589) || in(5000, 5099) || in(5600, 5899) || in(6000, 6999) || len(b) == 19 && in(4000, 4999)
}

func luhn(b []byte) bool {
	sum := 0
	for i := range b {
		d := int(b[len(b)-1-i])
		if i%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}
