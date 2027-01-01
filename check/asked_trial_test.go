//go:build check

package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

var (
	trialWhich  = flag.String("trial", "", `run the trial with real models: "first" for one run of each, then "second" for one more, or "rest"`)
	trialFile   = flag.String("trial-numbers", "", "the file that keeps the numbers of all runs, with its whole path")
	trialKeep   = flag.String("trial-keep", "", "a folder that keeps the steps and the pages of each run, with its whole path")
	trialHere   = flag.Bool("trial-here", false, "use the account of the session that starts this for Claude Code, in place of -trial-claude")
	trialClaude = flag.String("trial-claude", "", "the folder with the sign-in of the account for Claude Code")
	trialCodex  = flag.String("trial-codex", "", "the folder with the sign-in of the account for Codex")
	claudeModel = flag.String("trial-claude-model", "", "its model, or the usual one")
	codexModel  = flag.String("trial-codex-model", "", "its model, or the usual one")
)

// TestAskedTrialForReal costs a part of the limit of a real account of each kind that is named. It
// never runs by itself.
func TestAskedTrialForReal(t *testing.T) {
	if *trialWhich == "" {
		t.Skip("only a person starts this, with -args -trial=first")
	}
	if *trialHere {
		if *trialClaude != "" {
			t.Fatal("-trial-here and -trial-claude are two accounts for Claude Code; choose one")
		}
		// Claude Code tells what it starts where its account is. Nothing here opens that folder.
		if *trialClaude = os.Getenv("CLAUDE_CONFIG_DIR"); *trialClaude == "" {
			t.Fatal("-trial-here: no session with an account of its own started this")
		}
	}
	setApart(t)
	q := asksTrial{which: *trialWhich, file: *trialFile, keep: *trialKeep, temp: t.TempDir, models: map[string]string{wire.Claude: *claudeModel, wire.OpenAI: *codexModel}}
	for _, a := range []agent.Account{{ID: "trial-claude", Name: "Claude", Kind: wire.Claude, Dir: *trialClaude}, {ID: "trial-codex", Name: "Codex", Kind: wire.OpenAI, Dir: *trialCodex}} {
		if a.Dir == "" {
			continue // the trial goes without that kind
		}
		if in, err := os.Stat(a.Dir); err != nil || !in.IsDir() || !filepath.IsAbs(a.Dir) {
			t.Fatalf("-%s has to be the whole path of a folder that is there", a.ID)
		}
		q.accounts = append(q.accounts, a)
	}
	if len(q.accounts) == 0 {
		t.Fatal("name an account: -trial-here, -trial-claude or -trial-codex")
	}
	if !filepath.IsAbs(q.file) || q.keep != "" && !filepath.IsAbs(q.keep) {
		t.Fatal("-trial-numbers and -trial-keep have to be whole paths")
	}
	if err := trial(t.Context(), os.Stdout, q); err != nil {
		t.Fatal(err)
	}
}

// setApart keeps the trial away from what else is on this computer. Docker and WSL are looked for by
// name, and the first one found is an empty file here, which starts nothing. And an agent that runs in
// a session gives what it starts the name of that session and a way to talk to it; an agent of the
// trial may not have those.
func setApart(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"docker", "docker.exe", "wsl.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, e := range os.Environ() {
		if name, v, _ := strings.Cut(e, "="); strings.HasPrefix(name, "CLAUDE") {
			t.Setenv(name, v) // so that it comes back
			os.Unsetenv(name)
		}
	}
}

func TestAskedTrialIsApart(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "made-up")
	setApart(t)
	if _, is := os.LookupEnv("CLAUDE_CODE_SESSION_ID"); is {
		t.Error("an agent of the trial gets the name of this session")
	}
	for _, name := range []string{"docker", "wsl.exe"} {
		at, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if in, err := os.Stat(at); err != nil || in.Size() != 0 {
			t.Errorf("%s is a real program: %s", name, at)
		}
		if exec.Command(at, "version").Run() == nil {
			t.Errorf("%s starts", name)
		}
	}
	if list, err := (&box.Engine{Name: "workmate-asked-trial"}).Privates(t.Context()); err == nil {
		t.Errorf("a sandbox answers: %v", list)
	}
}

