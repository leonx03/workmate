package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// takesOrders lets the app do what its server says, as in Run, and gives the window here.
func (p *privateTest) takesOrders() {
	p.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	var done sync.WaitGroup
	x := &p.App.orders
	done.Go(func() { p.startsPrivates(ctx) })
	done.Go(func() { p.clearsPrivates(ctx) }) // without it a thread that a person deletes can think on for ever
	p.t.Cleanup(func() {
		// First what is under way: a thread rests for a moment before its first message goes out.
		// Closed in that moment it still gets its agent, which with a real Docker ends with its
		// sandbox. With this one it goes on, and holds the folder of the test.
		stop()
		done.Wait()
		p.until("the orders are over", func() bool { // besides those that never had their turn
			x.mu.Lock()
			defer x.mu.Unlock()
			return len(x.busy) == len(x.waits)
		})
		p.threads.close()
	})
	p.set(func() { p.App.orders.knows.Store(true); p.orders = p.orderPrivate })
}

// picked lets a person pick files in the window of the system. One that is not there goes right after.
func (p *privateTest) picked(paths ...string) (files []wire.PrivateChosen) {
	p.t.Helper()
	for _, path := range paths {
		_, none := os.Stat(path)
		if none != nil {
			writeAt(p.t, path, "x")
		}
		w, f := httptest.NewRecorder(), wire.PrivateChosen{}
		p.App.Window(Desktop{LoginURL: func() string { return "" }, PickFile: func(string) (string, error) { return path, nil }}).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/app/privates/file", nil))
		if json.Unmarshal(w.Body.Bytes(), &f) != nil || f.Path != path {
			p.t.Fatalf("%d %s", w.Code, w.Body)
		}
		if none != nil {
			ok(p.t, os.Remove(path))
		}
		files = append(files, f)
	}
	return files
}

type shownThreads struct {
	Threads []struct {
		ID, Title string
		Waits     bool
		Busy      bool
		Last      int64
		Steps     []wire.Event
	}
	Ends  []struct{ Why, File string }
	Words map[string]string
}

func (p *privateTest) window() (x shownThreads) {
	p.t.Helper()
	code, text := press(p.App, http.MethodGet, "/app/privates", nil)
	if code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		p.t.Fatalf("%d %s", code, text)
	}
	return x
}

func (p *privateTest) says(body map[string]any) (ids []string) {
	p.t.Helper()
	body["once"] = store.NewID()
	if body["do"] == "start" {
		body["word"] = p.window().Words[p.pc]
	}
	var x struct{ Threads []string }
	if code, text := press(p.App, http.MethodPost, "/app/privates", body); code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		p.t.Fatalf("%v: %d %s", body["do"], code, text)
	}
	return x.Threads
}

// restsAfterItsTask waits until the only thread did what it began with, here and at the server. A thread
// rests here for a moment before its first message too. That it began goes to the server beside all
// else, and until that is there the server neither calls it at work nor takes a message for it.
func (p *privateTest) restsAfterItsTask(id store.PrivateID) {
	p.t.Helper()
	p.until("it rests", func() bool {
		now := p.window().Threads[0]
		did := func(ev wire.Event) bool { return ev.Kind == wire.Done }
		return p.word(id) == privateRests && !now.Waits && !now.Busy && slices.ContainsFunc(p.steps(id.String()), did)
	})
}

func (p *privateTest) steps(id string) (all []wire.Event) {
	p.t.Helper()
	var x struct{ Steps []wire.Event }
	if code, text := press(p.App, http.MethodGet, "/app/privates?thread="+id+"&after=0", nil); code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		p.t.Fatalf("%d %s", code, text)
	}
	return x.Steps
}

