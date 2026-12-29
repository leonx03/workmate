package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// moves are the folders that got another name or place on their computer, and those that
// are about to. The app decides and does it on its disk. Around that it says three things
// here: hold, so that nothing begins there; done, so that all that the server has of the
// folder follows; or let go.
//
// What follows is in many files. So a done is written down before the first of them
// changes. Each step can be done twice, and a server that starts finishes what it finds.
type moves struct {
	path string
	turn sync.Mutex         // held for one word of an app, from the first look until all is stored
	step func(string) error // for tests: stops after a step

	mu   sync.Mutex      // for what follows; taken last
	all  []move          // the oldest first
	asks *move           // a hold that is still looked at; it holds already
	over map[string]bool // let go since this start, so that a hold that comes late holds nothing
}

type move struct {
	wire.Move
	By  string `json:"by"`
	Cut int64  `json:"cut,omitempty"` // the last narrowing that the computer got before it

	// Going is that the folder is at its new place, and not all here followed yet. Then these
	// are its linked, missing and left folders, as the app told them.
	Going   bool     `json:"going,omitempty"`
	Linked  []string `json:"linked,omitempty"`
	Missing []string `json:"missing,omitzero"`
	Left    []string `json:"left,omitzero"`

	Knows bool `json:"knows,omitempty"` // see MoveAsk

	Had  *had `json:"had,omitempty"`  // of what was under the new name before it, if there was anything
	Stay *had `json:"stay,omitempty"` // of one that puts another one back: the Had of that one
}

// had is what a folder elsewhere kept under the new name of a move already. It counted for both from
// then on. If the move is put back, it stays there, and only what went along goes back.
type had struct {
	Keys  map[string]bool   `json:"keys"`            // see noteKey and the others; yes if the old name had the same, so that both get it
	Names map[string]string `json:"names,omitempty"` // of the files that went along by their ID, as they were called: one can get a number
}

func noteKey(n wire.Note, rest string) string { return n.Kind + "\n" + rest + "\n" + n.Name }
func startKey(rest string) string             { return "start\n" + rest }
func fileKey(id string) string                { return "file\n" + id }

// has reports whether something was there already, and whether the other name had it too.
func (h *had) has(key string) (is, both bool) {
	if h != nil {
		both, is = h.Keys[key]
	}
	return is, both
}

var (
	errMoving      = refusal{http.StatusConflict, "This folder gets another place now"}
	errMovingName  = refusal{http.StatusConflict, "A folder with this name gets another name on another computer now, and what Workmate keeps goes by that name. Try it again after that"}
	errMovingThere = refusal{http.StatusConflict, "a folder on that computer gets another place now; try it again in a moment"}
)

// askTime is how long the other computers may take to look whether they have a folder.
var askTime = 8 * time.Second

func openMoves(path string) (*moves, error) {
	m := &moves{path: path, over: map[string]bool{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m.all)
}

// change stores another list. Of what happened it keeps the last ones.
func (m *moves) change(f func([]move) []move) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, happened := f(slices.Clone(m.all)), 0
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Held {
			continue
		}
		if happened++; happened > wire.MostMoves {
			all = slices.Delete(all, i, i+1)
		}
	}
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(m.path, b)
	}
	if err == nil {
		m.all = all
	}
	return err
}

// put stores one, in its place or as the last.
func (m *moves) put(x move) error {
	return m.change(func(all []move) []move {
		if i := slices.IndexFunc(all, func(y move) bool { return y.ID == x.ID }); i >= 0 {
			all[i] = x
			return all
		}
		return append(all, x)
	})
}

func (m *moves) get(id string) (move, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.all, func(x move) bool { return x.ID == id }); i >= 0 {
		return m.all[i], true
	}
	return move{}, false
}

func (m *moves) shown() (out []wire.Move) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.all {
		out = append(out, x.Move)
	}
	return out
}

