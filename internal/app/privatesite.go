package app

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person opens one site for the commands of one private thread: see "Opening a site" in the plan. It
// is only in memory here, so after a new start nothing is open. What is not sure is shut.

const (
	siteLook = 10 * time.Second // for where the name leads
	siteTick = time.Second      // between two looks at the clock; each piece that goes through looks too
)

var (
	errSiteName  = errors.New("this is not the whole name of one site on the internet")
	errSiteDesk  = errors.New("a session uses this computer now, so nothing is opened; stop it first")
	errSiteGone  = errors.New("this thread cannot have a site open now")
	errSiteShut  = errors.New("this was shut again before it was open")
	errSiteMoved = errors.New("this thread changed since you looked, so nothing was opened; look at it again")
)

type privateSites struct {
	mu    sync.Mutex
	all   map[string]*privateSite // by the ID of the yes
	turns map[string]bool         // the threads that work on an answer, by the same signs as at the server: see heard
}

type privateSite struct {
	id, thread string
	answer     bool // only for one answer
	during     bool // that one began
	at         time.Time
	to         privateHome // the server that knows of it
	open       bool        // that one took it
	box        *box.Site
	over       chan struct{} // closed once it is shut
}

// siteLate says whether the hour of a yes is over, by the time that the computer was awake and by the
// clock on the wall, which goes on while it sleeps. If somebody turned that back, nobody can tell.
func siteLate(awake, wall time.Duration) bool {
	return awake >= wire.SiteTime || wall >= wire.SiteTime || wall < -time.Minute
}

func (s *privateSite) late(now time.Time) bool {
	return siteLate(now.Sub(s.at), now.Round(0).Sub(s.at.Round(0)))
}

func (a *App) siteIsOpen(s *privateSite) bool {
	a.sites.mu.Lock()
	defer a.sites.mu.Unlock()
	return s.open && a.sites.all[s.id] == s && (!s.answer || a.sites.turns[s.thread]) && !a.guarded() && !s.late(a.ends.now())
}

// siteOf is what the gate of a thread asks at each connection.
func (a *App) siteOf(thread string) *box.Site {
	a.sites.mu.Lock()
	defer a.sites.mu.Unlock()
	for _, s := range a.sites.all {
		if s.thread == thread && s.open {
			return s.box
		}
	}
	return nil
}

// shutSites shuts all that is says. The connections end with it, and the server hears so.
func (a *App) shutSites(is func(*privateSite) bool) {
	a.sites.mu.Lock()
	defer a.sites.mu.Unlock()
	for id, s := range a.sites.all {
		if is(s) {
			delete(a.sites.all, id)
			close(s.over)
			if s.open { // else orderSite tells it
				go a.tellShut(s.thread, id, s.to)
			}
		}
	}
}

func (a *App) shutAllSites() { a.shutSites(func(*privateSite) bool { return true }) }

func (a *App) shutSitesOf(thread string) {
	a.shutSites(func(s *privateSite) bool { return s.thread == thread })
}

// siteTurn hears when a thread begins with an answer and when that is finished.
func (a *App) siteTurn(thread string, on bool) {
	x := &a.sites
	x.mu.Lock()
	if x.turns == nil {
		x.turns = map[string]bool{}
	}
	if on {
		x.turns[thread] = true
		for _, s := range x.all {
			s.during = s.during || s.thread == thread
		}
	} else {
		delete(x.turns, thread)
	}
	x.mu.Unlock()
	if !on {
		a.shutSites(func(s *privateSite) bool { return s.thread == thread && s.answer && s.during })
	}
}

// tellShut goes on until the server took it, as long as that can have it as open.
func (a *App) tellShut(thread, id string, to privateHome) {
	ctx, cancel := context.WithTimeout(a.orders.lives(), wire.SiteTime)
	defer cancel()
	for ctx.Err() == nil {
		if code, err := a.tellPrivate(ctx, to, "site", wire.PrivateSited{ID: id, Thread: thread, Shut: true}, nil); err == nil || code >= 400 && code < 500 {
			return
		}
		pause(ctx, orderAgain)
	}
}

