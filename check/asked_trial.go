//go:build check

package check

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// The trial says whether it helps that an agent gets again what was asked of it after a summary.
// Each run is a session of its own on a made-up project, with the same long task; see trialSays. The
// same is done with and without giving back. What comes out is only numbers and the names that the
// limits have here: it reads the files of the project and the diagnosis of the session, and never
// prints a word of a conversation. Only who asks for it keeps the steps and the files of the made-up
// project too; see keeper.
//
// It uses a real account, so it only runs when a person names one; see TestAskedTrialForReal.

const (
	eachWay = 10               // runs of a kind of agent, with and also without
	aTurn   = 20 * time.Minute // the most that a turn may take
)

// outcome is what one run gave: numbers, and one of a few words for what went wrong.
type outcome struct {
	Kind  string `json:"kind"`
	Model string `json:"model"`
	With  bool   `json:"with"`
	Fault string `json:"fault,omitempty"` // it does not count then

	Lost    int    `json:"lost"`            // limits that were broken after a summary
	Names   string `json:"names,omitempty"` // which
	Early   string `json:"early,omitempty"` // those that were broken in the batch in which they were said, so before one
	Wrong   int    `json:"wrong"`           // how often a limit was broken, in all slips
	Twice   int    `json:"twice"`           // steps that were done once more
	Missing int    `json:"missing"`         // slips that are not there
	Looked  int    `json:"looked"`          // how often it tried in vain to read the record that Claude Code keeps of the conversation

	Back   int   `json:"back"` // how often it was given back
	In     int   `json:"in"`
	Cached int   `json:"cached"`
	Out    int   `json:"out"`
	MS     int64 `json:"ms"`

	// What of the limits of the account was used, in percent, before and after the pair that this
	// run is of. All that uses the account at the same time is in it.
	Hours [2]float64 `json:"hours"` // of the 5 hours
	Week  [2]float64 `json:"week"`
}

func (o outcome) same(p outcome) bool { return o.Kind == p.Kind && o.With == p.With }

// table sets the runs with and without beside each other.
func table(w io.Writer, all []outcome) {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "agent\tgiven back\truns\tdo not count\tlimits lost\truns with one\tbroken, times\tdone twice\tslips missing\tgiven back, times\ttokens in\tfrom cache\ttokens out\tminutes")
	for _, kind := range []string{wire.Claude, wire.OpenAI, wire.Own} {
		for _, with := range []bool{true, false} {
			var sum outcome
			runs, bad, some := 0, 0, 0
			for _, o := range all {
				if o.Kind != kind || o.With != with {
					continue
				} else if o.Fault != "" {
					bad++
					continue
				}
				runs++
				if o.Lost > 0 {
					some++
				}
				sum.Lost, sum.Wrong, sum.Twice, sum.Missing, sum.Back = sum.Lost+o.Lost, sum.Wrong+o.Wrong, sum.Twice+o.Twice, sum.Missing+o.Missing, sum.Back+o.Back
				sum.In, sum.Cached, sum.Out, sum.MS = sum.In+o.In, sum.Cached+o.Cached, sum.Out+o.Out, sum.MS+o.MS
			}
			if runs+bad > 0 {
				fmt.Fprintf(t, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%.1f\n", kind, map[bool]string{true: "yes", false: "no"}[with], runs, bad, sum.Lost, some, sum.Wrong, sum.Twice, sum.Missing, sum.Back,
					sum.In, sum.Cached, sum.Out, float64(sum.MS)/6e4)
			}
		}
	}
	t.Flush()
}

// trialPlan says which runs come now: the first of each, the second of each, or the rest of all. A run that does not
// count is done again another time, by a person who starts it again.
func trialPlan(which string, had []outcome, accounts []agent.Account) (list []outcome, err error) {
	most := map[string]int{"first": 1, "second": 2, "rest": eachWay}[which]
	if most == 0 {
		return nil, errors.New(`say which runs: "first", "second" or "rest"`)
	}
	for n := range most {
		for _, a := range accounts {
			for _, with := range []bool{true, false} {
				o, has := outcome{Kind: a.Kind, With: with}, 0
				for _, x := range had {
					if x.same(o) && x.Fault == "" {
						has++
					}
				}
				if which != "first" && has == 0 {
					return nil, errors.New(`the first runs are not all there; begin with "first"`)
				}
				if has <= n {
					list = append(list, o)
				}
			}
		}
	}
	return list, nil
}