// letGo lets one go that a computer holds, or all without an ID. One that is going stays:
// that folder is at its new place.
func (m *moves) letGo(computer, id string) error {
	stays := func(x move) bool { return !x.Held || x.Going || x.Computer != computer || id != "" && x.ID != id }
	any := false
	m.mu.Lock()
	if id != "" {
		m.over[id] = true
	}
	for _, x := range m.all {
		if !stays(x) {
			any, m.over[x.ID] = true, true
		}
	}
	m.mu.Unlock()
	if !any {
		return nil
	}
	return m.change(func(all []move) []move { return slices.DeleteFunc(all, func(x move) bool { return !stays(x) }) })
}

// holds lists what is held. The caller has the lock.
func (m *moves) holds() []move {
	out := slices.DeleteFunc(slices.Clone(m.all), func(x move) bool { return !x.Held })
	if m.asks != nil {
		out = append(out, *m.asks)
	}
	return out
}

// at says no while a folder on a computer is in one that is held, at its old or new place.
// Nobody may take the new place, and on some systems that is the same one in other capitals.
func (m *moves) at(computer, folder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.holds() {
		if x.Computer == computer && (rights.Within(x.From, folder) || x.reaches(folder)) {
			return errMoving
		}
	}
	return nil
}

// deaf is at for what a person takes away: only if an older app holds the folder, that would let work
// begin there before it knows it.
func (m *moves) deaf(computer, folder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.holds() {
		if !x.Knows && x.Computer == computer && (rights.Within(x.From, folder) || x.reaches(folder)) {
			return x.tooOld()
		}
	}
	return nil
}

// deafTo is deaf for what goes out: each change goes by the name of a folder to all computers that have
// it, and one choice can be about folders in the one that a person chose.
//
// What another computer narrowed itself is not asked here. That counts there already, so a no would only
// bring it later to the one that holds the folder.
func (m *moves) deafTo(list []cut) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.holds() {
		if !x.Knows && slices.ContainsFunc(list, func(c cut) bool { return c.goesTo(x.Computer) && (isIn(x.Name, c.Folder) || isIn(x.As, c.Folder)) }) {
			return x.tooOld()
		}
	}
	return nil
}

// tooOld is what a person reads then.
func (x move) tooOld() error {
	return refusal{http.StatusConflict, fmt.Sprintf("Nothing was changed: a folder gets another name on %s now. Try it again in a moment. If that does not help, update Workmate on %s.", x.By, x.By)}
}

func (x move) reaches(folder string) bool {
	return rights.Within(strings.ToLower(x.To), strings.ToLower(folder))
}

// anyOn says no while a computer holds a folder. A command that comes from elsewhere can be
// about each folder there, whatever place it names.
func (m *moves) anyOn(computer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.holds(), func(x move) bool { return x.Computer == computer }) {
		return errMovingThere
	}
	return nil
}

// named says it for what is kept by the name of a folder, so for all computers that have it. What
// is about the folder on one of them is for at.
func (m *moves) named(folder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.namedLocked(folder)
}

func (m *moves) namedLocked(folder string) error {
	for _, x := range m.holds() {
		if x.renames() && (isIn(x.Name, folder) || isIn(x.As, folder)) {
			return errMoving
		}
	}
	return nil
}

// since says it for a shared file, also if its folder went away while the file was sent.
func (m *moves) since(f wire.File) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.all, func(x move) bool { return !x.Held && x.renames() && x.At >= f.At && isIn(x.Name, f.Folder) }) {
		return refusal{http.StatusConflict, "This folder got another place just now. Add the file again."}
	}
	return m.namedLocked(f.Folder)
}

