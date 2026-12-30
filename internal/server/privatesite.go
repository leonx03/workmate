package server

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person opens one site for the commands of one private thread: see "Opening a site" in the plan. The
// app of its computer opens and shuts it, and counts the time. The server looks who asks, once more just
// before it opens, and keeps what is open in memory alone, so after a new start it knows of none.

// siteWaits is how long the app gets to look where a site leads.
var siteWaits = 20 * time.Second

var (
	errSiteName = errors.New("this is not the whole name of one site on the internet")
	errSiteBusy = errors.New("a site is being opened for this thread just now; look at it again")
	errSiteLost = errors.New("Workmate on that computer gave no answer, so this site was not opened. Try it again")
	errSiteWho  = errors.New("this device may not do this any more, so nothing was opened")
	errSiteKept = errors.New("the server could not write down that this site is opened, so it was not opened")
)

// errSiteApp is what the app says is wrong.
type errSiteApp string

func (e errSiteApp) Error() string { return string(e) }

type privateSites struct {
	mu   sync.Mutex
	asks map[string]*asksSite  // by thread
	open map[string]*shownSite // by thread
}

type asksSite struct {
	wire.PrivateSite
	l      *link
	who    caller
	only   string
	answer chan error
}

// shownSite is a site that can be open, as the page gets it.
type shownSite struct {
	id       string
	computer string
	Thread   string `json:"thread"`
	Site     string `json:"site"`
	Until    int64  `json:"until"` // in Unix milliseconds; the app is never later
	Answer   bool   `json:"answer,omitempty"`
	Shuts    bool   `json:"shuts,omitempty"` // a person wants it shut, and the app did not say yet that it is
}

func (s *Server) openSite(w http.ResponseWriter, r *http.Request, q privateSays, c caller, only string) {
	ask, err := s.asksSite(q, c, only)
	if err != nil {
		refuseWord(w, err)
		return
	}
	// takesBack says whether nobody gave an answer yet, and nobody will.
	takesBack := func() bool {
		s.sites.mu.Lock()
		defer s.sites.mu.Unlock()
		if s.sites.asks[q.Thread] != ask {
			return false
		}
		delete(s.sites.asks, q.Thread)
		return true
	}
	late, lost := time.NewTimer(siteWaits), false
	defer late.Stop()
	select {
	case err = <-ask.answer:
	case <-ask.l.stop:
		lost = true
	case <-late.C:
		lost = true
	case <-s.closing.life.Done():
		lost = true
	case <-r.Context().Done():
		takesBack()
		return
	}
	if lost {
		if err = errSiteLost; !takesBack() {
			err = <-ask.answer // it comes just now
		}
	}
	if err != nil {
		refuseWord(w, err)
		return
	}
	s.notices.said()
	reply(w, map[string][]string{"threads": {}})
}

// asksSite looks at the word of a person who may do something with this thread, and asks the app.
func (s *Server) asksSite(q privateSays, c caller, only string) (*asksSite, error) {
	if q.Site == nil || q.Site.ID != "" {
		return nil, errPrivateWord
	} else if !wire.SiteName(q.Site.Site) {
		return nil, errSiteName
	}
	_, x, err := s.privateFor(q.Thread, only)
	if err != nil {
		return nil, err
	} else if x.Waits {
		return nil, errPrivateSoon
	}
	l := s.linkOf(x.Computer)
	if l == nil || !l.hello.Orders || !l.hello.Sites {
		return nil, errPrivateApp
	}
	ask := &asksSite{*q.Site, l, c, only, make(chan error, 1)}
	ask.ID = store.NewID()
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock()
	if s.sites.asks[q.Thread] != nil {
		return nil, errSiteBusy
	}
	if s.sites.asks == nil {
		s.sites.asks, s.sites.open = map[string]*asksSite{}, map[string]*shownSite{}
	}
	s.sites.asks[q.Thread] = ask
	site := ask.PrivateSite
	l.send(wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateOpen, Thread: q.Thread, Account: x.Account, Model: x.Model, Site: &site}})
	return ask, nil
}

