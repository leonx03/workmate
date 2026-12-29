// Package sift is the check on the way out of a private thread: it looks in a
// text for private keys, tokens, numbers of cards and numbers of bank accounts.
// It says what kind, how many and on which line, and never the value, also not
// in an error.
package sift

import (
	"bytes"
	"errors"
	"io"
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

// Look reads a text to its end and says what is in it. An error means that it
// could not look, and says nothing about what is in there: whoever calls it stops
// then too.
func Look(r io.Reader) ([]Found, error) {
	b, err := io.ReadAll(io.LimitReader(r, most+1))
	if err != nil {
		return nil, errRead
	}
	if len(b) > most {
		return nil, errSize
	}
	t, ok := clean(b)
	if !ok {
		return nil, errText
	}
	return t.all(), nil
}

// A text after clean has one form for each separator: a space, a dash or a line
// end. A character outside ASCII that is none of these is a zero.
type text []byte

// clean writes over b. It says no if b is not text that can be looked at.
func clean(b []byte) (text, bool) {
	// These have only plain characters, but what one reads in them is packed.
	for _, p := range []string{"%PDF-", "%!PS", `{\rtf`} {
		if bytes.HasPrefix(b, []byte(p)) {
			return nil, false
		}
	}
	t := b[:0]
	for i := 0; i < len(b); {
		c, size := rune(b[i]), 1
		if c >= utf8.RuneSelf {
			if c, size = utf8.DecodeRune(b[i:]); c == utf8.RuneError && size == 1 {
				return nil, false
			}
		}
		next := byte(0)
		if i+size < len(b) {
			next = b[i+size]
		}
		i += size
		switch {
		case c == '\r' && next == '\n':
		case c == '\r' || c == '\n':
			t = append(t, '\n')
		case c == '\\' && (next == 'n' || next == 'r' || next == 't'):
			// A line end as JSON and code write it. It is no line of this text.
			t = append(t, ' ', ' ')
			i++
		case c == '\t' || c == '\v' || c == '\f':
			t = append(t, ' ')
		case c == 0x1b: // the colours of a terminal
			t = append(t, 0)
		case c < ' ' || c == 0x7f:
			return nil, false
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
	return t, true
}

// all goes from one piece of letters and digits to the next. What begins at a
// piece is looked at only so far as a value can be long, so the time grows with
// the size and with nothing else.
func (t text) all() []Found {
	var all []Found
	line := 1
	open := false // a private key began and did not end yet
	digits := -1  // where the piece before ended, if that was a number
	for i := 0; i < len(t); {
		if !is(t[i], plain) {
			if t[i] == '\n' {
				line++
			}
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
		if end == 0 {
			kind, end = 0, i
		}
		for end < len(t) && is(t[end], plain) {
			end++
		}
		if kind != 0 {
			all = add(all, kind, line)
		}
		digits = -1
		if kind == 0 && digit(t[end-1]) {
			digits = end
		}
		line += bytes.Count(t[i:end], []byte{'\n'})
		i = end
	}
	return all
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
	for j := i; j < len(t) && j-i <= mostGap; j++ {
		switch t[j] {
		case '\n':
			line = true
		case ' ', '-':
		default:
			if j == i {
				return -1, false
			}
			return j, line
		}
	}
	return -1, false
}

func (t text) has(i int, s string) bool {
	return len(t)-i >= len(s) && string(t[i:i+len(s)]) == s
}

// marker finds the line before or after a private key, such as BEGIN RSA
// PRIVATE KEY with dashes around it. The functions from here on give where the
// value ends, or 0.
func (t text) marker(i int, word string) int {
	if !t.has(i, word) {
		return 0
	}
	before := i - 1
	for before > 0 && i-before < mostGap && t[before] == ' ' {
		before--
	}
	if before < 0 || t[before] != '-' {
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
		for n := 0; i < len(t) && is(t[i], plain); n++ {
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
	{kind: PrivateKey, set: upper, least: 58, prefixes: "AGE-SECRET-KEY-1"},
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
	for _, p := range prefixes[t[i]] {
		if !t.has(i, p.text) || p.form.after != 0 && (i == 0 || t[i-1] != p.form.after) {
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
// capitals in the middle of the letters, much more than words have.
func (t text) body(i int, f *form) int {
	n, changes, broken := 0, 0, false
	last := byte(' ')
	for n < f.least {
		if i < len(t) && is(t[i], f.set) {
			c := t[i]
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
		broken = true
	}
	if broken && changes*8 < n {
		return 0
	}
	for i < len(t) && is(t[i], f.set) {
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
		for ; i < len(t) && is(t[i], plain); i++ {
			if n == want {
				return 0
			}
			c := t[i]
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

// card needs to know where a number just before this one ended, or -1. One in ten
// rows of digits passes Luhn, so digits in odd groups only count if no other
// numbers are beside them.
func (t text) card(i, before int) int {
	if i > 1 && t[i-1] == '.' && digit(t[i-2]) {
		return 0 // the end of a fraction
	}
	alone, first := true, true // nothing before it, at all or on its line
	if before >= 0 {
		if next, line := t.gap(before); next == i {
			alone, first = false, line
		}
	}
	var b [19]byte
	var room [len(b)]int
	sizes := room[:0]
	n, lines := 0, false
	for {
		start := n
		for ; i < len(t) && digit(t[i]); i++ {
			if n == len(b) {
				return 0
			}
			b[n] = t[i] - '0'
			n++
		}
		if n == start || i < len(t) && is(t[i], plain) || i+1 < len(t) && t[i] == '.' && digit(t[i+1]) {
			return 0
		}
		sizes = append(sizes, n-start)
		next, line := t.gap(i)
		more := next >= 0 && digit(t[next])
		if issued(b[:n]) && luhn(b[:n]) {
			usual := fours(sizes) || len(sizes) == 3 && sizes[0] == 4 && sizes[1] == 6
			if len(sizes) == 1 || usual || alone && !more || !lines && first && (!more || line) {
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
