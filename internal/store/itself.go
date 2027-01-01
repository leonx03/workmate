package store

// An agent can begin a turn by itself, for example when a command in the background ended. No message
// comes before that, so the message of the last report does not say whether who leads heard of it. The
// place of what it said does.

// oldItself comes before the name of a session in Store.old.
const oldItself = "itself:"

// saysItself takes that something is said, or went wrong, at this place. It only counts in a turn that
// the agent began by itself, while nobody stopped the session and it works for who leads it.
func (s *session) saysItself(seq int64) {
	if s.now == nil && s.alone != nil && s.sum.Halter == "" && !s.sum.Aside && s.sum.Asker != "" {
		s.itself = seq
	}
}

// itselfOf is that place, or 0 if who leads the session now has nothing to hear of it. It needs the lock
// of the session.
func (s *Store) itselfOf(ses *session) int64 {
	if ses.itself <= max(ses.whole, s.old[oldItself+ses.sum.ID]) {
		return 0
	}
	return ses.itself
}

// Itself gives the last thing that the agent of a session said in a turn that it began by itself, if who
// leads the session did not hear it, or 0. All that was said after from is then for that one, and new.
func (s *Store) Itself(id string) (seq, from int64) {
	ses, err := s.get(id)
	if err != nil {
		return 0, 0
	}
	ses.mu.Lock()
	asker, seq, whole := s.LeadNow(ses.sum.Asker), s.itselfOf(ses), ses.whole
	ses.mu.Unlock()
	upto := s.HeardUpto(asker, id)
	if seq <= upto {
		return 0, 0
	}
	return seq, max(upto, whole)
}
