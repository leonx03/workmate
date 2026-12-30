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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// arrivals are the starts of sessions of which the folder is still to come. They are no
// sessions, so nothing that goes over those has them: no tool of an agent, no report, no
// limit. Nothing here goes by time, because the task of a person is in it.
//
// One goes on until the app says that the folder is there, or what went wrong. Then the
// server makes the session itself, with the same ID, so no page has to be open.
type arrivals struct {
	path string
	turn sync.Mutex // held for one word about an arrival, from the first look until all of it is stored

	mu   sync.Mutex // for what follows; taken after turn
	all  []arrival
	left map[string]string // thrown away, and the computer still has to clean up: that computer, by ID
	over map[string]bool   // thrown away since this start, so that a press that comes late makes no new one
}

type arrival struct {
	wire.Arrival
	Do    string `json:"do"` // the last word for the app
	Phone bool   `json:"phone,omitempty"`
	Ready bool   `json:"ready,omitempty"` // the folder is there, so only the session has to start

	By      string      `json:"by"`
	At      int64       `json:"at"`
	Text    string      `json:"text"`
	Files   []wire.File `json:"files,omitempty"`
	Account string      `json:"account"`
	Model   string      `json:"model"`
	Effort  string      `json:"effort"`
	Place   string      `json:"place"`
	Role    string      `json:"role,omitempty"`
}

// onDisk is how that is written down.
type onDisk struct {
	All  []arrival         `json:"all"`
	Left map[string]string `json:"left,omitempty"`
}

func openArrivals(path string) (*arrivals, error) {
	a := &arrivals{path: path, left: map[string]string{}, over: map[string]bool{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	} else if err != nil {
		return nil, err
	}
	var x onDisk
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, err
	}
	a.all = x.All
	maps.Copy(a.left, x.Left)
	return a, nil
}

// settle takes away what has its session already: the server can have stopped just
// after it made that.
func (a *arrivals) settle(has func(id string) bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	all := slices.DeleteFunc(slices.Clone(a.all), func(x arrival) bool { return has(x.ID) })
	if len(all) == len(a.all) {
		return nil
	}
	return a.save(all, a.left)
}

// save writes a new list down, and then it counts. The caller holds mu.
func (a *arrivals) save(all []arrival, left map[string]string) error {
	b, err := json.Marshal(onDisk{all, left})
	if err == nil {
		err = store.WriteFile(a.path, b)
	}
	if err == nil {
		a.all, a.left = all, left
	}
	return err
}

func (a *arrivals) get(id string) (arrival, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := slices.IndexFunc(a.all, func(x arrival) bool { return x.ID == id }); i >= 0 {
		return a.all[i], true
	}
	return arrival{}, false
}

func (a *arrivals) list() []arrival {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.all)
}

// shown is what all pages get.
func (a *arrivals) shown() (out []wire.Arrival) {
	for _, x := range a.list() {
		out = append(out, x.Arrival)
	}
	return out
}

// put adds an arrival, or stores how it is now.
func (a *arrivals) put(x arrival) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	all := slices.Clone(a.all)
	if i := slices.IndexFunc(all, func(y arrival) bool { return y.ID == x.ID }); i >= 0 {
		all[i] = x
	} else {
		all = append(all, x)
	}
	return a.save(all, a.left)
}

// take removes one that is over. With a computer, that one still has to clean up.
func (a *arrivals) take(id, computer string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	left := maps.Clone(a.left)
	if computer != "" {
		left[id] = computer
	}
	err := a.save(slices.DeleteFunc(slices.Clone(a.all), func(x arrival) bool { return x.ID == id }), left)
	if err == nil {
		a.over[id] = true
	}
	return err
}

// cleaned takes away the ID of one that its computer cleaned up. Without an ID it is
// about all of a computer that is not linked any more.
func (a *arrivals) cleaned(id, computer string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	left := maps.Clone(a.left)
	maps.DeleteFunc(left, func(k, v string) bool { return v == computer && (id == "" || id == k) })
	if len(left) == len(a.left) {
		return nil
	}
	return a.save(a.all, left)
}

