package server

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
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

// cuts is the list of narrowings, only ever added to. Each computer carries
// out those that it did not have yet, also when it was off.
type cuts struct {
	path    string
	sending sync.Mutex // held until all have it: a computer passes over a number below the last that it had
	mu      sync.Mutex
	all     []cut
}

type cut struct {
	wire.Cut
	From string `json:"from,omitempty"` // the computer that did it already
	Only string `json:"only,omitempty"` // the computer it is for, if not for all
}

func openCuts(path string) (*cuts, error) {
	c := &cuts{path: path}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var x cut
		if json.Unmarshal(sc.Bytes(), &x) == nil && x.N > 0 {
			c.all = append(c.all, x)
		}
	}
	return c, sc.Err()
}

// add numbers narrowings and keeps them: all of them, or none.
func (c *cuts) add(list []cut) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	last, lines := c.lastLocked(), []byte{}
	for i := range list {
		// The time, so that a number never comes back after a loss of data.
		last = max(time.Now().UnixMilli(), last+1)
		list[i].N = last
		b, err := json.Marshal(list[i])
		if err != nil {
			return err
		}
		// A line end in front, so that a line that was cut off spoils only itself.
		lines = append(append(append(lines, '\n'), b...), '\n')
	}
	f, err := store.OpenToWrite(c.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	was, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	_, err = f.Write(lines)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(err, os.Truncate(c.path, was.Size()))
	}
	c.all = append(c.all, list...)
	return nil
}

// forFolder lists what a computer got after a number about a folder that has another name
// now, under that name and for that computer alone. Else it could come there too late to
// find the folder.
func (c *cuts) forFolder(x wire.Move, after int64) (out []cut) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, y := range c.all {
		rest, in := inName(x.Name, y.Folder)
		if !in || y.N <= after || !y.goesTo(x.Computer) {
			continue
		}
		if y.Folder, y.Only, y.More = x.As+rest, x.Computer, 0; y.Path != "" {
			y.Path = rights.Rebase(x.From, x.To, y.Path)
		}
		y.From = ""
		out = append(out, y)
	}
	return out
}

// inherits gives a computer that was removed and let in again what was only for it as it was before,
// after the last one that it knows. Twice the same gives it once.
func (s *Server) inherits(was, now string, after int64) error {
	list := []cut{}
	s.cuts.mu.Lock()
	for i, x := range s.cuts.all {
		if x.Only != was || x.N <= after || x.From == now {
			continue
		}
		x.Only, x.From, x.More = now, "", 0
		if !slices.ContainsFunc(s.cuts.all[i+1:], func(y cut) bool { y.N = x.N; return y == x }) {
			list = append(list, x)
		}
	}
	s.cuts.mu.Unlock()
	if len(list) == 0 {
		return nil
	}
	return s.cut(list...)
}

// goesTo reports whether a computer has to carry it out.
func (x cut) goesTo(computer string) bool {
	return x.From != computer && (x.Only == "" || x.Only == computer)
}

// lastFor is the last number that a computer gets, or 0. By then it is on its way there.
func (c *cuts) lastFor(computer string) (n int64) {
	c.sending.Lock()
	defer c.sending.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range c.all {
		if x.goesTo(computer) {
			n = x.N
		}
	}
	return n
}

func (c *cuts) lastLocked() int64 {
	if len(c.all) == 0 {
		return 0
	}
	return c.all[len(c.all)-1].N
}

// after lists what a computer still has to do. One that never had any begins
// at the end: what was narrowed before it came does not count for it.
func (c *cuts) after(computer string, n *int64) []wire.Cut {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n == nil {
		return []wire.Cut{{N: c.lastLocked()}}
	}
	out := []wire.Cut{}
	for _, x := range c.all {
		if x.N > *n && x.goesTo(computer) {
			out = append(out, x.Cut)
		}
	}
	return out
}

