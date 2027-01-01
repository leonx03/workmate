package toolbox

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Known are services that Workmate knows by name. There is no address with them: who sets one up finds
// that at the service.
var Known = []string{"Gmail", "Google Calendar", "Slack", "Composio", "Linear", "Notion", "GitHub"}

// address is all that looks like a place to go to: a person who reads it on a card could follow it.
var addressLike = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*:/*[^\s]*[/@.][^\s]*|[^\s]*@[^\s]+|[^\s]*[\p{L}\p{N}]\.[\p{L}\p{N}-]{2,}[^\s]*|[^\s]*\d+\.\d+\.\d+\.\d+[^\s]*|[^\s]*//[^\s]*|\b(?:javascript|data|mailto):[^\s]*`)

// Plain makes one line of what an agent says, as a card shows it: at most this many characters, without
// what hides text or turns it around. Left says that something which looks like an address was taken out.
func Plain(s string, most int) (text string, left bool) {
	if r := []rune(s); len(r) > 20*most { // what is so far away is not shown anyway
		s = string(r[:20*most])
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\u2800': // also each kind of line break
			return ' '
		case strings.ContainsRune("\u2024\u3002\uff0e\uff61\ufe52", r): // a browser takes these for a dot
			return '.'
		case !unicode.IsGraphic(r), r == unicode.ReplacementChar, strings.ContainsRune("\u034f\u115f\u1160\u17b4\u17b5\u3164\uffa0", r), unicode.Is(unicode.Variation_Selector, r):
			return -1
		}
		return r
	}, s)
	text = addressLike.ReplaceAllString(s, "…")
	left = text != s
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > most {
		text = strings.TrimSpace(string(r[:most-1])) + "…"
	}
	if strings.Trim(text, "… ") == "" {
		text = ""
	}
	return text, left
}

// Words gives the words of a text, without capitals, signs and addresses.
func Words(text string) []string {
	text = addressLike.ReplaceAllString(text, " ")
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
}

// Says reports whether a text has all words of a name, whole and one after the other. Letters that only
// look the same are others.
func Says(text, name string) bool { return says(Words(text), Words(name)) }

func says(text, name []string) bool {
	for i := range text {
		if len(name) > 0 && len(text)-i >= len(name) && slices.Equal(text[i:i+len(name)], name) {
			return true
		}
	}
	return false
}

// Search gives the place of the one that an agent means, or -1: with just that name, else the first that
// has all of these words, and else the only one whose whole name was said.
func Search(asked string, names []string) int {
	words := Words(asked)
	if len(words) == 0 {
		return -1
	}
	if i := slices.IndexFunc(names, func(n string) bool { return slices.Equal(Words(n), words) }); i >= 0 {
		return i
	}
	if i := slices.IndexFunc(names, func(n string) bool { return says(Words(n), words) }); i >= 0 {
		return i
	}
	at := -1
	for i, n := range names {
		if says(words, Words(n)) {
			if at >= 0 {
				return -1
			}
			at = i
		}
	}
	return at
}

// KnownAs gives the service of the list that a name is about, or nothing.
func KnownAs(name string) string {
	for _, k := range Known {
		if Says(name, k) {
			return k
		}
	}
	return ""
}