func (a *arrivals) gone(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, left := a.left[id]
	return left || a.over[id]
}

// toClean lists what a computer still has to clean up.
func (a *arrivals) toClean(computer string) (out []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, c := range a.left {
		if c == computer {
			out = append(out, id)
		}
	}
	return out
}

// ---- What a person asks ----

// pressed is what a page sends: what a new session gets, and the repository.
type pressed struct {
	ID, Computer, Folder, Account, Model, Effort, Place, Text, Role string
	Files                                                           []string // that the device brought, or that the arrival has already
	Get                                                             wire.Get
}

var ownerAndName = regexp.MustCompile(`^[\w.-]{1,100}/[\w.-]{1,100}$`)

// mayArrive says why somebody may not have a say about the arrivals of a computer: a
// phone may, and the window of that computer. An agent could be using a browser on a
// computer with agents, and an app only speaks for its own computer.
func mayArrive(c caller, computer string) error {
	switch {
	case !c.mayApprove && !c.isComputer:
		return refusal{http.StatusForbidden, "on a computer that runs agents, use the Workmate window"}
	case c.isComputer && c.id != computer:
		return refusal{http.StatusForbidden, "only the window of that computer can do this, or a phone"}
	}
	return nil
}

// ruled refuses a place that has rules already, also under a name in other capitals: they
// would count for the new folder. With own those of exactly this name can be of the
// arrival itself. The app decides it once more.
func (s *Server) ruled(l *link, folder string, own bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range rights.Named(l.hello.Rights, folder) {
		if !own || path != folder {
			return refusal{http.StatusBadRequest, "There are rules for " + path + " already, of another folder or of one that is gone. Choose another name."}
		}
	}
	return nil
}

