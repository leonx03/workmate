// Package server is workmate-server: it keeps the sessions, serves the page and
// passes messages between the page and the computers.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/web"
)

const (
	page       = 60               // steps sent at once
	silence    = 25 * time.Second // a computer that says nothing this long is off
	heartbeat  = 10 * time.Second
	maxMessage = 200 << 10
)

// Options of a server.
type Options struct {
	Dir      string // where everything is kept
	Identify func(*http.Request) (wire.Peer, error)
	HostOK   func(host string) bool // whether the server goes by this name
	Update   UpdateTimes            // for tests; empty means the usual ones
	Nobody   NobodyTimes            // the same
	Own      string                 // the peer of the computer that this server is in, if it is in the app there
	ToolWay  *toolbox.Way           // for tests; empty means the usual one

	// DriveOf tells of the drive that Dir is on. It is for tests; nil means the real one.
	DriveOf func(dir string) (name string, room store.Disk, err error)
}

// Server is the whole server. It is an http.Handler.
type Server struct {
	opt     Options
	store   *store.Store
	devices *devices
	cuts    *cuts
	files   *files // shared
	added   *files // to messages
	fars    fars
	notes   *noteBook
	rooms   *rooms
	starts  *starts
	moves   *moves // of folders
	desks   desktops
	tools   *toolbox.Box // the services that a person added

	toolCalls  toolCalls
	toolRounds toolRounds

	toolHalves toolHalves
	toolGrants toolGrants // what phones ask of an app

	arrivals *arrivals
	updates  *updates
	keys     keyBook
	keyHelp  sync.Mutex // held while a private thread of a key change is made or ended
	privates privateShelf
	asks     privateAsks
	outs     sync.Map // of what a person takes out of a private thread: an asksOut by its ID
	sites    privateSites
	notices  *noticeBook
	nobody   nobodies
	limits   limits
	gave     gaveBack
	states   keptStates
	drives   drives
	mux      *http.ServeMux
	closing  closing

	latest    sync.Mutex // held from reading what is so until it is sent; taken before mu
	mu        sync.Mutex
	watchers  map[*watcher]bool
	computers map[string]*link     // by device
	left      map[string]time.Time // when each computer that is off went away
	seeing    sync.Mutex           // held while the time that a computer went away is kept; taken before mu
	began     time.Time            // when this server did
	partial   map[string]string    // unfinished answers, by session
	looking   map[string]chan wire.Looked
	spent     map[seat][]hit      // limits that a turn ended on
	untold    map[string]int64    // sessions that ended without a supervisor that hears it, with Ended; below 0 if the one above that hears it
	hushed    map[string]*hush    // sessions whose agent gives no sign of life
	nothing   map[string]proposal // coordinators that find that the turn that goes on has nothing for the user
	fresh     map[string]bool     // orders about waiting messages that the app may still take a moment to answer; see sendnow.go

	supervising sync.Mutex        // held while a session gives work to another
	unsaid      map[string]bool   // sessions on a local model whose last question did not say that an outside model hears it; needs supervising
	reports     sync.Mutex        // held while one hears that work has ended
	picking     sync.Mutex        // held while a device keeps a folder for some models
	picked      map[string]picked // the last of those choices, by computer; needs picking
	choosing    sync.Mutex        // held from the choice of an account until the store has the message; taken after supervising and reports, never before
	marking     sync.Mutex        // held while a coordinator is told what waits under it; taken after all of these
	held        []ending          // that wait until an account has room; needs reports
	late        map[string]*lull  // by session; needs reports
	stalled     map[string]*stall // the supervisors for which something waits like that; needs mu
	again       []string          // sessions whose row goes to the pages once more; needs reports
}

// watcher is one open page.
type watcher struct {
	out  chan []byte
	stop chan struct{} // closed when it cannot keep up or may no longer look
	once sync.Once
	id   string
	who  caller // when it opened; see mayApproveNow

	approves bool // as the page knows it; needs mu of the server

	tab   string // by which the page names itself; empty for one that does not say whether it is shown
	shown bool   // somebody has it in sight; needs mu of the server
}

func (w *watcher) close() { w.once.Do(func() { close(w.stop) }) }

// link is one connected computer.
type link struct {
	id    string // of the computer
	hello wire.Hello
	out   chan wire.Command
	stop  chan struct{}
	once  sync.Once
	heard time.Time
	since time.Time   // it linked then
	open  atomic.Bool // what the app has to hear first is in out, so a mark comes after it
	first first
}

// first is the time in which a new link goes through the sessions of its computer. Until it
// came to one, no message goes to that: what was cut off and what waits there goes before it.
type first struct {
	mu   sync.Mutex
	on   bool
	past map[string]bool // the sessions that it came to
}

func (f *first) begins() { f.on, f.past = true, map[string]bool{} }

func (f *first) reaches(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.past[id] = true
}

// ends gives the sessions that it came to.
func (f *first) ends() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on = false
	return f.past
}

func (f *first) before(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on && !f.past[id]
}

func (l *link) close() { l.once.Do(func() { close(l.stop) }) }

// Unreadable is something in the data folder that a server cannot open. Without it no
// server starts: going on without what is there would lose it.
type Unreadable struct {
	Name string // of the file
	Err  error
}

func (e *Unreadable) Error() string { return e.Name + " cannot be read: " + e.Err.Error() }
func (e *Unreadable) Unwrap() error { return e.Err }

func unreadable(name string, err error) error {
	var p *os.PathError
	if errors.As(err, &p) {
		name = filepath.Base(p.Path)
	}
	return &Unreadable{name, err}
}