// From the yes in the window here to what the thread says, one after the other, and on with it after
// it was closed.
func TestAPersonStartsPrivateThreads(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	dir := t.TempDir()
	one, two := writeAt(t, filepath.Join(dir, "a-secret-one.txt"), "x"), writeAt(t, filepath.Join(dir, "a-secret-two.txt"), "x")
	ids := p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "a-secret-task", "files": p.picked(one, filepath.Join(dir, "gone.txt"), two)})
	if len(ids) != 3 {
		t.Fatalf("%d threads", len(ids))
	}
	word := func(id string) string { x, _ := store.ReadPrivateID(id); return p.word(x) }
	p.until("the last one rests", func() bool { return word(ids[2]) == privateRests })
	if p.threads.has(ids[0]) || !p.threads.has(ids[2]) {
		t.Error("the first one is still open, or the last one is not")
	}
	now := p.window()
	if len(now.Threads) != 2 || len(now.Ends) != 1 || now.Ends[0].Why != errNoFile.Error() {
		t.Errorf("the window shows %+v", now)
	}
	said := func(id string) (n int) {
		for _, ev := range p.steps(id) {
			n += map[bool]int{true: 1}[ev.Kind == wire.Done]
		}
		return n
	}
	p.until("the first one is told", func() bool { return said(ids[0]) == 1 })
	p.says(map[string]any{"do": "say", "thread": ids[0], "text": "a-secret-question"})
	p.until("it goes on", func() bool { return said(ids[0]) == 2 })
	p.says(map[string]any{"do": "delete", "thread": ids[0]})
	if len(p.window().Threads) != 1 {
		t.Error("it is still in the list")
	}

	// A thread that waits is in no book yet, and one that the server does not have any more never begins.
	x, err := p.srv.NewPrivate(store.PrivateAbout{Computer: p.pc, Account: "o", Model: local, Waits: true})
	ok(t, err)
	ok(t, p.srv.EndPrivate(x.ID))
	before := p.called("docker volume create")
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateStart, Thread: x.ID.String(), Account: "o", Model: local, Text: "x"})
	p.until("the order is over", func() bool {
		p.App.orders.mu.Lock()
		defer p.App.orders.mu.Unlock()
		return len(p.App.orders.busy) == 0
	})
	if p.called("docker volume create") != before || word(x.ID.String()) != "" {
		t.Error("it began")
	}

	// The server asks after one of which nothing is known here.
	x, err = p.srv.NewPrivate(store.PrivateAbout{Computer: p.pc, Account: "o", Model: local, Waits: true})
	ok(t, err)
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateLook, Thread: x.ID.String()})
	p.until("it did not start", func() bool {
		ends := p.window().Ends
		return len(ends) == 2 && ends[1].Why == errPrivateLost.Error()
	})
	if log := p.logs.String(); strings.Contains(log, "a-secret") || slices.ContainsFunc(ids, func(id string) bool { return strings.Contains(log, id) }) {
		t.Errorf("the log has it: %s", log)
	}
}

// A person said yes to the files as they were then. One that waits for its turn and changes is refused,
// and the person sees which one.
func TestAFileThatChangesBeforeItsTurn(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	dir := t.TempDir()
	files := []string{writeAt(t, filepath.Join(dir, "a-secret-one.txt"), "x"), writeAt(t, filepath.Join(dir, "a-secret-two.txt"), "x")}
	ids := p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "think", "files": p.picked(files...)})
	first, _ := store.ReadPrivateID(ids[0])
	// What its agent said is told too, so only the word that a person deleted it can end it.
	p.until("the first one is at work", func() (told bool) {
		more, _ := p.ends.unsent.waits(ids[0])
		p.set(func() { told = len(p.told) > 0 })
		return told && !more && p.word(first) == privateWorks && p.App.orders.many() == 1
	})
	writeAt(t, files[1], "y")
	p.says(map[string]any{"do": "delete", "thread": ids[0]})
	p.until("the second one is over", func() bool {
		p.App.orders.mu.Lock()
		defer p.App.orders.mu.Unlock()
		return len(p.App.orders.busy) == 0
	})
	ends := p.window().Ends
	if len(ends) != 1 || !strings.Contains(ends[0].Why, errAnotherFile.Error()) || ends[0].File != "a-secret-two.txt" || len(p.window().Threads) != 0 {
		t.Errorf("a person sees %+v", p.window())
	}
}

// Only a file that a person picked in the window here goes into a thread, and once for each time. That
// the rest of the request is right, or that the server passes it on, is not enough.
func TestAFileThatNobodyPicked(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	dir := t.TempDir()
	one, two := writeAt(t, filepath.Join(dir, "a-secret-one.txt"), "x"), writeAt(t, filepath.Join(dir, "a-secret-two.txt"), "x")
	never, err := lookPrivateFile(two)
	ok(t, err)
	good := p.picked(one)[0]
	other := good
	other.Path = two
	start := func(f wire.PrivateChosen) string {
		return p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "x", "files": []wire.PrivateChosen{f}})[0]
	}
	n := 0
	refused := func(what string) {
		t.Helper()
		n++
		p.until(what+" is refused", func() bool { ends := p.window().Ends; return len(ends) == n && ends[n-1].Why == errNotPicked.Error() })
	}
	start(never)
	refused("one typed in the request of the window")
	start(other)
	refused("the name of another one with what was picked")
	x, err := p.srv.NewPrivate(store.PrivateAbout{Computer: p.pc, Account: "o", Model: local, Waits: true})
	ok(t, err)
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateStart, Thread: x.ID.String(), Account: "o", Model: local, Text: "x", File: &never})
	refused("one that only the server names")
	id, _ := store.ReadPrivateID(start(good))
	p.until("the one that was picked begins", func() bool { return p.word(id) == privateRests })
	start(good)
	refused("the same one again, for which nobody pressed")
	if p.called("docker volume create") != 2 {
		t.Error("something was made for a file that nobody picked")
	}
	for range mostPicked + 5 {
		p.App.orders.pick(good)
		good.At++
	}
	if len(p.App.orders.picked) != mostPicked {
		t.Errorf("it keeps %d", len(p.App.orders.picked))
	}
}