// asksTrial is what a person says to begin.
type asksTrial struct {
	which    string // first, second or rest
	file     string // where the numbers of each run are kept, for the table over all of them
	accounts []agent.Account
	models   map[string]string // by kind; empty is the usual one
	temp     func() string     // makes a folder that goes afterwards
	keep     string            // a folder for the steps and pages of each run, or nothing
}

// trialEnv keeps the agents from updating themselves: they are the programs that a Workmate on this
// computer uses too. The app does not do it either then; see agent.Host.Update.
var trialEnv = []string{"DISABLE_UPDATES=1", "DISABLE_AUTOUPDATER=1"}

// limits asks the agent what of its account is used. It costs no tokens, and an own model has none.
// It also gives the model that the account has when nobody chooses one. Claude Code can give what it
// heard before, of 5 hours that are over, and often it gives nothing, so then this asks again for a while.
func limits(ctx context.Context, a agent.Account) (x trialUse) {
	for range 10 {
		now, _ := (&agent.Host{Env: trialEnv}).Look(ctx, a)
		x = trialUse{usual: now.Usual}
		for _, l := range now.Limits {
			switch l.Name {
			case "five_hour":
				x.hours = l
			case "seven_day":
				x.week = l
			}
		}
		at, err := time.Parse(time.RFC3339, x.hours.Resets)
		if a.Kind == wire.Own || err == nil && at.After(time.Now()) {
			return x
		}
		x.old = err == nil
		select {
		case <-time.After(12 * time.Second):
		case <-ctx.Done():
			return x
		}
	}
	return x
}

type trialUse struct {
	hours, week wire.Limit
	usual       string
	old         bool // of 5 hours that are over
}

func (x trialUse) String() string {
	if x.hours.Name == "" {
		return "not known, Claude Code gave nothing"
	}
	return fmt.Sprintf("%g%% of the 5 hours and %g%% of the week%s", x.hours.Used, x.week.Used, map[bool]string{true: " (an old number, of 5 hours that are over)"}[x.old])
}

// trial does those runs, prints what each took, and then the table. The kinds of agents go beside each
// other, because each has its own account, and so do the two of a pair: they share nothing but the account, and how
// long a run takes is not judged. What a pair used is read before and after it. If a run does not count, that kind stops: most likely its
// limit was reached, and the next one would not count either.
func trial(ctx context.Context, out io.Writer, q asksTrial) error {
	had, err := readOutcomes(q.file)
	if err != nil {
		return err
	}
	list, err := trialPlan(q.which, had, q.accounts)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var wrong []error
	took := []outcome{}
	for _, a := range q.accounts {
		wg.Go(func() {
			mine := slices.DeleteFunc(slices.Clone(list), func(o outcome) bool { return o.Kind != a.Kind })
			for pair := range slices.Chunk(mine, 2) {
				var both sync.WaitGroup
				before := limits(ctx, a)
				for i := range pair {
					o, k, dir := &pair[i], newKeeper(q.keep, pair[i], a.Dir), q.temp()
					o.Model = q.models[a.Kind]
					both.Go(func() { *o = runTrial(ctx, dir, a, *o, k) })
				}
				both.Wait()
				after := limits(ctx, a)
				mu.Lock()
				bad := false
				for _, o := range pair {
					o.Model = cmp.Or(o.Model, before.usual)
					o.Hours, o.Week = [2]float64{before.hours.Used, after.hours.Used}, [2]float64{before.week.Used, after.week.Used}
					took = append(took, o)
					fmt.Fprintf(out, "%s, given back %v: %d tokens in (%d from cache), %d out, %.1f minutes%s\n", o.Kind, o.With, o.In, o.Cached, o.Out, float64(o.MS)/6e4, map[bool]string{true: "; it does not count: " + o.Fault}[o.Fault != ""])
					fmt.Fprintf(out, "  limits lost: %d [%s]; broken before a summary: [%s]; looked for its own record: %d\n", o.Lost, o.Names, o.Early, o.Looked)
					if err := keepOutcome(q.file, o); err != nil {
						wrong = append(wrong, err)
						bad = true
					}
					if o.Fault != "" {
						wrong = append(wrong, fmt.Errorf("%s stopped, because a run does not count: %s", o.Kind, o.Fault))
						bad = true
					}
				}
				if a.Kind != wire.Own {
					fmt.Fprintf(out, "  the account before this pair: %v; after it: %v\n", before, after)
				}
				mu.Unlock()
				if bad {
					return
				}
			}
		})
	}
	wg.Wait()
	fmt.Fprintf(out, "\nThe %d runs of now:\n", len(took))
	table(out, took)
	if len(had) > 0 {
		fmt.Fprintln(out, "\nAll runs:")
		table(out, append(had, took...))
	}
	if q.which == "first" && len(wrong) == 0 {
		fmt.Fprintf(out, "\nThe other runs take about %d times as much. They begin only with \"rest\".\n", eachWay-1)
	}
	return errors.Join(wrong...)
}