// New opens the data folder and makes a server. As long as that is open, no other one
// gets the folder: then it gives store.ErrTaken, and has read and changed nothing.
func New(opt Options) (_ *Server, err error) {
	unlock, err := store.Lock(opt.Dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	// The small files come first, so that nothing was repaired yet if one is damaged.
	dev, err := openDevices(filepath.Join(opt.Dir, "devices.json"))
	if err != nil {
		return nil, unreadable("devices.json", err)
	}
	cut, err := openCuts(filepath.Join(opt.Dir, "cuts.jsonl"))
	if err != nil {
		return nil, unreadable("cuts.jsonl", err)
	}
	book, err := openNotes(filepath.Join(opt.Dir, "notes.jsonl"))
	if err != nil {
		return nil, unreadable("notes.jsonl", err)
	}
	room, err := openRooms(filepath.Join(opt.Dir, "rooms.json"))
	if err != nil {
		return nil, unreadable("rooms.json", err)
	}
	start, err := openStarts(filepath.Join(opt.Dir, "starts.json"))
	if err != nil {
		return nil, unreadable("starts.json", err)
	}
	comes, err := openArrivals(filepath.Join(opt.Dir, "arrivals.json"))
	if err != nil {
		return nil, unreadable("arrivals.json", err)
	}
	places, err := openMoves(filepath.Join(opt.Dir, "moves.json"))
	if err != nil {
		return nil, unreadable("moves.json", err)
	}
	last, err := openUpdates(filepath.Join(opt.Dir, "update.json"), opt.Update)
	if err != nil {
		return nil, unreadable("update.json", err)
	}
	bell, err := openNotices(filepath.Join(opt.Dir, noticesFile))
	if err != nil {
		return nil, unreadable(noticesFile, err)
	}
	shut, err := openDrives(filepath.Join(opt.Dir, drivesFile), func(computer string) bool { return dev.all[computer] != nil })
	if err != nil {
		return nil, unreadable(drivesFile, err)
	}
	st, err := store.Open(filepath.Join(opt.Dir, "sessions"))
	if err != nil {
		return nil, unreadable("sessions", err)
	}
	shared, err := openFiles(filepath.Join(opt.Dir, "files"), maxFile)
	if err != nil {
		return nil, unreadable("files/list.json", err)
	}
	added, err := openFiles(filepath.Join(opt.Dir, "added"), wire.MaxAdded)
	if err != nil {
		return nil, unreadable("added/list.json", err)
	}
	has := func(id string) bool { _, err := st.Session(id); return err == nil }
	if err = comes.settle(has); err != nil {
		return nil, unreadable("arrivals.json", err)
	}
	if err = added.drop(func(x wire.File) bool { // what waited for a message, or lost its session
		_, comes := comes.get(x.Session)
		return !comes && !has(x.Session)
	}); err != nil {
		return nil, unreadable("added/list.json", err)
	}
	s := &Server{arrivals: comes, updates: last, opt: opt, store: st, devices: dev, cuts: cut, files: shared, added: added, rooms: room, starts: start, notes: book, moves: places, notices: bell, mux: http.NewServeMux(),
		watchers: map[*watcher]bool{}, computers: map[string]*link{}, left: map[string]time.Time{}, began: time.Now(), partial: map[string]string{}, looking: map[string]chan wire.Looked{}, untold: map[string]int64{}, hushed: map[string]*hush{}}
	s.closing.unlock, s.tools = unlock, openTools(opt)
	s.privates.more = make(chan struct{}, 1)
	s.privates.dir, s.privates.book = filepath.Join(opt.Dir, privateDir), store.OpenPrivateBook(filepath.Join(opt.Dir, privateBookFile))
	s.asks.path, s.asks.wake = filepath.Join(opt.Dir, privateAsksFile), make(chan struct{}, 1)
	s.closing.life, s.closing.end = context.WithCancel(context.Background())
	s.drives.path, s.drives.kept = filepath.Join(opt.Dir, drivesFile), shut
	s.desks.all, s.desks.was = map[string]*desktop{}, map[string]waited{}
	if err = s.desks.open(filepath.Join(opt.Dir, "stops.json"), func(session, computer string) bool { return has(session) && dev.all[computer] != nil }); err != nil {
		return nil, unreadable("stops.json", err)
	}
	s.nobody.times, s.nobody.now, s.nobody.all = opt.Nobody, time.Now, map[string]map[string]wait{}
	if opt.Nobody == (NobodyTimes{}) {
		s.nobody.times = usualWaits
	}
	st.Shut, book.may, start.may, shared.may = places.at, places.named, places.named, places.since
	s.freeMoves()
	s.finishMoves("")
	s.settleWishes()
	s.siftNotices()
	s.siftTools()
	s.routes()
	for _, x := range st.List() { // what was asked before this start
		s.until(x)
	}
	for _, x := range st.List() { // and what ended or began while it was not told
		if x.Role == wire.Coordinator {
			s.markAsks(x.ID)
			s.countsBack(x.ID)
			s.liftsBack(x.ID)
			s.liftsLeft(x.ID)
		}
	}
	s.choicesGone()
	s.knownLimits()
	if x := last.get(); x.active() {
		s.beside(func() { s.watchUpdate(x.ID) })
	}
	s.endRemoved() // and what a stop left halfway
	if opt.Own == "" {
		s.beside(s.watchOwnDrive)
	}
	if wire.PrivatesOpen(wire.PrivateReading) {
		s.asks.loop.Do(func() { s.beside(s.tellsAsks) }) // the day of a thread can be over
	}
	return s, nil
}

func (s *Server) routes() {
	s.mux.Handle("GET /", web.Handler(false))
	s.mux.HandleFunc("GET /api/me", s.me)
	s.mux.HandleFunc("GET /api/live", s.viewer(s.live))
	s.mux.HandleFunc("GET /api/sessions/{id}/events", s.viewer(s.events))
	s.mux.HandleFunc("GET /api/sessions/{id}/waiting", s.viewer(s.waitsUnder))
	s.mux.HandleFunc("GET /api/sessions/{id}/diagnostics", s.viewer(s.diagnostics))
	s.mux.HandleFunc("GET /api/sessions/{id}/memory", s.viewer(s.remembers))
	s.mux.HandleFunc("GET /api/sessions/{id}/state", s.viewer(s.readState))
	s.mux.HandleFunc("POST /api/sessions/{id}/state/strike", s.viewer(s.strikeOut))
	s.mux.HandleFunc("POST /api/sessions/{id}/state/keep", s.viewer(s.askToKeep))
	s.mux.HandleFunc("POST /api/sessions/{id}/state/save", s.viewer(s.saveAgain))
	s.mux.HandleFunc("POST /api/sessions/{id}/takeover", s.viewer(s.letTakeOver))
	s.mux.HandleFunc("POST /api/added", s.viewer(s.addFile))
	s.mux.HandleFunc("POST /api/added/parts", s.viewer(s.beginPart))
	s.mux.HandleFunc("GET /api/added/parts/{id}", s.viewer(s.partAt))
	s.mux.HandleFunc("POST /api/added/parts/{id}", s.viewer(s.addPart))
	s.mux.HandleFunc("DELETE /api/added/parts/{id}", s.viewer(s.dropPart))
	s.mux.HandleFunc("GET /api/sessions/{id}/files/{file}", s.viewer(s.addedFile))
	s.mux.HandleFunc("GET /api/diagnostics", s.viewer(s.fleet))
	s.mux.HandleFunc("POST /api/sessions", s.viewer(s.create))
	s.mux.HandleFunc("POST /api/sessions/{id}/messages", s.viewer(s.message))
	s.mux.HandleFunc("POST /api/sessions/{id}/back", s.viewer(s.takeBack))
	s.mux.HandleFunc("POST /api/sessions/{id}/now", s.viewer(s.sendNow))
	s.mux.HandleFunc("POST /api/sessions/{id}/answer", s.viewer(s.answer))
	s.mux.HandleFunc("POST /api/sessions/{id}/here", s.viewer(s.here))
	s.mux.HandleFunc("POST /api/sessions/{id}/go-on", s.viewer(s.goOn))
	s.mux.HandleFunc("POST /api/sessions/{id}/compact", s.viewer(s.compact))
	s.mux.HandleFunc("POST /api/computers/{id}/accounts/{account}/run", s.viewer(s.runServer))
	s.mux.HandleFunc("POST /api/computers/{id}/admin", s.viewer(s.adminWord))
	s.mux.HandleFunc("POST /api/app/admin", s.computer(s.adminNow))
	s.mux.HandleFunc("POST /api/rooms", s.viewer(s.setRoom))
	s.mux.HandleFunc("POST /api/starts", s.viewer(s.setStart))
	s.mux.HandleFunc("POST /api/sessions/{id}/stop", s.viewer(s.stopTurn))
	s.mux.HandleFunc("POST /api/sessions/{id}/archive", s.viewer(s.archive))
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.viewer(s.deleteSession))
	s.mux.HandleFunc("POST /api/devices/{id}/approve", s.viewer(s.approve))
	s.mux.HandleFunc("DELETE /api/devices/{id}", s.viewer(s.remove))
	s.mux.HandleFunc("GET /api/files/{id}", s.viewer(s.download))
	s.mux.HandleFunc("GET /api/files/{id}/page", s.viewer(s.showPage))
	s.mux.HandleFunc("POST /api/files", s.viewer(s.upload))
	s.mux.HandleFunc("DELETE /api/files/{id}", s.viewer(s.deleteFile))
	s.mux.HandleFunc("GET /api/sessions/{id}/screen", s.viewer(s.showScreen))
	s.mux.HandleFunc("POST /api/sessions/{id}/desk", s.viewer(s.deskWord))
	s.mux.HandleFunc("POST /api/app/sessions/{id}/desk", s.computer(s.deskNow))
	s.mux.HandleFunc("POST /api/app/sessions/{id}/screen", s.computer(s.screen))
	s.mux.HandleFunc("GET /api/app/files", s.computer(s.appFiles))
	s.mux.HandleFunc("GET /api/app/files/{id}", s.computer(s.appTake))
	s.mux.HandleFunc("POST /api/app/files", s.computer(s.appShare))
	s.mux.HandleFunc("POST /api/app/far", s.computer(s.farAsked))
	s.mux.HandleFunc("GET /api/app/far/{id}", s.computer(s.farResult))
	s.mux.HandleFunc("POST /api/app/far/{id}/step", s.computer(s.farStep))
	s.mux.HandleFunc("POST /api/app/far/{id}/file", s.computer(s.farFile))
	s.mux.HandleFunc("GET /api/notes", s.viewer(s.readNotes))
	s.mux.HandleFunc("POST /api/notes", s.viewer(s.writeNote))
	s.mux.HandleFunc("GET /api/app/notes", s.computer(s.appNotes))
	s.mux.HandleFunc("POST /api/app/lead", s.computer(s.supervise))
	s.mux.HandleFunc("POST /api/app/landing", s.computer(s.mayLand))
	s.mux.HandleFunc("POST /api/app/asked", s.computer(s.askedAgain))
	s.mux.HandleFunc("POST /api/landings/stop", s.viewer(s.stopLanding))
	s.mux.HandleFunc("GET /api/app/link", s.computer(s.link))
	s.mux.HandleFunc("POST /api/app/events", s.computer(s.posted))
	s.mux.HandleFunc("POST /api/app/accounts", s.computer(s.accounts))
	s.mux.HandleFunc("POST /api/app/seat", s.computer(s.setSeat))
	s.mux.HandleFunc("POST /api/app/pause", s.computer(s.paused))
	s.mux.HandleFunc("POST /api/update", s.viewer(s.updateWord))
	s.mux.HandleFunc("POST /api/app/update", s.computer(s.updateHere))
	s.mux.HandleFunc("GET /api/folders", s.viewer(s.look))
	s.mux.HandleFunc("POST /api/folders/new", s.viewer(s.makeFolder))
	s.mux.HandleFunc("POST /api/folders/rename", s.viewer(s.rename))
	s.mux.HandleFunc("GET /api/repos", s.viewer(s.repos))
	s.mux.HandleFunc("POST /api/arrivals", s.viewer(s.arrive))
	s.mux.HandleFunc("GET /api/arrivals/{id}", s.viewer(s.oneArrival))
	s.mux.HandleFunc("POST /api/arrivals/{id}", s.viewer(s.arrivalWord))
	s.mux.HandleFunc("POST /api/app/arrival", s.computer(s.arrived))
	s.mux.HandleFunc("POST /api/app/looked", s.computer(s.looked))
	s.mux.HandleFunc("POST /api/app/memory", s.computer(s.memory))
	s.mux.HandleFunc("POST /api/app/disk", s.computer(s.disk))
	s.mux.HandleFunc("POST /api/drives/close", s.viewer(s.closeDrive))
	s.mux.HandleFunc("POST /api/folders", s.viewer(s.narrow))
	s.mux.HandleFunc("POST /api/folders/models", s.viewer(s.chooseModels))
	s.mux.HandleFunc("POST /api/app/folders", s.computer(s.folders))
	s.mux.HandleFunc("POST /api/app/missing", s.computer(s.missing))
	s.mux.HandleFunc("POST /api/app/left", s.computer(s.leftOver))
	s.mux.HandleFunc("POST /api/app/cuts", s.computer(s.narrowed))
	s.mux.HandleFunc("POST /api/app/move", s.computer(s.moveFolder))
	s.mux.HandleFunc("POST /api/app/ping", s.computer(s.ping))
	s.mux.HandleFunc("GET /api/keychanges", s.viewer(s.readKeys))
	s.mux.HandleFunc("POST /api/keychanges", s.viewer(s.keyWord))
	s.mux.HandleFunc("POST /api/app/keychanges", s.computer(s.appKeys))
	s.mux.HandleFunc("POST /api/app/keychanges/tell", s.computer(s.tellKey))
	s.mux.HandleFunc("POST /api/app/private/steps", s.computer(s.privateSteps))
	s.mux.HandleFunc("POST /api/app/private/over", s.computer(s.privateOver))
	s.mux.HandleFunc("POST /api/app/private/here", s.computer(s.privateHere))
	s.mux.HandleFunc("POST /api/app/private/uses", s.computer(s.privateUses))
	s.mux.HandleFunc("POST /api/app/private/key", s.computer(s.privateKey))
	s.mux.HandleFunc("POST /api/app/private/state", s.computer(s.privateIs))
	s.mux.HandleFunc("POST /api/app/private/answer", s.computer(s.privateAnswer))
	s.mux.HandleFunc("POST /api/app/private/out", s.computer(s.privateTook))
	s.mux.HandleFunc("POST /api/app/private/site", s.computer(s.privateSited))
	s.mux.HandleFunc("POST /api/app/private/look", s.computer(s.seePrivatesHere))
	s.mux.HandleFunc("POST /api/app/private/word", s.computer(s.sayPrivatesHere))
	s.mux.HandleFunc("GET /api/privates", s.viewer(s.seePrivates))
	s.mux.HandleFunc("POST /api/privates", s.viewer(s.sayPrivates))
	s.mux.HandleFunc("GET /api/tools", s.viewer(s.listTools))
	s.mux.HandleFunc("POST /api/tools", s.viewer(s.addTool))
	s.mux.HandleFunc("POST /api/tools/finish", s.viewer(s.finishTool))
	s.mux.HandleFunc("POST /api/tools/{id}", s.viewer(s.changeTool))
	s.mux.HandleFunc("DELETE /api/tools/{id}", s.viewer(s.removeTool))
	s.mux.HandleFunc("POST /api/tools/{id}/less", s.viewer(s.lessTool))
	s.mux.HandleFunc("POST /api/tools/{id}/session", s.viewer(s.switchTool))
	s.mux.HandleFunc("GET /api/sessions/{id}/tools", s.viewer(s.toolsOf))
	s.mux.HandleFunc("GET /api/sessions/{id}/tools/card", s.viewer(s.cardOfTool))
	s.mux.HandleFunc("POST /api/sessions/{id}/tools/card", s.viewer(s.cardOfTool))
	s.mux.HandleFunc("POST /api/tools/{id}/begin", s.viewer(s.beginTool))
	s.mux.HandleFunc("POST /api/tools/{id}/same", s.viewer(s.sameTool))
	s.mux.HandleFunc("POST /api/tools/{id}/ended", s.viewer(s.oldEnded))
	s.mux.HandleFunc("POST /api/tools/{id}/try", s.viewer(s.tryTool))
	s.mux.HandleFunc("GET /api/app/tools", s.computer(s.offerTools))
	s.mux.HandleFunc("POST /api/app/tools/wanted", s.computer(s.wantsTool))
	s.mux.HandleFunc("POST /api/app/tools/here", s.computer(s.hearsTools))
	s.mux.HandleFunc("POST /api/app/tools/said", s.computer(s.saidTool))
	s.mux.HandleFunc("POST /api/app/tools/calls", s.computer(s.callTool))
	s.mux.HandleFunc("GET /api/app/tools/calls/{id}", s.computer(s.toolEnded))
	s.mux.HandleFunc("DELETE /api/app/tools/calls/{id}", s.computer(s.toolTold))
	s.mux.HandleFunc("GET /api/notices", s.noticeGuard(s.readNotice))
	s.mux.HandleFunc("POST /api/notices", s.noticeGuard(s.askNotices))
	s.mux.HandleFunc("DELETE /api/notices", s.noticeGuard(s.endNotices))
	s.mux.HandleFunc("POST /api/notices/shown", s.noticeGuard(s.noticeShown))
}

