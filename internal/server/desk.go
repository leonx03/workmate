package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const maxScreen = 2 << 20 // of one picture

// desktops is what the sessions do on the desktop of their computer now, with
// the last picture. It is only in memory, because a picture can hold anything. Only a Stop
// that the app does not have yet is on disk too; see keep.
type desktops struct {
	mu  sync.Mutex
	all map[string]*desktop
	was map[string]waited // of a connection that broke; the app says it again with the next one

	held map[string]map[string]bool // by computer, the sessions that use its desktop until the app says that they do not

	pressed map[string]press // by session, the last word that the app did not confirm yet
	wide    map[string]press // by session that may use all of the desktop, the Stop that takes that away
	narrow  map[string]press // the same by session that uses one program, for while its computer is away
	stops   map[string]press // the last Stop for its turns, without an ID once the app has it

	path string              // of the file with the Stops in pressed
	kept map[string]keptStop // what is in it
}

// keptStop is a Stop for the desktop that the app did not confirm yet, on disk.
type keptStop struct {
	ID       string `json:"id"`
	About    int64  `json:"about"`
	Computer string `json:"computer"`
}

// open reads the Stops that waited when the server ended. They are late by now. One of a
// session or a computer that is gone goes too.
func (d *desktops) open(path string, there func(session, computer string) bool) error {
	d.path, d.pressed = path, map[string]press{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err == nil {
		err = json.Unmarshal(b, &d.kept)
	}
	if err != nil {
		return err
	}
	for id, x := range d.kept {
		if there(id, x.Computer) {
			d.pressed[id] = press{wire.Command{Type: wire.UseDesk, Session: id, ID: x.ID, Text: wire.DeskStop, About: x.About}, x.Computer, true}
		}
	}
	return nil
}

// keep writes the Stops that wait to disk, if they changed. A Go on or a Skip is not kept:
// that lets an agent do something, and after a new start the page still asks for it. It is
// for who holds the lock.
func (d *desktops) keep() {
	all := map[string]keptStop{}
	for id, x := range d.pressed {
		if x.Text == wire.DeskStop {
			all[id] = keptStop{x.ID, x.About, x.computer}
		}
	}
	if maps.Equal(all, d.kept) {
		return
	}
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(d.path, b)
	}
	if err != nil {
		log.Printf("storage: %v", err) // the next change tries again
		return
	}
	d.kept = all
}

// stop tells an app which turns a person stopped, also again over a new connection, and
// keeps whether it has that. If a new line began since the caller looked, it goes there:
// that one can have gone past this session before the Stop was on disk. Without a name it
// could stop something newer there.
//
// A turn that the agent began by itself has no name. That Stop has the same ID each time, and
// goes on being told until the app has it: before any newer message, and only after the app told
// what ended.
func (s *Server) stop(l *link, session string) {
	c, d := wire.Command{Type: "stop", Session: session, Only: s.store.Halting(session)}, &s.desks
	own := s.store.HaltsOwn(session)
	d.mu.Lock()
	if now := s.linkOf(l.id); now != nil && (len(c.Only) > 0 || own != "" && now.hello.Presses) {
		l = now
	}
	old := d.stops[session]
	if own != "" && l.hello.Presses {
		x := wire.Command{Type: "stop", Session: session, ID: own}
		if d.stops == nil {
			d.stops = map[string]press{}
		}
		d.stops[session] = press{x, l.id, old.late && old.ID == own}
		s.later(hearsIn, func() { s.stopIs(session, own, true) })
		l.send(x)
		if len(c.Only) == 0 {
			d.mu.Unlock()
			return
		}
	}
	again := slices.Equal(old.Only, c.Only)
	if l.hello.Presses && len(c.Only) > 0 && !(again && old.ID == "") {
		c.ID = store.NewID()
		if d.stops == nil {
			d.stops = map[string]press{}
		}
		d.stops[session] = press{c, l.id, old.lateFor(c.Only)}
		s.later(hearsIn, func() { s.stopIs(session, c.ID, true) })
	}
	d.mu.Unlock()
	l.send(c)
}