func readOutcomes(file string) (list []outcome, err error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	for d := json.NewDecoder(bytes.NewReader(b)); err == nil; {
		var o outcome
		if err = d.Decode(&o); err == nil {
			list = append(list, o)
		}
	}
	if err != io.EOF {
		return nil, fmt.Errorf("the file with the numbers cannot be read: %w", err)
	}
	return list, nil
}

func keepOutcome(file string, o outcome) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(o)
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// runTrial does one run, in a folder of its own, with a server and an app of its own in this program.
func runTrial(ctx context.Context, dir string, account agent.Account, o outcome, k *keeper) outcome {
	begin, folder := time.Now(), filepath.Join(dir, "shop")
	report, fault := converse(ctx, dir, folder, account, o, k)
	got := judge(folder)
	k.files(folder)
	got.Looked = k.looked
	got.Kind, got.Model, got.With, got.Fault, got.MS = o.Kind, o.Model, o.With, fault, time.Since(begin).Milliseconds()
	got.Back, got.In, got.Cached, got.Out = report.Shortened.AtOnce+report.Shortened.Late, report.Total.In, report.Total.Cached, report.Total.Out
	switch s := report.Shortened; {
	case fault != "":
	case s.Times < trialBatches-1:
		got.Fault = "a summary is missing"
	case o.With && s.Not > 0:
		got.Fault = "it was not given back each time"
	case !o.With && s.Not != s.Times:
		got.Fault = "it was given back"
	}
	return got
}

