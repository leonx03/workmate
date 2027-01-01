package desk

import (
	"testing"
	"time"
)

// TestPerson goes through the rules with made-up input, on a made-up clock.
func TestPerson(t *testing.T) {
	const ms = time.Millisecond
	start := time.Now()
	at := func(after time.Duration) time.Time { return start.Add(after) }
	twice := func(p *Person) bool {
		select {
		case <-p.Twice():
			return true
		default:
			return false
		}
	}
	move := func(after time.Duration, dx, dy int) touch { return touch{at: at(after), moves: true, dx: dx, dy: dy} }
	key := func(after time.Duration) touch { return touch{at: at(after)} }
	down := func(after time.Duration) touch { return touch{at: at(after), escape: true, down: true} }
	up := func(after time.Duration) touch { return touch{at: at(after), escape: true} }
	made := func(list ...touch) []touch {
		for i := range list {
			list[i].made = true
		}
		return list
	}
	slow, shakes, fast := []touch{}, []touch{}, []touch{}
	for i := range 40 {
		slow = append(slow, move(time.Duration(i)*100*ms, 1, 1))
		shakes = append(shakes, move(time.Duration(i)*8*ms, 4-8*(i%2), 0))
		fast = append(fast, move(time.Duration(i)*8*ms, 1, 0))
	}
	for _, x := range []struct {
		name  string
		input []touch
		last  time.Duration // of a person; below 0 is never
		twice bool
	}{
		{"nothing", nil, -1, false},
		{"a key or a button", []touch{key(0), key(300 * ms)}, 300 * ms, false},
		{"one jerk of the mouse", []touch{move(20*ms, 10, 0)}, 20 * ms, false},
		{"up and to the left counts too", []touch{move(20*ms, -7, -8)}, 20 * ms, false},
		{"a table that shakes", []touch{move(0, 5, 0), move(100*ms, -5, 3), move(200*ms, 4, -3)}, -1, false},
		{"a mouse that trembles for long", shakes, -1, false},
		{"a mouse that creeps", slow, -1, false},
		{"a mouse that goes on slowly", fast, 312 * ms, false},
		{"10 pixels in more than half a second", []touch{move(0, 6, 0), move(501*ms, 6, 0)}, -1, false},
		{"10 pixels in half a second, whenever that began", []touch{move(0, 1, 0), move(400*ms, 6, 0), move(800*ms, 6, 0)}, 800 * ms, false},
		{"input of a program", made(move(0, 500, 0), key(20*ms), down(40*ms), up(60*ms), down(80*ms)), -1, false},
		{"a program and a small move", append(made(move(0, 500, 0)), move(10*ms, 2, 0)), -1, false},
		{"Escape once", []touch{down(0), up(50 * ms)}, 50 * ms, false},
		{"Escape twice", []touch{down(0), up(50 * ms), down(400 * ms)}, 400 * ms, true},
		{"Escape twice, too slowly", []touch{down(0), up(50 * ms), down(501 * ms)}, 501 * ms, false},
		{"the last two of three", []touch{down(0), up(50 * ms), down(600 * ms), up(650 * ms), down(900 * ms)}, 900 * ms, true},
		{"Escape that is held down", []touch{down(0), down(250 * ms), down(280 * ms), down(310 * ms), up(320 * ms)}, 320 * ms, false},
		{"an end of the first one that nobody heard", []touch{down(0), down(5000 * ms), up(5050 * ms), down(5300 * ms)}, 5300 * ms, true},
	} {
		p := newPerson(time.Time{})
		for _, in := range x.input {
			p.saw(in)
		}
		want := time.Time{}
		if x.last >= 0 {
			want = at(x.last)
		}
		if got := p.Last(); !got.Equal(want) || twice(p) != x.twice {
			t.Errorf("%s: a person at %v and not %v, Escape twice %v", x.name, got.Sub(start), want.Sub(start), twice(p))
		}
	}

	// With Hands at work only what has its mark is of no person.
	own := func(x touch) touch { x.made, x.marked = true, true; return x }
	for _, only := range []bool{true, false} {
		p := newPerson(time.Time{})
		p.Marked(only)
		for _, in := range []touch{own(key(0)), own(down(10 * ms)), own(up(20 * ms)), own(down(30 * ms)), own(move(40*ms, 500, 0))} {
			p.saw(in)
		}
		if !p.Last().IsZero() || twice(p) {
			t.Errorf("its own input is of a person, with the mark needed %v", only)
		}
		p.saw(made(key(50 * ms))[0])
		if got := !p.Last().IsZero(); got != only {
			t.Errorf("input of another program is of a person: %v, with the mark needed %v", got, only)
		}
		p.saw(touch{at: at(60 * ms), marked: true})
		if !p.Last().Equal(at(60 * ms)) {
			t.Error("the mark alone makes it input of a program")
		}
		for _, in := range made(down(100*ms), up(110*ms), down(200*ms)) {
			p.saw(in)
		}
		if twice(p) != only {
			t.Errorf("Escape twice from afar: %v, with the mark needed %v", twice(p), only)
		}
	}

	p := newPerson(at(0))
	if !p.Last().Equal(at(0)) {
		t.Error("what came before it listened is not of a person")
	}
	p.saw(made(key(1000 * ms))[0])
	for _, x := range []struct {
		name        string
		used, now   time.Duration
		last        time.Duration
		listensAnew bool
	}{
		{"what a program did is explained", 1010 * ms, 1100 * ms, 0, false},
		{"the hook can be a moment late", 2000 * ms, 2010 * ms, 0, false},
		{"it did not come, so in doubt it is a person", 2000 * ms, 2110 * ms, 2000 * ms, true},
		{"and once is enough", 2000 * ms, 2210 * ms, 2000 * ms, false},
	} {
		if anew := p.told(at(x.used), at(x.now)); anew != x.listensAnew || !p.Last().Equal(at(x.last)) {
			t.Errorf("%s: a person at %v, listens anew %v", x.name, p.Last().Sub(start), anew)
		}
	}
	p.told(at(3000*ms), at(3010*ms))
	p.saw(made(key(3005 * ms))[0])
	if p.told(at(3000*ms), at(3110*ms)) || !p.Last().Equal(at(2000*ms)) {
		t.Error("input of a program that came late counts as a person")
	}
	if p.told(time.Time{}, at(4000*ms)); !p.Last().Equal(at(4000 * ms)) {
		t.Error("Windows tells nothing, and that is not a person")
	}
	p.deaf(true)
	if d := time.Since(p.Last()); d < 0 || d > time.Second {
		t.Errorf("nobody listens, and a person was there %v ago", d)
	}
	if p.deaf(false); !p.Last().Equal(at(4000 * ms)) {
		t.Error("it listens again")
	}
}