// cut stores narrowings, all or none, and tells the computers that are on, in this order.
func (s *Server) cut(list ...cut) error {
	s.cuts.sending.Lock()
	defer s.cuts.sending.Unlock()
	if err := s.cuts.add(list); err != nil {
		return err
	}
	s.mu.Lock()
	links := map[string]*link{}
	for id, l := range s.computers {
		if l.hello.Rights != nil {
			links[id] = l
		}
	}
	s.mu.Unlock()
	for _, x := range list {
		for id, l := range links {
			if id == x.From || x.Only != "" && x.Only != id {
				continue
			}
			select {
			case <-l.stop: // it can have missed one, and nothing may arrive in front of that; it connects again
			default:
				l.send(wire.Command{Type: wire.Narrow, Cut: &x.Cut})
			}
		}
	}
	return nil
}

// cutFor writes a change by the names that it has on every computer.
func cutFor(by string, folders []wire.Folder, accounts []wire.Account, q wire.Change) (cut, error) {
	x := cut{Cut: wire.Cut{At: time.Now().UnixMilli(), By: by, Folder: rights.Name(folders, q.Folder), Model: q.Model, What: q.What, To: q.To, Repo: q.Repo, Allow: q.Allow}}
	if q.Account != "" {
		i := slices.IndexFunc(accounts, func(a wire.Account) bool { return a.ID == q.Account })
		if i < 0 {
			return x, errors.New("this account is not on that computer")
		}
		x.Kind, x.Account = accounts[i].Kind, accounts[i].Name
	}
	return x, nil
}

const (
	notFromHere = "a computer that runs agents cannot change the rights elsewhere; use a phone or the window of that computer"
	givesMore   = "this gives more rights, which is only possible in the Workmate window on that computer"
)

// narrow takes a right away from another device. Giving one is only possible
// on the computer itself, which also refuses it if this server would try.
func (s *Server) narrow(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, notFromHere, http.StatusForbidden)
		return
	}
	var q struct {
		Computer string
		wire.Change
	}
	if !read(w, r, 8<<10, &q) {
		return
	}
	switch q.What {
	case wire.Link, wire.Sandbox, wire.Direct, wire.VPN, wire.Repo, wire.Local:
		q.Account, q.Model = "", "" // these are about the folder
	}
	// No folder gets another name from here until it is kept. So it is about a folder that has its
	// name, or about one that is held: then the computer gets it by the old name, and once more by the
	// new one, see cuts.forFolder. It has to know it before anything begins there again.
	s.moves.turn.Lock()
	defer s.moves.turn.Unlock()
	l := s.linkOf(q.Computer)
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	folders, accounts := l.hello.Rights, l.hello.Accounts
	s.mu.Unlock()
	if err := s.moves.deaf(q.Computer, q.Folder); err != nil {
		refuse(w, err)
		return
	}
	q.Folder = s.moves.ruled(q.Computer, folders, q.Folder)
	next, wider, err := rights.Apply(folders, q.Change)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case wider || rights.ReadsMore(folders, next, ownModels(accounts)):
		http.Error(w, givesMore, http.StatusForbidden)
		return
	case rights.Same(folders, next):
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if q.What == wire.Link {
		for _, sum := range s.store.List() {
			if !sum.Apart && sum.Computer == q.Computer && (sum.State == wire.Running || sum.State == wire.Asking) && rights.Around(folders, sum.Folder) != nil && rights.Around(next, sum.Folder) == nil {
				http.Error(w, "a session is still at work in this folder; stop it first: "+sum.Title, http.StatusConflict)
				return
			}
		}
	}
	x, err := cutFor(c.name, folders, accounts, q.Change)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if q.What == wire.Link || q.What == wire.Sandbox || q.What == wire.Repo {
		x.Only = q.Computer
	}
	if q.What == wire.Link {
		x.Path = q.Folder
	}
	if err := s.moves.deafTo([]cut{x}); err != nil {
		refuse(w, err)
		return
	}
	if err := s.cut(x); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ownModels gives the accounts of a computer, and whether each is an own model.
func ownModels(accounts []wire.Account) map[string]bool {
	own := map[string]bool{}
	for _, a := range accounts {
		own[a.ID] = a.Kind == wire.Own
	}
	return own
}

