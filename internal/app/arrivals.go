package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// An arrival is a start of a session of which the folder is still to come: see
// wire.Arrival. The server keeps the start and says what to do. Whether that may be is
// decided here, by the rules of this computer, and here is written down what is about to
// be made before it is. So whatever breaks off, the same command goes on from there, and
// nothing comes twice. Nothing begins without a command.

// arrivals is what the app keeps of them. The task and its files are not in it.
type arrivals struct {
	path string

	mu    sync.Mutex
	own   string // what the server calls this computer
	since int64  // when it was linked, as the server says, or 0
	all   map[string]arrival
	runs  map[string]*arriving

	telling sync.Mutex            // held while the server hears of one
	at      func(id, what string) // of a test: it can end the work there
}

type arrival struct {
	ID     string   `json:"id"`
	N      int64    `json:"n"`
	Do     string   `json:"do,omitempty"`
	Folder string   `json:"folder,omitempty"`
	Get    wire.Get `json:"get"`
	Phone  bool     `json:"phone,omitempty"`

	Commit string `json:"commit,omitempty"` // the empty first one of a new repository
	Branch string `json:"branch,omitempty"`
	Print  string `json:"print,omitempty"` // of that repository as it was made
	Asks   bool   `json:"asks,omitempty"`  // GitHub was asked to make it, and nobody knows the answer

	Makes   string        `json:"makes,omitempty"` // what it is about to make
	Made    wire.Made     `json:"made"`
	Step    string        `json:"step,omitempty"`
	Problem *wire.Trouble `json:"problem,omitempty"`
	There   bool          `json:"there,omitempty"`

	Word *word     `json:"word,omitempty"`
	Said time.Time `json:"said,omitzero"`  // that word
	Idle bool      `json:"idle,omitempty"` // a word without a command, when the server last named all
}

// arriving is the work on one, at most one at a time for each.
type arriving struct {
	n      int64
	leaves bool
	repo   string // that it is about, in small letters
	stop   context.CancelFunc
	done   chan struct{}
}

// word is the yes of a person in the window of this computer, for one arrival with this
// number, and nothing else than what the question showed.
type word struct {
	ID       string `json:"id"`
	N        int64  `json:"n"`
	Computer string `json:"computer"`
	Folder   string `json:"folder"`
	Repo     string `json:"repo"`
	New      bool   `json:"new"`
	Public   bool   `json:"public"`
	outgoing
}

// outgoing is what the question has to say of a new folder before a person says so.
type outgoing struct {
	Local string `json:"local"` // the folder around it, if that does not go to GitHub
	Push  string `json:"push"`  // what an agent there may do at most
	Merge bool   `json:"merge"` // that was approved for good before, for this repository
}

const (
	makesFolder = "folder"
	makesGone   = "gone" // it is taken away again
)

func (s *arrivals) open(path string) error {
	s.path, s.all, s.runs = path, map[string]arrival{}, map[string]*arriving{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal(b, &s.all)
}

func (s *arrivals) get(id string) arrival {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all[id]
}

// change writes down how one is now. If that cannot be, it stays as it was.
func (s *arrivals) change(id string, f func(x *arrival)) (arrival, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	was, known := s.all[id]
	x := was
	x.ID = id
	f(&x)
	s.all[id] = x
	err := s.save()
	if err != nil && !known {
		delete(s.all, id)
	} else if err != nil {
		s.all[id] = was
	}
	return s.all[id], err
}

// save is for who holds mu.
func (s *arrivals) save() error {
	b, err := json.Marshal(s.all)
	if err != nil {
		return err
	}
	return store.WriteFile(s.path, b)
}

func (s *arrivals) forget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	was, known := s.all[id]
	if !known {
		return nil
	}
	delete(s.all, id)
	if err := s.save(); err != nil {
		s.all[id] = was
		return err
	}
	return nil
}

func (s *arrivals) reached(id, what string) {
	if s.at != nil {
		s.at(id, what)
	}
}

// trouble is why an arrival does not go on.
type trouble struct{ wire.Trouble }

func (t *trouble) Error() string { return t.Text }

func wrong(kind, text string) error { return &trouble{wire.Trouble{Kind: kind, Text: text}} }

// ---- What the server asks ----

// dropped is what the app asks of itself, for one that the server does not know any more.
const dropArrival = "drop"

