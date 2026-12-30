//go:build check

package app

import (
	"errors"
	"time"
)

// LetGo closes the file that an app keeps open until its program ends. For the tests in the
// folder check, after Run: they go on, and Windows removes no folder with an open file. The
// last words of the agents still go in there, so it waits for those first.
func (a *App) LetGo() error {
	a.repos.pending.Wait()
	h := a.opt.Agent
	for end := time.Now().Add(20 * time.Second); h.Busy()+h.Idle() > 0 || len(h.Memory()) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			return errors.New("an agent still runs after the end of the app")
		}
	}
	a.outbox.disk.Lock()
	defer a.outbox.disk.Unlock()
	return a.outbox.file.Close()
}