// begin holds a folder while it is looked at, unless one that is held is in its way.
func (m *moves) begin(x move) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.over[x.ID] {
		return refusal{http.StatusConflict, "this was let go already"}
	}
	cross := func(is func(a, b string) bool, a, b string) bool { return is(a, b) || is(b, a) }
	for _, y := range m.holds() {
		for _, p := range [][2]string{{x.From, y.From}, {x.From, y.To}, {x.To, y.From}, {x.To, y.To}} {
			if x.Computer == y.Computer && cross(rights.Within, p[0], p[1]) {
				return errMoving
			}
		}
		for _, p := range [][2]string{{x.Name, y.Name}, {x.Name, y.As}, {x.As, y.Name}, {x.As, y.As}} {
			if x.renames() && y.renames() && cross(isIn, p[0], p[1]) { // what goes along with one would not with the other
				return errMovingName
			}
		}
	}
	m.asks = &x
	return nil
}

func (m *moves) looked() {
	m.mu.Lock()
	m.asks = nil
	m.mu.Unlock()
}

// renames reports whether what goes by name has to follow. Two folders at other places can
// have the same name, and so can one with other capitals.
func (x move) renames() bool { return x.Name != x.As }

// ruled gives the path by which these folders of a computer have a place in one that it holds,
// whichever of its two names it is called by. That is the old one, until the new ones are here.
func (m *moves) ruled(computer string, list []wire.Folder, path string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.holds() {
		if x.Computer != computer {
			continue
		} else if x.Going && slices.ContainsFunc(list, func(f wire.Folder) bool { return rights.Within(x.To, f.Path) }) {
			path = rights.Rebase(x.From, x.To, path)
		} else {
			path = rights.Rebase(x.To, x.From, path)
		}
	}
	return path
}

func isIn(folder, name string) bool {
	_, is := inName(folder, name)
	return is
}