// After a new connection the server asks how a thread is that it takes for one at work. If its last
// message got lost, the person hears that, also if the app still had something to tell first.
func TestAMessageThatTheAppNeverGot(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	id := p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "x"})[0]
	x, _ := store.ReadPrivateID(id)
	p.restsAfterItsTask(x)
	lost := func() int64 {
		p.set(func() { p.orders = nil })
		p.says(map[string]any{"do": "say", "thread": id, "text": "a-secret-question"})
		now := p.window().Threads[0]
		if !now.Busy {
			t.Fatal("the server does not wait for it")
		}
		p.set(func() { p.orders = p.orderPrivate })
		return now.Last
	}
	told := func(n int) func() bool {
		return func() bool {
			many := 0
			for _, ev := range p.steps(id) {
				many += map[bool]int{true: 1}[ev.Kind == wire.Stopped]
			}
			return many == n && !p.window().Threads[0].Busy
		}
	}
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateLook, Thread: id, Last: lost()})
	p.until("the person hears that", told(1))

	last := lost()
	rests, err := p.enters(x) // as with a message on its way in. Without work the app calls it at rest again, at its next look
	ok(t, err)
	ok(t, p.ends.book.Put(x, privateWorks))
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateLook, Thread: id, Last: last - 1})
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateLook, Thread: id, Last: last})
	if p.lookPrivates(p.ends.now()); p.word(x) != privateWorks { // it does that each second, so also now
		t.Error("the app calls it at rest while a message is on its way in")
	}
	time.Sleep(300 * time.Millisecond) // longer than the app takes between two looks at a thread that is asked after
	if told(2)() {
		t.Error("it is told while the app is at work")
	}
	rests()
	p.until("the person hears that too", told(2))
}

// The window of the system gives a file with its size and time, and only the very same one is taken later.
func TestAFileAsThePersonPickedIt(t *testing.T) {
	wire.OpenPrivates(t)
	a, _ := newApp(t)
	picks, wrong := "", error(nil)
	h := a.Window(Desktop{LoginURL: func() string { return "" }, PickFile: func(string) (string, error) { return picks, wrong }})
	pick := func() (code int, f wire.PrivateChosen, text string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/app/privates/file", nil))
		text = w.Body.String()
		json.Unmarshal([]byte(text), &f)
		return w.Code, f, text
	}
	if code, _, text := pick(); code != http.StatusNoContent || text != "" {
		t.Errorf("nothing picked: %d %s", code, text)
	}
	picks = writeAt(t, filepath.Join(t.TempDir(), "a-secret-one.txt"), "x")
	was := time.Unix(1<<30, 123456700) // smaller than a number of a page can hold
	ok(t, os.Chtimes(picks, was, was))
	code, f, text := pick()
	if code != 200 || f.Path != picks || f.Size != 1 || f.At != was.UnixNano() || !strings.Contains(text, `"at":"`) {
		t.Fatalf("%d %s", code, text)
	}
	if _, err := choseThen(f); err != nil {
		t.Errorf("the same file: %v", err)
	}
	for what, change := range map[string]func(){
		"written again, as large": func() { writeAt(t, picks, "y") },
		"larger, at the old time": func() { writeAt(t, picks, "xx"); ok(t, os.Chtimes(picks, was, was)) },
	} {
		change()
		if got, err := choseThen(f); err != errAnotherFile || got.Open != nil {
			t.Errorf("%s: %s, %v", what, got.Name, err)
		}
	}
	ok(t, os.Remove(picks))
	if _, err := choseThen(f); err != errNoFile {
		t.Errorf("gone: %v", err)
	}
	if code, _, text := pick(); code < 400 || strings.Contains(text, "a-secret") {
		t.Errorf("gone, in the window: %d %s", code, text)
	}
}

