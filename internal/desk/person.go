package desk

import (
	"sync"
	"time"
)

const (
	leastMove  = 10                     // pixels in a moment; less is a table that shakes
	moment     = 500 * time.Millisecond // for that, and between two Escapes
	repeats    = 1100 * time.Millisecond
	lateBy     = 50 * time.Millisecond  // that Windows can be off about when something came
	looksEvery = 100 * time.Millisecond // whether Windows knows of input that did not come by
)

// Person tells when somebody last used the mouse or keyboard of this computer, and that
// Escape was pressed twice. What a program did does not count, and neither does a mouse that
// hardly moves. It keeps no key and no place: only times, and for half a second how far the
// mouse went. If it does not know, it says that a person was there.
type Person struct {
	twice chan struct{}
	stop  func()

	mu     sync.Mutex
	last   time.Time // that a person did something
	any    time.Time // that something came by, also of a program
	moved  []touch   // of the mouse, in the last moment
	first  time.Time // the Escape before
	down   time.Time // that Escape was last heard going down; zero once it came up
	missed bool      // Windows knew of input at the last look that did not come by
	silent bool      // nobody listens
	over   bool      // Escape was pressed twice
	marks  bool      // only input with the mark of Hands is of a program
}

// touch is one input, as far as anybody hears of it.
type touch struct {
	at     time.Time
	made   bool // by a program
	marked bool // with the mark of Hands
	moves  bool // the mouse, and nothing else
	dx, dy int  // how far, and not where
	escape bool
	down   bool // of Escape: it goes down, and not up
}

// newPerson begins with what Windows tells of the time before it. Who did that is not known.
func newPerson(used time.Time) *Person {
	return &Person{twice: make(chan struct{}), stop: func() {}, last: used, any: used}
}

// Last is when a person last used the mouse or keyboard, and now if nobody can tell.
func (p *Person) Last() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.silent {
		return time.Now()
	}
	return p.last
}

// Twice is closed once a person pressed Escape twice.
func (p *Person) Twice() <-chan struct{} { return p.twice }

// Marked says whether Hands does the work. From then on input that a program made without the
// mark of Hands counts as a person too: it can be somebody who works here from afar.
func (p *Person) Marked(only bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.marks = only
}

// Close ends the listening, and waits until Windows calls nobody any more.
func (p *Person) Close() { p.stop() }

// saw takes one input. Windows waits for this, so it is short.
func (p *Person) saw(x touch) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if x.at.After(p.any) {
		p.any = x.at
	}
	if x.made && (x.marked || !p.marks) {
		return
	}
	if x.moves {
		p.moved = append(p.moved, x)
		dx, dy := 0, 0
		for i := len(p.moved) - 1; i >= 0; i-- {
			m := p.moved[i]
			if x.at.Sub(m.at) > moment {
				p.moved = append(p.moved[:0], p.moved[i+1:]...)
				return
			}
			if dx, dy = dx+m.dx, dy+m.dy; dx*dx+dy*dy >= leastMove*leastMove {
				p.last = x.at
				return
			}
		}
		return
	}
	p.last = x.at
	switch {
	case !x.escape:
	case !x.down:
		p.down = time.Time{}
	case !p.down.IsZero() && x.at.Sub(p.down) <= repeats: // it is held down
		p.down = x.at
	case !p.first.IsZero() && x.at.Sub(p.first) <= moment:
		p.down = x.at
		if !p.over {
			p.over = true
			close(p.twice)
		}
	default:
		p.first, p.down = x.at, x.at
	}
}

// told compares that with the last input that Windows knows of. Windows can stop calling
// without a word, or not call at all, as with a program of an administrator in front. What did
// not come by at the next look either counts as a person, and then somebody has to listen anew.
func (p *Person) told(used, now time.Time) (anew bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if used.IsZero() {
		p.last = now
		return false
	}
	was := p.missed
	if p.missed = used.After(p.any.Add(lateBy)); !p.missed || !was {
		return false
	}
	p.missed, p.any = false, used
	if used.After(p.last) {
		p.last = used
	}
	return true
}

// deaf says whether nobody listens now.
func (p *Person) deaf(is bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.silent = is
}
