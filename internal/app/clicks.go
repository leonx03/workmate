package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/store"
)

const (
	clicksFor  = 30 * 24 * time.Hour // how long they are kept
	clicksMost = 20000               // lines; above that a tenth goes at once
)

// Outcomes of a step with a place. What is kept says no more than these words,
// because an error can hold a title or something from the screen.
const (
	pointChanged = "changed"       // a click, and the window changed
	pointSame    = "same"          // a click, and nothing changed
	pointDone    = "done"          // another step
	pointHeld    = "held"          // the same place again, without a closer look
	pointMoved   = "moved"         // the window was not where the model saw it
	pointOther   = "other-program" // the place is not of the approved program
	pointWaited  = "waited"        // a person was needed, or the task ended
	pointRefused = "refused"       // anything else
)

var (
	errHeld       = errors.New("a click on this place changed nothing before. Look closer first, with look and x and y")
	errMoved      = errors.New("the window in front moved or changed since your picture")
	errNotProgram = errors.New("this place belongs to another program")
)

// point is what is kept of a step with a place: no text, title or picture.
type point struct {
	At      int64   `json:"at"`
	Account string  `json:"account"`
	Model   string  `json:"model"`
	Program string  `json:"program"`
	Do      string  `json:"do"`
	Way     string  `json:"way"`
	X       float64 `json:"x"` // as the model gave it
	Y       float64 `json:"y"`
	Screen  *[2]int `json:"screen,omitempty"` // where that is
	Closer  bool    `json:"closer,omitempty"` // it pointed in a sharp part
	Outcome string  `json:"outcome"`
}

func (p point) when() int64 { return p.At }

// clicks keeps those.
type clicks struct{ filed[point] }

// filed is a file with lines on this computer. The server never gets them.
type filed[T interface{ when() int64 }] struct {
	mu   sync.Mutex
	path string
	n    int // lines in the file
}

// add keeps one. That it does not work never stops a step.
func (c *filed[T]) add(p T) {
	b, err := json.Marshal(p)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n >= clicksMost {
		c.trim(time.UnixMilli(p.when()), clicksMost-clicksMost/10)
	}
	f, err := os.OpenFile(c.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err == nil {
		c.n++
	}
}

// read gives all that can be read. The caller holds the lock.
func (c *filed[T]) read() (all []T) {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return nil
	}
	for lines := bufio.NewScanner(bytes.NewReader(b)); lines.Scan(); {
		var p T
		if json.Unmarshal(lines.Bytes(), &p) == nil && p.when() > 0 {
			all = append(all, p)
		}
	}
	return all
}

// trim takes away what is too old, and the oldest above most. The caller holds
// the lock.
func (c *filed[T]) trim(now time.Time, most int) {
	if _, err := os.Stat(c.path); err != nil {
		c.n = 0
		return
	}
	all := c.read()
	old := now.Add(-clicksFor).UnixMilli()
	left := slices.DeleteFunc(all, func(p T) bool { return p.when() < old })
	left = left[max(len(left)-most, 0):]
	var b bytes.Buffer
	for _, p := range left {
		l, _ := json.Marshal(p)
		b.Write(append(l, '\n'))
	}
	if store.WriteFile(c.path, b.Bytes()) == nil {
		c.n = len(left)
	}
}

func (c *filed[T]) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trim(now, clicksMost)
}

func (c *filed[T]) clear() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Remove(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("this could not be cleared: the file cannot be deleted now")
	}
	c.n = 0
	return nil
}

// clickSum is how one model did in one program.
type clickSum struct {
	Model   string `json:"model"`
	Program string `json:"program"`
	Clicks  int    `json:"clicks"`
	Same    int    `json:"same"`   // of those, that changed nothing
	Closer  int    `json:"closer"` // looks from nearby
}

func (c *clicks) sums(now time.Time) []clickSum {
	c.mu.Lock()
	all := c.read()
	c.mu.Unlock()
	out, old := []clickSum{}, now.Add(-clicksFor).UnixMilli()
	for _, p := range all {
		if p.At < old {
			continue
		}
		i := slices.IndexFunc(out, func(s clickSum) bool { return s.Model == p.Model && s.Program == p.Program })
		if i < 0 {
			i, out = len(out), append(out, clickSum{Model: p.Model, Program: p.Program})
		}
		switch {
		case p.Do == doCloser:
			out[i].Closer++
		case p.Outcome == pointSame:
			out[i].Same++
			out[i].Clicks++
		case p.Outcome == pointChanged:
			out[i].Clicks++
		}
	}
	out = slices.DeleteFunc(out, func(s clickSum) bool { return s.Clicks+s.Closer == 0 })
	inorder.Sort(out, func(a, b clickSum) int {
		if a.Clicks != b.Clicks {
			return b.Clicks - a.Clicks
		}
		return strings.Compare(a.Program+a.Model, b.Program+b.Model)
	})
	return out
}

func (a *App) watchClicks(ctx context.Context) {
	for ctx.Err() == nil {
		a.clicks.sweep(time.Now())
		a.halts.sweep(time.Now())
		pause(ctx, 24*time.Hour)
	}
}

const doCloser = "closer" // a look from nearby, among the steps

// pointed keeps what came of a step with a place. At is nil if it never got one
// on the screen.
func (a *App) pointed(t *task, do string, x, y float64, at *[2]int, err error, changed bool) {
	w := a.works.get(t.session)
	p := point{At: time.Now().UnixMilli(), Account: w.Account, Model: w.Real, Program: t.program.Name, Do: do, Way: t.way, X: x, Y: y, Screen: at, Closer: t.near, Outcome: pointDone}
	if p.Model == "" {
		p.Model = w.Model
	}
	h := (*desk.Halt)(nil)
	switch {
	case errors.Is(err, errHeld):
		p.Outcome = pointHeld
	case errors.Is(err, errMoved):
		p.Outcome = pointMoved
	case errors.Is(err, errNotProgram):
		p.Outcome = pointOther
	case errors.As(err, &h), errors.Is(err, context.Canceled):
		p.Outcome = pointWaited
	case err != nil:
		p.Outcome = pointRefused
	case do == desk.Click && changed:
		p.Outcome = pointChanged
	case do == desk.Click:
		p.Outcome = pointSame
	}
	a.clicks.add(p)
}