// arrive takes a command about one arrival. An older one than the last does nothing. The
// same one again tells how it is, or goes on after a new start of the app.
func (a *App) arrive(q wire.Arriving) {
	s := &a.comes
	leaves := slices.Contains([]string{wire.ArriveLeave, wire.ArriveOver, dropArrival}, q.Do)
	if store.Named(q.ID) != q.ID || !leaves && !slices.Contains([]string{wire.ArriveGet, wire.ArriveBare, wire.ArriveStop}, q.Do) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x, was := s.all[q.ID], s.runs[q.ID]
	last := x.N
	if was != nil {
		last = max(last, was.n)
	}
	if !leaves && q.N <= last && (q.N < last || was != nil || x.Problem != nil || x.There) {
		if q.N == last {
			a.untilOver(func(ctx context.Context) { a.tellArrival(ctx, q.ID) })
		}
		return
	}
	r, before := &arriving{n: q.N, leaves: leaves, done: make(chan struct{})}, []chan struct{}{}
	if was != nil {
		was.stop()
		before = append(before, was.done)
	}
	for _, other := range s.runs { // what goes away can have the place of this one
		if other.leaves && !leaves {
			before = append(before, other.done)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	r.stop = stop
	if a.untilOver(func(quit context.Context) {
		defer context.AfterFunc(quit, stop)()
		defer func() {
			s.mu.Lock()
			if s.runs[q.ID] == r {
				delete(s.runs, q.ID)
			}
			s.mu.Unlock()
			stop()
			close(r.done)
		}()
		for _, done := range before {
			<-done
		}
		if ctx.Err() == nil && quit.Err() == nil {
			a.arriveNow(ctx, r, q)
		}
	}) {
		s.runs[q.ID] = r
	}
}

// untilOver does something beside the rest, and ends it with the app. The app waits for it.
func (a *App) untilOver(f func(ctx context.Context)) bool {
	ctx, ended, err := a.untilQuit(context.Background())
	if err != nil {
		return false
	}
	go func() {
		defer ended()
		f(ctx)
	}()
	return true
}

// arrivalsNamed hears of which arrivals the server knows. What is kept of any other one is
// of no use. A person can have said yes just before the server gets the start itself, so a
// word alone goes one time later.
func (a *App) arrivalsNamed(names []string) {
	s, drop := &a.comes, []string{}
	s.mu.Lock()
	for id, x := range maps.Clone(s.all) {
		known := slices.Contains(names, id)
		if !known && (x.N > 0 || x.Idle) {
			drop = append(drop, id)
		} else if x.Idle == known {
			x.Idle = !known && x.N == 0
			s.all[id] = x
		}
	}
	s.save() // else a word stays one time longer
	s.mu.Unlock()
	for _, id := range drop {
		a.arrive(wire.Arriving{ID: id, Do: dropArrival})
	}
}

// arriveNow does it. Only one at a time is here for an arrival.
func (a *App) arriveNow(ctx context.Context, r *arriving, q wire.Arriving) {
	s := &a.comes
	x := s.get(q.ID)
	if r.leaves {
		cleaned := q.Do == wire.ArriveLeave && a.leaves(ctx, x) || q.Do != wire.ArriveLeave && a.sweep(x)
		if !cleaned || s.forget(q.ID) != nil { // the server says it again when the app connects
			return
		}
		if q.Do == wire.ArriveLeave {
			a.tellArrived(ctx, wire.Arrived{ID: q.ID, Left: true})
		}
		return
	}
	if x.N > 0 && (x.Folder != q.Folder || x.Get != q.Get) { // another choice first leaves the old one
		a.leaves(ctx, x)
		x = arrival{Word: x.Word}
	}
	x, err := s.change(q.ID, func(y *arrival) {
		*y = arrival{ID: q.ID, N: q.N, Do: q.Do, Folder: q.Folder, Get: q.Get, Phone: q.Phone, Commit: x.Commit, Branch: x.Branch, Print: x.Print, Asks: x.Asks, Makes: x.Makes, Made: x.Made, Word: y.Word, Said: y.Said}
	})
	if err == nil {
		switch q.Do {
		case wire.ArriveStop:
			err = wrong(wire.TroubleStopped, "It was stopped.")
		default:
			err = a.gets(ctx, r, x)
		}
	}
	if err != nil && ctx.Err() != nil {
		return // the app ends, or a person says something else; that goes on from here
	}
	end := func(x *arrival) {
		x.N, x.Step, x.Problem, x.There = q.N, "", nil, err == nil
		if x.Word != nil && x.Word.N <= x.N {
			x.Word = nil
		}
		if err != nil {
			t := a.troubleOf(err)
			x.Problem = &t
		}
	}
	if _, bad := s.change(q.ID, end); bad != nil { // then it is only told
		s.mu.Lock()
		x := s.all[q.ID]
		x.ID = q.ID
		end(&x)
		s.all[q.ID] = x
		s.mu.Unlock()
	}
	a.tellArrival(ctx, q.ID)
}

// nowDoes tells what happens now.
func (a *App) nowDoes(ctx context.Context, id, step string) (arrival, error) {
	x, err := a.comes.change(id, func(x *arrival) { x.Step = step })
	if err == nil {
		a.tellArrival(ctx, id)
		a.comes.reached(id, step)
	}
	return x, err
}

// tellArrival tells the server how one is now. Of two at the same time the last one tells
// the newest. If it does not arrive, the app connects anew: then the server asks again.
func (a *App) tellArrival(ctx context.Context, id string) {
	s := &a.comes
	s.telling.Lock()
	defer s.telling.Unlock()
	x := s.get(id)
	if x.N == 0 {
		return
	}
	if x.There {
		a.tellFolders(ctx) // the server looks at the rules there
	}
	a.tellArrived(ctx, wire.Arrived{ID: id, N: x.N, Step: x.Step, Made: x.Made, Problem: x.Problem, There: x.There})
}

func (a *App) tellArrived(ctx context.Context, x wire.Arrived) {
	b, err := json.Marshal(x)
	if err != nil || a.LinkState() != Linked {
		return
	}
	if a.post(ctx, "/api/app/arrival", b) != nil && ctx.Err() == nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.relink()
	}
}

// ---- Whether it may be ----

// letsOut tells what a new folder for a repository lets go to GitHub, if it is linked.
func (a *App) letsOut(folder, repo string) (q outgoing, err error) {
	if err := a.newPlace(folder); err != nil {
		return q, err
	}
	if err := goodRepoName(repo); err != nil {
		return q, err
	}
	list := a.Config().Folders
	up := rights.Outer(list, folder)
	if up == nil {
		return q, errors.New("this folder is not in one that Workmate may work in")
	}
	if err := ruled(list, folder, true); err != nil { // one of this name can be its own, from the last try
		return q, err
	}
	if rights.Held(up) {
		q.Local = up.Path
	}
	q.Push, q.Merge = wire.No, rights.Lands(list, repo)
	for id := range up.Who {
		r := rights.Of(up, id)
		if l := rights.Least(r.Push, rights.Least(r.Write, wire.Yes)); r.Use != wire.No && rights.Least(q.Push, l) == q.Push {
			q.Push = l
		}
	}
	return q, nil
}

// covers reports whether what is so now is no more than what a person said yes to.
func (q outgoing) covers(now outgoing) bool {
	return q.Local == now.Local && (now.Local == "" || rights.Least(q.Push, now.Push) == now.Push && (q.Merge || !now.Merge))
}

func (a *App) newPlace(folder string) error {
	if !filepath.IsAbs(folder) || filepath.Clean(folder) != folder || filepath.Dir(folder) == folder {
		return errors.New("give the whole path of a new folder")
	}
	return nil
}

// yesFor keeps the yes of the window for one arrival. It has to say what is so now, so
// that nobody says yes to an old question.
func (a *App) yesFor(w word) error {
	if store.Named(w.ID) != w.ID || w.N < 1 || w.Public && !w.New {
		return errors.New("unreadable request")
	}
	now, err := a.letsOut(w.Folder, w.Repo)
	if err != nil {
		return err
	}
	if w.Local != now.Local || now.Local != "" && w.outgoing != now {
		return errors.New("this changed in the meantime; read the question again")
	}
	s := &a.comes
	s.mu.Lock()
	own, last := s.own, s.all[w.ID].N
	if r := s.runs[w.ID]; r != nil {
		last = max(last, r.n)
	}
	waits := []arrival{}
	for _, x := range s.all {
		if x.N == 0 && x.ID != w.ID {
			waits = append(waits, x)
		}
	}
	s.mu.Unlock()
	if own == "" || w.Computer != own {
		return errors.New("this is about another computer; do it in the window there")
	} else if w.N <= last {
		return errors.New("this start changed in the meantime")
	}
	if len(waits) >= wire.MostArrivals { // of starts that never came
		oldest := slices.MinFunc(waits, func(a, b arrival) int { return cmp.Compare(a.Said.UnixNano(), b.Said.UnixNano()) })
		if err := s.forget(oldest.ID); err != nil {
			return err
		}
	}
	_, err = s.change(w.ID, func(x *arrival) { x.Word, x.Said, x.Idle = &w, time.Now(), false })
	return err
}

// ruled refuses a place that has rules already. Those can be of a folder that is gone, and
// would count for the new one: it could be open without a word of anybody. With own the
// rules of exactly this name can be those of the arrival itself.
func ruled(list []wire.Folder, folder string, own bool) error {
	for _, path := range rights.Named(list, folder) {
		if !own || path != folder {
			return wrong(wire.TroublePlace, "There are rules for "+path+" already, of another folder or of one that is gone. Choose another name.")
		}
	}
	return nil
}

// mayArrive says why an arrival may not be, by the rules as they are now. A person with a
// phone can only ask what gives nothing away: that is said here, whatever the server
// does. All else needs the word of the window, for exactly this.
func (a *App) mayArrive(x arrival) error {
	cfg := a.Config()
	up := rights.Outer(cfg.Folders, x.Folder)
	if up == nil {
		return wrong(wire.TroublePlace, "This folder is not in one that Workmate may work in.")
	}
	if err := ruled(cfg.Folders, x.Folder, x.madeFolder()); err != nil {
		return err
	}
	held, name := rights.Held(up), filepath.Base(up.Path)
	switch {
	case x.Phone && held:
		return wrong(wire.TroubleShut, name+" is not linked to GitHub, and what is in it stays on "+cfg.Name+". A linked folder in it can only be made in the Workmate window on "+cfg.Name+". You can choose another folder.")
	case x.Phone && x.Get.Public:
		return wrong(wire.TroubleWindow, "A repository that everybody can see can only be made in the Workmate window on "+cfg.Name+".")
	case x.Phone:
		return nil
	}
	now, err := a.letsOut(x.Folder, x.Get.Repo)
	if err != nil {
		return err
	}
	a.comes.mu.Lock()
	own := a.comes.own
	a.comes.mu.Unlock()
	w := x.Word
	switch {
	case w == nil || w.ID != x.ID || w.N != x.N || own != "" && w.Computer != own || w.Folder != x.Folder || w.Repo != x.Get.Repo || w.New != x.Get.New || w.Public != x.Get.Public:
		return wrong(wire.TroubleWindow, "Nobody said yes to this in the Workmate window on "+cfg.Name+". Try again there.")
	case held && w.Local == "":
		return wrong(wire.TroubleShut, name+" was unlinked from GitHub in the meantime, so this folder stays unlinked too.")
	case !w.covers(now):
		return wrong(wire.TroubleWindow, "What may go to GitHub from there changed since the question, so this folder stays closed. Try again in the Workmate window on "+cfg.Name+", and read the question again.")
	}
	return nil
}

// ---- Getting a repository that is there ----

func (a *App) gets(ctx context.Context, r *arriving, x arrival) error {
	repo, path := x.Get.Repo, x.Folder
	if err := errors.Join(a.newPlace(path), goodRepoName(repo)); err != nil {
		return wrong(wire.TroublePlace, err.Error())
	}
	if err := a.settleOpened(ctx, path); err != nil { // there can be rules of one that is gone
		return err
	}
	if x.Do == wire.ArriveBare {
		if !x.Get.New {
			return errors.New("only a new repository can go on without GitHub")
		}
		if err := a.claim(path, sending{Step: stepCommit}); err != nil {
			return err
		}
		defer a.letGoOf(path, nil)
		return a.withoutHub(ctx, x)
	}
	if a.isThere(ctx, x) { // it broke off after the last step, or was stopped then
		_, err := a.comes.change(x.ID, func(x *arrival) {
			x.Makes, x.Made = "", wire.Made{Folder: true, Repo: x.Get.New, Sent: x.Get.New, Linked: true}
		})
		return err
	}
	if err := a.mayArrive(x); err != nil {
		return err
	}
	if err := a.onlyRun(r, repo); err != nil {
		return err
	}
	a.opt.GitHub.Again() // a person can have signed in since the last time
	if err := a.claim(path, sending{Repo: repo, Step: stepLink}); err != nil {
		return err
	}
	defer a.letGoOf(path, nil)
	if x.Get.New {
		return a.makesNew(ctx, x)
	}
	return a.fetches(ctx, x)
}

// onlyRun takes care that no two get the same repository at the same time.
func (a *App) onlyRun(r *arriving, repo string) error {
	s := &a.comes
	s.mu.Lock()
	defer s.mu.Unlock()
	name := strings.ToLower(repo)
	for _, other := range s.runs {
		if other != r && other.repo == name {
			return wrong(wire.TroubleHere, repo+" is on its way already.")
		}
	}
	r.repo = name
	return nil
}

// isThere reports whether the folder of an arrival was made and opened already: it is
// open now, and leads to its repository.
func (a *App) isThere(ctx context.Context, x arrival) bool {
	list := a.Config().Folders
	up, f := rights.Outer(list, x.Folder), rights.Find(list, x.Folder)
	switch {
	case !x.madeFolder(), up == nil, ruled(list, x.Folder, true) != nil:
		return false
	case rights.Held(up) && (f == nil || !rights.IsOnly(f) || !strings.EqualFold(f.OnlyFor, x.Get.Repo)), rights.Local(list, x.Folder):
		return false
	}
	return a.leadsThere(ctx, x)
}

// madeFolder reports whether what is at its place can be of this arrival.
func (x arrival) madeFolder() bool { return x.Made.Folder || x.Makes != "" }

func (a *App) leadsThere(ctx context.Context, x arrival) bool {
	repo, err := a.leadsTo(ctx, a.Config().Folders, x.Folder)
	return err == nil && strings.EqualFold(repo, x.Get.Repo)
}

// fetches gets a repository aside, gives it its place once all is looked at again, and in
// an unlinked folder opens it as the very last step.
func (a *App) fetches(ctx context.Context, x arrival) error {
	x, err := a.nowDoes(ctx, x.ID, wire.StepGet)
	if err != nil {
		return err
	}
	if ours := x.madeFolder() && a.leadsThere(ctx, x); !ours {
		if err := errors.Join(a.nowhereElse(ctx, x), a.placeFree(x)); err != nil {
			return err
		}
		if _, found, err := a.opt.GitHub.Find(ctx, x.Get.Repo); err != nil {
			return err
		} else if !found {
			return wrong(wire.TroubleMissing, notFoundText(x.Get.Repo))
		}
		if err := a.fetchOne(ctx, x); err != nil {
			return err
		}
	}
	if _, err := a.comes.change(x.ID, func(x *arrival) { x.Makes, x.Made.Folder = "", true }); err != nil {
		return err
	}
	// In a linked folder it follows that one, and is linked by that.
	if x, err = a.nowDoes(ctx, x.ID, wire.StepLink); err != nil {
		return err
	}
	own := func() error { // it got none here, so they are of a person
		if len(rights.Named(a.Config().Folders, x.Folder)) > 0 {
			return wrong(wire.TroubleShut, x.Folder+" has rules of its own by now, so it stays as it is. You can link it on its page, in the Workmate window on "+a.Config().Name+".")
		}
		return nil
	}
	if err := own(); err != nil {
		return err
	}
	if rights.Held(rights.Outer(a.Config().Folders, x.Folder)) {
		if err := a.openFor(x.Folder, x.Get.Repo, x.Folder+": got from "+x.Get.Repo+" on GitHub", func() error { return cmp.Or(a.lastLook(ctx, x), own()) }); err != nil {
			return err
		}
	}
	a.comes.reached(x.ID, "opened")
	_, err = a.comes.change(x.ID, func(x *arrival) { x.Made.Linked = true })
	return err
}

// lastLook is for who holds a.setup, so that nobody changes a rule in between.
func (a *App) lastLook(ctx context.Context, x arrival) error {
	if ctx.Err() != nil { // it was stopped
		return ctx.Err()
	}
	if err := a.mayArrive(a.comes.get(x.ID)); err != nil {
		return err
	}
	if err := a.stillOpen(x.Folder); err != nil {
		return wrong(wire.TroubleShut, err.Error()+".")
	}
	return nil
}

// placeFree says why the place of an arrival cannot have it, if it cannot.
func (a *App) placeFree(x arrival) error {
	_, err := a.canHold(filepath.Dir(x.Folder), filepath.Base(x.Folder))
	switch {
	case errors.Is(err, errTaken):
		return errTaken
	case err != nil:
		return wrong(wire.TroublePlace, err.Error())
	}
	return ruled(a.Config().Folders, x.Folder, x.madeFolder())
}

// nowhereElse says where a repository is already, so that no second folder comes.
func (a *App) nowhereElse(ctx context.Context, x arrival) error {
	here, coming, _ := a.whereRepos(ctx)
	name := strings.ToLower(x.Get.Repo)
	at, ok := here[name]
	switch {
	case !ok:
		return nil
	case coming[name]:
		return wrong(wire.TroubleHere, x.Get.Repo+" is on its way to "+at+" already.")
	}
	return &trouble{wire.Trouble{Kind: wire.TroubleHere, Text: x.Get.Repo + " is in Workmate already, in " + at + ".", At: at}}
}

func (x arrival) aside(what string) string {
	return git.Aside(filepath.Dir(x.Folder), what+"-"+x.ID)
}

// fetchOne gets it, and gives it its place.
func (a *App) fetchOne(ctx context.Context, x arrival) error {
	select {
	case a.repos.room <- struct{}{}:
		defer func() { <-a.repos.room }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ready := x.aside("ready")
	if err := git.Away(ready); err != nil {
		return err
	}
	defer git.Away(ready)
	url, token := a.opt.GitHub.Access(ctx, x.Get.Repo)
	if err := git.Clone(ctx, url, x.aside("clone"), ready, token); err != nil {
		return &gitBroke{x.Get.Repo, wire.TroubleBroke, "Getting " + x.Get.Repo + " broke off. ", err}
	}
	a.comes.reached(x.ID, "ready")
	if err := a.nowhereElse(ctx, x); err != nil { // it can have taken hours
		return err
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	if err := errors.Join(a.lastLook(ctx, x), a.placeFree(x)); err != nil {
		return err
	}
	return a.takesPlace(x, ready)
}

// takesPlace gives what is made its name. The caller holds a.setup.
func (a *App) takesPlace(x arrival, from string) error {
	if _, err := a.comes.change(x.ID, func(x *arrival) { x.Makes = makesFolder }); err != nil {
		return err
	}
	if err := a.keep(func(c *Config) { c.madeByPhone(x.Folder, x.Phone) }); err != nil {
		return err
	}
	a.comes.reached(x.ID, "before the place")
	if err := git.Move(from, x.Folder); err != nil {
		a.comes.change(x.ID, func(x *arrival) { x.Makes = "" })
		return err
	}
	a.comes.reached(x.ID, "at the place")
	return nil
}

// ---- Making a new one ----

// makesNew makes the folder with an empty first commit, the repository on GitHub, and
// sends that commit there. The folder is closed from before it is there until the last
// step, and trying again goes on from what is there.
func (a *App) makesNew(ctx context.Context, x arrival) error {
	owner, name, _ := strings.Cut(x.Get.Repo, "/")
	if !github.GoodName(owner, name) {
		return wrong(wire.TroublePlace, "A name on GitHub has 1 to 100 letters, digits, dots, - or _, and does not end in .git.")
	}
	x, err := a.newFolder(ctx, x, func() error { return a.nowhereElse(ctx, x) }, func() error { return a.lastLook(ctx, x) })
	if err != nil {
		return err
	}
	g := git.Goes{Git: true, Commit: x.Commit, Branch: x.Branch}
	r, there, err := a.target(ctx, x.Get.Repo, g)
	if err == nil && there {
		err = seenBy(x.Get.Repo, r, x.Get.Public)
	}
	if err != nil {
		return err
	}
	asked := false // now, and not in a time before of which the answer was lost
	q := Publish{Path: x.Folder, Owner: owner, Name: name, Public: x.Get.Public, may: func() error { return a.lastLook(ctx, x) }, saw: func(what string) (err error) {
		a.comes.reached(x.ID, "before "+what)
		switch what {
		case stepCreate:
			if _, err = a.nowDoes(ctx, x.ID, wire.StepCreate); err == nil {
				_, err = a.comes.change(x.ID, func(x *arrival) { asked, x.Asks = !x.Asks, true })
			}
		case sawCreated:
			_, err = a.comes.change(x.ID, func(x *arrival) { x.Asks, x.Made.Repo = false, true })
		case stepSend:
			_, err = a.nowDoes(ctx, x.ID, wire.StepSend)
		case sawSent:
			if _, err = a.comes.change(x.ID, func(x *arrival) { x.Made.Sent = true }); err == nil {
				_, err = a.nowDoes(ctx, x.ID, wire.StepLink)
			}
		}
		return err
	}}
	if err := a.sendIt(ctx, q, x.Get.Repo, there, g); err != nil {
		if asked && saysNo(err) {
			a.comes.change(x.ID, func(x *arrival) { x.Asks = false })
		}
		return err
	}
	a.comes.reached(x.ID, "opened")
	_, err = a.comes.change(x.ID, func(x *arrival) { x.Made.Linked = true })
	return err
}

// saysNo reports whether GitHub surely made no repository.
func saysNo(err error) bool {
	return errors.Is(err, github.ErrExists) || errors.Is(err, github.ErrNotAllowed) || errors.Is(err, github.ErrNoSignIn) || errors.As(err, new(*github.Limited)) || errors.As(err, new(*github.SignOn))
}

// newFolder makes the folder of a new repository, or takes the one that is there from the
// time before. It is made aside, and gets rules of its own that keep it closed before it
// gets its name. first is looked at before that, and may at the last moment.
func (a *App) newFolder(ctx context.Context, x arrival, first, may func() error) (arrival, error) {
	x, err := a.nowDoes(ctx, x.ID, wire.StepFolder)
	if err != nil {
		return x, err
	}
	if !a.isOurs(ctx, x) {
		if err := errors.Join(first(), a.placeFree(x)); err != nil {
			a.setup.Lock()
			defer a.setup.Unlock()
			return x, errors.Join(err, a.neverCame(x))
		}
		if err := a.makeFolder(ctx, x, may); err != nil {
			return x, err
		}
	}
	return a.comes.change(x.ID, func(x *arrival) { x.Makes, x.Made.Folder = "", true })
}

// isOurs reports whether the folder at the place is the one that was made for this.
func (a *App) isOurs(ctx context.Context, x arrival) bool {
	if real, err := a.linkable(x.Folder); !x.madeFolder() || x.Commit == "" || err != nil || real != x.Folder || !isRepo(x.Folder) {
		return false
	}
	id, err := git.Commit(ctx, x.Folder, x.Commit)
	return err == nil && id == x.Commit
}

// neverCame takes back the rules for a folder that never got its place. A repository that
// is there can be the one that was made, also if git cannot say so now: that stays closed.
// The caller holds a.setup.
func (a *App) neverCame(x arrival) error {
	if x.Makes != makesFolder || isRepo(x.Folder) {
		return nil
	}
	if err := a.goesAlong(x.Folder, x.Folder+": was not made, so it has no rules for that any more"); err != nil {
		return err
	}
	_, err := a.comes.change(x.ID, func(x *arrival) { x.Makes = "" })
	return err
}

func (a *App) makeFolder(ctx context.Context, x arrival, may func() error) error {
	made, temp := x.aside("new"), x.aside("begin")
	if err := git.Plain(made); err != nil {
		return err
	}
	if err := errors.Join(git.Away(made), os.MkdirAll(made, 0o755)); err != nil {
		return err
	}
	defer git.Away(made)
	defer git.Away(temp)
	sorts := git.Sorts{Built: isBuilt, Closed: func(string) string { return "" }}
	g, err := git.Look(ctx, made, a.opt.Dir, sorts)
	if err != nil {
		return err
	}
	commit, branch, err := git.Begin(ctx, made, temp, g.Mark, nil, sorts)
	if err != nil {
		return err
	}
	print, err := git.Print(made)
	if err != nil {
		return err
	}
	a.comes.reached(x.ID, "ready")
	a.setup.Lock()
	defer a.setup.Unlock()
	if err := errors.Join(may(), a.placeFree(x)); err != nil {
		return err
	}
	x, err = a.comes.change(x.ID, func(x *arrival) {
		x.Makes, x.Made.Folder, x.Commit, x.Branch, x.Print = makesFolder, false, commit, branch, print
	})
	if err != nil {
		return err
	}
	if err := a.keep(func(c *Config) { c.madeByPhone(x.Folder, x.Phone) }); err != nil {
		return err
	}
	cfg := a.Config()
	if err := a.replace(cfg.Name, "", rights.Shut(cfg.Folders, x.Folder, a.setting()), []string{x.Folder + ": is made for a new repository, and stays on this computer until that is there"}); err != nil {
		return err
	}
	a.comes.reached(x.ID, "before the place")
	if err := git.Move(made, x.Folder); err != nil {
		return errors.Join(err, a.neverCame(x))
	}
	a.comes.reached(x.ID, "at the place")
	return nil
}

// goesAlong lets a folder follow the one around it again, if nobody changed another rule
// of it. The caller holds a.setup.
func (a *App) goesAlong(path, text string) error {
	cfg := a.Config()
	now := rights.Clone(cfg.Folders)
	f, up := rights.Find(now, path), rights.Outer(now, path)
	if f == nil || up == nil {
		return nil
	}
	f.Local = up.Local
	return a.replace(cfg.Name, "", rights.Follow(now, path, a.setting()), []string{text})
}

// withoutHub gives only the new folder. If its repository is on GitHub, or nobody knows
// whether it is, the folder stays closed: the work that comes in it was never shown to
// anybody. Else it is as any other new folder. That gives nothing away, so it needs no yes.
func (a *App) withoutHub(ctx context.Context, x arrival) error {
	may := func() error { return ctx.Err() }
	x, err := a.newFolder(ctx, x, may, may)
	if err != nil {
		return err
	}
	a.setup.Lock()
	defer a.setup.Unlock()
	if x.Made.Repo || x.Asks {
		cfg := a.Config()
		err = a.replace(cfg.Name, "", rights.Shut(cfg.Folders, x.Folder, a.setting()), []string{x.Folder + ": stays on this computer, without " + x.Get.Repo})
	} else {
		err = a.goesAlong(x.Folder, x.Folder+": goes on without GitHub")
	}
	if err == nil {
		_, err = a.comes.change(x.ID, func(x *arrival) { x.Made.Linked = false })
	}
	return err
}

// ---- Leaving one ----

const staysHere = ": stays, and is not linked to GitHub, because there can be something in it that Workmate did not make"

// leaves is for one that a person threw away, or chose another one for. A folder that was
// made for it goes only if nobody did anything in it: it holds the empty first commit and
// nothing else, and its hooks, settings and all else in .git are as they were made. All
// else stays: a clone, and what is on GitHub. A folder that was not opened stays closed,
// and the history says that it stays. It gives false if nobody can look now.
func (a *App) leaves(ctx context.Context, x arrival) bool {
	if !a.sweep(x) {
		return false
	}
	if !x.Get.New || !x.madeFolder() {
		return true
	}
	if a.claim(x.Folder, sending{Repo: x.Get.Repo, Step: stepLink}) != nil {
		return false
	}
	defer a.letGoOf(x.Folder, nil)
	defer a.holdClone(x.Folder)()
	a.setup.Lock()
	defer a.setup.Unlock()
	stays := func() bool {
		if ctx.Err() != nil || x.Made.Linked {
			return ctx.Err() == nil
		}
		cfg := a.Config()
		return a.writeHistory(time.Now().UnixMilli(), cfg, cfg.Name, "", []string{x.Folder + staysHere}) == nil
	}
	gone := x.aside("gone")
	if err := git.Plain(gone); err != nil {
		log.Printf("a folder that was made for a start that is thrown away stays for now: %v", err)
		return false
	}
	if _, err := os.Lstat(gone); errors.Is(err, fs.ErrNotExist) { // else it broke off here
		if _, err := os.Lstat(x.Folder); err == nil && (a.worksIn(x.Folder) || !git.Untouched(ctx, x.Folder, x.Print) || git.Move(x.Folder, gone) != nil) {
			return stays()
		}
		a.comes.reached(x.ID, "aside")
	}
	if _, err := os.Lstat(gone); err == nil {
		// Nobody comes at it any more, so what is so now stays so.
		if x.Makes != makesGone && !git.Untouched(ctx, gone, x.Print) {
			return git.Move(gone, x.Folder) != nil || stays()
		}
		if _, err := a.comes.change(x.ID, func(x *arrival) { x.Makes = makesGone }); err != nil || git.Away(gone) != nil {
			return false
		}
	}
	if _, err := os.Lstat(x.Folder); !errors.Is(err, fs.ErrNotExist) { // something else came there
		return true
	}
	cfg := a.Config()
	if rights.Find(cfg.Folders, x.Folder) != nil {
		now, _, err := rights.Apply(cfg.Folders, wire.Change{Folder: x.Folder, What: wire.Link, To: wire.No})
		if err == nil {
			err = a.replace(cfg.Name, "", rights.Fill(now, a.setting()), []string{x.Folder + ": was made for a start that is thrown away, and is gone"})
		}
		return err == nil
	}
	return true
}

// worksIn reports whether a session has its work in a folder.
func (a *App) worksIn(path string) bool {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for _, w := range a.works.all {
		if within(path, w.Folder) {
			return true
		}
	}
	return false
}

// sweep takes away what was made aside. It gives false if nobody can look now.
func (a *App) sweep(x arrival) bool {
	if x.Folder == "" || a.newPlace(x.Folder) != nil {
		return true
	}
	if _, err := os.Lstat(filepath.Dir(x.Folder)); err != nil {
		up := rights.Outer(a.Config().Folders, x.Folder)
		_, away := wentAway(up, x.Folder)
		return up == nil || !away
	}
	ok := true
	for _, what := range []string{"clone", "ready", "new", "begin"} {
		ok = git.Away(x.aside(what)) == nil && ok
	}
	return ok
}

// ---- What went wrong ----

// gitBroke is what git says of a repository there.
type gitBroke struct {
	repo, kind, text string // the kind, if nothing else is known
	err              error
}

func (g *gitBroke) Error() string { return g.err.Error() }
func (g *gitBroke) Unwrap() error { return g.err }

// troubleOf tells a person what went wrong, with a word for its kind.
func (a *App) troubleOf(err error) wire.Trouble {
	name := a.Config().Name
	var (
		known   *trouble
		broke   *gitBroke
		bad     *git.BadName
		limited *github.Limited
		signOn  *github.SignOn
		is      = func(kind, text string) wire.Trouble { return wire.Trouble{Kind: kind, Text: text} }
	)
	errors.As(err, &broke)
	switch {
	case errors.As(err, &known):
		return known.Trouble
	case errors.Is(err, github.ErrExists):
		return is(wire.TroubleExists, err.Error())
	case errors.Is(err, github.ErrNotAllowed):
		return is(wire.TroubleRefused, err.Error())
	case errors.Is(err, github.ErrNoSignIn):
		return is(wire.TroubleSignIn, "There is no sign-in to GitHub that works on "+name+". Run gh auth login there, and try again.")
	case errors.As(err, &limited):
		t := is(wire.TroubleLimit, plainHub(err))
		if !limited.Until.IsZero() {
			t.Until = limited.Until.UnixMilli()
		}
		return t
	case errors.As(err, &signOn):
		return is(wire.TroubleSignOn, plainHub(err))
	case errors.Is(err, github.ErrUnreachable):
		return is(wire.TroubleOffline, plainHub(err))
	case errors.Is(err, errTaken), errors.Is(err, git.ErrTaken):
		return is(wire.TroubleTaken, "There is something else at the place of the new folder, and Workmate does not write over it.")
	case errors.Is(err, git.ErrFull), store.Full(err):
		return is(wire.TroubleFull, "The disk of "+name+" is full. Make room, and try again.")
	case errors.As(err, &bad):
		return is(wire.TroubleName, broke.repo+" holds a file name that "+name+" cannot have: "+bad.Name)
	case broke == nil:
		return is(wire.TroubleOther, err.Error())
	case errors.Is(err, git.ErrStill):
		return is(broke.kind, broke.text+"The connection stood still, so it was ended.")
	case noNet.MatchString(broke.Error()):
		return is(wire.TroubleOffline, broke.text+"GitHub cannot be reached now.")
	case notSeen.MatchString(broke.Error()):
		return is(wire.TroubleMissing, notFoundText(broke.repo))
	}
	return is(broke.kind, broke.text+plainGit(context.Background(), broke.repo, broke.err))
}