// moveFolder takes a word of an app about a folder of its own computer. There is no other
// way: a page, a phone and an agent have none.
func (s *Server) moveFolder(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.MoveAsk
	if !read(w, r, 2<<20, &q) {
		return
	}
	if q.Do == wire.MoveLook { // it waits for others, so not with the turn
		x, err := s.about(c, q)
		if err != nil {
			refuse(w, err)
			return
		}
		out := wire.Moving{Move: x.Move, InWay: s.inWay(x), Stays: s.stays(x)}
		out.Joins, out.JoinedBy = s.joins(x)
		all := append(slices.Clone(x.Others), out.JoinedBy...)
		s.askOthers(r.Context(), all)
		last := s.cuts.lastFor(c.id)
		out.Last = &last
		out.Others, out.JoinedBy = all[:len(x.Others):len(x.Others)], all[len(x.Others):]
		reply(w, out)
		return
	}
	if store.Named(q.ID) != q.ID && (q.Do != wire.MoveLetGo || q.ID != "") {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	s.moves.turn.Lock()
	out, err := s.moveWord(c, q)
	if err == nil { // with the turn: what is taken away while a folder is held is in it
		last := s.cuts.lastFor(c.id)
		out.Last = &last
	}
	s.moves.turn.Unlock()
	if err != nil || !out.Held { // what waited can go on, also while a hold that is refused was looked at
		s.lookLimits(c.id)
		s.tellHeld(c.id)
	}
	if err != nil {
		refuse(w, err)
		return
	}
	reply(w, out)
}

// moveWord does it, with the turn held.
func (s *Server) moveWord(c caller, q wire.MoveAsk) (wire.Moving, error) {
	none := wire.Moving{}
	if !s.devices.has(c.id) { // it was removed just now, and nobody would let go what it holds
		return none, refusal{http.StatusForbidden, "this computer is not linked any more"}
	}
	again := q.Was != "" && q.Was != c.id && !s.devices.has(q.Was) // it was removed, and came back under a new ID
	if again {
		if err := s.inherits(q.Was, c.id, q.Cut); err != nil {
			return none, err
		}
	}
	x, known := s.moves.get(q.ID)
	if known && again && !x.Held && x.Computer == q.Was {
		x.Computer = c.id
		if err := s.moves.put(x); err != nil {
			return none, err
		}
	}
	if known && x.Computer != c.id {
		return none, refusal{http.StatusForbidden, "this folder is of another computer"}
	}
	if known && !x.Held { // the reply got lost
		return wire.Moving{Move: x.Move, Done: true}, nil
	}
	switch q.Do {
	case wire.MoveHold:
		if known && (x.From != q.From || x.To != q.To) {
			return none, refusal{http.StatusConflict, "this ID is of another move"}
		} else if !known {
			var err error
			if x, err = s.about(c, q); err != nil {
				return none, err
			}
			// First it holds, and then it looks. So nothing begins in between.
			if err := s.moves.begin(x); err != nil {
				return none, err
			}
			defer s.moves.looked()
			if in := s.inWay(x); len(in) > 0 {
				return wire.Moving{Move: x.Move, InWay: in}, nil
			}
			x.Along, x.Others = s.along(x), s.others(x) // another one can have come just before it was held
			x.Held, x.Cut = true, s.cuts.lastFor(c.id)
			if err := s.moves.put(x); err != nil {
				return none, err
			}
			s.pushState()
		}
		out := wire.Moving{Move: x.Move, Cut: x.Cut, Stays: s.stays(x)}
		out.Joins, out.JoinedBy = s.joins(x)
		return out, nil
	case wire.MoveLetGo:
		if known && x.Going {
			return none, refusal{http.StatusConflict, "this folder is at its new place already"}
		}
		if err := s.moves.letGo(c.id, q.ID); err != nil {
			return none, err
		}
		s.pushState()
		return none, nil
	case wire.MoveDone:
		if !known {
			return none, refusal{http.StatusConflict, "this folder is not held"}
		}
		if q.Folders == nil {
			return none, refusal{http.StatusBadRequest, "say which folders are linked now"}
		}
		if !x.Going {
			x.Going, x.At, x.Along, x.Others, x.Had = true, time.Now().UnixMilli(), s.along(x), s.others(x), s.hadThere(x)
		}
		x.Linked, x.Missing, x.Left = []string{}, q.Missing, q.Left
		for _, f := range q.Folders {
			x.Linked = append(x.Linked, f.Path)
		}
		if err := s.moves.put(x); err != nil {
			return none, err
		}
		x, err := s.carry(x, q.Folders)
		return wire.Moving{Move: x.Move, Done: true}, err
	}
	return none, refusal{http.StatusBadRequest, "unreadable request"}
}

// about works out what a move is, by the linked folders as they are before it.
func (s *Server) about(c caller, q wire.MoveAsk) (move, error) {
	x := move{Move: wire.Move{ID: q.ID, Computer: c.id, From: q.From, To: q.To, At: time.Now().UnixMilli(), Back: q.Back}, By: c.name, Knows: q.Knows}
	bad := func(why string) (move, error) { return x, refusal{http.StatusBadRequest, why} }
	l := s.linkOf(c.id)
	if l == nil {
		return x, refusal{http.StatusConflict, "this computer is not reachable"}
	}
	s.mu.Lock()
	list := l.hello.Rights
	s.mu.Unlock()
	switch {
	case list == nil:
		return x, refusal{http.StatusConflict, s.tooOld(l)}
	case len(q.From) > 4000 || len(q.To) > 4000 || !rights.Within(q.From, q.From) || !rights.Within(q.To, q.To) || q.From == q.To:
		return bad("unreadable request")
	case rights.Within(q.From, q.To) != rights.Within(q.To, q.From):
		return bad("a folder cannot go in itself, or take the place of one around it")
	case rights.Around(list, q.From) == nil || s.ofApart(l, q.From):
		return bad("this folder is not in one that Workmate may work in")
	}
	if x.Name, x.As = rights.Name(list, q.From), rights.Name(list, q.To); x.Name == "" || x.As == "" {
		return bad("a whole disk stays where it is")
	}
	y, known := s.moves.get(q.Back)
	if known = known && !y.Held && y.Computer == c.id; known {
		x.Stay = y.Had
	}
	if x.Along, x.Others = s.along(x), s.others(x); q.Back != "" && !known && len(x.Others) > 0 {
		return x, refusal{http.StatusConflict, "the server does not know any more what went along with this folder then, and another folder has this name too. Give the folder its old name yourself"}
	}
	return x, nil
}

// hadThere looks at what is under the new name of a move, just before all that is under the old one
// goes there too.
func (s *Server) hadThere(x move) *had {
	if !x.renames() {
		return nil
	}
	out, notes, starts, list := &had{Keys: map[string]bool{}, Names: map[string]string{}}, s.notes.titles(), s.starts.list(), s.files.all()
	for _, n := range notes {
		if rest, in := inName(x.As, n.Folder); in {
			key := noteKey(n, rest)
			out.Keys[key] = slices.ContainsFunc(notes, func(y wire.Note) bool {
				rest, in := inName(x.Name, y.Folder)
				return in && noteKey(y, rest) == key
			})
		}
	}
	for name := range starts {
		if rest, in := inName(x.As, name); in {
			_, both := starts[x.Name+rest]
			out.Keys[startKey(rest)] = both
		}
	}
	for _, f := range list {
		if isIn(x.As, f.Folder) {
			out.Keys[fileKey(f.ID)] = false
		}
	}
	if len(out.Keys) == 0 {
		return nil
	}
	for _, f := range list {
		if isIn(x.Name, f.Folder) {
			out.Names[f.ID] = f.Name
		}
	}
	return out
}

// along counts what the server keeps by the name of a folder, with the folders in it. If
// the name stays, that stays too, and so does what was there before one that is put back.
func (s *Server) along(x move) (out wire.Along) {
	if !x.renames() {
		return out
	}
	stays := func(key string) bool { is, _ := x.Stay.has(key); return is }
	for _, n := range s.notes.titles() {
		if rest, in := inName(x.Name, n.Folder); !in || stays(noteKey(n, rest)) {
			continue
		}
		switch n.Kind {
		case wire.Instructions:
			out.Instructions++
		case wire.Skill:
			out.Skills++
		case wire.MemoryNote:
			out.Memory++
		}
	}
	for _, f := range s.files.all() {
		if isIn(x.Name, f.Folder) && !stays(fileKey(f.ID)) {
			out.Files++
		}
	}
	for folder := range s.starts.list() {
		if rest, in := inName(x.Name, folder); in && !stays(startKey(rest)) {
			out.Starts++
		}
	}
	return out
}

// stays lists what does not go back with a folder that gets its old name again: it was under the other
// name before the folder came there. What both had then goes back too.
func (s *Server) stays(x move) (out []wire.Stays) {
	add := func(kind, name, folder, key string) {
		if is, both := x.Stay.has(key); is && !both {
			out = append(out, wire.Stays{Kind: kind, Name: name, Folder: folder})
		}
	}
	for _, n := range s.notes.titles() {
		if rest, in := inName(x.Name, n.Folder); in {
			add(n.Kind, n.Name, n.Folder, noteKey(n, rest))
		}
	}
	for _, folder := range slices.Sorted(maps.Keys(s.starts.list())) {
		if rest, in := inName(x.Name, folder); in {
			add("start", "", folder, startKey(rest))
		}
	}
	for _, f := range s.files.all() {
		if isIn(x.Name, f.Folder) {
			add("file", f.Name, f.Folder, fileKey(f.ID))
		}
	}
	return out
}

// others lists the folders elsewhere with the name of this one, also on a computer that is
// off. That goes by the linked ones, so in a folder around it nobody knows it for sure.
func (s *Server) others(x move) (out []wire.HasToo) {
	if !x.renames() {
		return nil
	}
	for _, d := range s.devices.list() {
		if !d.Computer || d.Waiting {
			continue
		}
		linked, missing, _ := s.devices.places(d.ID)
		list := []wire.Folder{}
		for _, p := range linked {
			list = append(list, wire.Folder{Path: p})
		}
		add := func(path string, sure bool) {
			if d.ID == x.Computer && rights.Within(x.From, path) || slices.ContainsFunc(out, func(y wire.HasToo) bool { return y.Computer == d.ID && sameFolder(y.Path, path) }) {
				return
			}
			out = append(out, wire.HasToo{Computer: d.ID, Path: path, Sure: sure, Off: s.linkOf(d.ID) == nil})
		}
		for _, p := range linked {
			if rights.Name(list, p) == x.Name {
				add(p, !slices.Contains(missing, p))
			}
		}
		for _, p := range linked {
			if rest, in := inName(rights.Name(list, p), x.Name); in && rest != "" {
				if strings.Contains(p, `\`) {
					rest = strings.ReplaceAll(rest, "/", `\`)
				}
				add(strings.TrimRight(p, `/\`)+rest, false)
			}
		}
	}
	return out
}

// joins is the other way round: what is under the new name already, and who has that name.
func (s *Server) joins(x move) (wire.Along, []wire.HasToo) {
	x.From, x.Name, x.As = x.To, x.As, x.Name
	return s.along(x), s.others(x)
}

// askOthers asks the computers that are on whether such a folder is really there. Only a
// yes says something: a name in other capitals can be another folder there.
func (s *Server) askOthers(ctx context.Context, list []wire.HasToo) {
	ctx, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	var all sync.WaitGroup
	for i := range list {
		if x := &list[i]; !x.Sure && !x.Off {
			all.Go(func() {
				_, err := s.asksDisk(ctx, x.Computer, wire.Command{Type: wire.Look, Folder: x.Path})
				x.Sure = err == nil
			})
		}
	}
	all.Wait()
}

// inWay lists what has to end or change before a folder can go. Of what goes by the disk
// the app knows more.
func (s *Server) inWay(x move) (out []wire.InWay) {
	if s.heldFor(x.Computer) {
		out = append(out, wire.InWay{What: wire.WayUpdate})
	}
	for _, y := range s.store.Settled() {
		if y.Computer == x.Computer && (busy(y) || y.Compacting) && (rights.Within(x.From, y.Folder) || y.Place != wire.Sandbox && rights.Within(x.From, y.Dir)) {
			out = append(out, wire.InWay{What: wire.WaySession, ID: y.ID})
		}
	}
	s.arrivals.turn.Lock() // one that is being stored now has to be in the list
	for _, y := range s.arrivals.list() {
		if y.Computer == x.Computer && (rights.Within(x.From, y.Folder) || x.reaches(y.Folder)) {
			out = append(out, wire.InWay{What: wire.WayArrival, ID: y.ID})
		}
	}
	s.arrivals.turn.Unlock()
	for _, id := range s.farsOn(x.Computer) {
		out = append(out, wire.InWay{What: wire.WayFar, ID: id})
	}
	switch {
	case !x.renames():
	case isIn(x.Name, x.As) || isIn(x.As, x.Name): // what follows could not be told from what was there
		out = append(out, wire.InWay{What: wire.WayName, Folder: x.As})
	default:
		out = append(append(out, s.notes.clash(x.Name, x.As, x.Stay)...), s.starts.clash(x.Name, x.As, x.Stay)...)
	}
	return out
}

// carry lets all that the server has of a folder follow to its new place. The pages get
// that as one state. With folders it is the app that says it now; without, a server that
// started finishes it.
func (s *Server) carry(x move, folders []wire.Folder) (move, error) {
	s.reports.Lock() // always before latest
	defer s.reports.Unlock()
	s.latest.Lock()
	defer s.latest.Unlock()
	steps := []struct {
		name string
		do   func() error
	}{
		{"notes", func() error { return s.notes.move(x.Name, x.As, x.Stay, x.By, x.At) }},
		{"starts", func() error { return s.starts.move(x.Name, x.As, x.Stay) }},
		{"files", func() error { return s.files.move(x.Name, x.As, x.Stay) }},
		{"cuts", func() error {
			if list := s.cuts.forFolder(x.Move, x.Cut); len(list) > 0 {
				return s.cut(list...)
			}
			return nil
		}},
		{"folders", func() error {
			err := s.devices.linked(x.Computer, x.Linked)
			if x.Missing != nil {
				err = cmp.Or(err, s.devices.missing(x.Computer, x.Missing))
			}
			if x.Left != nil {
				err = cmp.Or(err, s.devices.leftOver(x.Computer, x.Left))
			}
			if errors.Is(err, errNoDevice) { // it was removed meanwhile
				err = nil
			}
			s.mu.Lock()
			if l := s.computers[x.Computer]; l != nil && folders != nil {
				l.hello.Rights, l.hello.Folders = folders, x.Linked
			}
			s.mu.Unlock()
			return err
		}},
		{"sessions", func() error { return s.moveSessions(x) }},
		{"end", func() error {
			x.Held, x.Going, x.Linked, x.Missing, x.Left, x.Stay = false, false, nil, nil, nil, nil
			return s.moves.put(x)
		}},
	}
	for i, step := range steps {
		if i < 4 && !x.renames() { // these go by name
			continue
		}
		err := step.do()
		if err == nil && s.moves.step != nil {
			err = s.moves.step(step.name)
		}
		if err != nil {
			return x, err
		}
	}
	s.push(sse("state", s.state()))
	return x, nil
}

// moveSessions gives the sessions of that computer their folder and own copy at the new
// place, also those that were put away. One that is there already changes nothing. It needs
// reports: one that waits is about a session as it was, and whether its supervisor may hear
// it goes by the folder.
func (s *Server) moveSessions(x move) error {
	for _, y := range s.store.List() {
		if y.Computer != x.Computer {
			continue
		}
		_, err := s.store.Move(y.ID, func(y wire.Session) *wire.Event {
			ev := wire.Event{ID: x.ID, Folder: rights.Rebase(x.From, x.To, y.Folder)}
			if y.Place != wire.Sandbox { // there it is a place in the sandbox
				ev.Detail = rights.Rebase(x.From, x.To, y.Dir)
			}
			if ev.Folder == y.Folder && (ev.Detail == "" || ev.Detail == y.Dir) {
				return nil
			}
			if to := coordinatorOf(ev.Folder); y.Role == wire.Coordinator && y.Title == coordinatorOf(y.Folder) && y.Title != to {
				ev.Text = to
			}
			return &ev
		})
		if err != nil && !errors.Is(err, store.ErrUnknown) { // that one was deleted just now
			return err
		}
	}
	for i := range s.held {
		if y := &s.held[i].work; y.Computer == x.Computer {
			y.Folder = rights.Rebase(x.From, x.To, y.Folder)
		}
	}
	return nil
}

// endMoves is for a computer that is removed, so that nobody waits for its app. A folder that
// is at its new place is finished. For one that was only held nobody knows whether it got
// there: all that the server has stays under the old name, where it was.
func (s *Server) endMoves(computer string) {
	s.moves.turn.Lock()
	defer s.moves.turn.Unlock()
	if err := s.moves.letGo(computer, ""); err != nil {
		log.Printf("storage: %v", err)
	}
	s.finishMoves(computer)
}

// freeMoves is endMoves at the start, for what is only held by a computer that is not linked any
// more. The server before this one stopped just after that was removed.
func (s *Server) freeMoves() {
	for _, x := range s.moves.shown() {
		if x.Held && !s.devices.has(x.Computer) {
			if err := s.moves.letGo(x.Computer, ""); err != nil {
				log.Printf("storage: %v", err)
			}
		}
	}
}

// finishMoves does what was begun: at the start by a server before this one, or for one
// computer. If that fails, the folder stays held, and the app says once more that it is done,
// or the next start does it.
func (s *Server) finishMoves(computer string) {
	s.moves.mu.Lock()
	all := slices.Clone(s.moves.all)
	s.moves.mu.Unlock()
	for _, x := range all {
		if x.Going && (computer == "" || x.Computer == computer) {
			if _, err := s.carry(x, nil); err != nil {
				log.Printf("a folder that got another place waits: %v", err)
			}
		}
	}
}