// picked is a choice of models that another device made for a folder of a computer.
type picked struct {
	changes []wire.Change
	at      time.Time
}

// underway is how long a choice of models can be on its way to a computer. After that
// the next one goes by the rights that the computer told, whatever became of this one.
const underway = 30 * time.Second

// arrived reports whether a choice counts in the rights that its computer told.
func (p picked) arrived(folders []wire.Folder) bool {
	next, err := folders, error(nil)
	for _, c := range p.changes {
		if next, _, err = rights.Apply(next, c); err != nil {
			return true // the folder is gone, and the choice with it
		}
	}
	return rights.Same(folders, next)
}

// chooseModels keeps a folder for some models, from another device. That only takes away:
// a model that may not work there now, and every model, are for the window of the computer.
// It goes there as narrowings, which each app looks at again and can refuse. So this does
// not say that it counts already: the rights that the computer tells say that.
func (s *Server) chooseModels(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, notFromHere, http.StatusForbidden)
		return
	}
	var q struct {
		Computer, Folder string
		Picks            map[string][]string // per account, by their full names
		Inside, Every    bool
	}
	if !read(w, r, 64<<10, &q) {
		return
	}
	if q.Every {
		http.Error(w, givesMore, http.StatusForbidden)
		return
	}
	s.picking.Lock()
	defer s.picking.Unlock()
	s.moves.turn.Lock() // as in narrow
	defer s.moves.turn.Unlock()
	l := s.linkOf(q.Computer)
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	folders, accounts := l.hello.Rights, l.hello.Accounts
	s.mu.Unlock()
	if err := s.moves.deaf(q.Computer, q.Folder); err != nil {
		refuse(w, err)
		return
	}
	q.Folder = s.moves.ruled(q.Computer, folders, q.Folder)
	changes, err := fewerModels(folders, accounts, q.Folder, q.Picks, q.Inside)
	if err != nil {
		refuse(w, err)
		return
	}
	// Two at once would each go by what was there before the other. Nobody gets more by
	// that, but what is left is what neither of them chose.
	maps.DeleteFunc(s.picked, func(_ string, p picked) bool { return s.now().Sub(p.at) >= underway })
	if p, is := s.picked[q.Computer]; is && !p.arrived(folders) {
		http.Error(w, "another choice of models is still on its way; look at this folder again in a moment", http.StatusConflict)
		return
	}
	list := []cut{}
	for i, x := range changes {
		one, err := cutFor(c.name, folders, accounts, x)
		if err != nil { // it would stay as it is, and nobody would hear that
			http.Error(w, "the accounts on that computer are just changing; try it again in a moment", http.StatusConflict)
			return
		}
		one.More = len(changes) - 1 - i
		list = append(list, one)
	}
	if err := s.moves.deafTo(list); err != nil {
		refuse(w, err)
		return
	}
	if err := s.cut(list...); err != nil {
		fail(w, err)
		return
	}
	if s.picked == nil {
		s.picked = map[string]picked{}
	}
	s.picked[q.Computer] = picked{changes, s.now()}
	w.WriteHeader(http.StatusNoContent)
}

// fewerModels gives the changes for that, in the order in which none of them gives more.
// If one does, it gives none.
func fewerModels(folders []wire.Folder, accounts []wire.Account, path string, picks map[string][]string, inside bool) ([]wire.Change, error) {
	ids := []string{}
	for _, a := range accounts {
		ids = append(ids, a.ID)
		for _, m := range picks[a.ID] {
			f := rights.Find(folders, path)
			if f == nil || m == "" {
				continue // Choose says what is wrong
			}
			if rights.Level(f, a.ID, m) == wire.No {
				return nil, refusal{http.StatusForbidden, givesMore}
			}
			if _, had := f.Models[a.ID][m]; !had && listed(&a, m) == "" {
				return nil, refusal{http.StatusBadRequest, a.Name + " has no model with the full name " + m}
			}
		}
	}
	list := []wire.Change{}
	if inside { // first, or a folder that follows loses what it keeps
		in, err := rights.ChooseInside(folders, path, ids, picks, true)
		if err != nil {
			return nil, refusal{http.StatusBadRequest, err.Error()}
		}
		list = in
	}
	own, err := rights.Choose(folders, path, ids, picks, true)
	if err != nil {
		return nil, refusal{http.StatusBadRequest, err.Error()}
	}
	list = append(list, own...)
	next := folders
	for _, x := range list {
		wider := false
		if next, wider, err = rights.Apply(next, x); err != nil {
			return nil, refusal{http.StatusBadRequest, err.Error()}
		} else if wider {
			return nil, refusal{http.StatusForbidden, givesMore}
		}
	}
	return list, nil
}