// Once a computer was removed its server says nothing about its threads any more. The window says what
// is left of them, and a person clears it up there.
func TestWhatIsLeftAfterARemoval(t *testing.T) {
	p := readyForPrivate(t)
	p.takesOrders()
	x := p.starts()
	left := func() int {
		var is struct{ PrivatesLeft int }
		if code, text := press(p.App, http.MethodGet, "/app/status", nil); code != 200 || json.Unmarshal([]byte(text), &is) != nil {
			t.Fatalf("%d %s", code, text)
		}
		return is.PrivatesLeft
	}
	linked := func(state string) {
		p.App.mu.Lock()
		defer p.App.mu.Unlock()
		p.App.link = state
	}
	was := p.opt.Client.Transport
	p.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/me" {
			return was.RoundTrip(r)
		}
		w := httptest.NewRecorder()
		io.WriteString(w, `{"id":"x","waiting":true}`)
		return w.Result(), nil
	})
	unknown := func() { // the server that the app points at now says that it does not know this computer
		t.Helper()
		if err := p.connect(t.Context(), t.Context()); err != errNotApproved {
			t.Fatal(err)
		}
	}
	first := p.Config().Server
	points := func(to string) { ok(t, p.App.keep(func(c *Config) { c.Server = to })) }
	clear := func(want string) {
		t.Helper()
		if code, text := press(p.App, http.MethodPost, "/app/privates/clear", nil); (code == http.StatusNoContent) != (want == "") || !strings.Contains(text, want) {
			t.Errorf("%d %s, and not %q", code, text, want)
		}
	}
	linked(Linked)
	if left() != 0 {
		t.Error("it says so while its server clears up")
	}
	if clear(errPrivateLinked.Error()); p.left() == "" {
		t.Error("it was cleared up all the same")
	}
	unknown()
	if left() != 1 {
		t.Errorf("%d are left", left())
	}
	none := func(what string) {
		t.Helper()
		if left() != 0 {
			t.Errorf("%s: %d are left", what, left())
		}
		if clear(""); p.word(x.ID) != privateRests || !p.threads.has(x.id) || p.left() == "" {
			t.Errorf("%s: it was cleared up all the same", what)
		}
	}
	points("another")
	none("the first server said it, and the app points at another one now")
	unknown()
	none("another server never knew this computer")
	points(first)
	none("only the other server said it")
	unknown()
	ok(t, p.ends.book.PutOf(x.ID, privateRests, "")) // as an older app wrote it
	none("nobody knows of which server it is")
	ok(t, p.ends.book.PutOf(x.ID, privateRests, besides("", first)))
	if left() != 1 {
		t.Errorf("back at the first server %d are left", left())
	}
	ok(t, os.WriteFile(filepath.Join(p.here, "breaks"), []byte("volume rm"), 0o600))
	if clear(errPrivateStays.Error()); left() != 1 {
		t.Error("it says that nothing is left, and Docker did not remove it")
	}
	ok(t, os.Remove(filepath.Join(p.here, "breaks")))
	if clear(""); left() != 0 || p.left() != "" || p.threads.has(x.id) {
		t.Errorf("%d are left, with %q in Docker", left(), p.left())
	}
	clear("") // and nothing to do

	// Let in again, the server hears of it.
	linked(Linked)
	p.until("the server has nothing of it", func() bool { p.clearPrivates(t.Context()); return p.srv.Empty() })
}

// With more files waiting a thread is closed once it rests. A message that comes just then waits, and
// opens it again.
func TestAMessageWhileAThreadCloses(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	p.takesOrders()
	dir := t.TempDir()
	ids := p.says(map[string]any{"do": "start", "computer": p.pc, "account": "o", "model": local, "task": "x", "files": p.picked(writeAt(t, filepath.Join(dir, "one"), "x"), writeAt(t, filepath.Join(dir, "two"), "x"))})
	var first *PrivateThread
	p.until("the first one is there", func() bool { first = p.threads.get(ids[0]); return first != nil })
	select {
	case <-first.done:
	case <-time.After(inTime):
		t.Fatal("it is not closed")
	}
	p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateSay, Thread: ids[0], Account: "o", Model: local, Text: "a-secret-question"})
	p.until("it answers that too", func() bool {
		n := 0
		for _, ev := range p.steps(ids[0]) {
			if ev.Kind == wire.Stopped {
				t.Fatalf("the message is lost: %s", ev.Text)
			} else if ev.Kind == wire.Done {
				n++
			}
		}
		return n == 2
	})
}

