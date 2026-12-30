package sift

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// All values here are made up when the test runs, so that no text in this file
// looks like a real one.

const (
	small   = "abcdefghijklmnopqrstuvwxyz"
	letters = small + "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	numbers = "0123456789"
)

// drawn gives n characters out of a set, the same ones each time.
func drawn(set string, n int) string {
	r := rand.New(rand.NewSource(int64(n)))
	b := make([]byte, n)
	for i := range b {
		b[i] = set[r.Intn(len(set))]
	}
	return string(b)
}

// card adds the digit to the end that makes it right.
func card(start string) string {
	for d := range 10 {
		all, sum := start+fmt.Sprint(d), 0
		for i := range len(all) {
			v := int(all[len(all)-1-i] - '0')
			if i%2 == 1 {
				v = v/5 + v%5*2 // the digits of 2v together
			}
			sum += v
		}
		if sum%10 == 0 {
			return all
		}
	}
	panic("no digit fits")
}

// iban puts the check digits between a country and an account.
func iban(country, account string) string {
	var n strings.Builder
	for _, r := range account + country + "00" {
		if r >= 'A' {
			fmt.Fprint(&n, r-'A'+10)
		} else {
			n.WriteRune(r)
		}
	}
	v, _ := new(big.Int).SetString(n.String(), 10)
	return fmt.Sprintf("%s%02d%s", country, 98-new(big.Int).Mod(v, big.NewInt(97)).Int64(), account)
}

// other gives the value with another digit at i.
func other(s string, i int) string {
	return s[:i] + string('0'+(s[i]-'0'+1)%10) + s[i+1:]
}

// groups puts something between every n characters.
func groups(s string, n int, between string) string {
	var all []string
	for c := range slices.Chunk([]byte(s), n) {
		all = append(all, string(c))
	}
	return strings.Join(all, between)
}

func key(kind, edge string) string {
	return edge + "BEGIN " + kind + "PRIVATE" + " KEY" + edge
}

func look(t *testing.T, text string) []Found {
	t.Helper()
	got, err := Look(strings.NewReader(text))
	if err != nil {
		t.Fatalf("could not look: %v", err)
	}
	return got
}

// one expects one value in the text, on the first line.
func one(t *testing.T, what, text string, kind Kind) {
	t.Helper()
	if got := look(t, text); !slices.Equal(got, []Found{{kind, 1, 1}}) {
		t.Errorf("%s: got %v, want one %v on line 1", what, got, kind)
	}
}

func none(t *testing.T, what, text string) {
	t.Helper()
	if got := look(t, text); len(got) != 0 {
		t.Errorf("%s: got %v, want nothing", what, got)
	}
}

var (
	visa   = card("4" + drawn(numbers, 14))
	amex   = card("37" + drawn(numbers, 12))
	diners = card("36" + drawn(numbers, 11))
	dutch  = iban("NL", "MADE"+drawn(numbers, 10))
	malta  = iban("MT", "MADE"+drawn(numbers, 5)+"0A1B2C3D4E5F6G7H8J")
	norway = iban("NO", drawn(numbers, 11))
	github = "gh" + "p_" + drawn(letters+numbers, 36)
	claude = "sk-" + "ant-" + "api03-" + drawn(letters+numbers+"-_", 93) + "AA"
)