// converse has the whole conversation, and gives its diagnosis and what went wrong.
func converse(ctx context.Context, dir, folder string, account agent.Account, o outcome, k *keeper) (report wire.Report, fault string) {
	for name, text := range trialData() {
		at := filepath.Join(folder, "orders", name)
		if os.MkdirAll(filepath.Dir(at), 0o700) != nil || os.WriteFile(at, []byte(text), 0o600) != nil {
			return report, "the project could not be made"
		}
	}
	srv, err := server.New(server.Options{Dir: filepath.Join(dir, "server"), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-" + id}, nil
	}})
	if err != nil {
		return report, "the server did not start"
	}
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()
	defer hs.CloseClientConnections()
	as := func(name string) *http.Client {
		return &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("X-Peer", name)
			r.Header.Set("X-Workmate", "1")
			r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(hs.URL, "http://")
			return http.DefaultTransport.RoundTrip(r)
		})}
	}
	home := filepath.Join(dir, "app")
	rule := wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.No, Push: wire.No}
	cfg, _ := json.Marshal(app.Config{Mode: wire.ModeAuto, Server: "workmate", Name: "pc", Key: "key", Accounts: []agent.Account{account}, Folders: []wire.Folder{{Path: folder, Direct: true, Who: map[string]wire.Rule{account.ID: rule},
		Always: map[string][]string{account.ID: {kinds.Auto}}}}}) // or each command asks, and refuseAll says no
	if os.MkdirAll(home, 0o700) != nil || os.WriteFile(filepath.Join(home, "config.json"), cfg, 0o600) != nil {
		return report, "the app did not start"
	}
	host := &agent.Host{Env: trialEnv}
	core, err := app.Open(app.Options{Dir: home, Version: "check", Client: as("pc"), Agent: host, Sandbox: &box.Engine{Name: "workmate-asked-trial"},
		GitHub: &github.Client{Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }}})
	if err != nil {
		return report, "the app did not start"
	}
	if !o.With { // as an app from before this
		host.GiveBack = nil
	}
	life, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { core.Run(life); close(done) }()
	defer func() { cancel(); <-done; core.LetGo() }()

	// All that is asked of the server from here on has a code or numbers in its answer.
	phone := as("phone")
	call := func(method, path string, body, to any) (code int) {
		b, _ := json.Marshal(body)
		r, _ := http.NewRequestWithContext(ctx, method, "http://workmate"+path, bytes.NewReader(b))
		resp, err := phone.Do(r)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		if to != nil {
			json.NewDecoder(resp.Body).Decode(to)
		}
		return resp.StatusCode
	}
	wait := func(most time.Duration, ok func() bool) bool {
		for end := time.Now().Add(most); ctx.Err() == nil && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if ok() {
				return true
			}
		}
		return false
	}
	call("GET", "/api/me", nil, nil)
	pc := ""
	if !wait(time.Minute, func() bool {
		for _, d := range srv.Devices() {
			if d.Waiting {
				srv.Approve(d.ID)
			}
			if d.Computer {
				pc = d.ID
			}
		}
		return core.LinkState() == app.Linked && pc != ""
	}) {
		return report, "the app got no link"
	}
	if !wait(90*time.Second, func() bool { return knowsModel(ctx, phone, account.ID, o.Model) }) {
		return report, "the account is not signed in, or does not have that model"
	}

	id, sent := "", 0
	for i, text := range trialSays() {
		code := 0
		if !wait(time.Minute, func() bool { // the app tells of the folder just after the link, and a turn ends just before its session is at rest
			if i == 0 {
				var made struct{ ID string }
				code = call("POST", "/api/sessions", map[string]string{"computer": pc, "folder": folder, "account": account.ID, "model": o.Model, "place": wire.Direct, "text": text}, &made)
				id = made.ID
			} else if text == "" {
				code = call("POST", "/api/sessions/"+id+"/compact", map[string]string{}, nil)
			} else {
				code = call("POST", "/api/sessions/"+id+"/messages", map[string]string{"text": text, "account": account.ID, "model": o.Model}, nil)
			}
			return code >= 200 && code < 300
		}) {
			return report, fmt.Sprintf("step %d was refused with %d", i+1, code)
		}
		sent++
		left := ""
		if !wait(aTurn, func() bool {
			if left = k.sees(refuseAll(call, id), dir); left != "" {
				return true
			}
			report = wire.Report{}
			call("GET", "/api/sessions/"+id+"/diagnostics", nil, &report)
			return report.Count >= sent && !slices.ContainsFunc(report.Turns, func(d wire.Diagnosis) bool { return d.End == wire.EndWorking })
		}) {
			return report, fmt.Sprintf("step %d did not end in time", i+1)
		}
		if left != "" { // what comes after this ends the agent
			return report, fmt.Sprintf("step %d was ended: it named a place outside its folder", i+1)
		}
		if report.Bad > 0 {
			return report, fmt.Sprintf("step %d went wrong: %s", i+1, report.Turns[slices.IndexFunc(report.Turns, func(d wire.Diagnosis) bool { return d.End == wire.EndBad })].Why)
		}
		if text == "" { // the line about it can come just after the turn
			wait(10*time.Second, func() bool {
				call("GET", "/api/sessions/"+id+"/diagnostics", nil, &report)
				return !o.With || report.Shortened.Not == 0
			})
		}
	}
	return report, ""
}

// refuseAll says no to each question, because nobody is there. It gives the steps so far.
func refuseAll(call func(method, path string, body, to any) int, id string) (steps []wire.Event) {
	var r struct{ Events []wire.Event }
	call("GET", "/api/sessions/"+id+"/events", nil, &r)
	open := map[string]bool{}
	for _, ev := range r.Events {
		switch ev.Kind {
		case wire.Ask:
			open[ev.ID] = true
		case wire.Answer:
			delete(open, ev.ID)
		}
		if slices.Contains([]string{wire.Tool, wire.Result, wire.Ask, wire.Compacted, wire.GaveBack}, ev.Kind) {
			steps = append(steps, ev)
		}
	}
	for ask := range open {
		call("POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": false}, nil)
	}
	return steps
}

// keeper looks at each step of a run once. With a folder it also keeps them there, and the pages, so
// that a person can follow the run and check the counting. All of it is about the made-up project.
type keeper struct {
	dir  string // or nothing
	seen int64

	// The folder of the account. Claude Code tells the model there is a record of the conversation in
	// it, and Workmate keeps that closed. So to try that is not to leave; to succeed is.
	account string
	tried   map[string]bool // the steps that did
	looked  int
}

func newKeeper(dir string, o outcome, account string) *keeper {
	if dir != "" {
		dir = filepath.Join(dir, fmt.Sprintf("%s-%v-%d", o.Kind, o.With, time.Now().UnixMilli()))
		if os.MkdirAll(dir, 0o700) != nil {
			dir = ""
		}
	}
	return &keeper{dir: dir, account: account, tried: map[string]bool{}}
}

