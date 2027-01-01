package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// askedTest is a session of a made-up Claude Code, with a real app and server.
type askedTest struct {
	*network
	phone         *http.Client
	a             *App
	stop          func()
	home, dir, id string
	kind          string // of the agent
}

func newAskedTest(t *testing.T, kind string, older bool) *askedTest {
	n, phone := newNetwork(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	x := &askedTest{network: n, phone: phone, home: home, dir: folder(t, home, "work"), kind: kind}
	if err := os.WriteFile(x.heard()+".asks", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.boot(older)
	linkDirect(t, x.a, x.dir)
	var made struct{ ID string }
	eventually(t, "the server knows the folder", func() bool {
		code, _ := n.do(phone, "POST", "/api/sessions", map[string]string{"computer": n.srv.Devices()[slices.IndexFunc(n.srv.Devices(), func(d wire.Device) bool { return d.Name == "pc" })].ID,
			"folder": x.dir, "account": "c", "place": wire.Direct, "text": "hello"}, &made)
		return code == 200
	})
	x.id = made.ID
	t.Cleanup(func() {
		if t.Failed() {
			for _, ev := range x.events(phone, x.id) {
				t.Logf("%s %s ok=%v %.300q %s", ev.Kind, ev.ID, ev.OK, ev.Text, ev.Why)
			}
		}
	})
	return x
}

func (x *askedTest) heard() string { return filepath.Join(x.home, "heard") }

func (x *askedTest) boot(older bool) {
	x.t.Helper()
	self, err := os.Executable()
	if err != nil {
		x.t.Fatal(err)
	}
	host := &agent.Host{Claude: self, Codex: self, Env: []string{actsAsAgent + "=" + x.heard()}, GiveTime: 300 * time.Millisecond, GiveEvery: 50 * time.Millisecond}
	x.a, err = Open(Options{Dir: filepath.Join(x.home, "app"), Client: &http.Client{Transport: peer{"pc", x.url}}, Agent: host,
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }})
	if err != nil {
		x.t.Fatal(err)
	}
	x.a.boxes.ready = true // no Docker
	if older {             // it does not know of this, and does not say that it does
		host.GiveBack = nil
	}
	x.a.keep(func(c *Config) {
		c.Name, c.Accounts = "pc", []agent.Account{{ID: "c", Name: "Seat", Kind: x.kind, Dir: folder(x.t, x.home, "seat")}}
	})
	x.stop = x.run(x.a)
}

// says gives a message and waits for the end of its turn.
func (x *askedTest) says(text string) {
	x.t.Helper()
	ends := func() (n int) {
		for _, ev := range x.events(x.phone, x.id) {
			if ev.Kind == wire.Done {
				n++
			}
		}
		return n
	}
	eventually(x.t, "it is at rest", func() bool { return !x.a.opt.Agent.Working(x.id) && ends() > 0 })
	was := ends()
	if code, why := x.do(x.phone, "POST", "/api/sessions/"+x.id+"/messages", map[string]string{"text": text, "account": "c"}, nil); code != 204 {
		x.t.Fatal(code, why)
	}
	eventually(x.t, "the end of "+text, func() bool { return ends() > was })
}

func (x *askedTest) lines() (list []wire.Event) {
	for _, ev := range x.events(x.phone, x.id) {
		if ev.Kind == wire.GaveBack || ev.Kind == wire.Compacted {
			list = append(list, ev)
		}
	}
	return list
}

func (x *askedTest) kinds() string {
	list := []string{}
	for _, ev := range x.lines() {
		word := "summary"
		if ev.Kind == wire.GaveBack {
			if word = "not given"; ev.OK {
				word = "given"
			}
		}
		list = append(list, word)
	}
	return strings.Join(list, ", ")
}

func words(file string) (list []string) {
	b, _ := os.ReadFile(file)
	for l := range strings.Lines(string(b)) {
		s, _ := strconv.Unquote(strings.TrimSpace(l))
		list = append(list, s)
	}
	return list
}

func TestAskedComesBackAfterEachSummary(t *testing.T) {
	x := newAskedTest(t, wire.Claude, false)
	x.says("Paint it blue instead (packs twice)")
	given := words(x.heard() + ".given")
	if len(given) != 2 {
		t.Fatalf("%q", given)
	}
	for _, text := range given {
		if !strings.Contains(text, "its turn ended]\nhello") || !strings.Contains(text, "you were at work on it]\nPaint it blue instead (packs twice)") {
			t.Errorf("%q", text)
		}
	}
	eventually(t, "two lines", func() bool { return x.kinds() == "summary, given, summary, given" })
	for _, ev := range x.lines() {
		if ev.Kind == wire.GaveBack && (ev.Text != given[0] || ev.More != 1) {
			t.Errorf("the line is not what the agent got: %+v", ev)
		}
	}
	if code, text := x.do(x.phone, "POST", "/api/app/asked", wire.AskAgain{Session: x.id, Account: "c", Model: "m"}, nil); code < 400 || strings.Contains(text, "hello") {
		t.Errorf("a phone gets it: %d %q", code, text)
	}
	x.says("next")
	if last := words(x.heard()); last[len(last)-1] != "next" {
		t.Errorf("%q", last)
	}
}

// Without the server the turn goes on, and the next message brings the text, once. That also holds if
// the app starts again in between, and if the server does.
func TestAskedWithTheServerAway(t *testing.T) {
	for _, how := range []string{"lost", "silent", "the app starts again", "the server starts again"} {
		t.Run(how, func(t *testing.T) {
			x := newAskedTest(t, wire.Claude, false)
			quiet := make(chan struct{})
			x.loses.Store(func(path string) bool {
				if path != "/api/app/asked" {
					return false
				} else if how == "silent" {
					<-quiet
				}
				return true
			})
			x.says("Paint it blue (packs)")
			close(quiet)
			eventually(t, "it says so", func() bool { return x.kinds() == "summary, not given" })
			if list := x.lines(); list[1].Why == "" || list[1].Text != "" {
				t.Errorf("%+v", list[1])
			}
			if got := words(x.heard() + ".given"); !slices.Equal(got, []string{""}) {
				t.Errorf("%q", got)
			}
			switch how {
			case "the app starts again":
				x.stop()
				x.boot(false)
			case "the server starts again":
				x.open()
				x.hs.CloseClientConnections()
				eventually(t, "linked again", func() bool { return len(x.srv.Devices()) > 0 && x.a.LinkState() == Linked })
			}
			x.loses.Store(func(string) bool { return false })
			x.says("go on")
			x.says("and on")
			all := words(x.heard())
			with, last := all[len(all)-2], all[len(all)-1]
			if !strings.HasSuffix(with, "\n\ngo on") || !strings.Contains(with, "]\nhello") || !strings.Contains(with, "]\nPaint it blue (packs)") || strings.Count(with, "go on") != 1 {
				t.Errorf("%q", with)
			}
			if last != "and on" {
				t.Errorf("a second time: %q", last)
			}
			eventually(t, "one line that it has it", func() bool { return x.kinds() == "summary, not given, given" })
		})
	}
}

// The turn of Codex goes on at once, so it can end before the server answered. The next message then
// brings the text, or Codex has it already. Either way it comes once.
func TestAskedThatComesAfterTheTurn(t *testing.T) {
	for _, away := range []bool{true, false} {
		x := newAskedTest(t, wire.OpenAI, false)
		asked, ended := make(chan struct{}, 9), make(chan struct{})
		x.loses.Store(func(path string) bool {
			if path == "/api/app/asked" {
				asked <- struct{}{}
				<-ended
				return away
			}
			return false
		})
		x.a.opt.Agent.GiveTime = inTime // this test says itself when the server answers
		x.says("Paint it blue (packs)")
		<-asked
		close(ended)
		want := map[bool]string{true: "summary, not given", false: "summary, given"}[away]
		eventually(t, "the line behind the end of the turn", func() bool { return x.kinds() == want })
		if evs := x.events(x.phone, x.id); evs[len(evs)-1].Kind != wire.GaveBack {
			t.Errorf("the last is %s", evs[len(evs)-1].Kind)
		}
		x.says("go on")
		x.says("and on")
		all, given := words(x.heard()), words(x.heard()+".given")
		if with := strings.Contains(all[len(all)-2], "]\nPaint it blue (packs)"); with != away || len(given) != map[bool]int{false: 1}[away] || all[len(all)-1] != "and on" {
			t.Errorf("away %v: %q, and by itself %q", away, all, given)
		}
		if away {
			want += ", given"
		}
		eventually(t, "it was given once", func() bool { return x.kinds() == want })
	}
}

// With an app from before this all is as it was, and there is no line.
func TestAskedOfAnOlderApp(t *testing.T) {
	x := newAskedTest(t, wire.Claude, true)
	x.says("Paint it blue (packs)")
	x.says("go on")
	if all := words(x.heard()); all[len(all)-1] != "go on" || len(words(x.heard()+".given")) != 0 {
		t.Errorf("%q", all)
	}
	if x.kinds() != "summary" {
		t.Error(x.kinds())
	}
}

// And so it is with a server from before this.
func TestAskedOfAnOlderServer(t *testing.T) {
	m := newMemoryTest(t, 8<<30) // it answers 404 to all
	if got, err := m.askedAgain(t.Context(), "s"); err != nil || got.Text != "" {
		t.Errorf("%+v %v", got, err)
	}
}

func TestAskedSaysWhereTheFilesAre(t *testing.T) {
	a := &App{}
	x := wire.Again{Text: "asked", More: 2, From: "boss", Files: true}
	if got := a.withFiles(x, "/w/added"); got.Text != "asked\n\n"+agent.EarlierFiles("/w/added") || got.More != 2 || got.From != "boss" {
		t.Errorf("%+v", got)
	}
	for what, got := range map[string]*agent.Again{
		"no folder": a.withFiles(x, ""),
		"no files":  a.withFiles(wire.Again{Text: "asked"}, "/w/added"),
	} {
		if got.Text != "asked" {
			t.Errorf("%s: %q", what, got.Text)
		}
	}
	x.Text = strings.Repeat("é", wire.MostAgain-20)
	if got := a.withFiles(x, "/w/added"); utf8.RuneCountInString(got.Text) > wire.MostAgain {
		t.Error("it is too long")
	}
}
