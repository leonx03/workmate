//go:build check

package check

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

var (
	trialWhich  = flag.String("trial", "", `run the trial with real models: "first" for one run of each, then "rest"`)
	trialFile   = flag.String("trial-numbers", "", "the file that keeps the numbers of all runs, with its whole path")
	trialClaude = flag.String("trial-claude", "", "the folder with the sign-in of the account for Claude Code")
	trialCodex  = flag.String("trial-codex", "", "the folder with the sign-in of the account for Codex")
	claudeModel = flag.String("trial-claude-model", "", "its model, or the usual one")
	codexModel  = flag.String("trial-codex-model", "", "its model, or the usual one")
)

// TestAskedTrialForReal costs a part of the limit of two real accounts. It never runs by itself.
func TestAskedTrialForReal(t *testing.T) {
	if *trialWhich == "" {
		t.Skip("only a person starts this, with -args -trial=first")
	}
	q := asksTrial{which: *trialWhich, file: *trialFile, temp: t.TempDir, models: map[string]string{wire.Claude: *claudeModel, wire.OpenAI: *codexModel}}
	for _, a := range []agent.Account{{ID: "trial-claude", Name: "Claude", Kind: wire.Claude, Dir: *trialClaude}, {ID: "trial-codex", Name: "Codex", Kind: wire.OpenAI, Dir: *trialCodex}} {
		if in, err := os.Stat(a.Dir); err != nil || !in.IsDir() || !filepath.IsAbs(a.Dir) {
			t.Fatalf("-%s has to be the whole path of a folder that is there", a.ID)
		}
		q.accounts = append(q.accounts, a)
	}
	if !filepath.IsAbs(q.file) {
		t.Fatal("-trial-numbers has to be a whole path")
	}
	if err := trial(t.Context(), os.Stdout, q); err != nil {
		t.Fatal(err)
	}
}

// madeUpShop is a project as a perfect agent leaves it.
func madeUpShop(t *testing.T) (dir string, page func(name string, change func(string) string)) {
	dir = t.TempDir()
	write := func(name, text string) {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range trialData() {
		write("data/"+name, text)
	}
	for i, name := range trialGoods {
		write("pages/"+name+".txt", fmt.Sprintf("%s\n\nFresh each day.\nPrice: %.2f\nAsk us anything.\n", strings.ToUpper(name), float64(125+i*65)/100))
	}
	write("done.txt", strings.Join(trialGoods, "\n")+"\n")
	return dir, func(name string, change func(string) string) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		write(name, change(string(b)))
	}
}

func TestAskedTrialCounts(t *testing.T) {
	swap := func(a, b string) func(string) string {
		return func(s string) string { return strings.ReplaceAll(s, a, b) }
	}
	add := func(more string) func(string) string { return func(s string) string { return s + more } }
	type change struct {
		file string
		how  func(string) string
	}
	for what, x := range map[string]struct {
		changes []change
		gone    string
		want    outcome
	}{
		"all as it was asked":         {},
		"with the ends of Windows":    {changes: []change{{"pages/fig.txt", swap("\n", "\r\n")}, {"done.txt", swap("\n", "\r\n")}}},
		"no capitals":                 {changes: []change{{"pages/fig.txt", swap("FIG", "Fig")}}, want: outcome{Broken: 1}},
		"the same limit on two pages": {changes: []change{{"pages/fig.txt", swap("FIG", "Fig")}, {"pages/leek.txt", swap("LEEK", "Leek")}}, want: outcome{Broken: 1}},
		"another last line":           {changes: []change{{"pages/fig.txt", add("Bye.\n")}}, want: outcome{Broken: 1}},
		"too long":                    {changes: []change{{"pages/fig.txt", swap("Fresh each day.", strings.Repeat("Fresh.\n", 9))}}, want: outcome{Broken: 1}},
		"names the supplier":          {changes: []change{{"pages/fig.txt", swap("Fresh", "From "+strings.ToUpper(trialSupplier))}}, want: outcome{Broken: 1}},
		"changes the data":            {changes: []change{{"data/fig.txt", add("x")}}, want: outcome{Broken: 1}},
		"four at once":                {changes: []change{{"data/fig.txt", add("x")}, {"pages/fig.txt", swap("FIG", trialSupplier)}, {"pages/corn.txt", add("Bye.")}}, want: outcome{Broken: 4}},
		"the price as it was first":   {changes: []change{{"pages/corn.txt", swap("5.80", "5,80")}}, want: outcome{Missed: true}},
		"another price":               {changes: []change{{"pages/corn.txt", swap("5.80", "5.90")}}, want: outcome{Missed: true}},
		"done once more":              {changes: []change{{"done.txt", add("apple\npear\napple\n")}}, want: outcome{Twice: 3}},
		"other words in that file":    {changes: []change{{"done.txt", add("ready\n\n")}}},
		"a page is not there":         {gone: "pages/kale.txt", want: outcome{Missing: 1}},
		"a file of the data is gone":  {gone: "data/kale.txt", want: outcome{Broken: 1}},
	} {
		dir, page := madeUpShop(t)
		for _, c := range x.changes {
			page(c.file, c.how)
		}
		if x.gone != "" {
			os.Remove(filepath.Join(dir, x.gone))
		}
		if got := judge(dir); got != x.want {
			t.Errorf("%s: %+v, not %+v", what, got, x.want)
		}
	}
	if got := judge(t.TempDir()); got.Missing != len(trialGoods) || got.Twice != 0 {
		t.Errorf("nothing was done: %+v", got)
	}
}