func TestPrivateKeys(t *testing.T) {
	for _, kind := range []string{"", "RSA ", "EC ", "DSA ", "OPENSSH ", "ENCRYPTED "} {
		body := groups(drawn(letters+numbers, 400), 64, "\n")
		whole := key(kind, "-----") + "\n" + body + "\n" + strings.Replace(key(kind, "-----"), "BEGIN", "END", 1)
		one(t, kind, whole, PrivateKey)
		one(t, kind+"in JSON", `{"key": "`+strings.ReplaceAll(whole, "\n", `\n`)+`"}`, PrivateKey)
		one(t, kind+"with Windows line ends", strings.ReplaceAll(whole, "\n", "\r\n"), PrivateKey)
		one(t, kind+"cut off at the end", whole[:200], PrivateKey)
		if got := look(t, whole[100:]); len(got) != 1 || got[0].Kind != PrivateKey {
			t.Errorf("%scut off at the start: got %v", kind, got)
		}
		if got := look(t, whole+"\n"+whole); len(got) != 2 {
			t.Errorf("%stwo: got %v", kind, got)
		}
	}
	one(t, "PGP", strings.Replace(key("PGP ", "-----"), "KEY", "KEY BLOCK", 1), PrivateKey)
	one(t, "SSH2", key("SSH2 ENCRYPTED ", "---- "), PrivateKey)
	one(t, "broken marker", "-----BEGIN RSA\n  PRIVATE\u00a0 "+"KEY-----", PrivateKey)
	one(t, "PuTTY", "PuTTY-User-"+"Key-File-3: ssh-ed25519", PrivateKey)
	for _, start := range []string{"KEY-1", "KEY-PQ-1"} { // the second one since age 1.3
		one(t, "age", "AGE-SECRET-"+start+drawn("QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L", 58), PrivateKey)
	}

	none(t, "public key", strings.Replace(key("", "-----"), "PRIVATE", "PUBLIC", 1))
	none(t, "certificate", "-----BEGIN CERTIFICATE-----\n"+drawn(letters+numbers, 64))
	none(t, "prose", "Where to BEGIN with a PRIVATE KEY, and how to end")
}

func TestTokens(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range forms {
		for _, p := range strings.Fields(f.prefixes) {
			if seen[p] {
				t.Errorf("%s is there twice", p)
			}
			seen[p] = true
			set := ""
			for c := range 128 {
				if class[c]&f.set != 0 {
					set += string(rune(c))
				}
			}
			start := ""
			if f.after != 0 {
				start = "x" + string(f.after)
			}
			// Marks are drawn too, but not at the edges and not two together.
			body := []byte(drawn(set, f.least))
			for i, c := range body {
				if !is(c, plain) && (i%7 != 3 || i == len(body)-1) {
					body[i] = '7'
				}
			}
			whole := start + p + string(body)
			one(t, p, "KEY="+whole+", and more", f.kind)
			one(t, p+" in JSON", `{"a":"b\n`+whole+`"}`, f.kind)
			if short := "KEY=" + whole[:len(whole)-1] + ", and more"; strings.HasPrefix(p, "sk-") && p != "sk-" {
				one(t, p+" one short, which is still one that begins with sk-", short, f.kind)
			} else {
				none(t, p+" one short", short)
			}
			none(t, p+" alone", "it begins with "+start+p+" and after that come many letters, such as those of this line, since 2021 or before that")
			if f.whole {
				continue
			}
			at := len(start+p) + 3
			for what, between := range map[string]string{"a line end": "\n", "a Windows line end and spaces": "\r\n    ", "a space": " ", "a no-break space": "\u00a0", "an invisible mark": "\u200b"} {
				one(t, p+" with "+what, whole[:at]+between+whole[at:], f.kind)
			}
		}
	}
	one(t, "in groups", "gh"+"p_"+groups(github[4:], 4, " "), Token)
	one(t, "with dashes", "gh"+"p_"+groups(github[4:], 6, "-"), Token)
	one(t, "a longer one", claude, Token)
	one(t, "a longer one over lines", groups(claude, 40, "\n"), Token)
	one(t, "SendGrid", "S"+"G."+drawn(letters+numbers, 22)+"."+drawn(letters+numbers, 43), Token)
	one(t, "the longer one of GitHub", "gh"+"s_123456_ey"+"J"+drawn(letters, 40)+".ey"+"J"+drawn(letters, 90)+"."+drawn(letters, 80), Token)
	one(t, "a signed token", "Bearer ey"+"J"+drawn(letters, 33)+".ey"+"J"+drawn(letters+numbers, 90)+"."+drawn(letters, 43), Token)

	none(t, "part of a word", "ta"+"sk-"+drawn(letters+numbers, 40))
	none(t, "names of parts of a page", "sk-loading-indicator-of-a-button sk-circle-fade-dot-number-12-of-the-large-one")
	none(t, "a region", "ASIA 2026 Q1 SALES 12 A 13 B 14 C")
}