// inWindow says why only a person in the window of a computer can ask for this, if that
// is so. The app decides it once more, by its own rules.
func (s *Server) inWindow(l *link, folder string, get wire.Get) error {
	on := s.called(l.id)
	if get.Public {
		return refusal{http.StatusForbidden, "A repository that everybody can see can only be made in the Workmate window on " + on + "."}
	}
	s.mu.Lock()
	up := rights.Outer(l.hello.Rights, folder)
	s.mu.Unlock()
	if !rights.Held(up) {
		return nil
	}
	at := strings.TrimRight(up.Path, `/\`)
	return refusal{http.StatusForbidden, at[strings.LastIndexAny(at, `/\`)+1:] + " is not linked to GitHub, and what is in it stays on " + on + ". A linked folder in it can only be made in the Workmate window on " + on + ". You can choose another folder."}
}

// needsWindow is inWindow for one that failed, which can be on a computer that is off.
func (s *Server) needsWindow(x arrival) bool {
	l := s.linkOf(x.Computer)
	return !x.Ready && !x.Bare && (x.Get.Public || l != nil && s.inWindow(l, x.Folder, x.Get) != nil)
}

// otherArrival is a refusal that names the arrival that is in the way.
type otherArrival struct{ id, why string }

func (o otherArrival) Error() string { return o.why }

// refuseArrival answers with why, and with the way to the arrival that was first.
func refuseArrival(w http.ResponseWriter, err error) {
	var o otherArrival
	if errors.As(err, &o) {
		w.Header().Set("X-Workmate-Arrival", o.id)
		http.Error(w, o.why, http.StatusConflict)
		return
	}
	refuse(w, err)
}

// fits makes the checks of a new session for an arrival, and fills in what a person
// chose. It gives the files that it does not have yet. Nothing changes here.
func (s *Server) fits(c caller, x *arrival, q pressed) (add []wire.File, err error) {
	bad := func(why string) ([]wire.File, error) { return nil, refusal{http.StatusBadRequest, why} }
	l := s.linkOf(x.Computer)
	switch {
	case strings.TrimSpace(q.Text) == "" && len(q.Files) == 0:
		return bad("the message is empty")
	case q.Role == wire.Coordinator:
		return bad("a coordinator starts in a folder that is there")
	case q.Role != "" && q.Role != wire.Lead:
		return bad("unknown role")
	case len(q.Files) > wire.MostAdded:
		return bad(fmt.Sprintf("too many files; at most %d in one message", wire.MostAdded))
	case l == nil:
		return nil, refusal{http.StatusConflict, "this computer is not reachable"}
	case !s.gets(l):
		return nil, refusal{http.StatusConflict, s.tooOld(l)}
	}
	if x.Place, err = s.place(l, x.Folder, q.Place); err != nil {
		return bad(err.Error())
	}
	acc, _, err := s.forNew(l, x.Folder, x.Place, q.Account, q.Model, false)
	if err != nil {
		return nil, err
	}
	fresh := []string{}
	all := []wire.File{}
	for i, id := range q.Files {
		if f, ok := s.added.get(id); ok && f.Session == x.ID && !slices.Contains(q.Files[:i], id) {
			all = append(all, f)
		} else {
			fresh = append(fresh, id)
		}
	}
	if add, err = s.added.waiting(c.id, fresh); err != nil {
		return bad(err.Error())
	}
	if all = append(all, add...); len(all) > 0 {
		if err := s.takes(l, acc, q.Model, all); err != nil {
			return nil, err
		}
	}
	inorder.SortStable(all, func(a, b wire.File) int {
		return slices.Index(q.Files, a.ID) - slices.Index(q.Files, b.ID)
	})
	x.Text, x.Account, x.Model, x.Effort, x.Role = q.Text, q.Account, q.Model, q.Effort, q.Role
	line, _, _ := strings.Cut(strings.TrimSpace(q.Text), "\n") // all pages see this, and not the rest
	x.Files, x.Title = inMessage(all), titleOf(line, all)
	return add, nil
}

// chooses takes the folder and the repository of a choice, if they can be one.
func (s *Server) chooses(c caller, x *arrival, q pressed) error {
	bad := func(why string) error { return refusal{http.StatusBadRequest, why} }
	if !ownerAndName.MatchString(q.Get.Repo) || q.Get.Public && !q.Get.New {
		return bad("give a repository on GitHub, as owner/name")
	}
	l := s.linkOf(x.Computer)
	if l == nil {
		return refusal{http.StatusConflict, "this computer is not reachable"}
	}
	s.mu.Lock()
	up := rights.Outer(l.hello.Rights, q.Folder)
	s.mu.Unlock()
	if up == nil {
		return bad("this folder is not in one that Workmate may work in")
	}
	if err := s.moves.at(l.id, q.Folder); err != nil {
		return err
	}
	if err := s.ruled(l, q.Folder, q.Folder == x.Folder); err != nil {
		return err
	}
	if !c.isComputer {
		if err := s.inWindow(l, q.Folder, q.Get); err != nil {
			return err
		}
	}
	for _, y := range s.arrivals.list() {
		if y.ID == x.ID || y.Computer != x.Computer {
			continue
		}
		if sameFolder(y.Folder, q.Folder) {
			return otherArrival{y.ID, "this folder is on its way already, for " + y.Get.Repo}
		} else if strings.EqualFold(y.Get.Repo, q.Get.Repo) {
			return otherArrival{y.ID, y.Get.Repo + " is on its way already"}
		}
	}
	x.Folder, x.Get = q.Folder, q.Get
	return nil
}

// sameFolder also takes two names for one that only differ in capitals: on some systems
// that is one folder.
func sameFolder(a, b string) bool {
	return rights.Within(strings.ToLower(a), strings.ToLower(b)) && rights.Within(strings.ToLower(b), strings.ToLower(a))
}

// arrive takes the press on "Get it and start" or "Create and start". From then on the
// server keeps the start. The same press again gives the same one.
func (s *Server) arrive(w http.ResponseWriter, r *http.Request, c caller) {
	var q pressed
	if !read(w, r, maxMessage, &q) {
		return
	}
	if err := mayArrive(c, q.Computer); err != nil {
		refuse(w, err)
		return
	}
	if store.Named(q.ID) != q.ID {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	s.arrivals.turn.Lock()
	defer s.arrivals.turn.Unlock()
	if s.arrivedBefore(w, q.ID) {
		return
	}
	if s.arrivals.gone(q.ID) {
		http.Error(w, "this start was thrown away", http.StatusConflict)
		return
	}
	x := arrival{Arrival: wire.Arrival{ID: q.ID, N: 1, Computer: q.Computer}, Do: wire.ArriveGet, Phone: !c.isComputer, By: c.name, At: time.Now().UnixMilli()}
	err := s.chooses(c, &x, q)
	if err == nil && len(s.arrivals.list()) >= wire.MostArrivals {
		err = refusal{http.StatusConflict, fmt.Sprintf("%d starts wait for their folder already. Let one of them go on, or throw one away first.", wire.MostArrivals)}
	}
	var add []wire.File
	if err == nil {
		add, err = s.fits(c, &x, q)
	}
	if err == nil {
		err = s.keepArrival(c, x, add)
	}
	if err != nil {
		refuseArrival(w, err)
		return
	}
	s.passArrival(x)
	s.pushState()
	reply(w, map[string]any{"id": x.ID, "n": x.N})
}

// arrivedBefore answers a press for something that is there already: the arrival, or the
// session that came of it.
func (s *Server) arrivedBefore(w http.ResponseWriter, id string) bool {
	if _, err := s.store.Session(id); err == nil {
		reply(w, map[string]any{"id": id, "session": true})
		return true
	}
	if x, ok := s.arrivals.get(id); ok {
		reply(w, map[string]any{"id": id, "n": x.N})
		return true
	}
	return false
}

// keepArrival stores one with its new files. If that fails, the device still has them for
// the next press. Files that are not in it any more go last.
func (s *Server) keepArrival(c caller, x arrival, add []wire.File) error {
	if err := s.added.give(x.ID, add); err != nil {
		if errors.Is(err, errNoFile) {
			return refusal{http.StatusBadRequest, err.Error()}
		}
		return err
	}
	if err := s.arrivals.put(x); err != nil {
		if err := s.added.back(c.id, add); err != nil {
			log.Printf("storage: %v", err)
		}
		return err
	}
	if err := s.added.drop(func(f wire.File) bool {
		return f.Session == x.ID && !slices.ContainsFunc(x.Files, func(y wire.File) bool { return y.ID == f.ID })
	}); err != nil {
		log.Printf("storage: %v", err) // they go with the session
	}
	return nil
}

// ways are the words that count for an arrival now.
func (s *Server) ways(x arrival) []string {
	if x.Problem == nil {
		waits := s.reaches(x.Computer) == nil // that can be for long, or for good
		switch {
		case x.Ready && waits:
			return []string{wire.WayLeave}
		case x.Ready:
			return []string{}
		case waits:
			return []string{wire.WayStop, wire.WayLeave}
		}
		return []string{wire.WayStop}
	}
	out := []string{}
	kind := x.Problem.Kind
	if x.Ready {
		return []string{wire.WayAgain, wire.WayLeave}
	}
	if kind == wire.TroubleHere && x.Problem.At != "" {
		out = append(out, wire.WayThere)
	}
	if kind != wire.TroubleName && kind != wire.TroubleExists && kind != wire.TroubleRefused {
		out = append(out, wire.WayAgain)
	}
	out = append(out, wire.WayOther)
	if x.Get.New && !slices.Contains([]string{wire.TroubleTaken, wire.TroublePlace, wire.TroubleHere}, kind) {
		out = append(out, wire.WayBare)
	}
	return append(out, wire.WayLeave)
}

// oneArrival gives all of an arrival to a page that shows it.
func (s *Server) oneArrival(w http.ResponseWriter, r *http.Request, _ caller) {
	id := r.PathValue("id")
	x, ok := s.arrivals.get(id)
	if !ok {
		if !s.arrivedBefore(w, id) {
			http.Error(w, "this start is not there any more", http.StatusNotFound)
		}
		return
	}
	reply(w, wire.Waiting{Arrival: x.Arrival, By: x.By, At: x.At, Text: x.Text, Files: x.Files, Account: x.Account, Model: x.Model, Effort: x.Effort, Place: x.Place, Role: x.Role, Ways: s.ways(x), Window: s.needsWindow(x)})
}

// arrivalWord takes a word of a person for an arrival. It names the number that they saw,
// so of two devices the first one counts.
func (s *Server) arrivalWord(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct {
		N     int64
		Do    string
		Start *pressed // what is in the form now
	}
	if !read(w, r, maxMessage, &q) {
		return
	}
	id, at := r.PathValue("id"), "" // at is where the app says that another choice is already
	if x, ok := s.arrivals.get(id); ok && q.Do == wire.WayThere && q.N == x.N && mayArrive(c, x.Computer) == nil && s.choosesThere(x, q.Start) {
		var err error
		if at, err = s.placeOf(r.Context(), x, q.Start.Get.Repo); err != nil {
			refuse(w, err)
			return
		}
	}
	s.arrivals.turn.Lock() // not before: the app can take a while, and tells of arrivals meanwhile
	defer s.arrivals.turn.Unlock()
	x, ok := s.arrivals.get(id)
	if !ok {
		if err := mayArrive(c, c.id); err != nil {
			refuse(w, err)
		} else if !s.arrivedBefore(w, id) {
			http.Error(w, "this start is not there any more", http.StatusNotFound)
		}
		return
	}
	err := mayArrive(c, x.Computer)
	switch {
	case err != nil:
	case q.N != x.N:
		err = refusal{http.StatusConflict, "this start changed in the meantime"}
	case !slices.Contains([]string{wire.WayAgain, wire.WayOther, wire.WayThere, wire.WayBare, wire.WayStop, wire.WayLeave}, q.Do):
		err = refusal{http.StatusBadRequest, "unreadable request"}
	case at == "" && !slices.Contains(s.ways(x), q.Do):
		err = refusal{http.StatusConflict, "this cannot be done now"}
	case q.Do == wire.WayLeave:
		err = s.leaveArrival(x)
	case q.Do == wire.WayStop:
		err = s.stopArrival(x)
	default:
		err = s.nextWay(c, x, q.Do, at, q.Start)
	}
	if err != nil {
		refuseArrival(w, err)
		return
	}
	s.pushState()
	reply(w, map[string]any{"id": id, "n": q.N + 1})
}

// choosesThere reports whether Go there is about another choice, after something went wrong,
// and not about what the app said of this one.
func (s *Server) choosesThere(x arrival, form *pressed) bool {
	if form == nil || form.Get.Repo == "" || x.Problem == nil || x.Ready {
		return false
	}
	return !strings.EqualFold(form.Get.Repo, x.Get.Repo) || !slices.Contains(s.ways(x), wire.WayThere)
}

// placeOf asks the app in which folder it has a repository already. The page has no say in
// that. Nothing of the answer is kept but the folder, once the start goes there.
func (s *Server) placeOf(ctx context.Context, x arrival, repo string) (string, error) {
	no := func(why string) (string, error) { return "", refusal{http.StatusConflict, why} }
	l := s.linkOf(x.Computer)
	switch {
	case !ownerAndName.MatchString(repo):
		return "", refusal{http.StatusBadRequest, "give a repository on GitHub, as owner/name"}
	case l == nil:
		return no("this computer is not reachable")
	case !s.gets(l):
		return no(s.tooOld(l))
	}
	s.mu.Lock()
	up := rights.Outer(l.hello.Rights, x.Folder)
	s.mu.Unlock()
	if up == nil {
		return "", refusal{http.StatusBadRequest, "this folder is not in one that Workmate may work in"}
	}
	got, err := s.asksDisk(ctx, x.Computer, wire.Command{Type: wire.Repos, Folder: up.Path, Text: repo})
	if err != nil {
		return "", err
	}
	hub, name := cmp.Or(got.GitHub, &wire.GitHub{}), strings.ToLower(repo)
	switch at := hub.Here[name]; {
	case slices.Contains(hub.Coming, name):
		return no(repo + " is on its way already")
	case at == "" && hub.Problem != "":
		return no(hub.Problem)
	case at == "":
		return no(repo + " is not in Workmate there any more")
	case sameFolder(at, x.Folder):
		return no("that is the folder of this start itself")
	default:
		return at, nil
	}
}

// nextWay is what a person chooses after something went wrong. at is where to go for
// another choice that is there already.
func (s *Server) nextWay(c caller, x arrival, do, at string, form *pressed) error {
	another := at != ""
	if !another && x.Problem != nil {
		at = x.Problem.At
	}
	if form == nil {
		if do == wire.WayOther {
			return refusal{http.StatusBadRequest, "unreadable request"}
		}
		form = &pressed{Account: x.Account, Model: x.Model, Effort: x.Effort, Place: x.Place, Text: x.Text, Role: x.Role}
		for _, f := range x.Files {
			form.Files = append(form.Files, f.ID)
		}
	}
	x.N++
	x.Problem, x.Step, x.Phone = nil, "", !c.isComputer
	x.By, x.At = c.name, time.Now().UnixMilli()
	switch {
	case x.Ready:
	case do == wire.WayOther:
		if err := s.chooses(c, &x, *form); err != nil {
			return err
		}
		x.Do, x.Bare, x.Made = wire.ArriveGet, false, wire.Made{}
	case do == wire.WayThere:
		x.Folder, x.Ready, x.Made = at, true, wire.Made{}
		if another { // the app leaves the old choice, as it does for another one that it gets
			x.Do, x.Bare, x.Get = wire.ArriveLeave, false, wire.Get{Repo: form.Get.Repo}
		}
	case do == wire.WayBare:
		x.Do, x.Bare = wire.ArriveBare, true
	default:
		x.Do = wire.ArriveGet
		if x.Bare {
			x.Do = wire.ArriveBare
		} else if l := s.linkOf(x.Computer); l == nil { // fits says so
		} else if err := s.ruled(l, x.Folder, true); err != nil {
			return err
		} else if !c.isComputer && s.inWindow(l, x.Folder, x.Get) != nil {
			return refusal{http.StatusForbidden, "Do this in the Workmate window on " + s.called(x.Computer) + "."}
		}
	}
	add, err := s.fits(c, &x, *form)
	if err != nil {
		return err
	}
	if x.Ready {
		x.Step = wire.StepStart
	}
	if err := s.keepArrival(c, x, add); err != nil {
		return err
	}
	if x.Ready {
		if x.Do == wire.ArriveLeave {
			s.passArrival(x)
		}
		s.startArrived(x)
	} else {
		s.passArrival(x)
	}
	return nil
}

// stopArrival ends the step that an arrival is at. What is there by then, the app says.
// Without the computer it is stopped here, and that one hears it later.
func (s *Server) stopArrival(x arrival) error {
	x.N++
	x.Do, x.Step = wire.ArriveStop, wire.StepStop
	if s.reaches(x.Computer) == nil {
		x = x.stopped()
	}
	if err := s.arrivals.put(x); err != nil {
		return err
	}
	s.passArrival(x)
	return nil
}

func (x arrival) stopped() arrival {
	x.Step, x.Problem = "", &wire.Trouble{Kind: wire.TroubleStopped, Text: "It was stopped."}
	return x
}

// reaches gives the link of a computer that can go on with an arrival now. One that is
// off or removed cannot, and one with an older app does not know what that is.
func (s *Server) reaches(computer string) *link {
	if l := s.linkOf(computer); l != nil && s.gets(l) {
		return l
	}
	return nil
}

// leaveArrival throws one away: at once here, with its task and files, and its computer
// cleans up when it can. A repository on GitHub stays.
func (s *Server) leaveArrival(x arrival) error {
	computer := x.Computer
	if !s.devices.has(computer) {
		computer = ""
	}
	if err := s.arrivals.take(x.ID, computer); err != nil {
		return err
	}
	if err := s.added.drop(func(f wire.File) bool { return f.Session == x.ID }); err != nil {
		log.Printf("storage: %v", err) // the next start tries again
	}
	if l := s.reaches(x.Computer); l != nil {
		l.send(leaves(x.ID))
	}
	return nil
}

// ---- What the app hears and tells ----

func leaves(id string) wire.Command {
	return wire.Command{Type: wire.Arrive, Arrive: &wire.Arriving{ID: id, Do: wire.ArriveLeave}}
}

func (x arrival) command() wire.Command {
	return wire.Command{Type: wire.Arrive, Arrive: &wire.Arriving{ID: x.ID, N: x.N, Do: x.Do, Folder: x.Folder, Get: x.Get, Phone: x.Phone}}
}

// passArrival tells the computer what to do, if it is there. Else it hears that when it
// links.
func (s *Server) passArrival(x arrival) {
	if l := s.reaches(x.Computer); l != nil {
		l.send(x.command())
	}
}

// arrivalsOn is what a computer hears when it links: all that there is for it, what it
// has to clean up, and again what is on its way. Of what is there already only the
// session has to start.
func (s *Server) arrivalsOn(l *link) (out []wire.Command) {
	s.arrivals.turn.Lock()
	defer s.arrivals.turn.Unlock()
	if !s.gets(l) { // an older app was put back, which never says that it stopped one
		for _, x := range s.arrivals.list() {
			if x.Computer == l.id && !x.Ready && x.Do == wire.ArriveStop && x.Problem == nil {
				if err := s.arrivals.put(x.stopped()); err != nil {
					log.Printf("storage: %v", err)
				}
			}
		}
		return nil
	}
	names := wire.Command{Type: wire.Arrivals, Only: []string{}}
	for _, id := range s.arrivals.toClean(l.id) { // first, because another one can be for the same place
		names.Only = append(names.Only, id)
		out = append(out, leaves(id))
	}
	for _, x := range s.arrivals.list() {
		if x.Computer != l.id {
			continue
		}
		if names.Only = append(names.Only, x.ID); x.Ready {
			if x.Problem == nil {
				s.startArrived(x)
			}
		} else if x.Problem == nil || x.Do == wire.ArriveStop {
			out = append(out, x.command())
		}
	}
	return append([]wire.Command{names}, out...)
}

// arrived takes what the app tells of an arrival. Who asked something else in the
// meantime does not hear of the step before.
func (s *Server) arrived(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.Arrived
	if !read(w, r, 64<<10, &q) {
		return
	}
	defer w.WriteHeader(http.StatusNoContent)
	s.arrivals.turn.Lock()
	defer s.arrivals.turn.Unlock()
	if q.Left {
		if err := s.arrivals.cleaned(q.ID, c.id); err != nil {
			log.Printf("storage: %v", err) // it hears it again when it links
		}
		return
	}
	x, ok := s.arrivals.get(q.ID)
	stopped := x.Do == wire.ArriveStop
	if !ok || x.Computer != c.id || q.N != x.N || x.Ready || x.Problem != nil && !stopped {
		return
	}
	was := x
	x.Made = q.Made
	switch {
	case q.Problem != nil:
		p := *q.Problem
		p.Kind, p.Text = clip(p.Kind, 20), clip(p.Text, 1000)
		x.Step, x.Problem = "", &p
	case stopped:
	case q.There:
		x.Step, x.Ready = wire.StepStart, true
	default:
		x.Step = clip(q.Step, 20)
	}
	if was.Step == x.Step && was.Made == x.Made && was.Problem == nil && x.Problem == nil {
		return // it says it again after a break
	}
	if err := s.arrivals.put(x); err != nil {
		log.Printf("storage: %v", err) // the app says it again when it links
		return
	}
	if x.Ready {
		s.startArrived(x)
	}
	s.pushState()
}

// startArrived makes the session, now that the folder is there. All is looked at again:
// the account may not work there any more. Then the arrival waits, with its task. The
// session is stored first, and only then the arrival goes. The caller holds turn.
func (s *Server) startArrived(x arrival) {
	l := s.reaches(x.Computer)
	if l == nil {
		return // it goes on when that links
	}
	where, err := s.place(l, x.Folder, x.Place)
	var acc *wire.Account
	if err == nil {
		acc, _, err = s.forNew(l, x.Folder, where, x.Account, x.Model, false)
	}
	if err == nil && len(x.Files) > 0 {
		if err = s.stillThere(x.ID, x.Files); err == nil {
			err = s.takes(l, acc, x.Model, x.Files)
		}
	}
	if err == nil {
		_, err = s.newSession(l, wire.Session{ID: x.ID, Role: x.Role, Place: where, Computer: x.Computer, Folder: x.Folder, Account: x.Account, Model: x.Model, Effort: x.Effort}, acc.Kind, x.Text, x.By, x.Files)
	}
	if err != nil && acc == nil && s.stillLooks(l, x.Account) {
		return // it goes on when the app tells what it found
	}
	if err != nil && !errors.Is(err, store.ErrUnknown) { // that is a session that was deleted already
		x.Step, x.Problem = "", &wire.Trouble{Kind: wire.TroubleSession, Text: clip(whyNot(err), 1000)}
		if err := s.arrivals.put(x); err != nil {
			log.Printf("storage: %v", err)
		}
		return
	}
	cleans, last := "", wire.ArriveOver
	if x.Do == wire.ArriveLeave { // until the app says that it left the choice before this one
		cleans, last = x.Computer, wire.ArriveLeave
	}
	if err := s.arrivals.take(x.ID, cleans); err != nil {
		log.Printf("storage: %v", err) // the next start finds the session
	}
	l.send(wire.Command{Type: wire.Arrive, Arrive: &wire.Arriving{ID: x.ID, Do: last}})
}

// stillLooks reports whether an app that just started did not look yet at an account that
// can be the one for this choice. It links before it knows who is signed in.
func (s *Server) stillLooks(l *link, account string) bool {
	kind, chosen := strings.CutPrefix(account, auto)
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(l.hello.Accounts, func(a wire.Account) bool {
		return a.Unseen && (chosen && a.Kind == kind || a.ID == account)
	})
}

// startReady begins what waits for its session only, once there is news of the accounts.
func (s *Server) startReady(computer string) {
	s.arrivals.turn.Lock()
	defer s.arrivals.turn.Unlock()
	for _, x := range s.arrivals.list() {
		if x.Computer == computer && x.Ready && x.Problem == nil {
			s.startArrived(x)
			s.pushState()
		}
	}
}

// whyNot is why a session cannot start, for a person. What is wrong with the storage is
// in the log.
func whyNot(err error) string {
	var r refusal
	if errors.As(err, &r) || !errors.As(err, new(*os.PathError)) && !store.Full(err) {
		return err.Error()
	}
	log.Printf("storage: %v", err)
	if store.Full(err) {
		return "the disk with the data of Workmate is full; make room"
	}
	return "Workmate could not store this session"
}