// listed gives the name of a model in the list of an account, by its full one. Empty is
// that the account does not have it now.
func listed(a *wire.Account, full string) string {
	for _, m := range a.Models {
		if rights.Real(a, m.ID) == full {
			return m.ID
		}
	}
	return ""
}

// narrowed takes what a computer narrowed itself, for the others.
func (s *Server) narrowed(w http.ResponseWriter, r *http.Request, c caller) {
	var list []wire.Cut
	if !read(w, r, 256<<10, &list) {
		return
	}
	s.moves.turn.Lock() // as in narrow
	defer s.moves.turn.Unlock()
	for _, x := range list {
		x.More = 0 // each is stored alone, so something else can come in between
		if err := s.cut(cut{Cut: x, From: c.id}); err != nil {
			fail(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// folders takes news about the linked folders of a computer.
func (s *Server) folders(w http.ResponseWriter, r *http.Request, c caller) {
	list := []wire.Folder{}
	if !read(w, r, 1<<20, &list) {
		return
	}
	paths := []string{}
	for _, f := range list {
		paths = append(paths, f.Path)
	}
	s.mu.Lock()
	if l := s.computers[c.id]; l != nil {
		l.hello.Rights, l.hello.Folders = list, paths
	}
	s.mu.Unlock()
	if err := s.devices.linked(c.id, paths); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	s.lookLimits(c.id) // an account may work there again
	w.WriteHeader(http.StatusNoContent)
}

// missing takes news about folders that are not on the disk of a computer.
func (s *Server) missing(w http.ResponseWriter, r *http.Request, c caller) {
	list := []string{}
	if !read(w, r, 1<<20, &list) {
		return
	}
	if err := s.devices.missing(c.id, list); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

// leftOver takes news about the folders of deleted sessions that stay.
func (s *Server) leftOver(w http.ResponseWriter, r *http.Request, c caller) {
	list := []string{}
	if !read(w, r, 1<<20, &list) {
		return
	}
	if err := s.devices.leftOver(c.id, list); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

// isLinked reports whether a computer still has a folder linked. An app from
// before the rules decides for itself.
func (s *Server) isLinked(l *link, folder string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return l.hello.Rights == nil || rights.Around(l.hello.Rights, folder) != nil
}

var (
	errOnlySandbox = errors.New("this folder only allows work in the sandbox")
	errNoSandbox   = errors.New("this folder does not allow the sandbox")
)

// place says where a new session works: the place that was named, or else
// directly on the computer. What the folder does not have is refused, and the
// other place never comes instead of it.
func (s *Server) place(l *link, folder, want string) (string, error) {
	if err := s.moves.at(l.id, folder); err != nil {
		return "", err
	}
	if s.ofApart(l, folder) {
		return "", errors.New("this folder belongs to a session without a linked folder")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := rights.Around(l.hello.Rights, folder)
	if f != nil && f.Path != folder && !l.hello.Looks { // an older app only knows the linked ones
		f = nil
	}
	if f == nil {
		if l.hello.Rights == nil && slices.Contains(l.hello.Folders, folder) { // older still
			if want == wire.Sandbox {
				return "", errNoSandbox
			}
			return wire.Direct, nil
		}
		return "", errors.New("this folder is not in one that Workmate may work in")
	}
	switch want = cmp.Or(want, wire.Direct); {
	case want == wire.Sandbox && f.Sandbox || want == wire.Direct && f.Direct:
		return want, nil
	case want == wire.Sandbox:
		return "", errNoSandbox
	case want == wire.Direct && f.Sandbox:
		return "", errOnlySandbox
	}
	return "", errors.New("this folder does not allow work there")
}

// ---- Sessions without a linked folder ----
//
// Only a person starts one, on a computer where a person switched that on in its window.
// The app there decides: it looks at each message itself, and takes nothing that this
// server says for a yes.

// apartOn gives the folder in which those sessions of a computer have theirs. If this
// caller may not start one there, or go on with one, it says why. An agent could be
// using a browser on a computer with agents.
func (s *Server) apartOn(c caller, computer string) (in string, err error) {
	if !c.mayApprove && !c.isComputer {
		return "", refusal{http.StatusForbidden, "on a computer that runs agents, a session without a folder only goes from the Workmate window"}
	}
	on, l := s.called(computer), s.linkOf(computer)
	no := func(why string) (string, error) { return "", refusal{http.StatusConflict, why} }
	switch {
	case l == nil:
		return no(on + " is not reachable")
	case l.hello.Apart == nil:
		return no("Update Workmate on " + on + " first.")
	case len(l.hello.Apart.Accounts) == 0:
		return no("This is not switched on yet. Without a folder, a session can reach everything on " + on + ". So it has to be switched on once, on " + on + " itself: in Workmate there, under Settings.")
	case l.hello.Apart.In == "":
		return no(on + " does not say where its home folder is, so a session without a folder has no place there")
	}
	return l.hello.Apart.In, nil
}

// apartStops answers a request about a session without a linked folder that cannot go
// on now, for whatever gives its agent work.
func (s *Server) apartStops(w http.ResponseWriter, c caller, sum wire.Session) bool {
	if !sum.Apart {
		return false
	}
	_, err := s.apartOn(c, sum.Computer)
	if err != nil {
		refuse(w, err)
	}
	return err != nil
}

// apartFor says why an account that a person named may not do that. Automatic only
// chooses among those that may.
func (s *Server) apartFor(l *link, account string) error {
	if strings.HasPrefix(account, auto) || l.hello.Apart != nil && slices.Contains(l.hello.Apart.Accounts, account) {
		return nil
	}
	on := s.called(l.id)
	return refusal{http.StatusConflict, "This account may not work without a folder on " + on + ". A person chooses that on " + on + " itself: in Workmate there, under Settings."}
}

// noneApart is what a person hears if no account is left for such a session.
func (s *Server) noneApart(l *link) error {
	return refusal{http.StatusConflict, "no account that may work without a folder on " + s.called(l.id) + " can use this model there"}
}

// called is the name of a computer for a person. One that is the only one has none.
func (s *Server) called(computer string) string {
	name, n := "", 0
	for _, d := range s.devices.list() {
		if d.Computer && !d.Waiting {
			if n++; d.ID == computer {
				name = d.Name
			}
		}
	}
	if n < 2 || name == "" {
		return "this computer"
	}
	return name
}

// ownOf is the folder of one such session, as the app there makes it itself.
func ownOf(in, id string) string {
	sep := "/"
	if strings.Contains(in, `\`) {
		sep = `\`
	}
	return strings.TrimRight(in, sep) + sep + id[:8]
}

// ofApart reports whether a folder is that of a session without a linked one, or in it.
// Nothing else goes there, also not with a linked folder around it. A person can link it
// by itself.
func (s *Server) ofApart(l *link, folder string) bool {
	s.mu.Lock()
	f := rights.Around(l.hello.Rights, folder)
	s.mu.Unlock()
	return slices.ContainsFunc(s.store.List(), func(x wire.Session) bool {
		return x.Apart && x.Computer == l.id && rights.Within(x.Folder, folder) && (f == nil || !rights.Within(x.Folder, f.Path))
	})
}