// Commit is set at a build that does not see the repository, such as that of the
// container: -ldflags "-X github.com/leonx03/workmate/internal/server.Commit=..."
var Commit string

// Version says which build this is.
func Version() string {
	if Commit != "" {
		return Commit[:min(len(Commit), 7)]
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range bi.Settings {
			if kv.Key == "vcs.revision" && len(kv.Value) >= 7 {
				return kv.Value[:7]
			}
		}
	}
	return "dev"
}

// Release is the name of the release that this is, such as 2026.12.28, and empty in an
// own build: -ldflags "-X github.com/leonx03/workmate/internal/server.Release=..."
var Release string

// Build is what a newer release is compared with.
func Build() release.Build {
	info, _ := debug.ReadBuildInfo()
	return release.Of(Release, info)
}

// ShortOffer is what goes on of an Offer: no more, and no longer, than a window has room
// for. The app uses it for what it sends, and the server for what another computer sent.
func ShortOffer(x *wire.Offer) *wire.Offer {
	if x == nil {
		return nil
	}
	cut := func(s string, most int) string {
		s = release.Line(s)
		if r := []rune(s); len(r) > most {
			return strings.TrimSpace(string(r[:most-1])) + "…"
		}
		return s
	}
	out := &wire.Offer{ID: cut(x.ID, 64), Version: cut(x.Version, 40), At: x.At, Docker: x.Docker}
	if _, err := release.Number(x.Name); err != nil {
		return out // the link to GitHub is made from the name
	}
	out.Name, out.More = x.Name, min(max(x.More, 0), 9999)
	for _, s := range x.News {
		if len(out.News) == wire.OfferLines {
			break
		}
		if s = cut(s, wire.OfferLetters); s != "" {
			out.News = append(out.News, s)
		}
	}
	return out
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.WhileOpen(http.HandlerFunc(s.serve)).ServeHTTP(w, r)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	// Another website may point its own name at this server, to use the
	// visitor's device. Then the name is wrong.
	if !s.opt.HostOK(r.Host) {
		http.Error(w, "unknown host name", http.StatusMisdirectedRequest)
		return
	}
	// Another website cannot send this header.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Workmate") == "" {
		http.Error(w, "missing X-Workmate header", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// caller is a linked device.
type caller struct {
	id         string
	name       string
	addr       string // on the own network
	isComputer bool
	// mayApprove is false for a computer that runs agents, whichever way it
	// comes in: an agent there could otherwise approve its own request.
	mayApprove bool
	// person is the window of an app that is its own server. It has the number of that
	// app, so it is a computer too, and may approve.
	person bool
}

var errWaiting = errors.New("this device is not approved yet")

func bearer(r *http.Request) string {
	k, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return k
}

func (s *Server) who(r *http.Request) (caller, error) {
	p, err := s.opt.Identify(r)
	if err != nil {
		return caller{}, err
	}
	key := bearer(r)
	name := p.Name
	if n := r.Header.Get("X-Workmate-Name"); key != "" && n != "" {
		name = clip(n, 60)
	}
	d, fresh := s.devices.meet(p, name, key)
	if fresh {
		s.pushState()
	}
	if d.Waiting {
		return caller{id: d.ID, name: d.Name}, errWaiting
	}
	c := caller{id: d.ID, name: d.Name, addr: p.Addr, isComputer: d.Computer, person: p.Person}
	c.mayApprove = s.mayApprove(c)
	return c, nil
}

func (s *Server) mayApprove(c caller) bool {
	return c.person || !c.isComputer && !s.devices.runsAgents(c.addr)
}

// mayApproveNow is for what a device gets later than it asked: a page stays open for days, and
// meanwhile the device can be removed, or turn out to be a browser beside an agent.
func (s *Server) mayApproveNow(c caller) bool { return s.devices.has(c.id) && s.mayApprove(c) }

func (s *Server) guard(next func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.who(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !stopsThere[r.Pattern] && s.besideDesk(c) {
			http.Error(w, errInUse, http.StatusForbidden)
			return
		}
		next(w, r, c)
	}
}

func (s *Server) viewer(next func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return s.guard(next)
}

func (s *Server) computer(next func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return s.guard(func(w http.ResponseWriter, r *http.Request, c caller) {
		if !c.isComputer {
			http.Error(w, "only for the app", http.StatusForbidden)
			return
		}
		s.mu.Lock()
		if l := s.computers[c.id]; l != nil {
			l.heard = time.Now()
		}
		s.mu.Unlock()
		next(w, r, c)
	})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func read(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	c, err := s.who(r)
	if err != nil && !errors.Is(err, errWaiting) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	reply(w, map[string]any{"id": c.id, "name": c.name, "waiting": err != nil, "mayApprove": c.mayApprove, "window": c.person, "anyFiles": anyFiles(c), "private": true, "wide": true, "privates": wire.PrivatesOpen(wire.PrivateReading), "sites": wire.PrivatesOpen(wire.PrivateReading), "tools": wire.ToolRules, "since": s.devices.since(c.id), "version": Version(), "page": web.Page})
}

// ---- What the page asks ----

// state is how things are now, for every device.
func (s *Server) state() wire.State {
	st := wire.State{Sessions: s.allWithNeeds(), Computers: []wire.Computer{}, Devices: s.devices.list(), Files: s.files.all(), Rooms: s.rooms.list(), Starts: s.starts.list(), Notes: s.notes.titles(), Desktops: s.desks.list(), Arrivals: s.arrivals.shown(), Moves: s.moves.shown(), Wishes: s.moves.wished(), Tools: s.tools.Seq()}
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Drives = s.drives.shownLocked("", s.drives.own)
	for _, d := range st.Devices {
		if !d.Computer || d.Waiting {
			continue
		}
		c := wire.Computer{ID: d.ID, Name: d.Name, Folders: []string{}, Accounts: []wire.Account{}}
		c.Linked, c.Missing, c.Left = s.devices.places(d.ID)
		c.Seat = s.devices.seat(d.ID)
		if l := s.computers[d.ID]; l != nil {
			c.OS, c.Online, c.Folders, c.Accounts, c.Rights, c.Memory, c.Looks, c.Far, c.VPN, c.Apart = l.hello.OS, true, l.hello.Folders, l.hello.Accounts, l.hello.Rights, l.hello.Memory, l.hello.Looks, l.hello.Far, l.hello.VPN, l.hello.Apart
			c.Offer, c.Gets, c.Renames, c.Moves, c.Admin, c.AnyFiles, c.Wide = l.hello.Offer, l.hello.Gets, l.hello.Renames, l.hello.Moves, l.hello.Admin, l.hello.AnyFiles, l.hello.Wide
			c.Drives = s.drives.shownLocked(d.ID, l.hello.Drives)
		} else if at := s.devices.seen(d.ID); !at.IsZero() {
			c.Seen = at.UnixMilli()
		}
		st.Computers = append(st.Computers, c)
	}
	return st
}

func sse(kind string, v any) []byte {
	b, _ := json.Marshal(v)
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, b)
}

func (s *Server) push(msg []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushLocked(msg)
}

func (s *Server) pushLocked(msg []byte) {
	for w := range s.watchers {
		w.tell(msg)
	}
}

func (w *watcher) tell(msg []byte) {
	select {
	case w.out <- msg:
	default: // too slow; the page connects again and catches up
		w.close()
	}
}

// pushState tells every page how things are now. Reading and sending are one
// step: otherwise an older state can arrive last, and the page keeps it.
func (s *Server) pushState() {
	s.latest.Lock()
	defer s.latest.Unlock()
	s.pushStateLocked()
}

// pushStateLocked needs latest.
func (s *Server) pushStateLocked() {
	msg := sse("state", s.state())
	s.mu.Lock()
	defer s.mu.Unlock()
	for w := range s.watchers {
		if now := s.mayApproveNow(w.who); now != w.approves {
			w.approves = now
			w.tell(sse("me", 0)) // the page asks once more what it may do
		}
		w.tell(msg)
	}
}

type stepMsg struct {
	Session string       `json:"session"`
	Events  []wire.Event `json:"events"`
}

func (s *Server) pushEvents(id string, evs []wire.Event) {
	if len(evs) == 0 {
		return
	}
	s.noSupervisor(id, evs)
	s.push(sse("steps", stepMsg{id, s.forPage(id, evs)}))
	s.pushRow(id)
	s.updateMoved(evs)
	s.asksMoved(id, evs)
	if slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.TakeBack && ev.OK }) {
		s.countsBack(id)
	}
	if slices.ContainsFunc(s.store.Choices(id), func(c store.Choice) bool {
		return slices.ContainsFunc(evs, func(ev wire.Event) bool { return slices.Contains(c.Anew, ev.Seq) })
	}) {
		s.liftsBack(id)
		s.choicesGone() // a choice that opened again can be about a session that was deleted meanwhile
	}
}

// visible leaves out what is only for Workmate itself. The page still learns
// the last number from the session row.
func visible(evs []wire.Event) []wire.Event {
	out := make([]wire.Event, 0, len(evs))
	for _, ev := range evs {
		if ev.Kind == wire.Turned && ev.Turn != nil && len(ev.Turn.Others) > 0 { // a person has to see which models worked beside it
			out = append(out, wire.Event{Seq: ev.Seq, At: ev.At, Kind: ev.Kind, Turn: &wire.Turn{Others: ev.Turn.Others}})
			continue
		}
		if !slices.Contains([]string{wire.Got, wire.Agent, wire.Created, wire.Measured, wire.Turned, wire.Compact, wire.Compacting, wire.Branch, wire.PRs, wire.Archive, wire.Tasks, wire.Stands, wire.KeptState, wire.Decided, wire.KeptLine, wire.Landing, wire.Moved, wire.LeftChoice, wire.Given, wire.SendNow, wire.Past, wire.WasAsked, wire.Counted}, ev.Kind) {
			if ev.Took != nil {
				ev.Took = ev.Took.ForPage()
			}
			if ev.Kind == wire.TakeBack && !ev.OK && ev.Why == "" { // only asked; the row says so
				continue
			}
			if ev.Kind == wire.Read || ev.Kind == wire.TakeBack { // as the page names a message
				ev.ID = strings.TrimPrefix(ev.ID, wire.User+":")
			}
			ev.Src, ev.N, ev.Order, ev.Names, ev.Fine, ev.Counts, ev.Lifted, ev.Words = "", 0, "", nil, false, false, false, nil
			out = append(out, ev)
		}
	}
	return out
}