// Between the count of the threads here and the moment that direct work is on no start comes in. After
// that one that a person said yes to as Private is refused, and one as Shielded begins.
func TestNoStartWhileDirectWorkGoesOn(t *testing.T) {
	p := newPrivateTest(t)
	mustTick(t, p.App, local, false)
	mode(t, p.App, wire.ModeSandbox)
	order := func(word string) store.PrivateID {
		x, err := p.srv.NewPrivate(store.PrivateAbout{Computer: p.pc, Account: "o", Model: local, Waits: true})
		ok(t, err)
		go p.orderPrivate(wire.PrivateOrder{Do: wire.PrivateStart, Thread: x.ID.String(), Account: "o", Model: local, Text: "x", Word: word})
		return x.ID
	}
	old := p.Config()
	to := old
	to.Mode, to.Chosen, to.Direct = wire.ModeAsk, true, true
	changed, err := p.mayOpen(old, to)
	ok(t, err)
	one := order(wire.WordPrivate)
	time.Sleep(50 * time.Millisecond)
	if p.App.orders.many() > 0 {
		t.Error("a start came in meanwhile, and nobody counted it")
	}
	ok(t, p.App.keep(func(c *Config) { c.Mode, c.Chosen, c.Direct = to.Mode, to.Chosen, to.Direct }))
	changed()
	p.until("it came in", func() bool { return p.App.orders.many() == 1 })
	p.takesOrders()
	p.until("it did not start", func() bool { ends := p.window().Ends; return len(ends) == 1 && ends[0].Why == errPrivateOpen.Error() })
	two := order(wire.WordShielded)
	p.until("the other one began", func() bool { return p.word(two) == privateRests })
	if p.word(one) == privateRests || p.word(one) == privateWorks {
		t.Error("the first one began")
	}
}

// The tool of a thread goes to the server with the ID of that thread, whatever its input says.
func TestAPrivateThreadAnswers(t *testing.T) {
	p := newPrivateTest(t)
	form := []laiddown.Question{{Name: "kind", Choices: []string{"invoice", "letter"}}}
	made := func() store.PrivateID {
		x, err := p.srv.NewPrivate(store.PrivateAbout{Computer: p.pc, Account: "o", Model: local, Choices: form, Ask: &store.PrivateAsk{ID: "a", Part: 1}})
		ok(t, err)
		return x.ID
	}
	id, other := made(), made()
	s := p.orderedAs(id, wire.PrivateOrder{Thread: id.String(), Form: form})
	if len(s.Tools) != 1 || s.Tools[0].Name != wire.AnswerTool {
		t.Fatalf("its tools are %+v", s.Tools)
	}
	give := func(choice string) agent.Reply {
		return s.Call(wire.AnswerTool, json.RawMessage(`{"thread":"`+other.String()+`","answers":[{"question":"kind","choice":"`+choice+`"}]}`))
	}
	p.away.Store(true)
	if got := give("letter"); got.OK || !strings.Contains(got.Text, "again") {
		t.Errorf("without a server: %+v", got)
	}
	p.away.Store(false)
	if got := give("a-secret"); got.OK || !strings.Contains(got.Text, "not one of the choices") {
		t.Errorf("no choice: %+v", got)
	}
	if got := give("letter"); !got.OK {
		t.Errorf("a choice: %+v", got)
	}
	answered := p.orderedAs(other, wire.PrivateOrder{Thread: other.String(), Form: form})
	if got := answered.Call(wire.AnswerTool, json.RawMessage(`{"answers":[{"question":"kind","choice":"letter"}]}`)); !got.OK {
		t.Errorf("the other one has an answer already: %+v", got)
	}
	if s := p.orderedAs(id, wire.PrivateOrder{Thread: id.String()}); len(s.Tools) != 0 || s.Call != nil {
		t.Error("without questions it has a tool")
	}
}