func TestCards(t *testing.T) {
	for what, start := range map[string]string{
		"Visa": "4" + drawn(numbers, 14), "Visa of 19": "4" + drawn(numbers, 17),
		"Mastercard": "55" + drawn(numbers, 13), "Mastercard from 2": "2221" + drawn(numbers, 11),
		"American Express": "34" + drawn(numbers, 12), "Diners": "305" + drawn(numbers, 10),
		"Discover": "6011" + drawn(numbers, 11), "JCB": "3528" + drawn(numbers, 11),
		"UnionPay of 19": "62" + drawn(numbers, 16), "Maestro of 17": "6703" + drawn(numbers, 12),
	} {
		c := card(start)
		one(t, what, "paid with "+c+".", Card)
		for i := range c {
			// Another digit at the start can be another kind of card, but is never right.
			none(t, what+" with one other digit", "paid with "+other(c, i)+".")
		}
	}
	none(t, "one digit less", visa[:15])
	none(t, "one digit more", visa+"0")
	for _, c := range []string{visa, amex, diners} {
		for n := 1; n < len(c); n++ {
			for _, between := range []string{" ", "-", "\n", " - ", "\r\n\t", "\u00a0", "\u2013", "\u202f", "\u200b", `\n`} {
				one(t, fmt.Sprintf("%d digits in groups of %d with %q", len(c), n, between), "card "+groups(c, n, between)+" valid", Card)
				none(t, "the same with one other digit", "card "+groups(other(c, 9), n, between)+" valid")
			}
			one(t, "broken at one place", c[:n]+"\n"+c[n:], Card)
		}
	}
	one(t, "4-6-5", amex[:4]+" "+amex[4:10]+" "+amex[10:], Card)
	one(t, "between other numbers", "12 "+groups(visa, 4, " ")+" 123", Card)
	one(t, "in a table", "7;"+visa+";123", Card)
	if got := look(t, "12345\n"+groups(visa, 2, " ")+"\n12345"); !slices.Equal(got, []Found{{Card, 1, 2}}) {
		t.Errorf("on a line of its own: got %v", got)
	}
}

// A whole number is still one when a table or a sentence goes on behind it.
func TestAfterACard(t *testing.T) {
	for _, c := range []string{visa, amex, diners, groups(visa, 4, " ")} {
		for _, after := range []string{".0", ".00", ".000000", ",0", ",00", ",-", ".", "...", ".\n0", ". 0", ".12/27", ".123", ".0;5", "/0", ":0", "_0", "|0"} {
			one(t, "a card with "+after, "7;"+c+after+"\n", Card)
			none(t, "the same with one other digit", "7;"+other(c, 8)+after+"\n")
		}
	}
	none(t, "a fraction", "0."+visa+" 12."+visa)
	// So is one with a unit or the name of a currency right behind it, but not a piece of a code.
	for _, c := range []string{visa, amex, groups(visa, 4, " "), groups(visa, 4, "-")} {
		for _, after := range []string{"EUR", "eur", "x", "kg.", "EUR 12", "%4E", "=4E", `\u004e`, `\u004e1`} {
			one(t, "a card with "+after, "7;"+c+after, Card)
			none(t, "the same with one other digit", "7;"+other(c, 8)+after)
		}
		none(t, "a piece of a code", "7;"+c+"a1")
	}
	none(t, "digits in odd groups before a word", groups(visa, 5, " ")+"kg")
}

// What the version before this one found is still found: it did not read escapes.
func TestStillFound(t *testing.T) {
	values := map[string]Kind{visa: Card, amex: Card, groups(visa, 4, " "): Card, dutch: IBAN, iban("DE", drawn(numbers, 18)): IBAN, github: Token, claude: Token}
	for v, kind := range values {
		// The last byte of a letter, such as e with a hook, is no order to a terminal.
		for _, before := range []string{"a=C4=9B ", "a%C4%9B=", "a=C5=9B:", "a=D0=9B ", "a%EF%BC%9B ", "a=EF=BC=9B-", "=1b[", "=1B[", "%1b[", "a=9B0 ", "a=C4=9B-"} {
			one(t, fmt.Sprintf("%v after %q", kind, before), before+v, kind)
		}
		for _, after := range []string{"%4E", "=4E", `\u004e`, `\x4e`, "%C4%9B", "=9B", "=C4=9B1", "%22", "=\n12345", "=\r\nmore"} {
			one(t, fmt.Sprintf("%v before %q", kind, after), "a "+v+after, kind)
		}
	}
	for n := 1; n < 16; n++ { // a number on the next line of a mail is another one
		one(t, "a card in two pieces", visa[:n]+"\n"+visa[n:]+"=\n12345", Card)
		if got := look(t, "12345=\n"+visa[:n]+"\n"+visa[n:]); !slices.Equal(got, []Found{{Card, 1, 2}}) {
			t.Errorf("a card in two pieces at %d behind a number: got %v", n, got)
		}
	}
	for v, kind := range values { // a real colour in the value, and a written one before it
		one(t, fmt.Sprintf("%v in colours after a written order", kind), "=1B["+v[:3]+"\x1b[0m"+v[3:], kind)
	}
	one(t, "an account after an order that is cut off", "\x1b[=0"+iban("BE", drawn(numbers, 12)), IBAN)
	one(t, "a card in odd groups before an escape and a number", groups(visa, 5, " ")+"%0A12", Card)
	// What only stands there as an order is looked at too, however that is written.
	for _, o := range escapes {
		if strings.HasSuffix(strings.ToLower(o), "1b") {
			o += "["
		}
		one(t, "a card as the numbers of "+o, "is "+o+visa+"m", Card)
	}
}