// onlySites is after a new connection: what the server does not know as open is shut, and it hears
// which one is not open here any more.
func (a *App) onlySites(ids []string) {
	knows := map[string]bool{}
	for _, id := range ids {
		knows[id] = true
	}
	a.shutSites(func(s *privateSite) bool { return !knows[s.id] })
	a.sites.mu.Lock()
	defer a.sites.mu.Unlock()
	for id := range knows {
		if a.sites.all[id] == nil {
			go a.tellShut("", id, a.privateServer())
		}
	}
}

// asksSite writes a yes down at once, so that all that shuts it counts from here on. The rest of it
// takes longer.
func (a *App) asksSite(id store.PrivateID, o wire.PrivateOrder) {
	x := &a.sites
	x.mu.Lock()
	defer x.mu.Unlock()
	if o.Site == nil || o.Site.ID == "" || x.all[o.Site.ID] != nil {
		return
	}
	s := &privateSite{id: o.Site.ID, thread: o.Thread, answer: o.Site.Answer, during: x.turns[o.Thread], at: a.ends.now(), to: a.privateServer(), over: make(chan struct{})}
	s.box = &box.Site{Name: o.Site.Site, Over: s.over, Net: a.opt.Sites, Open: func() bool { return a.siteIsOpen(s) }}
	if x.all == nil {
		x.all = map[string]*privateSite{}
	}
	x.all[s.id] = s
	go a.orderSite(id, s, o.Account, o.Model)
}

// orderSite looks whether it may be open, asks the server whether the person still may, and opens it
// only after that said yes. A yes from before stays as it was until then. From then on the server has no
// other one of this thread, so the app has this one or none.
func (a *App) orderSite(id store.PrivateID, s *privateSite, account, model string) {
	way, err := a.maySite(id, s, account, model)
	said := wire.PrivateSited{ID: s.id, Thread: s.thread}
	a.sites.mu.Lock()
	if err == nil && a.sites.all[s.id] != s {
		err = errSiteShut
	}
	a.sites.mu.Unlock()
	if err != nil {
		said.Problem = whyShort(err)
		a.shutSites(func(x *privateSite) bool { return x == s })
	}
	code, no := a.tellPrivate(a.orders.lives(), s.to, "site", said, nil)
	if err != nil {
		return
	}
	a.sites.mu.Lock()
	open := no == nil && a.sites.all[s.id] == s
	s.open = open
	a.sites.mu.Unlock()
	switch {
	case open:
		a.shutSites(func(x *privateSite) bool { return x.thread == s.thread && x != s })
		a.watchSite(s, way)
	case no == nil, code == 0: // it was shut meanwhile, or the server can have it as open: in the place of the one before
		a.shutSitesOf(s.thread)
		a.tellShut(s.thread, s.id, s.to)
	default:
		a.shutSites(func(x *privateSite) bool { return x == s })
	}
}

func (a *App) maySite(id store.PrivateID, s *privateSite, account, model string) (*box.Way, error) {
	word, t := a.ends.book.Is(id), a.threads.get(s.thread)
	switch {
	case !wire.SiteName(s.box.Name):
		return nil, errSiteName
	case a.guarded():
		return nil, errSiteDesk
	case word != privateRests && word != privateWorks, t != nil && (t.host.Bare || t.closed()):
		return nil, errSiteGone
	case t != nil && (t.account.ID != account || t.model != model):
		return nil, errSiteMoved
	}
	way, _, err := a.privateWay(account, model)
	if err != nil {
		return nil, err
	}
	server := a.Config().host()
	if host, _, err := net.SplitHostPort(server); err == nil {
		server = host
	}
	s.box.Not = []string{server, way.To.Hostname()}
	ctx, cancel := context.WithTimeout(a.orders.lives(), siteLook)
	defer cancel()
	_, err = s.box.Leads(ctx)
	return way, err
}

// watchSite shuts it once its time is over or the yes to its model goes, also if nothing asks for it.
func (a *App) watchSite(s *privateSite, way *box.Way) {
	tick := time.NewTicker(siteTick)
	defer tick.Stop()
	for {
		select {
		case <-s.over:
			return
		case <-way.Over:
			a.shutSitesOf(s.thread)
		case <-a.orders.lives().Done():
			a.shutSitesOf(s.thread)
		case <-tick.C:
			a.lookSites()
		}
	}
}

func (a *App) lookSites() {
	now := a.ends.now()
	a.shutSites(func(s *privateSite) bool { return s.late(now) || a.guarded() })
}