func stream(w http.ResponseWriter) func([]byte) bool {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	return func(b []byte) bool {
		rc.SetWriteDeadline(time.Now().Add(silence))
		if _, err := w.Write(b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
}

func (s *Server) live(w http.ResponseWriter, r *http.Request, c caller) {
	q := r.URL.Query()
	me := &watcher{out: make(chan []byte, 256), stop: make(chan struct{}), id: c.id, who: c, approves: c.mayApprove, tab: clip(q.Get("tab"), 40), shown: q.Get("tab") != "" && q.Get("shown") == "1"}
	s.noticesLook(c, me.shown)
	s.mu.Lock()
	s.watchers[me] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.watchers, me)
		s.mu.Unlock()
	}()
	send := stream(w)
	if !send(sse("state", s.state())) || !send(sse("update", s.updateShown())) {
		return
	}
	// Catch up on the open session. Steps that also arrive live are the same
	// by number, so the page skips them.
	if id := r.URL.Query().Get("session"); id != "" {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		for after > 0 {
			evs, err := s.store.Events(id, after, 0, 500)
			if err != nil || len(evs) == 0 {
				break
			}
			if !send(sse("steps", stepMsg{id, s.forPage(id, evs)})) {
				return
			}
			after = evs[len(evs)-1].Seq
		}
		s.mu.Lock()
		text := s.partial[id]
		s.mu.Unlock()
		if !send(sse("partial", map[string]string{"session": id, "text": text})) {
			return
		}
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case b := <-me.out:
			if !send(b) {
				return
			}
		case <-tick.C:
			if !send([]byte("event: tick\ndata: 0\n\n")) {
				return
			}
		case <-me.stop:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// events gives a page of the newest steps, or of those before a number. With own
// it leaves out what subagents did, and with of it gives only that of one. A page
// that was loaded before an update asks for neither, and gets all.
func (s *Server) events(w http.ResponseWriter, r *http.Request, _ caller) {
	id, q := r.PathValue("id"), r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	var evs []wire.Event
	var first, last int64
	var err error
	if of := q.Get("of"); of != "" || q.Get("own") == "1" {
		evs, first, last, err = s.store.Part(id, of, before, page)
	} else if evs, err = s.store.Events(id, 0, before, page); len(evs) > 0 {
		first, last = evs[0].Seq, evs[len(evs)-1].Seq
	} else {
		first = 1
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.mu.Lock()
	text := s.partial[id]
	s.mu.Unlock()
	reply(w, map[string]any{"events": s.forPage(id, evs), "first": first, "last": last, "partial": text})
}

func fail(w http.ResponseWriter, err error) {
	var r refusal
	if errors.As(err, &r) {
		http.Error(w, r.why, r.code)
		return
	}
	if errors.Is(err, store.ErrUnknown) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	log.Printf("storage: %v", err)
	if why, code := ofDisk(err); why != "" {
		http.Error(w, why, code)
		return
	}
	http.Error(w, "the server could not store or read this", http.StatusInternalServerError)
}

// ofDisk says for a person what is wrong with the disk, and the status for it, or nothing if it
// is not the disk. It names no system, because a container does not know the one around it. One
// that can only be read goes first: making room does not help then.
func ofDisk(err error) (why string, code int) {
	const do = "; check whether the drive of its computer is full, and then restart its system"
	switch {
	case store.ReadOnly(err):
		return "the disk with the data of Workmate can only be read now" + do, wire.StatusReadOnly
	case store.Full(err):
		return "the disk with the data of Workmate is full; make room", http.StatusInsufficientStorage
	case store.Fails(err):
		return "the disk with the data of Workmate gives errors" + do, wire.StatusDiskFails
	}
	return "", 0
}

var errAway = refusal{http.StatusConflict, "this computer is not reachable"}

func off(w http.ResponseWriter) { refuse(w, errAway) }

func (s *Server) linkOf(computer string) *link {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.computers[computer]
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n]) + "…"
	}
	return s
}

func (s *Server) create(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		ID, Computer, Folder, Account, Model, Effort, Place, Text, Role string
		Files                                                           []string // that the device brought
		Apart                                                           bool     // without a linked folder; it gets one of its own
	}
	if !read(w, r, maxMessage, &q) {
		return
	}
	if _, err := s.store.Session(q.ID); err == nil { // sent again, because the reply got lost
		reply(w, map[string]string{"id": q.ID})
		return
	}
	in := ""
	if q.Apart {
		var err error
		if in, err = s.apartOn(c, q.Computer); err != nil {
			refuse(w, err)
			return
		}
	}
	l := s.linkOf(q.Computer)
	switch {
	case q.Apart && (q.Folder != "" || q.Role != "" || q.Place != "" && q.Place != wire.Direct):
		http.Error(w, "a session without a folder works directly on the computer, and leads no others", http.StatusBadRequest)
		return
	case strings.TrimSpace(q.Text) == "" && len(q.Files) == 0:
		http.Error(w, "the message is empty", http.StatusBadRequest)
		return
	case !slices.Contains([]string{"", wire.Coordinator, wire.Lead}, q.Role):
		http.Error(w, "unknown role", http.StatusBadRequest)
		return
	case l == nil:
		off(w)
		return
	}
	id, where := store.Named(q.ID), wire.Direct
	if q.Apart {
		q.Folder = ownOf(in, id)
	} else {
		err := s.moves.at(l.id, q.Folder)
		if err != nil {
			refuse(w, err)
			return
		}
		if where, err = s.place(l, q.Folder, q.Place); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	acc, _, err := s.forNew(l, q.Folder, where, q.Account, q.Model, q.Apart)
	if err != nil {
		refuse(w, err)
		return
	}
	files, _, ok := s.forMessage(w, c, l, acc, q.Model, "", q.Files)
	if !ok {
		return
	}
	if !s.giveFiles(w, id, files) {
		return
	}
	fresh, err := s.newSession(l, wire.Session{ID: id, Role: q.Role, Place: where, Apart: q.Apart, Computer: q.Computer, Folder: q.Folder, Account: q.Account, Model: q.Model, Effort: q.Effort}, acc.Kind, q.Text, c.name, files)
	if err != nil {
		s.backFiles(c, id, files)
		refuse(w, err)
		return
	}
	if !fresh { // it came twice at the same time
		s.dropFiles(id, files)
	}
	reply(w, map[string]string{"id": id})
}