// privateSited is an app that can open a site, or that shut one. It opens it only if this says yes.
func (s *Server) privateSited(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateSited
	if privatesShut(w) || !readPrivate(w, r, c, 8<<10, &q) {
		return
	}
	if q.Shut {
		s.siteIsShut(c.id, q.ID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.sites.mu.Lock()
	ask := s.sites.asks[q.Thread]
	mine := ask != nil && ask.ID == q.ID && ask.l.id == c.id
	if mine {
		delete(s.sites.asks, q.Thread) // it counts once
	}
	s.sites.mu.Unlock()
	if !mine {
		http.Error(w, errPrivateOther.Error(), http.StatusConflict)
		return
	}
	err := error(errSiteApp(q.Problem))
	if q.Problem == "" {
		err = s.siteOpens(q.Thread, ask)
	}
	if ask.answer <- err; err != nil {
		http.Error(w, "not opened", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// siteOpens looks once more whether that person may, because a while went by, and writes it down in the
// thread before anything is open.
func (s *Server) siteOpens(thread string, ask *asksSite) error {
	if ask.only == "" && !s.mayApproveNow(ask.who) || ask.only != "" && !s.devices.has(ask.only) || s.desks.usedOn(ask.who.id) {
		return errSiteWho
	}
	st, x, err := s.privateFor(thread, ask.only)
	if err != nil {
		return err
	} else if s.linkOf(x.Computer) != ask.l {
		return errSiteLost
	}
	now := time.Now()
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock() // so that who deletes the thread now shuts this one too
	if word, _ := s.privates.ended(x.ID); word != "" {
		return errPrivateGone
	}
	if kept, err := st.Append(x.ID, wire.Event{Kind: wire.PrivateSiteStep, Text: ask.Site, OK: ask.Answer, By: ask.who.name, At: now.UnixMilli()}); err != nil || len(kept) == 0 {
		return errSiteKept
	}
	s.sites.open[thread] = &shownSite{id: ask.ID, computer: x.Computer, Thread: thread, Site: ask.Site, Until: now.Add(wire.SiteTime).UnixMilli(), Answer: ask.Answer}
	go s.privateNews(x.Computer)
	return nil
}

func (s *Server) siteIsShut(computer, id string) {
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock()
	for thread, x := range s.sites.open {
		if x.id == id && x.computer == computer {
			delete(s.sites.open, thread)
			go s.privateNews(computer)
		}
	}
	for thread, ask := range s.sites.asks {
		if ask.ID == id && ask.l.id == computer { // the app does not know what became of its question
			delete(s.sites.asks, thread)
			ask.answer <- errSiteLost
		}
	}
}

// shutSite wants it shut. As long as the app did not say that it is, a page sees that nobody knows.
func (s *Server) shutSite(x store.PrivateThread) {
	thread := x.ID.String()
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock()
	if ask := s.sites.asks[thread]; ask != nil {
		delete(s.sites.asks, thread) // so the app gets no yes
		ask.answer <- errSiteApp("this was shut again before it was open")
	}
	if at := s.sites.open[thread]; at != nil {
		at.Shuts = true
		s.orders(x, wire.PrivateOrder{Do: wire.PrivateShut, Site: &wire.PrivateSite{ID: at.id}})
	}
}

// sitesOf gives what can be open on a computer, or on all of them.
func (s *Server) sitesOf(computer string) []shownSite {
	list := []shownSite{}
	s.sites.mu.Lock()
	defer s.sites.mu.Unlock()
	for thread, x := range s.sites.open {
		if id, _ := store.ReadPrivateID(thread); time.Now().UnixMilli() >= x.Until {
			delete(s.sites.open, thread)
		} else if word, _ := s.privates.ended(id); word == "" && (computer == "" || x.computer == computer) {
			list = append(list, *x)
		}
	}
	return list
}

// onlySites tells an app after a new connection which sites may be open there. All others it shuts.
func (s *Server) onlySites(l *link) {
	if !l.hello.Sites {
		return
	}
	ids := []string{}
	for _, x := range s.sitesOf(l.id) {
		if x.Shuts {
			l.send(wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateShut, Thread: x.Thread, Site: &wire.PrivateSite{ID: x.id}}})
		} else {
			ids = append(ids, x.id)
		}
	}
	l.send(wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateOnly, Sites: ids}})
}