// Nothing makes private threads Shielded before a person in the window here saw how many there are.
func TestDirectWorkBesidePrivateThreads(t *testing.T) {
	wire.OpenPrivates(t)
	a, home := newApp(t)
	mode(t, a, wire.ModeSandbox)
	anew := 0
	a.mu.Lock()
	a.relink = func() { anew++ }
	a.mu.Unlock()
	mode(t, a, wire.ModeAsk)
	if anew == 0 {
		t.Error("the server does not hear that agents work directly now")
	}
	mode(t, a, wire.ModeSandbox)
	ok(t, a.ends.book.Put(newID(t), privateRests))
	ok(t, a.ends.book.Put(newID(t), privateOver)) // that one does not count
	direct := func() error { return a.SetMode(wire.ModeAsk, seen(a, wire.ModeAsk)) }
	shielded := func(n any) int {
		code, _ := press(a, http.MethodPost, "/app/privates/shielded", map[string]any{"threads": n})
		return code
	}
	lines := len(a.History(100))
	if err := direct(); err == nil || !strings.Contains(err.Error(), "on this computer: 1.") || a.Config().worksHere() {
		t.Errorf("direct work went on: %v", err)
	}
	if err := a.SetMode(wire.ModeAuto, nil); err == nil || a.Config().worksHere() {
		t.Error("going on by themselves went on")
	}
	ok(t, a.LinkFolder(folder(t, home, "work")))
	cfg := a.Config() // an agent proposed it and a person said yes there; the agent hears nothing of private threads
	if err := a.put("", "s", setup{wire.ModeAsk, true, true, false, nil, cfg.Folders}, []string{"x"}); err != errWider || a.Config().worksHere() {
		t.Errorf("a proposal: %v", err)
	}
	if n := len(a.History(100)); n != lines+1 {
		t.Errorf("the history has %d lines more", n-lines)
	}
	if _, text := press(a, http.MethodGet, "/app/privates/shielded", nil); text != `{"closed":true,"threads":1}` {
		t.Errorf("the window says %s", text)
	}
	if shielded(2) == http.StatusNoContent || shielded(nil) != http.StatusBadRequest || direct() == nil {
		t.Error("another number, or none, is enough")
	}
	if shielded(1) != http.StatusNoContent {
		t.Error("the right number is refused")
	}
	ok(t, a.ends.book.Put(newID(t), privateRests))
	if direct() == nil {
		t.Error("a thread that came since then counts as seen")
	}
	if shielded(2) != http.StatusNoContent {
		t.Error("the right number is refused")
	}
	ok(t, direct())
	mode(t, a, wire.ModeSandbox)
	if direct() == nil {
		t.Error("the yes of before counts for the next time")
	}
	a.desks.on.Add(1) // an agent could press it itself
	defer a.desks.on.Add(-1)
	if shielded(2) != http.StatusForbidden {
		t.Error("it can be pressed while a session uses the desktop")
	}
	if code, _ := press(a, http.MethodGet, "/app/privates", nil); code != http.StatusForbidden {
		t.Errorf("a thread is shown while a session uses the desktop: %d", code)
	}
}

// With the door as it is now no agent gets or hears of the tool, and no word of the server starts one.
func TestTheDoorOfPrivateThreadsIsShut(t *testing.T) {
	if wire.PrivateDoor&wire.PrivateReading != 0 {
		t.Skip("it is open for everybody")
	}
	a, home := newApp(t)
	withLocal(t, a, home)
	mustTick(t, a, local, false)
	a.orders.knows.Store(true)
	for _, role := range []string{"", wire.Lead, wire.Coordinator} {
		for _, x := range slices.Concat(tools, roleTools(role), a.keyTools(role), a.privateTools(role)) {
			b, _ := json.Marshal([]any{x.Name, x.Description, x.Input})
			if text := string(b); x.Name == privateTool.Name || strings.Contains(text, privateTool.Name) || strings.Contains(text, wire.AnswerTool) || strings.Contains(strings.ToLower(text), "private thread") {
				t.Errorf("%q hears of it: %s", role, text)
			}
		}
	}
	if text, good := a.supervise("s", privateTool.Name, []byte(`{"do":"ask","task":"x"}`)); good || text != "unknown tool" {
		t.Errorf("by hand: %v %s", good, text)
	}
	for _, x := range [][2]string{{"GET", "/app/privates"}, {"POST", "/app/privates"}, {"GET", "/api/privates"}, {"POST", "/api/privates"}, {"GET", "/app/privates/shielded"}, {"POST", "/app/privates/shielded"}, {"POST", "/app/privates/file"}, {"POST", "/app/privates/place"}, {"POST", "/app/privates/clear"}, {"POST", "/api/app/private/word"}} {
		if code, text := press(a, x[0], x[1], map[string]any{"do": "start"}); code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", x[0], x[1], code, text)
		}
	}
	id := newID(t)
	ok(t, a.ends.book.Put(id, privateRests)) // as if something was left of when it was open
	a.mu.Lock()
	a.link = Waiting
	a.mu.Unlock()
	if _, text := press(a, http.MethodGet, "/app/status", nil); strings.Contains(text, `"privates`) {
		t.Errorf("the window hears of it: %s", text)
	}
	ok(t, a.ends.book.Put(id, ""))
	a.do(t.Context(), wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateStart, Thread: id.String(), Account: "o", Model: local, Text: "x"}})
	if _, err := a.takesOut(t.Context(), id, wire.PrivateOut{Do: wire.OutFiles}); err != errPrivateShut {
		t.Errorf("something goes out: %v", err)
	}
	ok(t, a.ends.book.Put(id, privateRests))
	a.do(t.Context(), wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateOpen, Thread: id.String(), Account: "o", Model: local, Site: &wire.PrivateSite{ID: "x", Site: "shop.example"}}})
	ok(t, a.ends.book.Put(id, ""))
	if a.orders.many()+len(a.sites.all) > 0 {
		t.Error("an order of the server counts")
	}
	if _, err := a.StartPrivate(t.Context(), PrivateStart{ID: id, Account: "o", Model: local}); err != errPrivateShut {
		t.Errorf("the app itself: %v", err)
	}
	if _, err := a.StartPrivate(t.Context(), PrivateStart{ID: id, Account: "o", Model: local, Key: true}); err != errPrivateBegin && wire.PrivateDoor&wire.PrivateKeys != 0 {
		t.Errorf("one for a key change without its tools: %v", err)
	}
	mode(t, a, wire.ModeSandbox)
	mode(t, a, wire.ModeAsk) // as before there were any
	if _, err := os.Stat(filepath.Join(home, ownDir, "asks.json")); err == nil {
		t.Error("something is written down")
	}
}

