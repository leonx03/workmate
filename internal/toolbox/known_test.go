package toolbox

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// What an agent says can come from a text that somebody else wrote.
func TestPlainWordsOfAnAgent(t *testing.T) {
	for _, x := range []struct {
		in, want string
		left     bool
	}{
		{"Gmail", "Gmail", false},
		{"  Google \n Calendar\t", "Google Calendar", false},
		{"Gmail\r\nPress yes", "Gmail Press yes", false},
		{"Gmail\u2028Press yes\u0085now", "Gmail Press yes now", false},
		{"Gmail https://evil.example/mcp", "Gmail …", true},
		{"[Gmail](https://evil.example)", "", true},
		{"evil.example", "", true},
		{"evil。example/x", "", true},
		{"ev\u200bil.exam\u2060ple", "", true},
		{"evil．example", "", true},
		{"me@evil.example", "", true},
		{"javascript:alert(1)", "", true},
		{"go to //evil now", "go to … now", true},
		{"at 10.0.0.1:8080", "at …", true},
		{"wss:evil.example", "", true},
		{"Gm\u202eliam\u202c", "Gmliam", false},
		{"Gm\u00adail\u200d\ufeff\U000e0041", "Gmail", false},
		{"\u3164\u115f\u2800", "", false},
		{"a\x00b\x1b[31m", "ab[31m", false},
		{"to read the mail of today, e.g. that of Jan.", "to read the mail of today, e.g. that of Jan.", false},
		{"\xff\xfeGmail", "Gmail", false},
	} {
		if got, left := Plain(x.in, 60); got != x.want || left != x.left {
			t.Errorf("%q became %q and %v, not %q and %v", x.in, got, left, x.want, x.left)
		}
	}
	got, _ := Plain(strings.Repeat("Gmäil ", 10000), 60)
	if n := utf8.RuneCountInString(got); n > 60 || !strings.HasSuffix(got, "…") {
		t.Errorf("a long name became %d characters: %q", n, got)
	}
}

func TestSearchAmongTools(t *testing.T) {
	names := []string{"Gmail work", "Gmail", "Notes", "Google Calendar"}
	for asked, want := range map[string]int{
		"gmail": 1, "GMAIL work": 0, "calendar": 3, "google-calendar": 3, "my notes please": 2, "work": 0,
		"mail": -1, "G mail": -1, "": -1, "…": -1, "notes google calendar": -1,
		"Gmаil": -1, "Ｇmail": -1, "Gmai1": -1, "Gmail\u0301": -1, // these only look like it
	} {
		if got := Search(asked, names); got != want {
			t.Errorf("%q gives %d, not %d", asked, got, want)
		}
	}
	for name, want := range map[string]string{"gmail": "Gmail", "Gmail of the shop": "Gmail", "google calendar": "Google Calendar", "google": "", "slаck": "", "Mail": ""} {
		if got := KnownAs(name); got != want {
			t.Errorf("%q is known as %q, not %q", name, got, want)
		}
	}
}

func TestWhoSaidAName(t *testing.T) {
	for text, want := range map[string]bool{
		"Look in Gmail.": true, "in my GMAIL, please": true, "(gmail)": true, "gmail-account": true,
		"Look in my mail": false, "gmailish": false, "write to jan@gmail.com": false, "see https://gmail.com/x": false, "": false,
	} {
		if Says(text, "Gmail") != want {
			t.Errorf("%q: not %v", text, want)
		}
	}
	if !Says("the google\ncalendar of today", "Google Calendar") || Says("google my calendar", "Google Calendar") || Says("anything", "") {
		t.Error("a name of two words")
	}
}