// stopIs takes that the app has a Stop, or that it is late, and tells the pages.
func (s *Server) stopIs(session, id string, late bool) {
	d := &s.desks
	d.mu.Lock()
	x := d.stops[session]
	news := x.ID == id && x.late != late
	if x.ID == id {
		if x.late = late; !late {
			x.ID = ""
		}
		d.stops[session] = x
	}
	d.mu.Unlock()
	if news {
		s.pushRow(session)
	}
}

// unstopped reports whether a Stop is late for a turn that did not end meanwhile, or one
// for the desktop, whatever happens there by now.
func (s *Server) unstopped(session string) bool {
	s.desks.mu.Lock()
	turn, x := s.desks.stops[session], s.desks.pressed[session]
	s.desks.mu.Unlock()
	return x.late && x.Text == wire.DeskStop || turn.lateFor(s.store.Halting(session)) ||
		turn.late && turn.ID != "" && turn.ID == s.store.HaltsOwn(session)
}

// press is what a person pressed. late is that the app should have had it by now.
type press struct {
	wire.Command
	computer string
	late     bool
}

// lateFor reports whether this is late for one of these turns.
func (x press) lateFor(only []string) bool {
	return x.late && slices.ContainsFunc(only, func(id string) bool { return slices.Contains(x.Only, id) })
}

var hearsIn = 3 * time.Second // that an app may take to confirm what a person pressed

// press sends what a person pressed, and keeps it until the app has it. That can only be
// done for a use or a wait with a number, else it could stop something newer later. A Stop
// that is kept stays, whatever comes after it.
func (s *Server) press(l *link, c wire.Command) {
	d := &s.desks
	d.mu.Lock()
	if old := d.pressed[c.Session]; l.hello.Presses && c.About > 0 && (c.Text == wire.DeskStop || old.Text != wire.DeskStop) {
		c.ID = store.NewID()
		if d.pressed == nil {
			d.pressed = map[string]press{}
		}
		d.pressed[c.Session] = press{c, l.id, old.late && old.Text == c.Text && (c.Text == wire.DeskStop || old.About == c.About)}
	}
	d.mu.Unlock()
	if l = s.linkOf(l.id); l != nil { // else pressAgain does it
		l.send(c)
	}
	if c.ID != "" {
		d.mu.Lock()
		d.keep() // only now, so that a Stop does not wait for the disk
		d.mu.Unlock()
		s.later(hearsIn, func() { s.pressIs(c.Session, c.ID, true) })
	}
}

// deskDrop takes back that a session may use all of the desktop, if it may. If its computer
// is away, the Stop waits for that, and also one for a use of one program: that goes on by
// itself after a break.
func (s *Server) deskDrop(session string) bool {
	s.desks.mu.Lock()
	x, all := s.desks.wide[session]
	if !all {
		x = s.desks.narrow[session]
	}
	s.desks.mu.Unlock()
	if x.computer == "" {
		return false
	}
	l := s.linkOf(x.computer)
	if l != nil && !all {
		return false
	}
	if l == nil {
		l = &link{id: x.computer, hello: wire.Hello{Presses: true}} // each app that knows of this does
	}
	s.press(l, x.Command)
	return true
}

// pressAgain sends over a new connection what the app did not confirm on the one before. An
// older app confirms nothing, so with that one nothing of it can be late any more.
func (s *Server) pressAgain(l *link) {
	d := &s.desks
	d.mu.Lock()
	defer d.mu.Unlock()
	mine := func(_ string, x press) bool { return x.computer == l.id }
	if !l.hello.Presses {
		maps.DeleteFunc(d.pressed, mine)
		maps.DeleteFunc(d.stops, mine)
		d.keep()
	}
	for id, x := range d.pressed {
		if mine(id, x) {
			l.send(x.Command)
		}
	}
}

// pressIs takes that the app has a word, or that it is late, and tells the pages.
func (s *Server) pressIs(session, id string, late bool) {
	d := &s.desks
	d.mu.Lock()
	x := d.pressed[session]
	if x.ID != id {
		d.mu.Unlock()
		return
	}
	row := x.Text == wire.DeskStop && x.late != late // see unstopped
	if x.late = late; late {
		d.pressed[session] = x
	} else {
		delete(d.pressed, session)
		d.keep()
	}
	now, news := wire.Desktop{}, false
	if y := d.all[session]; y != nil {
		was := y.Unheard
		y.Unheard = d.unheard(session, y.Desktop)
		now, news = y.shown(), y.Unheard != was
	}
	d.mu.Unlock()
	if news {
		s.pushDesk(session, now)
	}
	if row {
		s.pushRow(session)
	}
}