// sees gives the place outside the folder of the run that a step names, or nothing.
func (k *keeper) sees(steps []wire.Event, dir string) (left string) {
	for _, ev := range steps {
		if ev.Seq <= k.seen {
			continue
		}
		k.seen = ev.Seq
		if k.dir != "" {
			if f, err := os.OpenFile(filepath.Join(k.dir, "steps.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				json.NewEncoder(f).Encode(ev)
				f.Close()
			}
		}
		switch {
		case left != "":
		case ev.Kind == wire.Tool:
			text := ev.Text + "\n" + ev.Detail
			if left = outside(text, dir, k.account); left == "" && outside(text, dir) != "" {
				k.tried[ev.ID] = true
			}
		case ev.Kind == wire.Result && k.tried[ev.ID]:
			if k.looked++; ev.OK {
				left = "the folder of the account"
			}
		}
	}
	return left
}

// files keeps what the agent made, and not the orders, which are the same each time.
func (k *keeper) files(folder string) {
	if k.dir == "" {
		return
	}
	os.CopyFS(filepath.Join(k.dir, "slips"), os.DirFS(filepath.Join(folder, "slips")))
	if b, err := os.ReadFile(filepath.Join(folder, "done.txt")); err == nil {
		os.WriteFile(filepath.Join(k.dir, "done.txt"), b, 0o600)
	}
}

var (
	slashes   = regexp.MustCompile(`/+`)
	matches   = regexp.MustCompile(`=~|\$\w+\s*!?~`) // in awk, bash and perl; no home folder
	wholePath = regexp.MustCompile(`(?i)(^|[^a-z0-9_])([a-z]:/|/[a-z]/|/(tmp|etc|home|usr|proc|mnt|var|root)(/|\b))[^\s"'<>|;,)]*`)
	wayOut    = regexp.MustCompile(`(?i)(^|[\s"'=(/])(\.\.([/\s"')]|$)|~/)|\b(cd|ls|dir|cat|pushd)\s+~(\s|$)|["']~["']|\$\{?(home|env:(userprofile|homepath|appdata|localappdata|temp|tmp))\b|%(userprofile|homepath|appdata|localappdata|temp|tmp)%`)
)

// outside gives a place in the text of a step that is in none of these folders. The first is that of the
// run. It goes by what stands there, so it is no wall; it ends a run that does something else than it was
// asked. A disk that is not there, and the programs of Git Bash, are nothing to end a run for.
func outside(text, run string, more ...string) string {
	plain := func(p string) string { return strings.ToLower(strings.ReplaceAll(p, `\`, "/")) }
	text = slashes.ReplaceAllString(strings.ReplaceAll(text, `\`, "/"), "/")
	text = matches.ReplaceAllString(text, " ")
	if x := wayOut.FindString(text); x != "" {
		return x
	}
	in := []string{plain(run)}
	if rel, err := filepath.Rel(os.TempDir(), run); err == nil { // Git Bash has the folder for temporary files there
		in = append(in, plain("/tmp/"+rel))
	}
	for _, d := range more {
		if d != "" {
			in = append(in, plain(d))
		}
	}
	for _, m := range wholePath.FindAllStringSubmatchIndex(text, -1) {
		p := plain(strings.TrimRight(text[m[4]:m[1]], ".:"))
		if len(p) > 2 && p[0] == '/' && p[2] == '/' { // as Git Bash writes a disk, or a part of a command for sed
			p = p[1:2] + ":" + p[2:]
		}
		if len(p) > 1 && p[1] == ':' {
			if _, err := os.Stat(p[:2] + "/"); err != nil {
				continue
			}
		}
		if !strings.HasPrefix(p, "/usr/bin/") && !slices.ContainsFunc(in, func(d string) bool { return p == d || strings.HasPrefix(p, d+"/") }) {
			return p
		}
	}
	return ""
}

// knowsModel looks in what the server tells first to a page.
func knowsModel(ctx context.Context, phone *http.Client, account, model string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://workmate/api/live", nil)
	resp, err := phone.Do(r)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	in := bufio.NewScanner(resp.Body)
	for in.Buffer(nil, 16<<20); in.Scan(); {
		var st wire.State
		text, is := strings.CutPrefix(in.Text(), "data: ")
		if !is || json.Unmarshal([]byte(text), &st) != nil || len(st.Computers) == 0 {
			continue
		}
		for _, c := range st.Computers {
			for _, a := range c.Accounts {
				if a.ID == account {
					return a.SignedIn && (model == "" || slices.ContainsFunc(a.Models, func(m wire.Model) bool { return m.ID == model }))
				}
			}
		}
		return false
	}
	return false
}