// Once it is open the tool is there for who leads, if a model is on and the server knows it too.
func TestWhoCanAskForAPrivateThread(t *testing.T) {
	wire.OpenPrivates(t)
	a, home := newApp(t)
	withLocal(t, a, home)
	has := func(role string) bool { return len(a.privateTools(role)) == 1 }
	a.orders.knows.Store(true)
	if has(wire.Lead) {
		t.Error("it is offered without a model")
	}
	mustTick(t, a, local, false)
	if !has(wire.Lead) || !has(wire.Coordinator) || has("") {
		t.Error("it is not for all who lead, or also for another one")
	}
	a.orders.knows.Store(false)
	if has(wire.Lead) {
		t.Error("it is offered with an older server")
	}
	a.orders.knows.Store(true)
	var got wire.SupervisorAsk
	says := ""
	a.opt.Client = &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		got = wire.SupervisorAsk{}
		json.NewDecoder(r.Body).Decode(&got)
		w := httptest.NewRecorder()
		if says != "" {
			w.WriteHeader(http.StatusBadRequest)
		}
		io.WriteString(w, cmp.Or(says, "{}"))
		return w.Result(), nil
	})}
	if text, good := a.supervise("s", privateTool.Name, []byte(`{"do":"ask","task":"x","questions":[{"name":"kind","choices":["invoice","letter"]}]}`)); !good || text != privateAskedText || got.Do != wire.AskPrivate || got.Session != "s" || len(got.Form) != 1 || len(got.Form[0].Choices) != 2 {
		t.Errorf("%v %s: %+v", good, text, got)
	}
	if text, good := a.supervise("s", privateTool.Name, []byte(`{"do":"stop","task":"x"}`)); !good || text != privateStopText || got.Do != wire.StopPrivate || got.Text != "" {
		t.Errorf("%v %s: %+v", good, text, got)
	}
	says = "there is no such session under this one" // an older server
	if text, good := a.supervise("s", privateTool.Name, []byte(`{"do":"ask","task":"x"}`)); good || !strings.Contains(text, "older") {
		t.Errorf("%v %s", good, text)
	}
}

// Whatever a thread that leads puts in one of its tools, the ID of a private thread gives the same as
// one that was never given. The tools come from the code, so a later one is in here by itself. Both
// IDs go through the same steps in a world of their own, because some of those change what comes next.
func TestNoToolOfALeadTellsOfAPrivateThread(t *testing.T) {
	var with, without []string
	t.Run("private", func(t *testing.T) { with = toolsOfLeads(t, true) })
	t.Run("never", func(t *testing.T) { without = toolsOfLeads(t, false) })
	if len(with) != len(without) || len(with) < 200 {
		t.Fatalf("there are %d answers, and %d for one that was never given", len(with), len(without))
	}
	for i := range with {
		if with[i] != without[i] || strings.Contains(with[i], "a-secret") {
			t.Errorf("%q, and for one that was never given %q", with[i], without[i])
		}
	}
	for _, want := range []string{"read_session", "message_session", "stop_session", "archive_session", "tell_step"} {
		if !slices.ContainsFunc(with, func(x string) bool {
			return strings.Contains(x, " "+want+" ") && strings.HasSuffix(x, "false there is no such session under this one")
		}) {
			t.Errorf("%s did not come to the server", want)
		}
	}
}