// coordinatorOf is the title of the coordinator of a folder.
func coordinatorOf(folder string) string {
	at := strings.TrimRight(folder, `/\`)
	return "Coordinator of " + clip(at[strings.LastIndexAny(at, `/\`)+1:], 60)
}

// newSession is the end of each way in which a person starts one: a press, and an arrival
// of which the folder came. All of it was checked already, and the files are with it. The
// row has the account as the person chose it, of this kind. Without fresh it was there.
func (s *Server) newSession(l *link, row wire.Session, kind, text, by string, files []wire.File) (fresh bool, err error) {
	row.Title = titleOf(text, files)
	if row.Role == wire.Coordinator {
		// It stays, whatever the first message was about.
		row.Title = coordinatorOf(row.Folder)
	}
	if row.Role != "" {
		text = s.withRole(l, row.Role, row.Folder, kind, row.Model, text)
	}
	id, evs, err := func() (string, []wire.Event, error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		// Another message can have gone first, so this is the choice that counts.
		acc, auto, err := s.forNew(l, row.Folder, row.Place, row.Account, row.Model, row.Apart)
		if err != nil {
			return "", nil, err
		}
		row.Account, row.Auto, row.Own = acc.ID, auto, acc.Kind == wire.Own
		return s.store.Create(row, text, by, inMessage(files)...)
	}()
	if err != nil {
		return false, err
	}
	s.pushEvents(id, evs)
	s.deliver(id, evs)
	return evs != nil, nil
}

// refusal is why a message is not taken, for the person who sent it.
type refusal struct {
	code int
	why  string
}

func (r refusal) Error() string { return r.why }

func refuse(w http.ResponseWriter, err error) { fail(w, err) }

// spentFor tells a person that nothing is left. Only a person can choose.
func spentFor(err error) error {
	return refusal{http.StatusConflict, err.Error() + ". You can also choose an account instead of Automatic."}
}

// forNew is the account for a new session of a person.
func (s *Server) forNew(l *link, folder, where, account, model string, apart bool) (*wire.Account, bool, error) {
	if apart {
		if err := s.apartFor(l, account); err != nil {
			return nil, false, err
		}
	}
	acc, auto, err := s.account(l, folder, where, account, model, "", apart)
	if err != nil {
		return nil, false, spentFor(err)
	}
	if acc == nil && apart {
		return nil, false, s.noneApart(l)
	} else if acc == nil {
		return nil, false, refusal{http.StatusBadRequest, "no account that may work here can use this model"}
	}
	return acc, auto, nil
}

// forNext is the account for the next message of a person. With share, what an
// own model saw may go to an outside one.
func (s *Server) forNext(l *link, x wire.Session, account, model string, share bool) (*wire.Account, bool, error) {
	if x.Apart {
		if err := s.apartFor(l, account); err != nil {
			return nil, false, err
		}
	}
	acc, auto, err := s.account(l, x.Folder, x.Place, account, model, x.Account, x.Apart)
	if auto && busy(x) {
		acc, _, err = s.account(l, x.Folder, x.Place, x.Account, x.Model, "", x.Apart) // it can move after this answer
	}
	switch {
	case err != nil:
		return nil, false, s.stillWaits(x, spentFor(err))
	case acc == nil && x.Apart:
		return nil, false, s.noneApart(l)
	case acc == nil:
		return nil, false, refusal{http.StatusBadRequest, "choose a model that may work in this folder"}
	case acc.ID != x.Account && busy(x):
		return nil, false, refusal{http.StatusConflict, "wait until this answer is finished, then switch"}
	case x.Own && acc.Kind != wire.Own && !share:
		return nil, false, refusal{http.StatusConflict, "this session was on a local model until now; confirm that it may go to an outside model"}
	}
	return acc, auto, nil
}

func (s *Server) message(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		ID, Text, Account, Model, Effort string
		Share                            bool     // what an own model saw may go to an outside one
		Files                            []string // that the device brought
		Again                            int64    // the Seq of a message that was not carried out: that one, with its files
		Via                              string   // the coordinator from whose conversation a person wrote this; it only ever refuses more
		Shows                            string   // with Via: what that page shows of the answer, as wire.ShowsAnswers
		GoOn                             string   // the mark of what waits there: a person pressed Go on or Ask again, and wrote nothing
		Answers                          string   // the ID of a choice: Text is one of its options, or words of their own
		Lets                             string   // with Answers: the mark of the lock that the card showed, as wire.Choice.Lets
	}
	if !read(w, r, maxMessage, &q) {
		return
	}
	if q.Answers != "" && (q.Again > 0 || q.Via != "") {
		http.Error(w, "an answer to a choice is a message of its own", http.StatusBadRequest)
		return
	}
	if q.Lets != "" && q.Answers == "" {
		http.Error(w, "only an answer to a choice lets a session go on", http.StatusBadRequest)
		return
	}
	if q.GoOn != "" {
		if q.Text != "" || len(q.Files) > 0 || q.Again != 0 || q.Answers != "" {
			http.Error(w, "to let a session go on is a message of its own", http.StatusBadRequest)
			return
		}
		if err := s.mayPress(c, "do"); err != nil {
			refuse(w, err)
			return
		}
	}
	id := r.PathValue("id")
	sum, err := s.store.Session(id)
	if err != nil {
		fail(w, err)
		return
	}
	if q.GoOn != "" && q.Via == "" && sum.Role != wire.Coordinator {
		http.Error(w, "this goes from the conversation of its coordinator", http.StatusBadRequest)
		return
	}
	if s.store.Said(id, q.ID) { // sent again, because the reply got lost
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var again wire.Event
	if q.Again > 0 {
		if again, err = s.store.Undone(id, q.Again); err != nil {
			refuse(w, wentOn(err))
			return
		}
		q.Text, q.Files = again.Text, nil
	}
	if q.GoOn == "" && strings.TrimSpace(q.Text) == "" && (len(q.Files)+len(again.Files) == 0 || q.Answers != "") {
		http.Error(w, "the message is empty", http.StatusBadRequest)
		return
	}
	if s.apartStops(w, c, sum) {
		return
	}
	if err := s.moves.at(sum.Computer, sum.Folder); err != nil {
		refuse(w, err)
		return
	}
	l := s.linkOf(sum.Computer)
	if l == nil {
		off(w)
		return
	}
	if !sum.Apart && !s.isLinked(l, sum.Folder) {
		http.Error(w, "the folder of this session is not linked on that computer any more; link it again to go on", http.StatusConflict)
		return
	}
	same := q.Account == ""
	if same {
		q.Account, q.Model, q.Effort = sum.Account, sum.Model, sum.Effort
	}
	// That a session on a local model goes to an outside model is a yes like any other. A window gives
	// none while a session uses the desktop that it is on.
	forNext := func() (*wire.Account, bool, error) {
		acc, auto, err := s.forNext(l, sum, q.Account, q.Model, q.Share)
		if err == nil && sum.Own && acc.Kind != wire.Own && !c.mayApprove && (!c.isComputer || c.id != sum.Computer) {
			return nil, false, refusal{http.StatusForbidden, "a computer that runs agents cannot let a session on a local model go to an outside model; use a phone or that computer's Workmate window"}
		}
		if err == nil && sum.Own && acc.Kind != wire.Own && c.isComputer && s.desks.usedOn(c.id) {
			return nil, false, refusal{http.StatusForbidden, "a session uses this computer now and could press this itself; confirm it on another device"}
		}
		return acc, auto, err
	}
	acc, _, err := forNext()
	if err != nil {
		refuse(w, err)
		return
	}
	if err := s.mayReply(q.Via, id); err != nil {
		refuse(w, err)
		return
	}
	if _, _, err := s.answerTo(c, sum, q.Answers, q.Text); err != nil {
		refuse(w, err)
		return
	}
	files, brought, ok := s.forMessage(w, c, l, acc, q.Model, id, q.Files)
	if !ok || !s.giveFiles(w, id, brought) {
		return
	}
	with := inMessage(files)
	if len(again.Files) > 0 { // they are with the session already
		if with, err = again.Files, s.stillThere(id, again.Files); err == nil {
			err = s.takes(l, acc, q.Model, with)
		}
		if err != nil {
			refuse(w, err)
			return
		}
	}
	var counted []string
	evs, err := func() ([]wire.Event, error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		// It can have moved, or be at work, since the first look.
		if sum, err = s.store.Session(id); err != nil {
			return nil, err
		}
		if same {
			q.Account, q.Model, q.Effort = sum.Account, sum.Model, sum.Effort
		}
		acc, auto, err := forNext()
		if err != nil {
			return nil, err
		}
		if err := s.mayReply(q.Via, id); err != nil {
			return nil, err
		}
		if !s.added.has(id, with) { // the same message came twice, and the other one was refused and took them back
			return nil, refusal{http.StatusBadRequest, errNoFile.Error()}
		}
		text, to := q.Text, again.Answers
		if q.Answers != "" {
			next := sum
			next.Own = acc.Kind == wire.Own
			if text, to, err = s.answerTo(c, next, q.Answers, q.Text); err != nil {
				return nil, err
			}
			to.Lets = clip(q.Lets, 20) // longer is none of ours
		}
		if again.Pressed != "" && again.Own && acc.Kind != wire.Own { // it has what was asked on that model
			return nil, refusal{http.StatusConflict, "this is about questions from a local model, so write yourself what an outside model may know"}
		}
		ev := wire.Event{Kind: wire.User, ID: store.Named(q.ID), Text: text, Files: with, By: c.name, Account: acc.ID, Model: q.Model, Effort: q.Effort, Auto: auto, Own: acc.Kind == wire.Own, Again: q.Again, Via: q.Via, Shows: q.Via != "" && q.Shows == wire.ShowsAnswers, Pressed: again.Pressed, Answers: to}
		if q.GoOn != "" || again.Pressed != "" { // a session can have taken the desktop since the first look
			if err := s.mayPress(c, "do"); err != nil {
				return nil, err
			}
		}
		switch {
		case q.GoOn != "":
			return s.store.Press(id, ev, func(m store.Missed, ev *wire.Event) error { return ofPress(m, ev, q.GoOn) })
		case again.Pressed == wire.PressedAsk:
			return s.store.Press(id, ev, pressAgain)
		}
		// Only what a person wrote or answered themselves, from where they may also let a session go on.
		ev.Counts = sum.Role == wire.Coordinator && ev.Via == "" && ev.Pressed == "" && s.mayPress(c, "do") == nil
		var evs []wire.Event
		lead := ""
		if ev.Answers != nil {
			evs, lead, err = s.sayAnswer(id, ev)
		} else {
			evs, err = s.store.Say(id, ev)
		}
		if err == nil && evs != nil && ev.Counts {
			counted = s.countUnder(id, ev.ID)
		}
		if lead != "" {
			counted = append(counted, lead)
		}
		return evs, err
	}()
	if err != nil {
		s.backFiles(c, id, brought)
		refuse(w, wentOn(err))
		return
	}
	if evs == nil { // it came twice at the same time
		s.dropFiles(id, brought)
	}
	s.pushEvents(id, evs)
	for _, lead := range counted {
		s.pushRow(lead)
	}
	s.deliver(id, evs)
	// After a reply that session stays with who leads it, but not with another one that wrote there.
	if now, err := s.store.Session(id); q.Via == "" || err == nil && now.Asker != sum.Asker {
		s.lost(wire.Session{}, sum, "The user went on with one of its sessions, so it does not hear how that ends.")
	}
	if len(evs) > 0 && (sum.Alone >= maxAlone || sum.Awaits || stoppedByPerson(sum)) {
		s.hearsAgain(sum)
	}
	w.WriteHeader(http.StatusNoContent)
}

// wentOn is for who wants to send a message again that is not there for that any more.
func wentOn(err error) error {
	if errors.Is(err, store.ErrWentOn) {
		return refusal{http.StatusConflict, err.Error()}
	}
	return closedChoice(err)
}

// goOn lets a turn that was cut off go on. If it waits for a usage limit, a person can
// choose another account of the same kind for it.
func (s *Server) goOn(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Account string }
	if r.ContentLength != 0 && !read(w, r, 1<<10, &q) {
		return
	}
	id := r.PathValue("id")
	sum, err := s.store.Session(id)
	if err != nil {
		fail(w, err)
		return
	}
	if s.apartStops(w, c, sum) {
		return
	}
	if s.linkOf(sum.Computer) == nil {
		off(w)
		return
	}
	if sum.Limit != nil || q.Account != "" {
		x, evs, err := s.goOnNow(id, q.Account, c)
		if errors.Is(err, store.ErrNotCut) {
			err = refusal{http.StatusConflict, err.Error()}
		}
		if err != nil {
			refuse(w, err)
			return
		}
		s.pushEvents(id, evs)
		s.wentOnAfterLimit(x, evs)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.choosing.Lock() // so that no message moves it to another account in between
	evs, err := s.store.GoOn(id, c.name)
	s.choosing.Unlock()
	if errors.Is(err, store.ErrNotCut) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	s.pushEvents(id, evs)
	s.deliver(id, evs)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot approve; use a phone or that computer's Workmate window", http.StatusForbidden)
		return
	}
	var q struct {
		ID      string
		OK      bool
		Keep    string
		Minutes int
	}
	if !read(w, r, 1<<10, &q) {
		return
	}
	if q.Keep == wire.Always {
		http.Error(w, "this gives more rights, which is only possible in the Workmate window on that computer", http.StatusForbidden)
		return
	}
	if q.Keep != "" && (q.Keep != wire.ThisSession && q.Keep != wire.ThisComputer || !q.OK) {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	if s.store.WasLeft(id, q.ID) {
		http.Error(w, wire.LateText, http.StatusConflict)
		return
	}
	if q.Minutes != 0 && (!q.OK || q.Keep == "" && !slices.Contains(wire.DeskTimes, q.Minutes) || q.Keep != "" && !wire.DeskHours(q.Minutes) || s.store.Asked(id, q.ID).Tool != wire.DeskTool) {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	sum, err := s.store.Session(id)
	if err != nil {
		fail(w, err)
		return
	}
	on := sum.Computer
	far := s.store.AskedBy(id, q.ID) // a computer that this session uses
	if far != "" {
		on = far
	}
	if s.linkOf(on) == nil && (far != "" || !sum.Parked) { // a parked session has no agent that waits for it
		off(w)
		return
	}
	if far != "" && !s.fars.asks(id, q.ID) {
		http.Error(w, "this question is no longer open", http.StatusConflict)
		return
	}
	if q.Keep == wire.ThisComputer {
		if q.Minutes != 0 || far != "" || !s.store.Asked(id, q.ID).Wide {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if err := s.mayGiveAll(c, sum); err != nil {
			fail(w, err)
			return
		}
	}
	if far == "" && s.heldFor(sum.Computer) && !sum.Parked && !s.keeps(sum.Computer) && !s.updates.get().asksWithin(q.ID) {
		http.Error(w, errUpdating.Error(), http.StatusConflict)
		return
	}
	if far == "" && !q.OK {
		if err := s.refused(sum, s.store.Asked(id, q.ID), wire.Event{By: c.name}); err != nil {
			fail(w, err)
			return
		}
	}
	evs, open, here, err := s.store.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: q.ID, OK: q.OK, Keep: q.Keep, Minutes: q.Minutes, By: c.name})
	if err != nil {
		fail(w, err)
		return
	}
	if here {
		http.Error(w, "this gives more rights, so approve it in the Workmate window on that computer", http.StatusForbidden)
		return
	}
	if !open {
		text := "this question is no longer open"
		if s.store.WasLeft(id, q.ID) { // just now
			text = wire.LateText
		}
		http.Error(w, text, http.StatusConflict)
		return
	}
	s.passAnswer(id, far, evs)
	s.personAnswered(sum)
	w.WriteHeader(http.StatusNoContent)
}

// passAnswer tells an answer that is stored to the pages and to who asked: the agent
// of the session, or the computer that the question is about.
func (s *Server) passAnswer(id, far string, evs []wire.Event) {
	s.pushEvents(id, evs)
	if far == "" {
		s.deliver(id, evs)
		s.answeredParked(id)
		s.rested(id)
		return
	}
	for _, ev := range evs {
		if ev.Kind == wire.Answer {
			s.farAnswered(id, ev)
		}
	}
}

// halt stops what a session does. That is kept first, or a turn that was
// stopped would go on by itself if the app crashes just then.
// A turn that waits for a usage limit has no agent that has to hear of it, so there it
// is the end at once.
func (s *Server) halt(l *link, id, by string) error {
	was, _ := s.store.Session(id)
	evs, err := s.haltFor(was, by)
	return s.halted(l, was, evs, err)
}

// haltTurn is that for another session that leads this one. What a person wrote there stays.
func (s *Server) haltTurn(l *link, id, by string) error {
	was, _ := s.store.Session(id)
	s.deskDrop(id)
	evs, err := s.store.HaltTurn(id, by)
	return s.halted(l, was, evs, err)
}

func (s *Server) halted(l *link, was wire.Session, evs []wire.Event, err error) error {
	id := was.ID
	if err != nil {
		return err
	}
	s.pushEvents(id, evs)
	if was.Limit != nil && len(evs) > 1 {
		s.report(id)
		return nil
	}
	if was.Parked { // what others sent goes on its way
		defer s.deliverAgain(id)
	}
	return s.endStopped(l, id)
}

// endStopped ends the messages that were stopped: here, or by telling the computer.
func (s *Server) endStopped(l *link, id string) error {
	// What never left the server, because of an update for example, ends here. Its
	// computer has nothing to say of it, and could stop something else.
	if evs, err := s.store.SettleHere(id); err != nil {
		return err
	} else if len(evs) > 0 {
		s.pushEvents(id, evs)
		s.report(id)
		if len(s.store.Halting(id)) == 0 {
			return nil
		}
	}
	if l != nil { // else it hears of it once it is linked
		s.stop(l, id)
	}
	return nil
}

// stopTurn stops a session, and with below also those below it. Then it answers which of them it could
// not reach.
func (s *Server) stopTurn(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Below bool }
	if r.ContentLength != 0 && !read(w, r, 1<<10, &q) {
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if q.Below {
		left, err := s.stopBelow(sum, c.name)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"left": left})
		return
	}
	if err := s.stopOne(sum, c.name); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stopOne is what Stop of a person does for one session.
func (s *Server) stopOne(sum wire.Session, by string) error {
	s.deskDrop(sum.ID) // the app does not hear of each Stop, and not at once if it is away
	l, waits := s.linkOf(sum.Computer), !busy(sum)
	if l == nil && !sum.Parked && sum.Limit == nil && len(sum.Landings) == 0 && !waits {
		return errAway
	}
	defer s.unland(sum)
	if sum.Parked || sum.Limit != nil { // it has no agent that has to hear of it
		evs, err := s.haltFor(sum, by)
		if err != nil {
			return err
		}
		if len(evs) > 1 {
			s.pushEvents(sum.ID, evs)
			if sum.Parked { // something can wait behind it, and that goes nowhere by itself
				if len(s.store.Halting(sum.ID)) > 0 {
					if err := s.endStopped(l, sum.ID); err != nil {
						return err
					}
				}
				s.deliverAgain(sum.ID)
			}
			s.report(sum.ID)
			if sum.Role != "" { // what waited for it can be told now
				s.tellHeld(sum.Computer)
			}
			return nil
		}
		s.pushEvents(sum.ID, evs) // it went on just now
		if l == nil {
			return nil
		}
	}
	if err := s.halt(l, sum.ID, by); err != nil {
		return err
	}
	if waits && sum.Role == wire.Lead { // no end of a turn follows, and what waited for it does not come any more
		s.tellHeld(sum.Computer)
		s.report(sum.ID)
	}
	return nil
}

// stopsOwn stops what a stopped session does without a message, such as a turn that its agent began by
// itself because a command in the background ended: only a message lets that session go on. No message
// comes between the look and the Stop, so the app never gets one before a Stop that is not about it.
func (s *Server) stopsOwn(l *link, id string) {
	if x, err := s.store.Session(id); err != nil || x.Halter == "" {
		return
	}
	ended, err := func() ([]wire.Event, error) {
		s.choosing.Lock()
		defer s.choosing.Unlock()
		evs, err := s.store.HaltOwn(id)
		if len(evs) == 0 {
			return nil, err
		}
		s.pushEvents(id, evs)
		ended, err := s.store.SettleHere(id)
		s.pushEvents(id, ended)
		if l != nil && (evs[0].ID != "" || len(s.store.Halting(id)) > 0) { // else it hears of it once it is linked
			s.stop(l, id)
		}
		return ended, err
	}()
	if err != nil {
		log.Printf("storage: %v", err) // its next step tries again
	}
	if len(ended) > 0 { // it takes reports, so not while choosing
		s.report(id)
	}
}

// atWork refuses what cannot be done to a session while its agent works.
func (s *Server) atWork(w http.ResponseWriter, sum wire.Session) bool {
	if !s.works(sum) {
		return false
	}
	http.Error(w, "this session is still at work; stop it first", http.StatusConflict)
	return true
}

// works reports whether the agent of a session works. A computer that is off does not count: it may
// never come back.
func (s *Server) works(x wire.Session) bool {
	return busy(x) && (s.linkOf(x.Computer) != nil || x.Parked && s.heldFor(x.Computer))
}

func (s *Server) archive(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ OK, Below bool }
	if !read(w, r, 1<<10, &q) {
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if q.Below {
		if !q.OK { // each of them is taken back by itself
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		if err := s.archiveBelow(sum, c.name); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if q.OK && s.atWork(w, sum) {
		return
	}
	if err := s.moves.at(sum.Computer, sum.Folder); err != nil {
		refuse(w, err)
		return
	}
	if sum.Archived != q.OK {
		evs, err := s.store.Append(sum.ID, wire.Event{Kind: wire.Archive, OK: q.OK, By: c.name})
		if err != nil {
			fail(w, err)
			return
		}
		s.archived(sum, evs, q.OK)
	}
	w.WriteHeader(http.StatusNoContent)
}

// archived does what follows once a person put a session away, or took it back. Sum is from before that.
func (s *Server) archived(sum wire.Session, evs []wire.Event, away bool) {
	s.pushEvents(sum.ID, evs)
	s.moved(sum, away)
	s.unland(sum)
	if away {
		s.adminDrop(s.linkOf(sum.Computer), sum.ID)
		s.deskDrop(sum.ID)
	}
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request, c caller) {
	// An agent could otherwise wipe out what it did.
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot delete sessions; use a phone", http.StatusForbidden)
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if s.atWork(w, sum) {
		return
	}
	if err := s.moves.at(sum.Computer, sum.Folder); err != nil { // its own copy is in that folder
		refuse(w, err)
		return
	}
	tell, boss := s.deleted(sum), s.coordinatorOver(sum.ID)
	s.choicesLeft(sum)
	if err := s.store.Delete(sum.ID); err != nil {
		fail(w, err)
		return
	}
	if err := s.tools.Forget(sum.ID); err != nil {
		log.Printf("storage: %v", err)
	}
	s.markAsks(boss)
	s.choicesGone()
	defer tell()
	if err := s.added.drop(func(x wire.File) bool { return x.Session == sum.ID }); err != nil {
		log.Printf("storage: %v", err) // the next start tries again
	}
	s.clearPartial(sum.ID)
	s.gave.forget(sum.ID)
	s.toolRounds.forget(sum.ID)
	s.states.forget(sum.ID)
	s.endFars(sum.ID)
	s.showDesk(sum.Computer, sum.ID, wire.Desktop{}) // its app still has to end it
	s.desks.forget(sum.ID)
	s.mu.Lock()
	delete(s.hushed, sum.ID)
	s.mu.Unlock()
	s.pushState()
	if l := s.linkOf(sum.Computer); l != nil {
		l.send(forget(sum.ID))
	}
	w.WriteHeader(http.StatusNoContent)
}

func forget(id string) wire.Command { return wire.Command{Type: wire.Forget, Session: id, ID: id} }

func noDevice(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoDevice) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	fail(w, err)
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot approve devices; use a phone or the server", http.StatusForbidden)
		return
	}
	if err := s.Approve(r.PathValue("id")); err != nil {
		noDevice(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot remove devices; use a phone or the server", http.StatusForbidden)
		return
	}
	if c.person && r.PathValue("id") == c.id {
		http.Error(w, "this is the only computer here, so it stays", http.StatusForbidden)
		return
	}
	if err := s.Remove(r.PathValue("id")); err != nil {
		noDevice(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Approve links a waiting device.
func (s *Server) Approve(id string) error {
	if err := s.devices.approve(id); err != nil {
		return err
	}
	s.pushState()
	return nil
}

// Remove unlinks a device and cuts its connections.
func (s *Server) Remove(id string) error {
	if err := s.devices.remove(id); err != nil {
		return err
	}
	s.endRemoved(id)
	if err := s.arrivals.cleaned("", id); err != nil { // it never comes back to say so
		log.Printf("storage: %v", err)
	}
	s.mu.Lock()
	if l := s.computers[id]; l != nil {
		l.close()
	}
	for w := range s.watchers {
		if w.id == id {
			w.close()
		}
	}
	s.mu.Unlock()
	s.siftNotices()
	s.toolHalves.put(id, nil)
	if err := s.tools.Unlinked(id); err != nil { // else it goes at the next start
		log.Printf("storage: %v", err)
	}
	s.desks.gone(id)
	s.forgetDrives(id)
	s.endMoves(id)
	s.pushState()
	return nil
}

// Empty reports whether there is no session, private thread, note, shared file or tool, and no start
// that waits for its folder.
func (s *Server) Empty() bool {
	return len(s.store.List()) == 0 && len(s.arrivals.list()) == 0 && len(s.notes.now()) == 0 && len(s.files.all()) == 0 && s.privates.empty() && s.tools.Empty()
}

// Devices lists linked and waiting devices.
func (s *Server) Devices() []wire.Device { return s.devices.list() }

// ---- What the app asks ----

func (l *link) send(c wire.Command) {
	select {
	case l.out <- c:
	default: // it does not take anything any more; let it connect again
		l.close()
	}
}

// deliver passes new messages and answers on. What a computer does not confirm is
// sent again when it reconnects.
//
// Two devices can write at the same moment, and the one whose message is second in the log can
// be the first to come here. So with a message goes all that is before it and did not go yet,
// in the order of the log, and who is later finds nothing. An answer takes no message along.
// Only here one goes out with wire.ThisComputer: it is for now, so what is sent later is an
// ordinary yes.
func (s *Server) deliver(id string, evs []wire.Event) {
	s.pass(id, func() []wire.Event {
		list, upTo := s.store.Unsent(id), 0
		for i, p := range list {
			if slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == p.Kind && ev.ID == p.ID }) {
				upTo = i + 1
			}
		}
		answers := slices.DeleteFunc(slices.Clone(evs), func(ev wire.Event) bool { return ev.Kind != wire.Answer })
		return append(answers, once(list[:upTo])...)
	})
}

// deliverAgain passes on all that the computer of a session did not confirm, also what went
// before.
func (s *Server) deliverAgain(id string) {
	s.pass(id, func() []wire.Event { return once(s.store.Pending(id)) })
}

// once gives events as they go out again, so without wire.ThisComputer.
func once(list []wire.Event) []wire.Event {
	list = slices.Clone(list)
	for i := range list {
		if list[i].Kind == wire.Answer && list[i].Keep == wire.ThisComputer {
			list[i].Keep = ""
		}
	}
	return list
}

func (s *Server) pass(id string, list func() []wire.Event) {
	defer s.store.Passing(id)()
	sum, err := s.store.Session(id)
	if err != nil {
		return
	}
	l := s.linkOf(sum.Computer)
	if l == nil || l.first.before(id) || sum.Apart && l.hello.Apart == nil { // an older app would take it for one in a linked folder; it waits
		return
	}
	for _, ev := range list() {
		if (store.ForAgent(ev.Kind) || ev.Kind == wire.Answer) && s.maySend(sum, ev) {
			if store.ForAgent(ev.Kind) && !s.store.Leaves(id, store.CommandID(ev)) {
				continue
			}
			c := wire.Command{Type: ev.Kind, Session: id, ID: ev.ID, Folder: sum.Folder, Branch: sum.Branch, Dir: sum.Dir, Place: sum.Place, Apart: sum.Apart, Text: s.wordsFor(sum, ev), OK: ev.OK, Keep: ev.Keep, Minutes: ev.Minutes, Nobody: ev.Nobody, Role: sum.Role, Files: ev.Files, On: ev.Cut != "", Tooled: ev.Pressed == wire.PressedTool}
			if !ev.Own {
				c.Text = store.ToldOutside(ev, c.Text)
			}
			c.Text += s.mayGoOn(sum, ev)
			if store.ForAgent(ev.Kind) {
				c.Parent = sum.Parent != "" && ev.Pressed != wire.PressedTake // that lead a person started
				c.Joins = l.hello.Joins && store.MayJoin(ev) && !store.IsCommand(c.Text)
				if c.Twice = s.store.Twice(id, store.CommandID(ev)); c.Twice {
					c.Text = store.TwiceText + c.Text
				}
				if ev.Cut != "" {
					c.Text = s.store.WithoutStruck(id, c.Text)
				}
				if sum.Next != "" && !store.IsCommand(c.Text) {
					c.Text = "This comes from Workmate, not from the user. Another lead took over from you: " + sum.Next + ". You lead nothing any more, and your tools to lead others are refused.\n\nThe message:\n\n" + c.Text
				}
				c.Account, c.Model, c.Effort = ev.Account, ev.Model, ev.Effort
				c.Room = s.roomFor(l, ev.Account, ev.Model)
				if c.Agent = s.store.Conversation(id, ev.Account); ev.Anew {
					c.Agent, c.Anew = "", true
				}
				if c.Agent == "" && sum.Role == wire.Coordinator {
					c.History = s.recall(l, sum, ev).text
				} else if c.Agent == "" {
					var back *wire.Event
					c.History, back = s.historyOf(l, sum, ev)
					s.gave.keep(id, ev.Seq, back)
					if len(sum.Tasks) > 0 && c.History != "" && sum.Role != wire.Lead { // a lead gets them with its state
						c.History += "\n\n" + taskList(sum.Tasks)
					}
					if len(sum.Landings) > 0 && c.History != "" {
						c.History += "\n\n" + landText(sum.Landings, math.MaxInt)
					}
				} else {
					c.Text = s.struckText(sum, ev) + c.Text // a new conversation gets a state that leaves it out
					if l.hello.Again && ev.Kind == wire.User && s.store.Shortened(id) {
						if c.Again, err = s.forAgain(l, sum, ev); err != nil { // the one after it brings it then
							log.Printf("what was asked could not be read: %v", err)
						}
					}
				}
			}
			l.send(c)
		}
	}
}

// keepSeen keeps when a computer went away, or takes that away if it is there.
// It looks how things are now, so it does not matter if the end of an old
// connection comes after the start of the next one.
func (s *Server) keepSeen(id string) {
	s.seeing.Lock()
	defer s.seeing.Unlock()
	var at time.Time
	s.mu.Lock()
	if s.computers[id] == nil {
		at = s.left[id]
	}
	s.mu.Unlock()
	if err := s.devices.setSeen(id, at); err != nil && !errors.Is(err, errNoDevice) {
		log.Printf("storage: %v", err)
	}
}

// closing is about a stop in order. Whoever opens the folder next must find it as it
// stays, so nothing here may write in it any more once the lock is gone.
type closing struct {
	unlock func()
	life   context.Context // until Close
	end    context.CancelFunc
	once   sync.Once

	mu   sync.Mutex // taken last
	over bool
	work sync.WaitGroup // what still goes on: requests, and what runs beside them
}

// enter says that something begins, unless the server is closing. Then
// s.closing.work.Done says that it is over.
func (s *Server) enter() bool {
	s.closing.mu.Lock()
	defer s.closing.mu.Unlock()
	if s.closing.over {
		return false
	}
	s.closing.work.Add(1)
	return true
}

// beside runs something that Close waits for. If it takes long, it has to rest with rests.
func (s *Server) beside(f func()) {
	if s.enter() {
		go func() {
			defer s.closing.work.Done()
			f()
		}()
	}
}

// later does something after a while, if the server is still open then.
func (s *Server) later(d time.Duration, f func()) {
	time.AfterFunc(d, func() { s.beside(f) })
}

// rests waits, and reports whether the server is still open after that.
func (s *Server) rests(d time.Duration) bool { return s.restsUntil(d, nil) }

// restsUntil is that, but it waits no longer once more says something.
func (s *Server) restsUntil(d time.Duration, more <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-more:
	case <-s.closing.life.Done():
	}
	return s.closing.life.Err() == nil
}

// WhileOpen lets requests through until Close. That ends those which wait for news, and
// waits for all others.
func (s *Server) WhileOpen(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.enter() {
			http.Error(w, "the server is closing", http.StatusServiceUnavailable)
			return
		}
		defer s.closing.work.Done()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(s.closing.life, cancel)()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Close ends all connections, keeps when those of the computers ended, and lets go of
// the folder. Whoever closes the network first does not wait for a slow visitor.
func (s *Server) Close() { s.closing.once.Do(s.close) }

func (s *Server) close() {
	s.closing.mu.Lock()
	s.closing.over = true
	s.closing.mu.Unlock()
	s.closing.end()
	defer s.closing.unlock()
	defer s.privates.close() // after the last request
	defer s.tools.Close()    // it waits for a sign-in that is being renewed
	defer s.closing.work.Wait()
	s.mu.Lock()
	gone := []string{}
	for id, l := range s.computers {
		delete(s.computers, id)
		s.left[id] = time.Now()
		l.close()
		gone = append(gone, id)
	}
	s.mu.Unlock()
	for _, id := range gone {
		s.keepSeen(id)
	}
}

func (s *Server) link(w http.ResponseWriter, r *http.Request, c caller) {
	var hello wire.Hello
	if json.Unmarshal([]byte(r.URL.Query().Get("hello")), &hello) != nil {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if err := errors.Join(s.devices.addrs(c.id, hello.Addrs), s.devices.linked(c.id, hello.Folders), s.devices.afar(c.id, hello.Accounts), s.devices.joins(c.id, hello.Joins)); err != nil {
		fail(w, err)
		return
	}
	s.siftNotices() // a device can turn out to be a browser on this computer
	hello.Offer = ShortOffer(hello.Offer)
	hello.Drives, _ = soundDrives(hello.Drives)
	l := &link{id: c.id, hello: hello, out: make(chan wire.Command, 256), stop: make(chan struct{}), heard: time.Now(), since: s.now()}
	l.first.begins()
	s.mu.Lock()
	was, _ := s.drivesLocked(c.id)
	if old := s.computers[c.id]; old != nil {
		old.close()
	}
	s.computers[c.id] = l
	s.drives.openLocked(c.id, hello.Drives)
	dips, saw := s.drives.dipsLocked(c.id, was, hello.Drives)
	s.mu.Unlock()
	s.tellDips(dips, saw)
	s.keepSeen(c.id)
	s.deskOff(c.id) // the one before it may still have to notice that it is gone
	s.desks.uses(c.id, hello.Uses)
	defer func() {
		s.mu.Lock()
		mine := s.computers[c.id] == l
		if mine {
			delete(s.computers, c.id)
			s.left[c.id] = time.Now()
		}
		s.mu.Unlock()
		if mine {
			s.keepSeen(c.id)
			s.deskOff(c.id)
			s.deskLet(c.id)
			s.forgetKeys(c.id)
			s.pushState()
		}
	}()

	send := stream(w)
	if !send([]byte(": hello\n\n")) {
		return
	}
	s.linkedFor(l)
	s.privateAccounts(c.id, hello.Accounts)
	s.askAfterPrivates(l)
	for _, sum := range s.store.List() {
		if sum.Computer == c.id && sum.State != wire.Running && sum.Compacting && !slices.Contains(hello.Live, sum.ID) {
			if evs, err := s.store.Append(sum.ID, wire.Event{Kind: wire.Compacted, Auto: true, Text: "Workmate restarted on this computer"}); err == nil {
				s.pushEvents(sum.ID, evs)
			}
		}
		if sum.Computer != c.id || sum.State == wire.Idle || sum.State == wire.Failed {
			continue
		}
		// What the app does not know any more was cut off by a restart. Only a
		// message that it still has to get goes on. A turn that the agent began by itself is
		// gone too, and a Stop for that may not wait for what comes after it.
		waits := slices.ContainsFunc(s.store.Pending(sum.ID), func(ev wire.Event) bool { return store.ForAgent(ev.Kind) })
		live := slices.Contains(hello.Live, sum.ID)
		if !live && (s.store.Busy(sum.ID, hello.Open...) || !waits || s.store.HaltsOwn(sum.ID) != "") {
			s.choosing.Lock()
			evs, err := s.store.CutOff(sum.ID, "Workmate restarted on this computer", s.full(sum, s.store.Going(sum.ID))...)
			s.choosing.Unlock()
			if err != nil {
				log.Printf("storage: %v", err)
			}
			s.clearPartial(sum.ID)
			s.endFars(sum.ID)
			s.pushEvents(sum.ID, evs)
		}
		evs, err := s.store.Settle(sum.ID, live)
		if err != nil {
			log.Printf("storage: %v", err)
		}
		s.pushEvents(sum.ID, evs)
		if evs, err = s.store.SettleOrders(sum.ID, hello.Joins); err != nil {
			log.Printf("storage: %v", err)
		}
		s.pushEvents(sum.ID, evs)
		// Perhaps it did not hear of a stop. That comes before the messages: an
		// older app stops all that it has.
		if live && (len(s.store.Halting(sum.ID)) > 0 || hello.Presses && s.store.HaltsOwn(sum.ID) != "") {
			s.stop(l, sum.ID)
		}
		s.stopsOwn(l, sum.ID) // the server can have ended between what it did and the Stop for that
		l.first.reaches(sum.ID)
		s.deliverAgain(sum.ID)
		s.passOrders(sum.ID)
		if sum.Archived { // one that asks is in sight again, now that its computer is there
			s.markAsks(s.coordinatorOver(sum.ID))
		}
	}
	past := l.first.ends()
	for _, sum := range s.store.List() { // what came for the others meanwhile
		if sum.Computer == c.id && !past[sum.ID] {
			s.deliverAgain(sum.ID)
			s.passOrders(sum.ID)
		}
	}
	s.lookLimits(c.id)
	// After all of them, because this gives work to a supervisor, and
	// that may have to go on first with a turn of its own. It is also about what
	// ended while the server or the connection stopped just before the report,
	// but not about what was put away or ended before reports were kept.
	for _, sum := range s.store.List() {
		if sum.Computer == c.id && (!sum.Archived || under(sum)) {
			s.report(sum.ID)
		}
	}
	s.tellHeld(c.id)
	if hello.Rights != nil {
		for _, x := range s.cuts.after(c.id, hello.Cut) {
			if !send(sse("command", wire.Command{Type: wire.Narrow, Cut: &x})) {
				return
			}
		}
	}
	for _, id := range s.store.Deleted(c.id) {
		if !send(sse("command", forget(id))) {
			return
		}
	}
	for _, cmd := range s.arrivalsOn(l) {
		if !send(sse("command", cmd)) {
			return
		}
	}
	s.farConnected(c.id, l)
	s.pressAgain(l)
	s.adminLinked(l)
	s.pushState()
	l.open.Store(true)

	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case cmd := <-l.out:
			b := []byte(wire.MarkLine + cmd.ID + "\n\n")
			if cmd.Type != wire.Mark {
				b = sse("command", cmd)
			}
			if !send(b) {
				return
			}
		case <-tick.C:
			s.mu.Lock()
			quiet := time.Since(l.heard) > silence
			s.mu.Unlock()
			if quiet || !send([]byte(": tick\n\n")) {
				return
			}
		case <-l.stop:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// accounts takes news about the accounts of a computer, such as their usage.
func (s *Server) accounts(w http.ResponseWriter, r *http.Request, c caller) {
	var list []wire.Account
	if !read(w, r, 64<<10, &list) {
		return
	}
	s.mu.Lock()
	if l := s.computers[c.id]; l != nil {
		l.hello.Accounts = list
	}
	s.mu.Unlock()
	if err := s.devices.afar(c.id, list); err != nil {
		log.Printf("storage: %v", err)
	}
	s.pushState()
	s.lookLimits(c.id)
	s.tellHeld(c.id)
	s.startReady(c.id)
	s.privateAccounts(c.id, list)
	w.WriteHeader(http.StatusNoContent)
}

// memory takes news about the memory of a computer. It comes often, so the
// page gets only that.
func (s *Server) memory(w http.ResponseWriter, r *http.Request, c caller) {
	var m wire.Memory
	if !read(w, r, 64<<10, &m) {
		return
	}
	s.mu.Lock()
	if l := s.computers[c.id]; l != nil {
		l.hello.Memory = &m
		s.pushLocked(sse("memory", map[string]any{"computer": c.id, "memory": m}))
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clearPartial(id string) {
	s.mu.Lock()
	delete(s.partial, id)
	s.mu.Unlock()
}

// fromApp lists what an app adds to a session, and notFromApp what it may not:
// messages, for example, come from people. Of a kind that is in neither, a newer
// app tells something that this server does not know yet. That is kept as it came.
var (
	fromApp    = []string{wire.Text, wire.Tool, wire.Result, wire.Ask, wire.Answer, wire.Done, wire.Stopped, wire.Agent, wire.Got, wire.Given, wire.Read, wire.TakeBack, wire.Branch, wire.PRs, wire.Measured, wire.Turned, wire.Compacting, wire.Compacted, wire.GaveBack, wire.Landing}
	notFromApp = []string{"", wire.Created, wire.User, wire.Compact, wire.Archive, wire.Shared, wire.Tasks, wire.Stands, wire.KeptState, wire.Decided, wire.KeptLine, wire.Struck, wire.Lost, wire.Halt, wire.Limited, wire.Moved, wire.Asked, wire.Told, wire.LeftChoice, wire.Quiet, wire.Showed, wire.SendNow, wire.Past, wire.WasAsked, wire.Took, wire.Passed, wire.Counted}
)

// newer reports whether this server does not know a kind of step.
func newer(p wire.Posted) bool {
	return p.Event.Kind != wire.Delta && !slices.Contains(fromApp, p.Event.Kind) && !slices.Contains(notFromApp, p.Event.Kind)
}

// keepNewer keeps all of the steps that this server does not know, also the
// parts that have no place in an Event.
func keepNewer(batch []wire.Posted, body []byte) {
	for i := range batch {
		batch[i].Event.Raw, batch[i].Event.Past = nil, false // only the server says that
	}
	if !slices.ContainsFunc(batch, newer) {
		return
	}
	var all []struct{ Event json.RawMessage }
	if json.Unmarshal(body, &all) == nil {
		for i, p := range batch {
			if newer(p) {
				batch[i].Event.Raw = all[i].Event
			}
		}
	}
}

func (s *Server) posted(w http.ResponseWriter, r *http.Request, c caller) {
	var batch []wire.Posted
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil || json.Unmarshal(body, &batch) != nil {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	keepNewer(batch, body)
	s.signs(c.id, batch)
	for i := 0; i < len(batch); {
		id := batch[i].Session
		sum, err := s.store.Session(id)
		if ev := batch[i].Event; errors.Is(err, store.ErrUnknown) && ev.Kind == wire.Got && ev.ID == wire.Forget+":"+id {
			if err := s.store.Forgotten(id, c.id); err != nil {
				fail(w, err)
				return
			}
		}
		if err != nil || sum.Computer != c.id {
			i++ // not a session of this computer: nothing to keep
			continue
		}
		if batch[i].Event.Kind == wire.Delta {
			text := batch[i].Event.Text
			s.mu.Lock()
			s.partial[id] += text
			s.pushLocked(sse("delta", map[string]string{"session": id, "text": text}))
			s.mu.Unlock()
			i++
			continue
		}
		var evs []wire.Event
		for ; i < len(batch) && batch[i].Session == id && batch[i].Event.Kind != wire.Delta; i++ {
			ev := batch[i].Event
			// Only a numbered event counts as the app's own. An answer
			// without a number would pass for one given on a phone.
			if ev.Kind == wire.Ask && len(evs) > 0 {
				break // whether it waits in vain hangs on what came before it
			}
			if endsAtLimit(ev) && len(evs) > 0 {
				break // the same for what becomes of a turn that ends on a limit
			}
			if ev.Src != "" && ev.N > 0 && !slices.Contains(notFromApp, ev.Kind) && (ev.Kind != wire.Landing || landStep(sum, &ev)) {
				if ev.Kind == wire.Answer && !ev.OK {
					if len(evs) > 0 { // it counts for what came before it, so that is kept first
						break
					}
					if err := s.refused(sum, s.store.Asked(id, ev.ID), ev); err != nil {
						fail(w, err)
						return
					}
				}
				if ev.Kind == wire.Tool && sum.Role == wire.Coordinator && strings.HasSuffix(ev.Tool, leaveChoice) {
					ev.Text, ev.Detail = "", "" // the step of the choice has them, and who may see that can change
				}
				ev.Fine, ev.Counts, ev.Lifted, ev.Quiet, ev.Closes = false, false, false, nil, nil // only the server says that
				evs = append(evs, s.aboutWaiting(id, ev))
				if ev.Kind == wire.Ask || endsAtLimit(ev) || sum.Role == wire.Coordinator && ev.Kind == wire.Done {
					i++
					break
				}
				if ev.Kind == wire.Agent && sum.Role == wire.Coordinator && s.store.Anew(id, ev) {
					evs = append(evs, s.anewRow(sum, evs, ev))
				} else if ev.Kind == wire.Agent && s.store.Anew(id, ev) {
					if row, is := s.gaveRow(sum, evs, ev); is {
						evs = append(evs, row)
					}
				}
			} else {
				log.Printf("a step of the kind %q from the app on %s is refused", clip(ev.Kind, 20), c.name)
			}
		}
		var kept []wire.Event
		if len(evs) == 1 && evs[0].Kind == wire.Ask {
			_, leaves := s.leaves(sum, "")
			kept, err = s.store.AppendAsk(id, evs[0], leaves)
		} else if len(evs) == 1 && endsAtLimit(evs[0]) {
			kept, err = s.endAtLimit(sum, evs[0])
		} else if len(evs) > 0 && sum.Role == wire.Coordinator && evs[len(evs)-1].Kind == wire.Done {
			kept, err = s.store.AppendHiding(id, s.hides(sum), evs...)
		} else {
			kept, err = s.store.Append(id, evs...)
		}
		if err != nil {
			fail(w, err)
			return
		}
		freed := false
		for _, ev := range kept {
			if press, is := strings.CutPrefix(ev.ID, wire.UseDesk+":"); is && ev.Kind == wire.Got {
				s.pressIs(id, press, false)
			} else if stop, is := strings.CutPrefix(ev.ID, "stop:"); is && ev.Kind == wire.Got {
				s.stopIs(id, stop, false)
			}
			if ev.Kind == wire.Text || ev.Kind == wire.Done || ev.Kind == wire.Stopped {
				s.clearPartial(id)
			}
			if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
				if ev.Cut != wire.CutUpdate && s.ended(c.id, id, ev) {
					freed = true
				}
				s.endFars(id)
				s.decided(id)
			}
		}
		s.pushEvents(id, kept)
		s.stopsOwn(s.linkOf(c.id), id)
		if evs, err := s.store.SettleBare(id); err != nil {
			log.Printf("storage: %v", err)
		} else {
			s.pushEvents(id, evs)
		}
		ends := slices.ContainsFunc(kept, func(ev wire.Event) bool { return ev.Kind == wire.Done || ev.Kind == wire.Stopped })
		// Also a turn that ended well can leave one that it waited behind, and that waits again.
		if x, err := s.store.Session(id); err == nil && ends && x.Limit != nil {
			s.watchLimits(false)
			if s.lookLimit(id) && sum.Role != "" { // before a report, because it can go on at once
				s.tellHeld(c.id)
			}
		}
		if freed {
			s.lookLimits(c.id)
			s.tellHeld(c.id)
		}
		if ends {
			s.report(id)
		} else if slices.ContainsFunc(kept, func(ev wire.Event) bool {
			return ev.Kind == wire.TakeBack && ev.OK || ev.Kind == wire.Answer
		}) {
			s.rested(id)
		}
		if slices.ContainsFunc(kept, func(ev wire.Event) bool {
			return ev.Kind == wire.PRs || ev.Kind == wire.Landing || ev.Kind == wire.Done || ev.Kind == wire.Stopped
		}) {
			s.newFaults(c.id)
		}
		if slices.ContainsFunc(kept, func(ev wire.Event) bool { return ev.Kind == wire.Stopped && ev.Cut == wire.CutUpdate }) {
			s.parkedLate(c.id)
		}
		if slices.ContainsFunc(kept, func(ev wire.Event) bool { return ev.Kind == wire.Answer }) {
			s.deliver(id, slices.DeleteFunc(kept, func(ev wire.Event) bool { return !ev.Nobody && ev.Kind != wire.User })) // what was asked in vain, and what goes on after a yes
			s.answeredParked(id)
			s.personAnswered(sum)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