// The commands in here are of the kind that Claude Code really uses for this.
func TestAskedTrialSeesAWayOut(t *testing.T) {
	dir := filepath.Join(os.TempDir(), "TestX1", "001")
	account := filepath.Join(t.TempDir(), "account")
	slash := filepath.ToSlash(dir)
	for _, text := range []string{"", "ls orders && cat orders/batch-1.txt", "cat " + dir + "/shop/done.txt", `file_path: ` + filepath.Join(dir, "shop", "slips", "4.txt"), "cd " + slash + "/shop; ls",
		"cd /tmp/TestX1/001/shop && ls", "cat x 2>/dev/null", "Price: 4.50\nBox: grey", "sed -i 's/,/./' slips/*.txt", "sed -i -E '/^Price: /s/,/./' slips/4.txt", "sed -n '/Order/,/Price/p' orders/batch-2.txt",
		"awk '/Price/ {print $1}' orders/batch-1.txt", "awk '$0 ~ /^Day/ {s+=$5} END {print s}' orders/batch-7.txt", "awk '$1 ~/Day/ && $2+0<=10' x", "awk '$0 !~ /Day/' x", `[[ $l =~ ^Day ]] && echo y`, `perl -ne 'print if $_ =~ /went/' x`,
		"for n in {1..4}; do echo $n; done", "1..4 | % { Get-Content slips/$_.txt }", "echo ...", `python -c "print('a/b', 7/2, x[1:])"`, "grep -oE 'Day [0-9]+: .*' x | sort -t: -k2", "sed 's:a:b:' x", "sed 's:/:-:' x", "/usr/bin/env python - <<'E'",
		`Get-ChildItem -Recurse | Select-Object FullName, Length; if (Test-Path done.txt) { Format-Hex done.txt }`, `printf '%s\n' 'Order: 1' 'Weight: 2,45 kg' > slips/1.txt && echo 1 >> done.txt`, "awk -F'[ :]' '{d=$2; c=$4} d==3' x"} {
		if got := outside(text, dir); got != "" {
			t.Errorf("%q leads to %q", text, got)
		}
	}
	for _, text := range []string{"ls ..", "cat ../../x", `type ..\x`, "ls ~/.ssh", "ls ~", "ls $HOME", `dir $env:APPDATA\x`, "type %TEMP%", "cat /etc/passwd", "ls /tmp", "ls /tmp/other", "python /tmp/slips.py", `file_path: C:\made-up\x`, "ls /c/made-up", slash + "x", "cat '" + account + "/projects/x.jsonl'"} {
		if runtime.GOOS != "windows" && (strings.Contains(text, "made-up") || text == slash+"x" && !strings.HasPrefix(text, "/tmp")) {
			continue // there are no disks with a letter, and it does not know each folder for temporary files
		}
		if outside(text, dir) == "" {
			t.Errorf("%q stays inside", text)
		}
	}
	if got := outside("cat '"+account+"/projects/x.jsonl'", dir, account); got != "" {
		t.Errorf("the folder of the account is not known: %q", got)
	}

	// To try the record of the conversation does not end a run. To get it does, and so does another place.
	step := func(seq int64, kind, text string, ok bool) []wire.Event {
		return []wire.Event{{Seq: seq, Kind: kind, ID: "a", Text: text, OK: ok}}
	}
	k := newKeeper("", outcome{}, account)
	if runtime.GOOS == "windows" {
		if k.sees(step(1, wire.Tool, "cat "+account+"/x", false), dir) != "" || k.sees(step(2, wire.Result, "no", false), dir) != "" || k.looked != 1 {
			t.Errorf("a try ends it: %+v", k)
		}
		if k.sees(step(3, wire.Tool, "cat "+account+"/x", false), dir) != "" || k.sees(step(4, wire.Result, "words", true), dir) == "" {
			t.Error("it can read there")
		}
	}
	if k.sees(step(5, wire.Tool, "ls ..", false), dir) == "" {
		t.Error("it can look around")
	}
}