var anyID, anyTime = regexp.MustCompile(`\b[a-z2-7]{26}\b`), regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d`)

func toolsOfLeads(t *testing.T, private bool) (all []string) {
	wire.OpenPrivates(t)
	n, phone := newNetwork(t)
	a, home := newApp(t)
	withLocal(t, a, home)
	mustTick(t, a, local, false)
	at := folder(t, home, "work")
	ok(t, a.LinkFolder(at))
	mode(t, a, wire.ModeAuto)
	a.orders.knows.Store(true)
	a.opt.Client = &http.Client{Transport: peer{"pc", n.url}}
	r, err := a.request(t.Context(), http.MethodGet, "/api/me", nil)
	ok(t, err)
	resp, err := a.opt.Client.Do(r)
	ok(t, err)
	resp.Body.Close()
	n.approveAll()
	pc := ""
	for _, d := range n.srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	accounts := []wire.Account{{ID: "c", Kind: wire.Claude}, {ID: "x", Kind: wire.OpenAI}, {ID: "o", Kind: wire.Own, Private: []wire.Privately{{Model: local}}}}
	who := map[string]wire.Rule{}
	for i := range accounts {
		accounts[i].Name, accounts[i].SignedIn, accounts[i].Sandbox, accounts[i].Models = accounts[i].ID, true, true, []wire.Model{{ID: "m"}}
		who[accounts[i].ID] = wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
	}
	hello, _ := json.Marshal(wire.Hello{Run: "r", Looks: true, Files: true, Private: true, Orders: true, Live: []string{}, Accounts: accounts, Folders: []string{at}, Rights: []wire.Folder{{Path: at, Sandbox: true, Direct: true, Who: who}}})
	r, err = a.request(t.Context(), http.MethodGet, "/api/app/link?hello="+url.QueryEscape(string(hello)), nil)
	ok(t, err)
	resp, err = a.opt.Client.Do(r)
	ok(t, err)
	defer resp.Body.Close()
	id := store.NewID()
	eventually(t, "the computer is on", func() bool {
		x, err := n.srv.NewPrivate(store.PrivateAbout{Title: "a-secret-title", Computer: pc, Account: "o", Model: local, Ask: &store.PrivateAsk{ID: "a-secret-ask", Part: 1}})
		if err == nil && private {
			id = x.ID.String()
		}
		return err == nil && a.ends.book.Put(x.ID, privateRests) == nil // the app knows it too
	})
	for _, x := range accounts {
		for _, role := range []string{wire.Coordinator, wire.Lead} {
			lead := ""
			eventually(t, "a thread that leads", func() bool {
				var made struct{ ID string }
				code, _ := n.do(phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": at, "account": x.ID, "model": "m", "place": wire.Sandbox, "role": role, "text": "hello"}, &made)
				lead = made.ID
				return code == 200
			})
			a.works.change(lead, func(w *work) { w.Folder, w.Place, w.Role, w.Account = at, wire.Sandbox, role, x.ID })
			for _, tool := range slices.Concat(tools, roleTools(role), a.keyTools(role), a.privateTools(role)) {
				if slices.Contains([]string{"use_desktop", "use_computer", "run_as_admin", "read_outside", "push", "put_back", "propose_setup"}, tool.Name) {
					continue // these are about files and this computer, know no session, and wait for a person
				}
				fields, _ := tool.Input["properties"].(map[string]any)
				needs, _ := tool.Input["required"].([]string)
				for _, name := range slices.Sorted(maps.Keys(fields)) {
					for _, each := range []bool{false, true} { // beside it only what it needs, or something for each field
						in := map[string]any{}
						for other, about := range fields {
							if each || slices.Contains(needs, other) {
								in[other] = madeUpFor(about, "x")
							}
						}
						in[name] = madeUpFor(fields[name], id)
						b, _ := json.Marshal(in)
						done := make(chan agent.Reply, 1)
						go func() { done <- a.call(lead, "", tool.Name, b) }()
						select {
						case got := <-done:
							text := strings.ReplaceAll(anyTime.ReplaceAllString(anyID.ReplaceAllString(got.Text, "(id)"), "(time)"), home, "")
							lines := strings.Split(text, "\n")
							slices.Sort(lines) // what was used at the same moment has no order
							all = append(all, fmt.Sprint(x.Kind, " ", role, " ", tool.Name, " ", name, " ", each, " ", got.OK, " ", strings.Join(lines, "\n")))
						case <-time.After(inTime):
							t.Fatalf("%s waits for somebody", tool.Name)
						}
					}
				}
			}
		}
	}
	return all
}

// madeUpFor fills a field of a tool by its schema.
func madeUpFor(about any, text string) any {
	x, _ := about.(map[string]any)
	switch x["type"] {
	case "integer", "number":
		return 1
	case "boolean":
		return false
	case "array":
		return []any{madeUpFor(x["items"], text)}
	case "object":
		out := map[string]any{}
		fields, _ := x["properties"].(map[string]any)
		for name, about := range fields {
			out[name] = madeUpFor(about, text)
		}
		return out
	}
	if list, _ := x["enum"].([]string); len(list) > 0 && text == "x" {
		return list[0]
	}
	return text
}