// unheard is the word about this that the app should have by now. It is for who holds
// the lock.
func (d *desktops) unheard(session string, now wire.Desktop) string {
	if x := d.pressed[session]; x.late && x.About == about(now, x.Text) {
		return x.Text
	}
	return ""
}

// about is the number of what a word is for: a Stop for this use, and another one for the
// wait. There is none once the use is over, because the next one can have begun already.
func about(now wire.Desktop, word string) int64 {
	switch {
	case word != wire.DeskStop:
		return now.Wait
	case now.State == wire.DeskOver || now.State == wire.DeskEnded:
		return 0
	}
	return now.Run
}

// waited is a desktop that waited for a person, and the step at which that began.
type waited struct {
	state string
	seq   int64
	wait  int64 // its number, if the app gave one
}

type desktop struct {
	wire.Desktop
	jpeg []byte
	by   *link     // it came with, of the computer
	at   time.Time // when it came
	seq  int64     // the last step of the session when this began to wait for a person, or 0
}

// shown is that for a page that gets it now.
func (x *desktop) shown() wire.Desktop {
	now := x.Desktop
	if now.Left > 0 {
		now.Left = max(now.Left-time.Since(x.at).Milliseconds(), 0)
	}
	return now
}

// using are the states with a picture.
var using = []string{wire.DeskLive, wire.DeskPaused, wire.DeskStuck, wire.DeskReview}

func (d *desktops) list() map[string]wire.Desktop {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]wire.Desktop{}
	for id, x := range d.all {
		out[id] = x.shown()
	}
	return out
}

// usedOn reports whether a session uses the desktop of a computer now. That is so until the
// app says that it is over: when a connection breaks, a step can still be under way.
func (d *desktops) usedOn(computer string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.held[computer]) > 0
}

// holds keeps whether a session uses the desktop of a computer. It is for who holds the lock.
func (d *desktops) holds(computer, session string, on bool) {
	switch {
	case !on:
		delete(d.held[computer], session)
	case d.held[computer] == nil:
		if d.held == nil {
			d.held = map[string]map[string]bool{}
		}
		d.held[computer] = map[string]bool{session: true}
	default:
		d.held[computer][session] = true
	}
}

// uses takes which sessions use the desktop of a computer, as its app says with a hello.
// Nothing else counts after it, and an older app says nothing.
func (d *desktops) uses(computer string, sessions []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.held, computer)
	its := func(_ string, x press) bool { return x.computer == computer }
	maps.DeleteFunc(d.wide, its) // the app says it again
	maps.DeleteFunc(d.narrow, its)
	for _, id := range sessions {
		d.holds(computer, id, true)
	}
}

// deskLeft is how long a desktop still counts as used once its computer is away. An app
// without the server begins no step, and the longest one takes a minute.
var deskLeft = 2 * time.Minute

// deskLet lets the desktop of a computer go that stays away. What a session may use there stays
// known, because only the app can end that; see deskDrop.
func (s *Server) deskLet(computer string) {
	s.later(deskLeft, func() {
		s.mu.Lock()
		away := s.computers[computer] == nil && time.Since(s.left[computer]) >= deskLeft
		s.mu.Unlock()
		if away {
			s.desks.mu.Lock()
			delete(s.desks.held, computer)
			s.desks.mu.Unlock()
		}
	})
}

// errInUse is what a browser on a computer in use hears.
const errInUse = "a session uses the desktop of this computer now, so a browser on it can only read and stop. Use the Workmate window there, or another device"

// stopsThere are the routes that stay open for such a browser, because they stop something.
// What else those of a desktop, Admin and a session of a tool can do is only for who may approve, so not for
// that browser.
var stopsThere = map[string]bool{
	"POST /api/sessions/{id}/stop":   true,
	"POST /api/landings/stop":        true,
	"POST /api/sessions/{id}/desk":   true,
	"POST /api/computers/{id}/admin": true,
	"POST /api/tools/{id}/less":      true,
	"POST /api/tools/{id}/session":   true,
}

