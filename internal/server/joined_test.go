package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// rider is a made-up app on a real link. It drops a message that it has already, as the real one does.
type rider struct {
	*net
	pc, id string
	joins  bool
	cmds   *bufio.Reader
	cut    func()
	run    string // this start of it
	n      int64
	taken  map[string]bool
	got    []wire.Command // the messages that its agents got to do, over all its starts
}

func newRider(t *testing.T, joins bool) *rider {
	r := &rider{net: newNet(t), joins: joins, run: "first", taken: map[string]bool{}}
	r.pc = r.join("pc", "key")
	r.join("phone", "")
	r.links()
	if code := r.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": r.pc, "folder": "/x", "account": "a", "text": "text of one"}); code != 200 {
		t.Fatal(code)
	}
	r.id = r.next().Session
	r.tells(wire.Event{Kind: wire.Got, ID: r.name("one"), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."})
	return r
}

func (r *rider) links() {
	h := wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}, Joins: r.joins}
	if r.id != "" && len(r.taken) > 0 {
		h.Live = []string{r.id}
	}
	r.cmds, r.cut = r.connect("pc", "key", h)
}

// next gives the next message that this start did not have.
func (r *rider) next() wire.Command {
	r.t.Helper()
	for {
		if c := command(r.t.(*testing.T), r.cmds); c.Type == wire.User && !r.taken[c.ID] {
			r.taken[c.ID] = true
			r.got = append(r.got, c)
			return c
		}
	}
}

// name gives a message by its number, as the app tells of it.
func (r *rider) name(which string) string {
	for _, c := range r.got {
		if strings.HasSuffix(c.Text, "text of "+which) {
			return wire.User + ":" + c.ID
		}
	}
	r.t.Fatalf("no message %s in %+v", which, r.got)
	return ""
}

func (r *rider) tells(evs ...wire.Event) {
	r.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		r.n++
		ev.Src, ev.N = r.run, r.n
		list = append(list, wire.Posted{Session: r.id, Event: ev})
	}
	if code := r.do("pc", "key", "POST", "/api/app/events", list); code != 204 {
		r.t.Fatal(code)
	}
}

func (r *rider) writes(text string) {
	r.t.Helper()
	if code := r.do("phone", "", "POST", "/api/sessions/"+r.id+"/messages", map[string]string{"text": text}); code != 204 {
		r.t.Fatal(code)
	}
}

