package app

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
)

// Installs puts the program that runs in its place, for a person who has settings already.
// Placing asks who has none.
type Installs struct {
	From    string       // the program that runs
	Place   string       // the folder where Install puts a copy of it
	There   func() bool  // whether an installed one is there
	Install func() error // what goes wrong is a sentence for a person

	turn       sync.Mutex // held while it installs
	busy, done atomic.Bool
}

// installState is what the window shows of it.
type installState struct {
	From  string `json:"from"`
	Place string `json:"place"`
	Busy  bool   `json:"busy,omitempty"`
	Done  bool   `json:"done,omitempty"` // since this program started
}

var errInstalled = errors.New("Workmate is installed on this computer already")

// state is nothing where there is nothing to install. After an install it stays until this
// program ends, because it says how to go on.
func (x *Installs) state() *installState {
	if x == nil {
		return nil
	}
	busy, there := x.busy.Load(), x.There() // in this order, or it would be gone for a moment at the end
	if there && !busy && !x.done.Load() {
		return nil
	}
	return &installState{From: x.From, Place: x.Place, Busy: busy, Done: there && !busy}
}

// press installs it once. A second press waits, and then finds it done.
func (x *Installs) press() error {
	x.turn.Lock()
	defer x.turn.Unlock()
	if x.There() {
		if x.done.Load() {
			return nil
		}
		return errInstalled
	}
	x.busy.Store(true)
	defer x.busy.Store(false)
	err := x.Install()
	x.done.Store(err == nil)
	return err
}

// placed is the press in the window. No server has this route, and Window lets nothing of this
// kind pass while a session has the mouse. So it is a person at this computer.
func placed(x *Installs) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if x == nil {
			http.Error(w, "this Workmate cannot be installed here", http.StatusNotFound)
			return
		}
		if err := x.press(); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