// besideDesk reports whether a page is open on a computer whose desktop is in use. The window
// of the app is no such page: a step never lands in it, and the app looks after it.
func (s *Server) besideDesk(c caller) bool {
	return !c.isComputer && slices.ContainsFunc(s.devices.at(c.addr), s.desks.usedOn)
}

// waits gives the desktops that wait for a person.
func (d *desktops) waits() map[string]waited {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]waited{}
	for id, x := range d.all {
		if x.seq > 0 {
			out[id] = waited{x.State, x.seq, x.Wait}
		}
	}
	return out
}

func (s *Server) pushDesk(session string, now wire.Desktop) {
	s.push(sse("desk", map[string]any{"session": session, "desk": now}))
}

// forget is for a session that is deleted, also while its computer is off.
func (d *desktops) forget(session string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.was, session)
	delete(d.pressed, session)
	delete(d.stops, session)
	delete(d.wide, session)
	delete(d.narrow, session)
	d.keep()
}

// gone is for a computer that is removed: it never comes back to confirm anything.
func (d *desktops) gone(computer string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	its := func(_ string, x press) bool { return x.computer == computer }
	maps.DeleteFunc(d.pressed, its)
	maps.DeleteFunc(d.stops, its)
	maps.DeleteFunc(d.wide, its)
	maps.DeleteFunc(d.narrow, its)
	delete(d.held, computer)
	d.keep()
}

// setDesk keeps what a session does now. What is over has no picture any more.
// Without a connection of its computer it takes nothing: that comes too late,
// and nobody would take it away again.
func (s *Server) setDesk(computer, session string, now wire.Desktop) bool {
	d := &s.desks
	d.mu.Lock()
	if s.linkOf(computer) != nil {
		d.holds(computer, session, slices.Contains(using, now.State))
	}
	d.mu.Unlock()
	return s.showDesk(computer, session, now)
}

// showDesk is setDesk for what the pages show, and does not say that the desktop is let go.
func (s *Server) showDesk(computer, session string, now wire.Desktop) bool {
	d := &s.desks
	d.mu.Lock()
	by := s.linkOf(computer) // with the lock held, so that deskOff comes before or after
	if by == nil {
		d.mu.Unlock()
		return false
	}
	old, before := d.all[session], d.was[session]
	delete(d.was, session)
	delete(d.wide, session)
	delete(d.narrow, session)
	if d.wide == nil {
		d.wide, d.narrow = map[string]press{}, map[string]press{}
	}
	stop := press{Command: wire.Command{Type: wire.UseDesk, Session: session, Text: wire.DeskStop, About: now.Run}, computer: computer}
	if now.Wide {
		d.wide[session] = stop
	} else if by.hello.Presses && now.Run > 0 && slices.Contains(using, now.State) {
		d.narrow[session] = stop
	}
	if now.State == "" {
		delete(d.all, session)
		d.mu.Unlock()
		if old != nil {
			s.pushDesk(session, wire.Desktop{})
			if old.seq > 0 {
				s.pushRow(session)
			}
		}
		return true
	}
	x := &desktop{Desktop: now, by: by, at: time.Now()}
	if x.Shot = 0; old != nil && slices.Contains(using, now.State) {
		x.Shot, x.jpeg = old.Shot, old.jpeg
	}
	if now.State == wire.DeskStuck || now.State == wire.DeskReview || now.State == wire.DeskPaused && now.Asks {
		same := func(x waited) bool { return x.seq > 0 && x.state == now.State && x.wait == now.Wait }
		if sum, err := s.store.Session(session); err == nil {
			x.seq = sum.Last
			if same(before) && before.seq > sum.Ended { // the same turn still waits for it
				x.seq = before.seq
			}
		}
		if old != nil && same(waited{old.State, old.seq, old.Wait}) {
			x.seq = old.seq
		}
	}
	x.Unheard = d.unheard(session, now)
	d.all[session] = x
	now = x.Desktop
	d.mu.Unlock()
	s.pushDesk(session, now)
	if x.seq > 0 || old != nil && old.seq > 0 {
		s.pushRow(session)
	}
	return true
}