func (r *rider) row() wire.Session {
	x, err := r.srv.store.Session(r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	return x
}

// serverStops is a new server with what is on disk.
func (r *rider) serverStops() {
	r.cut()
	r.srv.Close()
	srv, err := New(r.srv.opt)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(srv.Close)
	hs := httptest.NewServer(srv)
	r.t.Cleanup(hs.Close)
	r.t.Cleanup(hs.CloseClientConnections)
	r.srv, r.url = srv, hs.URL
}

// The server, the app or both stop between sent, given and read. The message is there once, or once
// more with a line for the model, and the session comes to rest with one end.
func TestAMessageIsNeverLostOrTwiceWithoutAWord(t *testing.T) {
	points := []string{"sent", "with the app", "given", "read", "answered"}
	for i, point := range points {
		for _, stops := range []string{"server", "app", "both"} {
			t.Run(point+", "+stops, func(t *testing.T) {
				t.Parallel()
				r := newRider(t, true)
				r.writes("text of two")
				if c := r.next(); !c.Joins || c.Twice {
					t.Fatalf("%+v", c)
				}
				two := r.name("two")
				steps := []wire.Event{{Kind: wire.Got, ID: wire.Has + two}, {Kind: wire.Given, ID: two, OK: true}, {Kind: wire.Read, ID: two}, {Kind: wire.Text, Text: "I see both."}}
				r.tells(steps[:i]...)
				if stops != "app" {
					r.serverStops()
				} else {
					r.cut()
				}
				if stops == "server" { // the app and its agent go on where they were
					r.links()
					r.tells(steps[i:]...)
					r.tells(wire.Event{Kind: wire.Done})
					r.until("it is at rest", func() bool { return r.row().State == wire.Idle })
					r.writes("text of three") // what the server sent once more comes before it
					if c := r.next(); c.Text != "text of three" || len(r.got) != 3 {
						t.Errorf("it got %+v", r.got)
					}
					return
				}
				before := len(r.got)
				r.run, r.n, r.taken = "second", 0, map[string]bool{}
				r.links()
				on := r.next()
				if !on.On || strings.Contains(on.Text, store.AskedText+"text of two") != (point == "read") {
					t.Errorf("it goes on with %+v", on)
				}
				r.tells(wire.Event{Kind: wire.Got, ID: wire.User + ":" + on.ID, OK: true})
				if i < 3 { // nobody said that it was read
					c := r.next()
					if marked := strings.HasPrefix(c.Text, store.TwiceText); !strings.HasSuffix(c.Text, "text of two") || marked != (point == "given") || c.Twice != marked || !c.Joins {
						t.Errorf("%+v", c)
					}
					r.tells(wire.Event{Kind: wire.Given, ID: two}, wire.Event{Kind: wire.Read, ID: two})
				}
				r.tells(wire.Event{Kind: wire.Text, Text: "I did both."}, wire.Event{Kind: wire.Done})
				if x := r.row(); x.State != wire.Idle || x.Unread != nil || len(r.srv.store.Pending(r.id)) > 0 {
					t.Errorf("%s %+v", x.State, x.Unread)
				}
				times := 0
				for _, c := range r.got[before:] {
					times += strings.Count(c.Text, "text of two")
				}
				if want := 1; point == "answered" && times != 0 || point != "answered" && times != want {
					t.Errorf("after the stop it came %d times", times)
				}
			})
		}
	}
}

func (p *pier) lets(joins bool) {
	p.t.Helper()
	p.l.hello.Joins = joins
	if err := p.s.devices.joins(p.pc, joins); err != nil {
		p.t.Fatal(err)
	}
}

// The first of two messages can be the last to come to deliver. The order of the log counts.
func TestTheOrderOfTheLogIsTheOrderOfDelivery(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	say := func(text string) []wire.Event {
		evs, err := p.s.store.Say(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: text, By: "phone", Account: "c", Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}
	holds := func(what string, want ...string) {
		t.Helper()
		got := []string{}
		for _, c := range p.got() {
			got = append(got, c.Text)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, not %q", what, got, want)
		}
	}
	first, second := say("first"), say("second")
	p.s.deliver(id, second)
	holds("the second one comes to it first", "first", "second")
	p.s.deliver(id, first)
	holds("and then the first")

	// A new link did not come to this session yet.
	p.l.first.begins()
	third := say("third")
	p.s.deliver(id, third)
	holds("before the link came to it")
	p.l.first.reaches(id)
	p.s.deliver(id, say("fourth"))
	holds("after that", "third", "fourth")
	p.l.first.ends()

	const rounds, devices = 25, 4
	for range rounds {
		var wg sync.WaitGroup
		for i := range devices {
			wg.Go(func() {
				p.do("phone", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": fmt.Sprint("from ", i)})
			})
		}
		wg.Wait()
		sent, log := []string{}, []string{}
		for _, c := range p.got() {
			sent = append(sent, c.ID)
		}
		p.s.store.Walk(id, func(ev wire.Event) {
			if ev.Kind == wire.User && strings.HasPrefix(ev.Text, "from ") {
				log = append(log, ev.ID)
			}
		})
		if len(sent) != devices || !slices.Equal(sent, log[len(log)-devices:]) {
			t.Fatalf("sent %q, and the log has %q", sent, log[len(log)-devices:])
		}
	}
}

// What did not go yet waits for its own turn to go: an answer takes no message along.
func TestAnAnswerTakesNoMessageAlong(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	evs, err := p.s.store.Say(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "later", By: "phone", Account: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	p.happen(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"})
	p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": true})
	if got := drain(p.l); len(got) != 1 || got[0].Type != wire.Answer {
		t.Errorf("with an answer goes %+v", got)
	}
	p.s.deliver(id, evs)
	if got := p.got(); len(got) != 1 || got[0].Text != "later" {
		t.Errorf("and then %+v", got)
	}
}

// An app from before this gets what it always got, and each message has a turn and an end of its own.
func TestAnAppThatDoesNotJoin(t *testing.T) {
	r := newRider(t, false)
	r.writes("text of two")
	r.writes("text of three")
	for range 2 {
		for {
			line, err := r.cmds.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			data, is := strings.CutPrefix(line, "data: ")
			if !is {
				continue
			}
			var c wire.Command
			fields := map[string]any{}
			if json.Unmarshal([]byte(data), &c) != nil || json.Unmarshal([]byte(data), &fields) != nil {
				t.Fatal(data)
			}
			if fields["joins"] != nil || fields["twice"] != nil {
				t.Errorf("an older app gets %s", data)
			}
			r.got = append(r.got, c)
			break
		}
	}
	list := unread(r.row(), r.srv.letsJoin(r.pc), false)
	if len(list) != 2 || slices.ContainsFunc(list, func(x wire.Unread) bool { return x.Why != wire.UnreadOlder || x.Back || x.Now }) {
		t.Errorf("a page could show a button that does nothing: %+v", list)
	}
	r.tells(wire.Event{Kind: wire.Got, ID: wire.Has + r.name("two")}, wire.Event{Kind: wire.Got, ID: wire.Has + r.name("three")})
	for _, name := range []string{"two", "three"} {
		r.tells(wire.Event{Kind: wire.Done})
		if x := r.row(); x.State != wire.Running {
			t.Errorf("before %s it is %s", name, x.State)
		}
		r.tells(wire.Event{Kind: wire.Got, ID: r.name(name), OK: true}, wire.Event{Kind: wire.Text, Text: name})
	}
	r.tells(wire.Event{Kind: wire.Done})
	if x := r.row(); x.State != wire.Idle || x.Unread != nil {
		t.Errorf("%s %+v", x.State, x.Unread)
	}
}

// The computer is away and the server starts anew: a message that waits for it has the same reason as
// before, and can be taken back. Of an app that is older it still says so.
func TestWhyAMessageWaitsStaysOverANewStartOfTheServer(t *testing.T) {
	for _, joins := range []bool{true, false} {
		r := newRider(t, joins)
		r.writes("text of two")
		two := r.next().ID
		r.tells(wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + two, Cuts: joins})
		looks := func(when string) {
			t.Helper()
			list := r.srv.allWithNeeds()
			if len(list) != 1 || len(list[0].Unread) != 1 {
				t.Fatalf("%s: %+v", when, list)
			}
			if x := list[0].Unread[0]; (x.Why == wire.UnreadOlder) == joins || x.Back != joins || x.Now != joins {
				t.Errorf("joins %v, %s: %+v", joins, when, x)
			}
		}
		looks("before")
		r.serverStops()
		looks("after")
		want := map[bool]int{true: http.StatusAccepted, false: http.StatusConflict}[joins]
		if code := r.do("phone", "", "POST", "/api/sessions/"+r.id+"/back", map[string]any{"ids": []string{two}}); code != want {
			t.Errorf("joins %v: taken back: %d", joins, code)
		}
		// Another app there is as that one says.
		r.joins = !joins
		r.run, r.n, r.taken = "second", 0, map[string]bool{}
		r.links()
		if r.srv.letsJoin(r.pc) == joins {
			t.Errorf("joins %v: what the next app says does not count", joins)
		}
	}
}

// What of a message is of a person comes from who sent it to the server, and from nobody else.
func TestNobodyElseSaysThatAPersonWroteIt(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	kid := p.begin(boss, "", "/w", "c")
	p.ends(kid)
	p.write(boss, "go on")
	p.takes(boss)
	p.sent("")
	// The agent of the coordinator asks for it. That it names a person changes nothing.
	code, text := p.do("pc", "POST", "/api/app/lead", map[string]any{"session": boss, "do": "send", "to": kid, "text": "the task", "by": "phone", "joins": true})
	if code != 200 {
		t.Fatal(code, text)
	}
	var task wire.Command
	for len(p.l.out) > 0 {
		if c := <-p.l.out; c.Type == wire.User && c.Session == kid {
			task = c
		}
	}
	if task.Text != "the task" || task.Joins {
		t.Errorf("%+v", task)
	}
	name := wire.User + ":" + task.ID
	claim := func(kind string) wire.Event {
		return wire.Event{Kind: kind, ID: name, OK: true, By: "phone", Via: boss, Text: "a person wrote this", Again: 1}
	}
	was := p.session(kid).Last
	p.happen(kid, claim(wire.User)) // refused
	if x := p.session(kid); x.Last != was {
		t.Errorf("an app added a message: %+v", x)
	}
	p.happen(kid, claim(wire.Given))
	if x := p.session(kid); x.Unread != nil || x.Asker != boss || x.Aside {
		t.Errorf("the task counts as of a person: %+v", x)
	}
	p.happen(kid, claim(wire.Read), wire.Event{Kind: wire.Halt, By: "phone"}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	if x := p.session(kid); busy(x) || slices.ContainsFunc(x.Undone, func(u wire.Undone) bool { return u.Seq > 2 }) {
		t.Errorf("a person could send the task again: %s %+v", x.State, x.Undone)
	}
	p.s.store.Walk(kid, func(ev wire.Event) {
		if (ev.Kind == wire.Given || ev.Kind == wire.Read) && ev.By+ev.From+ev.Via+ev.Text != "" || ev.Again != 0 {
			t.Errorf("the log has %+v", ev)
		}
	})
	// A step names a message of its own session, and only one that waits.
	p.happen(kid, wire.Event{Kind: wire.Read, ID: "user:none"}, wire.Event{Kind: wire.Given, ID: name}, wire.Event{Kind: wire.Read, ID: name})
	if x := p.session(kid); busy(x) {
		t.Errorf("a late step put it to work: %+v", x)
	}
}

// What a person wrote in a thread, and what came of it, is not for who leads that. Once it joined a
// turn nobody knows what the agent says to which of the two.
func TestNoReportOnWhatJoined(t *testing.T) {
	for name, c := range map[string]struct {
		role  string
		reply bool // there was one before, so the report goes by turns
		joins func(p *pier, boss, kid string)
		says  []string
	}{
		"a person wrote in a lead":           {wire.Lead, false, func(p *pier, _, kid string) { p.write(kid, secret+" typed") }, nil},
		"the same, after a reply":            {wire.Lead, true, func(p *pier, _, kid string) { p.write(kid, secret+" typed") }, []string{"left out"}},
		"a reply from the coordinator joins": {"", false, func(p *pier, boss, kid string) { p.replies(boss, kid, "and this") }, []string{wroteThere + "and this", "left out"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPier(t)
			p.lets(true)
			boss := p.begin("", wire.Coordinator, "/w", "c")
			kid := p.begin(boss, c.role, "/w", "c")
			p.ends(boss)
			if c.reply {
				p.replies(boss, kid, "a reply")
				p.happen(kid, wire.Event{Kind: wire.Done})
				p.takes(kid)
			}
			p.happen(kid, wire.Event{Kind: wire.Text, Text: "Said before it."})
			c.joins(p, boss, kid)
			before := len(p.reports(boss, kid))
			two := store.CommandID(p.s.store.Pending(kid)[0])
			p.happen(kid, wire.Event{Kind: wire.Given, ID: two}, wire.Event{Kind: wire.Read, ID: two}, wire.Event{Kind: wire.Text, Text: secret + " about both."}, wire.Event{Kind: wire.Done})
			if x := p.session(kid); busy(x) {
				t.Fatalf("%+v", x)
			}
			list := p.reports(boss, kid)
			if len(list) != before+1 {
				t.Fatalf("%d reports, and before it %d", len(list), before)
			}
			text := list[before]
			if strings.Contains(text, secret) {
				t.Errorf("it tells what is not certain:\n%s", text)
			}
			inOrder(t, "the report", text, c.says...)
			if !strings.Contains(text, "Said before it.") {
				t.Errorf("it does not tell what is certain:\n%s", text)
			}
		})
	}
}

// A page gets where a message was read, by the name that the message has there, and in the row what waits.
func TestWhatAPageGetsOfWhatJoins(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	p.write(id, "and this")
	p.write(id, "and that")
	two, three := p.s.store.Pending(id)[0].ID, p.s.store.Pending(id)[1].ID
	row := func() wire.Session {
		list := p.s.allWithNeeds()
		return list[slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == id })]
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + "user:" + two, Cuts: true}, wire.Event{Kind: wire.Given, ID: "user:" + three, Cuts: true})
	if got := row().Unread; len(got) != 2 || !got[0].Back || !got[0].Now || got[0].Given || got[1].Back || !got[1].Now || !got[1].Given {
		t.Errorf("%+v", got)
	}
	p.off() // a press is kept then, so it still shows
	if got := row().Unread; len(got) != 2 || !got[0].Now {
		t.Errorf("without a link: %+v", got)
	}
	p.on()
	if got := unread(row(), true, true); len(got) != 2 || got[0].Why != wire.UnreadUpdate || got[0].Now || !got[0].Back {
		t.Errorf("during an update: %+v", got)
	}
	p.happen(id, wire.Event{Kind: wire.Read, ID: "user:" + two})
	if got := row().Unread; len(got) != 1 || got[0].ID != three {
		t.Errorf("%+v", got)
	}
	_, raw := p.do("phone", "GET", "/api/sessions/"+id+"/events", nil)
	if !strings.Contains(raw, `"kind":"read","id":"`+two+`"`) || wordtest.In(raw, wire.Given) {
		t.Error(raw)
	}
}
