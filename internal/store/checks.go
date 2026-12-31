package store

import (
	"maps"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A lead hears how the checks of a pull request of its thread ended. The store marks the
// step with which they did, in Event.Checks. Steps from before that have no mark, so of
// what ended then nobody hears.

// pull names a pull request.
type pull struct {
	repo   string
	number int
}

// checks is how those of a pull request were at the last look.
type checks struct {
	commit, state string
	named         bool // the app said which checks there are
	ended         bool // see wire.PR.Checked
	news          bool // that end has a mark
}

// checksOf gives how the checks are after a look, and which of them ended since the one
// before. That is also so if they ended in another way than before, or for the same
// commit once more after they ran again. What is not in the list stays, because it can
// come back. An older app did not say the commit or the checks: that a newer one does, is
// no end.
func checksOf(was map[pull]checks, list []wire.PR) (now map[pull]checks, ended []wire.Checked) {
	if now = maps.Clone(was); now == nil {
		now = map[pull]checks{}
	}
	for _, p := range list {
		at := pull{p.Repo, p.Number}
		old := now[at]
		c, is := p.Checked()
		x := checks{commit: p.Commit, state: p.Checks, named: len(p.Runs)+p.More > 0, ended: is}
		same := old.state == x.state && (old.commit == x.commit || old.commit == "")
		if same && old.ended && is {
			x.news = old.news
		} else if is && !(same && !old.named) {
			ended = append(ended, c)
		}
		now[at] = x
	}
	return now, ended
}

// Checked gives how the checks of the open pull requests of a session ended, each with
// whether that was seen as it happened. Of the others it was so before anybody looked.
func (s *Store) Checked(id string) map[wire.Checked]bool {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	out := map[wire.Checked]bool{}
	for _, p := range ses.sum.PRs {
		if x := ses.checks[pull{p.Repo, p.Number}]; x.ended {
			out[wire.Checked{Repo: p.Repo, Number: p.Number, Commit: x.commit, State: x.state}] = x.news
		}
	}
	return out
}

// Knows reports whether a lead was told of this end of checks.
func (s *Store) Knows(lead string, c wire.Checked) bool {
	ses, err := s.get(lead)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.knows[c]
}

// Merges reports whether a session still wants to merge that pull request once its checks
// are green, or did so, or perhaps did so, with that commit. The list of pull requests can
// say later that it is merged.
func (s *Store) Merges(id string, c wire.Checked) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, x := range ses.lands {
		if x.Number == c.Number && strings.EqualFold(x.Repo, c.Repo) && (x.open() || x.Commit == c.Commit && (x.State == wire.LandMerged || x.Unsure)) {
			return true
		}
	}
	return false
}