// deskOff forgets what came with an earlier connection of a computer, when that
// goes away or another one takes its place.
func (s *Server) deskOff(computer string) {
	for id := range s.desks.list() {
		if sum, err := s.store.Session(id); err == nil && sum.Computer != computer {
			continue
		}
		s.desks.mu.Lock()
		x := s.desks.all[id]
		gone := x != nil && x.by != s.linkOf(computer)
		now := wire.Desktop{}
		if gone && x.Wide && s.linkOf(computer) == nil { // it still may, as far as anybody knows, so it can be taken back
			now = wire.Desktop{State: wire.DeskRest, Run: x.Run, Wide: true}
			now.Unheard = s.desks.unheard(id, now)
			s.desks.all[id] = &desktop{Desktop: now, by: x.by}
		} else if gone {
			delete(s.desks.all, id)
		}
		if gone {
			if x.seq > 0 {
				s.desks.was[id] = waited{x.State, x.seq, x.Wait}
			}
		}
		s.desks.mu.Unlock()
		if gone {
			s.pushDesk(id, now)
		}
	}
}

// watched tells the app whether anybody has a page open, apart from the window
// of that computer itself.
func (s *Server) watched(w http.ResponseWriter, c caller) {
	s.mu.Lock()
	defer s.mu.Unlock()
	any := false
	for x := range s.watchers {
		any = any || x.id != c.id
	}
	reply(w, map[string]bool{"watched": any})
}

// mine returns a session of the computer that asks.
func (s *Server) mine(w http.ResponseWriter, r *http.Request, c caller) (id string, ok bool) {
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return "", false
	}
	if sum.Computer != c.id {
		http.Error(w, "this session is on another computer", http.StatusForbidden)
		return "", false
	}
	return sum.ID, true
}

// deskNow takes from the app what a session does on the desktop.
func (s *Server) deskNow(w http.ResponseWriter, r *http.Request, c caller) {
	var now wire.Desktop
	if !read(w, r, 32<<10, &now) { // with all of a text that waits for a yes
		return
	}
	if !slices.Contains(append([]string{"", wire.DeskTaken, wire.DeskOver, wire.DeskEnded, wire.DeskRest}, using...), now.State) {
		http.Error(w, "unknown state", http.StatusBadRequest)
		return
	}
	id, ok := s.mine(w, r, c)
	if !ok {
		if !slices.Contains(using, now.State) { // of a session that is deleted: its driver is closed now
			s.desks.mu.Lock()
			s.desks.holds(c.id, r.PathValue("id"), false)
			s.desks.mu.Unlock()
		}
		return
	}
	now.Program, now.Task, now.Now = clip(now.Program, 100), clip(now.Task, 300), clip(now.Now, 300)
	if now.State != wire.DeskReview {
		now.Press, now.Type = "", ""
	}
	if !s.setDesk(c.id, id, now) {
		off(w)
		return
	}
	if now.State == wire.DeskRest { // it can have been put away while its computer did not tell this yet
		if sum, err := s.store.Session(id); err == nil && sum.Archived {
			s.deskDrop(id)
		}
	}
	s.watched(w, c)
}

// screen takes one picture from the app, in place of the last one.
func (s *Server) screen(w http.ResponseWriter, r *http.Request, c caller) {
	id, ok := s.mine(w, r, c)
	if !ok {
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxScreen))
	if err != nil || !bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}) {
		http.Error(w, "this is not a picture", http.StatusBadRequest)
		return
	}
	d := &s.desks
	d.mu.Lock()
	x := d.all[id]
	if l := s.linkOf(c.id); l == nil || x != nil && x.by != l {
		d.mu.Unlock()
		off(w)
		return
	}
	if x == nil || !slices.Contains(using, x.State) {
		d.mu.Unlock()
		http.Error(w, "this session does not use the desktop", http.StatusConflict)
		return
	}
	// Never the number of another picture, so that a page does not keep an old one.
	x.jpeg, x.Shot = b, max(x.Shot+1, time.Now().UnixMilli())
	now := x.shown()
	d.mu.Unlock()
	s.pushDesk(id, now)
	s.watched(w, c)
}

