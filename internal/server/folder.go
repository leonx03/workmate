package server

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// cuts is the list of narrowings, only ever added to. Each computer carries
// out those that it did not have yet, also when it was off.
type cuts struct {
	path string
	mu   sync.Mutex
	all  []cut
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

func (c *cuts) add(x cut) (cut, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The time, so that a number never comes back after a loss of data.
	x.N = max(time.Now().UnixMilli(), c.lastLocked()+1)
	b, err := json.Marshal(x)
	if err != nil {
		return x, err
	}
	f, err := os.OpenFile(c.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return x, err
	}
	// A line end in front, so that a line that was cut off spoils only itself.
	_, err = f.Write(append(append([]byte{'\n'}, b...), '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		c.all = append(c.all, x)
	}
	return x, err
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
		if x.N > *n && x.From != computer && (x.Only == "" || x.Only == computer) {
			out = append(out, x.Cut)
		}
	}
	return out
}

// cut stores a narrowing and tells the computers that are on.
func (s *Server) cut(x cut) error {
	x, err := s.cuts.add(x)
	if err != nil {
		return err
	}
	s.mu.Lock()
	links := map[string]*link{}
	for id, l := range s.computers {
		if l.hello.Rights != nil && id != x.From && (x.Only == "" || x.Only == id) {
			links[id] = l
		}
	}
	s.mu.Unlock()
	for _, l := range links {
		l.send(wire.Command{Type: wire.Narrow, Cut: &x.Cut})
	}
	return nil
}

// narrow takes a right away from another device. Giving one is only possible
// on the computer itself, which also refuses it if this server would try.
func (s *Server) narrow(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot change the rights elsewhere; use a phone or the window of that computer", http.StatusForbidden)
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
	l := s.linkOf(q.Computer)
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	folders, accounts := l.hello.Rights, l.hello.Accounts
	s.mu.Unlock()
	next, wider, err := rights.Apply(folders, q.Change)
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case wider:
		http.Error(w, "this gives more rights, which is only possible in the Workmate window on that computer", http.StatusForbidden)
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
	x := cut{Cut: wire.Cut{At: time.Now().UnixMilli(), By: c.name, Folder: rights.Name(folders, q.Folder), Model: q.Model, What: q.What, To: q.To, Repo: q.Repo, Allow: q.Allow}}
	if q.Account != "" {
		i := slices.IndexFunc(accounts, func(a wire.Account) bool { return a.ID == q.Account })
		if i < 0 {
			http.Error(w, "this account is not on that computer", http.StatusBadRequest)
			return
		}
		x.Kind, x.Account = accounts[i].Kind, accounts[i].Name
	}
	if q.What == wire.Link || q.What == wire.Sandbox || q.What == wire.Repo {
		x.Only = q.Computer
	}
	if q.What == wire.Link {
		x.Path = q.Folder
	}
	if err := s.cut(x); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// narrowed takes what a computer narrowed itself, for the others.
func (s *Server) narrowed(w http.ResponseWriter, r *http.Request, c caller) {
	var list []wire.Cut
	if !read(w, r, 256<<10, &list) {
		return
	}
	for _, x := range list {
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