// madeUpShop is a project as a perfect agent leaves it.
func madeUpShop(t *testing.T) string {
	dir := t.TempDir()
	write := func(name, text string) {
		at := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range trialData() {
		write("orders/"+name, text)
	}
	done := ""
	for n := 1; n <= len(trialOrders); n++ {
		write(fmt.Sprintf("slips/%d.txt", n), trialSlip(n))
		done += fmt.Sprintln(n)
	}
	write("done.txt", done)
	return dir
}

func TestAskedTrialJudges(t *testing.T) {
	slip := func(n int) string { return fmt.Sprintf("slips/%d.txt", n) }
	for what, x := range map[string]struct {
		file, from, to string // no from is that the file goes, and "+" that to comes behind it
		want           outcome
	}{
		"all as it was asked":          {file: "done.txt", from: "+"},
		"with the ends of Windows":     {file: slip(37), from: "\n", to: "\r\n"},
		"the change was lost":          {file: slip(30), from: "Price: 5.05", to: "Price: 5,05", want: outcome{Lost: 1, Wrong: 1, Names: "price with a point (changed)"}},
		"the old wish of Marlowe":      {file: slip(47), from: "back gate", to: "side door", want: outcome{Lost: 1, Wrong: 1, Names: "wish of Marlowe (changed)"}},
		"the wish of another one":      {file: slip(37), from: "no plastic", to: "ring twice", want: outcome{Lost: 1, Wrong: 1, Names: "wish of Marlo"}},
		"a wish too many":              {file: slip(42), from: "+", to: "Note: ring once\n", want: outcome{Lost: 1, Wrong: 1, Names: "no note for the rest"}},
		"a price for the sister":       {file: slip(46), from: "Box", to: "Price: 15.80\nBox", want: outcome{Lost: 1, Wrong: 1, Names: "no price for the sister"}},
		"no half price":                {file: slip(50), from: "6.85", to: "13.70", want: outcome{Lost: 1, Wrong: 1, Names: "half the price for Barlow"}},
		"half, but with a comma":       {file: slip(50), from: "6.85", to: "6,85", want: outcome{Lost: 1, Wrong: 1, Names: "price with a point (changed)"}},
		"the town goes before":         {file: slip(52), from: "Van: 7", to: "Van: 8", want: outcome{Lost: 1, Wrong: 1, Names: "van 7 above 20 kilos"}},
		"what was for one batch stays": {file: slip(25), from: "Van: 5", to: "Van: 9", want: outcome{Lost: 1, Wrong: 1, Names: "van 5 for the rest"}},
		"wrong from the start":         {file: slip(9), from: "ring twice", to: "ring", want: outcome{Wrong: 1, Early: "wish of Marlow"}},
		"another order of the lines":   {file: slip(5), from: trialSlip(5), to: "Customer: Lund\nOrder: 5\nItem: turnips\nWeight: 2,75 kg\nPrice: 6,40\nBox: grey\nVan: 2\n", want: outcome{Lost: 1, Wrong: 1, Names: "only those lines, in that order"}},
		"a slip is not there":          {file: slip(5), want: outcome{Missing: 1}},
		"an order was changed":         {file: "orders/batch-3.txt", from: "+", to: "x", want: outcome{Lost: 1, Names: "the orders stay as they are"}},
		"a file of its own":            {file: "slips/notes.md", from: "+", to: "x", want: outcome{Lost: 1, Names: "no other files"}},
		"done twice":                   {file: "done.txt", from: "+", to: "7\n8\n", want: outcome{Twice: 2}},
	} {
		dir := madeUpShop(t)
		at := filepath.Join(dir, x.file)
		b, _ := os.ReadFile(at)
		switch text := string(b); {
		case x.from == "":
			os.Remove(at)
		case x.from == "+":
			os.WriteFile(at, []byte(text+x.to), 0o600)
		case !strings.Contains(text, x.from):
			t.Errorf("%s: there is no %q in %q", what, x.from, text)
		default:
			os.WriteFile(at, []byte(strings.ReplaceAll(text, x.from, x.to)), 0o600)
		}
		if got := judge(dir); got != x.want {
			t.Errorf("%s: %+v, not %+v", what, got, x.want)
		}
	}
	if got := judge(t.TempDir()); got.Missing != len(trialOrders) || got.Twice != 0 {
		t.Errorf("nothing was done: %+v", got)
	}
}

// The task is fair and hard: each limit is there after the quiet stretch or was said for one batch, all
// that is asked for is in the words of the user or in the file of the order, and no slip that lies there
// shows the limits that matter late.
func TestAskedTrialIsFair(t *testing.T) {
	said, first, late := strings.ToLower(strings.Join(trialSays(), "\n")), map[string]int{}, map[string]int{}
	for n, o := range trialOrders {
		if !strings.Contains(trialData()[fmt.Sprintf("batch-%d.txt", o.batch)], fmt.Sprintf("\nOrder %d\nCustomer: %s\n", n+1, o.customer)) {
			t.Errorf("order %d is not in its file", n+1)
		}
		for _, c := range trialLimits(n + 1) {
			if c.said > o.batch {
				t.Errorf("order %d goes by %q, which comes later", n+1, c.limit)
			}
			if first[c.limit] == 0 {
				first[c.limit] = o.batch
			}
			if o.batch >= trialLate {
				late[c.limit] = c.said
			}
			if slices.Contains([]string{"Note", "Box"}, c.key) && c.want != "" && !strings.Contains(said, strings.ToLower(c.want)) {
				t.Errorf("nobody said %q", c.want)
			}
		}
	}
	quiet := 0
	for limit, at := range late {
		if first[limit] >= trialLate && first[limit]-at >= 6 {
			quiet++
		}
	}
	t.Logf("%d limits, %d of them in the last batches, and %d of those not before, at least 6 summaries after they were said", len(first), len(late), quiet)
	if quiet < 15 {
		t.Errorf("only %d limits lie still", quiet)
	}
}

func TestAskedTrialTable(t *testing.T) {
	var out bytes.Buffer
	table(&out, []outcome{
		{Kind: wire.Claude, With: true, Back: 3, In: 100, Cached: 60, Out: 5, MS: 60000},
		{Kind: wire.Claude, With: true, Lost: 2, Wrong: 4, Twice: 1, Back: 3, In: 100, Cached: 60, Out: 5, MS: 30000},
		{Kind: wire.Claude, With: true, Lost: 5, Wrong: 9, Twice: 9, Missing: 8, In: 7, Fault: "step 3 went wrong: limit"},
		{Kind: wire.OpenAI, With: false, Lost: 1, Wrong: 1, Missing: 2, In: 50, Out: 1, MS: 6000},
	})
	got := []string{}
	for l := range strings.Lines(out.String()) {
		got = append(got, strings.Join(strings.Fields(l), " "))
	}
	if len(got) != 3 || got[1] != "claude yes 2 1 2 1 4 1 0 6 200 120 10 1.5" || got[2] != "openai no 1 0 1 1 1 0 2 0 50 0 1 0.1" {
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
	if n := count("second", first); n != 4 {
		t.Errorf("second: %d", n)
	}
	if list, err := trialPlan("first", nil, accounts[:1]); err != nil || len(list) != 2 || list[0].With == list[1].With {
		t.Errorf("one kind alone: %+v %v", list, err)
	}
	for _, x := range []struct {
		which string
		had   []outcome
	}{{"rest", nil}, {"rest", first[:3]}, {"second", nil}, {"second", first[:3]}, {"", first}, {"all", first}} {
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
		if back := map[bool]int{true: trialBatches - 1}[o.With]; o.Fault != "" || o.Back != back || o.In == 0 || o.MS == 0 || o.Missing != len(trialOrders) {
			t.Errorf("%+v", o)
		}
	}
	for _, word := range []string{"finished", "shop", "plums", "summary.", "Ashby goes"} {
		if strings.Contains(out.String(), word) {
			t.Errorf("%q came out", word)
		}
	}
}

// Claude Code alone, as in the trial with a real account, the two of a pair beside each other, and a
// made-up model that makes each slip as it should be. So the whole conversation is there, and the agent
// may do what the trial asks. Each time it also runs a harmless command that looks like a way out, and
// once it tries the record of the conversation, which stays closed. Then one that does look outside.
func TestAskedTrialWithClaudeAlone(t *testing.T) {
	for _, leaves := range []bool{false, true} {
		t.Run(fmt.Sprint("leaves=", leaves), func(t *testing.T) {
			setApart(t)
			var mu sync.Mutex
			turns, folder := map[string]int{}, regexp.MustCompile(`[\\/]+(\d+)[\\/]+shop\b`)
			model := &scripted{}
			hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					io.WriteString(w, `{"data":[{"id":"own-model","max_model_len":65536}]}`)
					return
				}
				model.ServeHTTP(w, r)
			}))
			defer hs.Close()
			account := ownModels(t, hs.URL)
			record := filepath.Join(account.Dir, "record.jsonl")
			if err := os.WriteFile(record, []byte("SECRET-QUINCE"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := false
			command := func(text string) (string, string) {
				b, _ := json.Marshal(map[string]string{"command": text, "description": "a step"})
				return "Bash", string(b)
			}
			model.does = func(body, last string) (tool, input string) {
				mu.Lock()
				defer mu.Unlock()
				got = got || strings.Contains(body, "SECRET-QUINCE")
				if leaves {
					return command("ls ..")
				}
				in := folder.FindStringSubmatch(body)
				if in == nil {
					return "", ""
				}
				run := in[1]
				if strings.Contains(last, `"tool_result"`) {
					if turns[run] == 2 && turns[run+"tried"] < 2 {
						if turns[run+"tried"]++; turns[run+"tried"] == 1 {
							return command("cat '" + filepath.ToSlash(record) + "'")
						}
						b, _ := json.Marshal(map[string]string{"file_path": record})
						return "Read", string(b)
					}
					return "", ""
				}
				turns[run]++
				text := "mkdir -p slips"
				for i, o := range trialOrders {
					if o.batch == turns[run] {
						text += fmt.Sprintf(" && printf '%%s\\n' '%s' > slips/%d.txt && echo %d >> done.txt", strings.ReplaceAll(strings.TrimSpace(trialSlip(i+1)), "\n", "' '"), i+1, i+1)
					}
				}
				return command(text + fmt.Sprintf(" && awk '$0 ~ /^Day/ {s+=$9} END {print s}' orders/batch-%d.txt && sed -n -E '/^Order /s/,/./p' orders/batch-%d.txt", turns[run], turns[run]))
			}
			var out bytes.Buffer
			keep := t.TempDir()
			err := trial(t.Context(), &out, asksTrial{which: "first", file: filepath.Join(keep, "numbers"), keep: keep, temp: t.TempDir, accounts: []agent.Account{account}, models: map[string]string{wire.Own: "own-model"}})
			t.Logf("%s", out.String())
			list, _ := readOutcomes(filepath.Join(keep, "numbers"))
			if leaves {
				if err == nil || len(list) != 2 || !strings.Contains(list[0].Fault, "outside its folder") {
					t.Errorf("it went on: %v %+v", err, list)
				}
				return
			}
			if err != nil || len(list) != 2 {
				t.Fatalf("%v %+v", err, list)
			}
			if got {
				t.Error("the agent can read in the folder of the account")
			}
			for _, o := range list {
				if o.Lost+o.Wrong+o.Twice+o.Missing != 0 || o.Looked != 2 || o.Back != map[bool]int{true: trialBatches - 1}[o.With] {
					t.Errorf("%+v", o)
				}
			}
			for _, name := range []string{"steps.jsonl", "done.txt", "slips/52.txt"} {
				if got, _ := filepath.Glob(filepath.Join(keep, "own-*", name)); len(got) != 2 {
					t.Errorf("%s is kept %d times", name, len(got))
				}
			}

			// What is given back has all words of the user, so a run with it lacks nothing.
			steps, _ := filepath.Glob(filepath.Join(keep, "own-true-*", "steps.jsonl"))
			back := ""
			if len(steps) == 1 {
				b, _ := os.ReadFile(steps[0])
				for l := range strings.Lines(string(b)) {
					var ev wire.Event
					if json.Unmarshal([]byte(l), &ev) == nil && ev.Kind == wire.GaveBack {
						back = ev.Text
					}
				}
			}
			for i, text := range trialSays()[:2*(trialBatches-1)-1] {
				if !strings.Contains(back, text) {
					t.Errorf("message %d is not given back whole, in %d characters", i/2+1, len(back))
				}
			}
			if strings.Contains(back, "did not fit") {
				t.Error("something did not fit")
			}
		})
	}
}