// showScreen gives the last picture to a page, on a device that may approve. A
// picture can hold anything, and a computer that runs agents has agents. In the window
// of that computer nobody needs it: who sits there sees the screen.
func (s *Server) showScreen(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove || c.person {
		http.Error(w, "only a device that may approve sees this screen; use a phone", http.StatusForbidden)
		return
	}
	s.desks.mu.Lock()
	var b []byte
	if x := s.desks.all[r.PathValue("id")]; x != nil {
		b = x.jpeg
	}
	s.desks.mu.Unlock()
	if b == nil {
		http.Error(w, "there is no picture", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Cache-Control", "no-store")
	w.Write(b)
}

// deskWord passes on what a person wants with the desktop. Everybody can stop
// it; the rest lets an agent go on, so that is for who may approve. The window is on
// that desktop itself, so an agent with the mouse could press it there. DeskAll and DeskApprove
// go out once and are never kept: they are for how things are when somebody presses them.
func (s *Server) deskWord(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		Do   string
		Wait int64 // of DeskApprove and DeskSkip: the wait that the page showed
	}
	if !read(w, r, 1<<10, &q) {
		return
	}
	switch q.Do {
	case wire.DeskStop:
	case wire.DeskAll, wire.DeskApprove:
	case wire.DeskResume, wire.DeskSkip, wire.DeskTake:
		if !c.mayApprove || c.person {
			http.Error(w, "a computer that runs agents cannot do this; use a phone", http.StatusForbidden)
			return
		}
	default:
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if q.Do == wire.DeskAll {
		if err := s.mayGiveAll(c, sum); err != nil {
			fail(w, err)
			return
		}
	}
	if q.Do == wire.DeskApprove {
		if err := s.mayApproveStep(c, sum, q.Wait); err != nil {
			fail(w, err)
			return
		}
	}
	now := s.desks.list()[sum.ID]
	// A Skip is for the step that they saw, and not for one that came after it.
	if q.Do == wire.DeskSkip && q.Wait != now.Wait && (q.Wait != 0 || now.Press+now.Type != "") {
		http.Error(w, errOtherStep, http.StatusConflict)
		return
	}
	l := s.linkOf(sum.Computer)
	if l == nil && q.Do == wire.DeskStop && s.deskDrop(sum.ID) { // it waits for that computer
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if l == nil {
		off(w)
		return
	}
	if q.Do == wire.DeskAll || q.Do == wire.DeskApprove {
		l.send(wire.Command{Type: wire.UseDesk, Session: sum.ID, Text: q.Do, About: q.Wait})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.press(l, wire.Command{Type: wire.UseDesk, Session: sum.ID, Text: q.Do, About: about(now, q.Do)})
	w.WriteHeader(http.StatusNoContent)
}

// mayGiveAll says why a person may not let a session use all of the desktop from here now, if
// so. A window tells its own app, so this is only for other devices.
func (s *Server) mayGiveAll(c caller, sum wire.Session) error {
	l := s.linkOf(sum.Computer)
	switch {
	case s.besideDesk(c):
		return refusal{http.StatusForbidden, errInUse}
	case !c.mayApprove || c.isComputer:
		return refusal{http.StatusForbidden, "a computer that runs agents cannot do this; use a phone"}
	case l == nil:
		return refusal{http.StatusConflict, "this computer is not reachable"}
	case s.heldFor(sum.Computer):
		return refusal{http.StatusConflict, errUpdating.Error()}
	case sum.Archived || sum.Parked || !l.hello.Wide:
		return refusal{http.StatusConflict, "this cannot be done for this session now"}
	}
	return nil
}

const errOtherStep = "this step does not wait for you any more. Look what is there now"

// mayApproveStep says why a person may not approve the step that waits from here now, if so. It
// has to be the one that they saw. A window tells its own app here too.
func (s *Server) mayApproveStep(c caller, sum wire.Session, wait int64) error {
	now := s.desks.list()[sum.ID]
	switch {
	case s.besideDesk(c):
		return refusal{http.StatusForbidden, errInUse}
	case !c.mayApprove || c.isComputer:
		return refusal{http.StatusForbidden, "a computer that runs agents cannot do this; use a phone"}
	case s.linkOf(sum.Computer) == nil:
		return refusal{http.StatusConflict, "this computer is not reachable"}
	case now.State != wire.DeskReview || now.Press+now.Type == "" || wait == 0 || now.Wait != wait:
		return refusal{http.StatusConflict, errOtherStep}
	}
	return nil
}

// Desktops tells what the sessions do on the desktop now.
func (s *Server) Desktops() map[string]wire.Desktop { return s.desks.list() }