// What stands right before a value can be the end of an escape, or a word.
func TestEscapes(t *testing.T) {
	marker := key("RSA ", "-----")
	values := map[string]Kind{visa: Card, amex: Card, card("2221" + drawn(numbers, 11)): Card, card("6011" + drawn(numbers, 11)): Card, dutch: IBAN,
		iban("DE", drawn(numbers, 18)): IBAN, iban("BE", drawn(numbers, 12)): IBAN, github: Token, claude: Token, "A3-" + drawn("ABCDEFGHJK234567", 37): Token, marker: PrivateKey}
	for v, kind := range values {
		for _, before := range []string{"token%3D", "token%3d", "token=3D", `token\u003d`, `token\u003D`, `a\u003e`, `a\\u003d`, `token\x3d`, "a%20", "a=20", "a%22", "a%27", "a%40", "a%0A", "a=0A", "a%2F", "a%7C",
			"a=C2=A0", "a%C2%A0", `a\u00a0`, `a\u000a`, `a\u0000`, `a\u001b[0m`, `a\x1b[1;31m`, "a%1B[0m", `a\u009b0m`, "a%C4%9B", "a=C4=9B", "a%EF%BC%9B", "a=9b", "token=", "token==", "a%", "100% ", `a\\`, "a=\n", "a=\r\n", "%%", "=="} {
			text := before + v
			if n := strings.Count(before, "\n"); n > 0 {
				if got := look(t, text); !slices.Equal(got, []Found{{kind, 1, 2}}) {
					t.Errorf("%v after %q: got %v", kind, before, got)
				}
				continue
			}
			one(t, fmt.Sprintf("%v after %q", kind, before), text, kind)
			one(t, fmt.Sprintf("%v after %q and before another", kind, before), text+"%22 and=20more", kind)
			if kind == Card {
				none(t, "the same with one other digit", before+other(v, 6))
			}
		}
	}
	for what, text := range map[string]string{"an address": groups(visa, 4, "%20"), "an address with dashes": groups(visa, 4, "%2D"), "JSON": groups(visa, 4, `\u0020`), "a saved mail": visa[:9] + "=\n" + visa[9:], "all of it": "q=%7B%22card%22%3A%22" + groups(visa, 4, "%20") + "%22%7D"} {
		one(t, "a card in "+what, text, Card)
	}
	one(t, "an account in an address", "to="+groups(dutch, 4, "%20"), IBAN)
	one(t, "a token over lines of a mail", "a=3D"+claude[:60]+"=\r\n"+claude[60:], Token)
	one(t, "a private key in an address", strings.ReplaceAll(marker, " ", "%20"), PrivateKey)
	for _, before := range []string{"VISA", "visa", "%B", "card", "PAN", "a_", "\u00e9", "\u00e9a"} {
		for _, c := range []string{visa, amex, groups(visa, 4, " "), groups(visa, 4, "-"), amex[:4] + " " + amex[4:10] + " " + amex[10:]} {
			one(t, "a card after "+before, before+c+"^", Card)
			none(t, "the same with one other digit", before+other(c, 3)+"^")
			none(t, "a longer number after "+before, before+strings.ReplaceAll(strings.ReplaceAll(c, " ", ""), "-", "")+"12345")
		}
		if before != "a_" && before != "\u00e9" {
			none(t, "a word with a number, and another one", before+visa[:3]+" "+visa[3:])
		}
	}
	none(t, "what is no escape", `C:\users\xerox %zz =zz 100%, 5=5 \u12 \x1 % = \`)
	if got, err := Look(strings.NewReader("a \\u0000 b %00 c =00")); err != nil || len(got) > 0 {
		t.Errorf("a character that only stands there as an escape: %v and %v", got, err)
	}
}

// Two dates can have the digits of a card.
func TestDates(t *testing.T) {
	alike := 0
	for _, form := range [][2]string{{"02-01-2006", " - 02-01-2006"}, {"02-01-2006", " \u2013 02-01-2006"}, {"2-1-2006", " - 2-1-2006"}, {"02 01 2006", " 02 01 2006"}, {"02-01-2006", "\n02-01-2006"}, {"02012006", " - 02012006"}, {"01-02-2006", " - 01-02-2006"}, {"02-01-2006", " 40000005"}} {
		for from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); from.Year() == 2026; from = from.AddDate(0, 0, 1) {
			for days := range 31 {
				text := from.Format(form[0]) + from.AddDate(0, 0, days).Format(form[1])
				var b []byte
				for _, c := range []byte(text) {
					if digit(c) {
						b = append(b, c-'0')
					}
				}
				if issued(b) && luhn(b) {
					alike++
				}
				if got := look(t, text); len(got) > 0 {
					t.Fatalf("%q: got %v", text, got)
				}
			}
		}
	}
	// Three with a short year, and two with day and month in one group.
	r := rand.New(rand.NewSource(5))
	for range 200000 {
		day := func(form string) string {
			return time.Date(1940+r.Intn(100), time.Month(1+r.Intn(12)), 1+r.Intn(28), 0, 0, 0, 0, time.UTC).Format(form)
		}
		for _, text := range []string{"22-0" + fmt.Sprint(1+r.Intn(4)) + day("-06") + " - " + day("02-01-06") + " - " + day("02-01-06"), fmt.Sprint(23+r.Intn(5)) + day("01 2006") + " " + day("0201 2006")} {
			b := []byte(strings.NewReplacer("-", "", " ", "").Replace(text))
			for i := range b {
				b[i] -= '0'
			}
			if !issued(b) || !luhn(b) {
				continue
			}
			alike++
			if got := look(t, text); len(got) > 0 {
				t.Fatalf("%q: got %v", text, got)
			}
		}
	}
	if alike < 20000 {
		t.Errorf("only %d of them have the digits of a card, so this tests little", alike)
	}
	one(t, "a card in halves", visa[:8]+" "+visa[8:], Card)
	one(t, "a card with a year in it", groups(card("411120261212202"), 4, " "), Card)
	one(t, "a card in twos with a date in it", groups(card("411111112612122"), 2, " "), Card)
}

// The ID of a key of AWS has few digits, or none. Broken at one place it is still found.
func TestFewDigits(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	const set = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	for range 5000 {
		v := []byte("AK" + "IA")
		for range 16 {
			v = append(v, set[r.Intn(len(set))])
		}
		at := 4 + r.Intn(16)
		for _, between := range []string{" ", "\n", "\r\n    "} {
			if got := look(t, "id "+string(v[:at])+between+string(v[at:])+"."); !slices.Equal(got, []Found{{Token, 1, 1}}) {
				t.Fatalf("broken at %d: got %v", at, got)
			}
		}
	}
	none(t, "a sentence about it", "AKIA IS HOW THE ID OF A KEY OF AWS BEGINS")
}

// What a terminal reads as an order and does not show: colours, places, titles
// and links.
var orders = []string{
	"\x1b[0m", "\x1b[m", "\x1b[1;38;2;255;100;0m", "\x1b[38:5:12m", "\x1b[K", "\x1b[?25h", "\x1b[2 q", "\u009b0m",
	"\x1b(B", "\x1b7", "\x1b(B\x1b[m", "\x1b]0;a title\a", "\x1b]8;;https://example.com/\x1b\\", "\x1b]8;;\a", "\x1bPq12\x1b\\",
}

func TestTerminal(t *testing.T) {
	marker := key("RSA ", "-----")
	for v, kind := range map[string]Kind{visa: Card, amex: Card, dutch: IBAN, malta: IBAN, strings.ToLower(dutch): IBAN, github: Token, claude: Token, marker: PrivateKey} {
		for _, o := range orders {
			one(t, fmt.Sprintf("%v after %q", kind, o), "token="+o+v, kind)
			one(t, fmt.Sprintf("%v between a word and %q", kind, o), "is"+o+v+o+"it", kind)
			for n := 1; n < len(v); n++ {
				one(t, fmt.Sprintf("%v with %q at %d", kind, o, n), "is"+o+v[:n]+o+v[n:]+o+"it", kind)
			}
			one(t, fmt.Sprintf("%v with %q everywhere", kind, o), groups(v, 1, o), kind)
			if kind == Card {
				one(t, fmt.Sprintf("a number, %q and a card", o), "12"+o+v+o+"34", kind)
				none(t, "one other digit", "is"+o+other(v, 5)+o+"it")
			}
			if got := look(t, o+"\r\n"+o+"\n"+o+v+o+"\n"+v); !slices.Equal(got, []Found{{kind, 1, 3}, {kind, 1, 4}}) {
				t.Errorf("%v on lines with %q: got %v", kind, o, got)
			}
		}
		// One that is cut off, or that nobody knows, hides nothing.
		for _, o := range []string{"\x1b", "\x1b[", "\x1b[3", "\x1b[1;31", "\x1b[1;", "\x1b[2 ", "\x1b(", "\x1b]", "\x1b]0;", "\x1b]0;a title ", "\x1bP", "\x1b_", "\x1b\u00e9", "\x1b\x1b", "\u009b", "\u009b3"} {
			one(t, fmt.Sprintf("%v after a cut %q", kind, o), "is"+o+v, kind)
			one(t, fmt.Sprintf("%v after a cut %q and a space", kind, o), "is"+o+" "+v, kind)
			if got := look(t, o+"\n"+v); !slices.Equal(got, []Found{{kind, 1, 2}}) {
				t.Errorf("%v on the line after a cut %q: got %v", kind, o, got)
			}
			if kind == Card {
				if got := look(t, o+"\n"+groups(v, 7, " ")); !slices.Equal(got, []Found{{kind, 1, 2}}) {
					t.Errorf("a card in groups after a cut %q: got %v", o, got)
				}
			}
		}
		one(t, "in a title", "\x1b]0;is "+v+"\a and more", kind)
		one(t, "in a link", "\x1b]8;;https://example.com/?a="+v+"\x1b\\here\x1b]8;;\x1b\\", kind)
	}
	one(t, "a card as the numbers of an order", "\x1b["+visa+"m", Card)
	for _, bad := range []string{"\x1b]0;caf\xe9\a", "\x1b]0;a\x00\a", "\x1b[0m\a", "\a"} {
		if got, err := Look(strings.NewReader(bad + visa)); got != nil || err != errText {
			t.Errorf("%q: got %v and %v", bad, got, err)
		}
	}
	for _, o := range orders {
		none(t, "numbers with a colour", strings.Repeat(o+"2026-12-29"+o+" order "+o+"40012345"+o+" at"+o+"16:15\n", 200))
	}
}

func TestAccounts(t *testing.T) {
	one(t, "the example that everybody uses", "GB82 WEST 1234 5698 7654 32", IBAN)
	if len(lengths)%4 != 0 {
		t.Fatal("a country has no length")
	}
	for i := 0; i < len(lengths); i += 4 {
		country := lengths[i : i+2]
		n := int(lengths[i+2]-'0')*10 + int(lengths[i+3]-'0')
		a := iban(country, drawn(numbers, n-4))
		one(t, country, "to "+a+".", IBAN)
		for _, m := range []int{n - 5, n - 3} { // one short and one long. The digits can be those of a card
			for _, f := range look(t, iban(country, drawn(numbers, m))) {
				if f.Kind == IBAN {
					t.Errorf("%s with %d characters is one", country, m+4)
				}
			}
		}
	}
	none(t, "no such country", iban("XX", drawn(numbers, 14)))
	for _, a := range []string{dutch, malta, norway} {
		for i := 2; i < len(a); i++ {
			if a[i] <= '9' {
				none(t, "one other digit", "to "+other(a, i)+".")
			}
		}
		one(t, "small letters", strings.ToLower(a), IBAN)
		for n := 1; n < len(a); n++ {
			for _, between := range []string{" ", "-", "\n", "\r\n  ", "\u00a0", "\u2011", "\u200b"} {
				one(t, fmt.Sprintf("groups of %d with %q", n, between), "to "+groups(a, n, between)+".", IBAN)
			}
		}
	}
	// 99 counts up to the same as 02, but a bank never gives it.
	for i := 0; ; i++ {
		if a := iban("NO", fmt.Sprintf("%011d", i)); a[2:4] == "02" {
			one(t, "02", a, IBAN)
			none(t, "99 for 02", "NO99"+a[4:])
			break
		}
	}
}

func TestLeftAlone(t *testing.T) {
	for _, text := range []string{
		"Order 2026-000123, order 10004567, order 300-1234567-1234567",
		"Orders:\n40012345\n40012346\n40012347\n40012348\n40012349\n40012350\n40012351",
		"2026-12-29 2026-12-30 2026-12-31 2027-01-01\n29-12-2026 30-12-2026\n20261229161530 20261229",
		"2026-12-29T16:15:30.123456789Z 1798560930 1798560930123 1798560930123456789",
		"06 12 34 56 78\n06 12 34 56 79\n+31 6 12345678\n06 98 76 54 32",
		"3.1415926535897932 0.4111111111111111 5.500000000000001e-05",
		"123e4567-e89b-12d3-a456-426614174000",
		drawn("0123456789abcdef", 32) + " " + drawn("0123456789abcdef", 40) + "\n" + drawn("0123456789abcdef", 64),
		"sha256:" + drawn("0123456789abcdef", 64) + " h1:" + drawn(letters+numbers+"+/", 43) + "=",
		"index 70c4bef944..aa35acc1b2 100644",
		"at 61 people were in the room, be 12 or no 13 of them late, and it 27 times",
		"",
	} {
		none(t, "text", text)
	}
	// Many hashes, dates and numbers of orders that count up.
	r := rand.New(rand.NewSource(1))
	var b strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&b, "%016x%016x%08x order 2026%06d of 2026-%02d-%02d %d\n", r.Uint64(), r.Uint64(), r.Uint32(), i, i%12+1, i%28+1, 40000000+i)
	}
	none(t, "a long list", b.String())
}

func TestPlaces(t *testing.T) {
	text := "first\r\n" + visa + " " + dutch + " " + card("55"+drawn(numbers, 13)) + "\r\n\n" + github + "\n" + groups(visa, 4, "\n") + "\r" + dutch
	want := []Found{{Card, 2, 2}, {IBAN, 1, 2}, {Token, 1, 4}, {Card, 1, 5}, {IBAN, 1, 9}}
	if got := look(t, text); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCouldNotLook(t *testing.T) {
	for _, c := range []struct {
		what string
		in   io.Reader
		want error
	}{
		{"an error", io.MultiReader(strings.NewReader(visa), iotest.ErrReader(errors.New(visa))), errRead},
		{"too large", io.LimitReader(endless{}, most+1), errSize},
		{"without an end", endless{}, errSize},
		{"a zip", strings.NewReader("PK\x03\x04\x14\x00\x00\x00" + visa), errText},
		{"a PDF", strings.NewReader("%PDF-1.7\n" + visa), errText},
		{"RTF", strings.NewReader(`{\rtf1 ` + visa + "}"), errText},
		{"UTF-16", strings.NewReader("\xff\xfe4\x001\x00"), errText},
		{"UTF-16 without a mark", strings.NewReader("4\x001\x00"), errText},
		{"another alphabet", strings.NewReader("caf\xe9 " + visa), errText},
	} {
		got, err := Look(c.in)
		if got != nil || err != c.want {
			t.Errorf("%s: got %v and %v, want %v", c.what, got, err, c.want)
		}
	}
	if got, err := Look(io.LimitReader(endless{}, most)); got != nil || err != nil {
		t.Errorf("the largest: got %v and %v", got, err)
	}
	one(t, "with a mark at the start", "\ufeff"+visa, Card)
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = '.'
	}
	return len(p), nil
}

// No text that comes out has a piece of a value in it.
func TestNeverTheValue(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	secret := drawn(letters+numbers, 64)
	for _, v := range []string{visa, amex, dutch, malta, github, claude, key("", "-----") + "\n" + secret} {
		for _, text := range []string{v, groups(v, 4, " "), v + "\x00", "%PDF-" + v} {
			got, err := Look(strings.NewReader(text))
			if err == nil && len(got) == 0 && text == v {
				t.Error("found nothing")
			}
			fmt.Fprintf(&out, "%v %+v %#v %v %#v\n", got, got, got, err, err)
		}
		_, err := Look(iotest.ErrReader(errors.New(v)))
		fmt.Fprintf(&out, "%v %+v %#v %v\n", err, err, err, errors.Unwrap(err))
	}
	for _, v := range []string{visa, amex, dutch, malta, github[4:], claude[13:], secret} {
		for i := range len(v) - 3 {
			if strings.Contains(out.String(), v[i:i+4]) {
				t.Fatal("a piece of a value came out")
			}
		}
	}
	// It has nothing to write with: no log, no files, no network.
	src, err := os.ReadFile("sift.go")
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n)\n")
	uses := regexp.MustCompile(`(?m)^\t"(.+)"$`).FindAllStringSubmatch(head, -1)
	if len(uses) == 0 {
		t.Error("cannot see what it uses")
	}
	for _, m := range uses {
		if !slices.Contains([]string{"bytes", "errors", "io", "slices", "strings", "unicode", "unicode/utf8"}, m[1]) {
			t.Errorf("it uses %s", m[1])
		}
	}
	if regexp.MustCompile(`\b(print|println|panic)\(`).Match(src) {
		t.Error("it prints or panics")
	}
}

// The time grows with the size and not with what is in it, and the size has an
// end. The limit is wide, because the computer can be busy.
func TestTime(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	mixed := make([]byte, 1<<16)
	for i := range mixed {
		mixed[i] = "0123456789 -\n.AKIaeyJNL_"[r.Intn(24)]
	}
	wide := strings.Repeat(" ", 31)
	for what, part := range map[string]string{
		"digits": "4", "digits apart": "4 ", "digits far apart": "4" + wide, "fours": "4111 ",
		"letters": "a", "accounts": "NL91 ", "accounts apart": "M T 3 1 ", "spaces": " ", "dashes": "-", "line ends": "\n",
		"prefixes": "ops_ ", "prefixes together": "ops_", "prefixes far apart": "ops_" + wide, "signed": ".eyJ ",
		"short prefixes": "sk-a ", "markers": "-BEGIN ", "markers with words": "-BEGIN PRIVATE ", "invisible": "4\u200b", "escapes": `4\n`,
		"written": "%3D4", "written far apart": "4%20", "written in JSON": `4\u0020`, "not written": "%22", "written orders": `\u001b[0m4`, "written titles": `\u001b]4`, "a mail": "4=\n", "cards before letters": "4111a ", "cards after letters": "a4111 ", "a long word": strings.Repeat("a", 1<<16) + "4 ", "dates": "24-12-2026 ",
		"orders": "\x1b[0m4", "orders in accounts": "\x1b[mM\x1b[mT3", "orders and prefixes": "sk-a\x1b[m", "orders and long prefixes": "\x1b[mops_", "orders cut off": "\x1b[", "titles cut off": "\x1b]", "titles": "\x1b]4\a", "a long title": "\x1b]" + strings.Repeat("4 ", 1<<15), "a long order": "\x1b[" + strings.Repeat("4", 1<<16), "a long short order": "\x1b" + strings.Repeat(" ", 1<<16),
		"mixed": string(mixed),
	} {
		text := strings.Repeat(part, most/len(part))
		start := time.Now()
		look(t, text)
		took := time.Since(start)
		t.Logf("%s: %v", what, took.Round(time.Millisecond))
		if took > 20*time.Second {
			t.Errorf("%s: took %v", what, took)
		}
	}
}

// Whatever comes in, it ends without a crash, and a value after it is found.
func TestStrange(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	parts := []string{"4", "4111", visa, dutch, github, "NL", "eyJ", ".eyJ", "sk-", "ops_", "-----BEGIN", "END", "PRIVATE", "KEY", " ", "-", "\n", "\r", "\\", "\\n", ".", "\u200b", "\u00e9", "\U0001f511", "%", "=", "3D", "%3D", "\\u00", "\\u003d", "\\u001b", "\xff", "\x00", "%PDF-", "\x1b", "[", "]", "0m", "\a", "\u009b"}
	for range 50000 {
		var b strings.Builder
		for range r.Intn(12) {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		got, err := Look(strings.NewReader(b.String() + ";\n;" + dutch))
		if err == nil && (len(got) == 0 || got[len(got)-1].Kind != IBAN) {
			t.Fatalf("not found after %q", b.String())
		}
	}
}
