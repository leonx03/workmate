package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person takes something out of a private thread: see "Taking something out" in the plan. The app of
// its computer does it. The server only looks who asks, passes the question on, and passes the answer
// back to that one page. Of neither is anything kept, also not in a log or an error.

// outWaits is how long the app gets for one answer. It is more than the app takes for it at most.
var outWaits = 3*time.Minute + 20*time.Second

const mostOutcome = 2 << 20

var (
	errOutHere = errors.New("a file only goes out in the Workmate window of the computer that this thread is on")
	errOutWork = errors.New("this thread is at work. Wait until its turn ends, or stop it first")
	errOutLost = errors.New("Workmate on that computer gave no answer. Look there whether it was taken out, before you do it again")
	errOutWho  = errors.New("this device may not see this any more. Look on that computer whether it was taken out")
)

// asksOut is one question that is at an app.
type asksOut struct {
	computer string
	answer   chan *wire.PrivateOutcome
}

func (s *Server) takeOut(w http.ResponseWriter, r *http.Request, q privateSays, c caller, only string) {
	x, l, err := s.mayTakeOut(q, only)
	if err != nil {
		refuseWord(w, err)
		return
	}
	o := *q.Out
	o.ID = store.NewID()
	ask := asksOut{x.Computer, make(chan *wire.PrivateOutcome, 1)}
	s.outs.Store(o.ID, ask)
	defer s.outs.Delete(o.ID)
	l.send(wire.Command{Type: wire.DoPrivate, Order: &wire.PrivateOrder{Do: wire.PrivateTake, Thread: x.ID.String(), Out: &o}})
	late := time.NewTimer(outWaits)
	defer late.Stop()
	var got *wire.PrivateOutcome
	select {
	case got = <-ask.answer:
	case <-l.stop:
		err = errOutLost
	case <-late.C:
		err = errOutLost
	case <-s.closing.life.Done():
		err = errOutLost
	case <-r.Context().Done():
		return
	}
	// That can take minutes, so who asked has to be somebody who may see it still.
	if only == "" && !s.mayApproveNow(c) || only != "" && !s.devices.has(only) {
		http.Error(w, errOutWho.Error(), http.StatusForbidden)
		return
	} else if !s.unwatched(w, c) {
		return
	}
	if err == nil {
		if _, _, err = s.privateFor(q.Thread, only); err != nil && got.Took { // it is out, whatever became of the thread
			err = nil
		}
	}
	if err != nil {
		refuseWord(w, err)
		return
	}
	s.notices.said()
	got.ID = ""
	reply(w, got)
}

// mayTakeOut looks at the question of a person who may do something with this thread.
func (s *Server) mayTakeOut(q privateSays, only string) (x store.PrivateThread, l *link, err error) {
	o := q.Out
	has := func(file, look, folder bool) bool {
		return (o.File != "") == file && (o.Look != "") == look && (folder || o.Folder == "") && (look || !o.Anyway)
	}
	switch {
	case o == nil || o.ID != "" || len(o.File)+len(o.Look) > 200 || len(o.Folder) > 4<<10:
		return x, nil, errPrivateWord
	case o.Do == wire.OutFiles && has(false, false, false), o.Do == wire.OutFile && has(true, false, false), o.Do == wire.OutTake && has(false, true, false):
		if only == "" {
			return x, nil, errOutHere
		}
	case o.Do == wire.OutCommits && has(false, false, false), o.Do == wire.OutTake && has(false, true, true):
	default:
		return x, nil, errPrivateWord
	}
	st, x, err := s.privateFor(q.Thread, only)
	switch {
	case err != nil:
		return x, nil, err
	case x.Waits:
		return x, nil, errPrivateSoon
	case atWork(st, x):
		return x, nil, errOutWork
	}
	if l = s.linkOf(x.Computer); l == nil || !l.hello.Orders || !l.hello.Takes {
		return x, nil, errPrivateApp
	}
	return x, l, nil
}

// privateTook takes the answer of an app, for who waits for it. If nobody does, it is gone.
func (s *Server) privateTook(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateOutcome
	if privatesShut(w) || !readPrivate(w, r, c, mostOutcome, &q) {
		return
	}
	if x, ok := s.outs.Load(q.ID); ok && x.(asksOut).computer == c.id {
		select {
		case x.(asksOut).answer <- &q:
		default: // it came twice
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// refuseWord says why nothing is done with a word of a person.
func refuseWord(w http.ResponseWriter, err error) {
	is := func(x error) bool { return errors.Is(err, x) }
	switch {
	case is(errPrivateWord):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case is(errOutHere):
		http.Error(w, err.Error(), http.StatusForbidden)
	case is(errOutLost):
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
	case is(errOutWork), is(errPrivateOther), is(errPrivateFiles), is(errPrivateWindow), is(errPrivateSoon), is(errPrivateApp), is(errPrivateNo), is(errPrivateOpen), is(errPrivateClosed):
		http.Error(w, err.Error(), http.StatusConflict)
	case is(errSiteName):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case is(errSiteWho):
		http.Error(w, err.Error(), http.StatusForbidden)
	case is(errSiteLost):
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
	case is(errSiteBusy), is(errSiteKept), errors.As(err, new(errSiteApp)):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		refusePrivate(w, err)
	}
}