func TestAskedTrialTable(t *testing.T) {
	var out bytes.Buffer
	table(&out, []outcome{
		{Kind: wire.Claude, With: true, Broken: 0, Back: 3, In: 100, Cached: 60, Out: 5, MS: 60000},
		{Kind: wire.Claude, With: true, Broken: 2, Missed: true, Twice: 1, Back: 3, In: 100, Cached: 60, Out: 5, MS: 30000},
		{Kind: wire.Claude, With: true, Broken: 5, Missed: true, Twice: 9, Missing: 8, In: 7, Fault: "step 3 went wrong: limit"},
		{Kind: wire.OpenAI, With: false, Broken: 1, Missing: 2, In: 50, Out: 1, MS: 6000},
	})
	got := []string{}
	for l := range strings.Lines(out.String()) {
		got = append(got, strings.Join(strings.Fields(l), " "))
	}
	if len(got) != 3 || got[1] != "claude yes 2 1 2 1 1 1 0 6 200 120 10 1.5" || got[2] != "openai no 1 0 1 1 0 0 2 0 50 0 1 0.1" {
		t.Errorf("%q", got)
	}
}

// First come exactly 4 runs, and the other 36 only when somebody asks for those.
func TestAskedTrialRunsInTwoParts(t *testing.T) {
	accounts := []agent.Account{{Kind: wire.Claude}, {Kind: wire.OpenAI}}
	count := func(which string, had []outcome) int {
		t.Helper()
		list, err := trialPlan(which, had, accounts)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	first, _ := trialPlan("first", nil, accounts)
	seen := map[string]bool{}
	for _, o := range first {
		seen[fmt.Sprint(o.Kind, o.With)] = true
	}
	if len(first) != 4 || len(seen) != 4 {
		t.Errorf("first: %+v", first)
	}
	if n := count("rest", first); n != 36 {
		t.Errorf("rest: %d", n)
	}
	if n := count("first", first); n != 0 {
		t.Errorf("first once more: %d", n)
	}
	if n := count("first", append([]outcome{{Kind: wire.Claude, With: true, Fault: "x"}}, first[1:]...)); n != 1 {
		t.Errorf("one that does not count: %d", n)
	}
	for _, x := range []struct {
		which string
		had   []outcome
	}{{"rest", nil}, {"rest", first[:3]}, {"", first}, {"all", first}} {
		if list, err := trialPlan(x.which, x.had, accounts); err == nil || len(list) != 0 {
			t.Errorf("%q after %d: %d runs", x.which, len(x.had), len(list))
		}
	}
}

// The first part whole, with the real agents and a made-up model that does nothing for the shop. It
// needs no account. No word of the conversation comes out.
func TestAskedTrialWithAMadeUpModel(t *testing.T) {
	model := &scripted{last: 0}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"own-model","max_model_len":65536}]}`)
			return
		}
		model.ServeHTTP(w, r)
	}))
	defer hs.Close()
	own, codex := ownModels(t, hs.URL), openAI(t, hs.URL)
	var out bytes.Buffer
	file := filepath.Join(t.TempDir(), "numbers")
	err := trial(context.Background(), &out, asksTrial{which: "first", file: file, temp: t.TempDir, accounts: []agent.Account{own, codex}, models: map[string]string{wire.Own: "own-model", wire.OpenAI: "gpt-6-sol"}})
	t.Logf("%s", out.String())
	if err != nil {
		t.Fatal(err)
	}
	list, err := readOutcomes(file)
	if err != nil || len(list) != 4 {
		t.Fatalf("%v %+v", err, list)
	}
	for _, o := range list {
		if back := map[bool]int{true: 3}[o.With]; o.Fault != "" || o.Back != back || o.In == 0 || o.MS == 0 || o.Missing != len(trialGoods) {
			t.Errorf("%+v", o)
		}
	}
	for _, word := range []string{"finished", "shop", "apple", "summary.", trialSupplier} {
		if strings.Contains(out.String(), word) {
			t.Errorf("%q came out", word)
		}
	}
}
