package app

import (
	"context"
	_ "embed"
	"errors"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// aimPicture is a drawn screen of 2560 x 1440, made as small as a picture of
// the desktop is. It has the buttons of aimButtons and nothing of anybody.
//
//go:embed aim.jpg
var aimPicture []byte

// aimButtons are where its buttons are on that screen: the middle and the size.
var aimButtons = []struct {
	name                string
	x, y, width, height float64
}{
	{"Copy", 243, 180, 42, 22},
	{"Reset", 715, 104, 44, 22},
	{"Attach", 1340, 193, 49, 22},
	{"Scan", 2360, 117, 40, 22},
	{"Freeze", 273, 296, 49, 22},
	{"Pause", 882, 400, 46, 22},
	{"Import", 1736, 283, 51, 22},
	{"Rename", 2221, 306, 58, 22},
	{"Verify", 245, 514, 45, 22},
	{"Undo", 701, 582, 44, 22},
	{"Filter", 1690, 554, 41, 22},
	{"Launch", 2028, 523, 53, 22},
	{"Detach", 457, 762, 52, 22},
	{"Paste", 1137, 871, 43, 22},
	{"Sort", 1379, 749, 36, 22},
	{"Clear", 2410, 847, 42, 22},
	{"Resume", 458, 991, 57, 22},
	{"Backup", 1109, 1076, 53, 22},
	{"Trace", 1606, 1092, 43, 22},
	{"Mute", 2037, 1069, 43, 22},
	{"Split", 407, 1202, 38, 22},
	{"Merge", 749, 1212, 50, 22},
	{"Patch", 1713, 1242, 44, 22},
	{"Dump", 2341, 1285, 48, 22},
}

const (
	aimWide, aimHigh = 2560, 1440 // the drawn screen
	aimSmall         = 1280       // how wide its picture is
	aimPass          = 22         // buttons that a model has to hit
)

var aimTime = 3 * time.Minute // for one question; a model may think first

var errNoAim = errors.New("only a local model that reads images can be tested")

// aims keeps the tests that run. What they found is with the account.
type aims struct {
	one    sync.Mutex // held during a test, so that there is one at a time
	mu     sync.Mutex
	run    map[aimed]chan struct{} // closed at the end
	silent map[aimed]bool          // the last test had no answer
}

// aimed is an own model of an account.
type aimed struct{ account, model string }

// pointing tells a model how to give places. The test and the desktop say it in
// the same words, because a model answers in another way to other words.
func pointing(way string) string {
	if way == agent.Scale {
		return "Places: x runs from 0 at the left edge of the picture to 1000 at the right edge, y from 0 at the top edge to 1000 at the bottom edge, whatever the size of the picture."
	}
	return "Places are pixels in the picture."
}

// aim tests how an own model points and keeps that. If a test of it runs
// already, it waits for that one.
func (a *App) aim(account, model string) error {
	k := aimed{account, model}
	a.aims.mu.Lock()
	if end := a.aims.run[k]; end != nil {
		a.aims.mu.Unlock()
		<-end
		return nil
	}
	x, err := a.accountOf(account)
	if err != nil || !slices.Contains(x.Sees, model) {
		a.aims.mu.Unlock()
		return errNoAim
	}
	if a.aims.run == nil {
		a.aims.run, a.aims.silent = map[aimed]chan struct{}{}, map[aimed]bool{}
	}
	end := make(chan struct{})
	a.aims.run[k] = end
	a.aims.mu.Unlock()

	a.aims.one.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-a.desks.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	found, err := tryAim(ctx, x, model)
	cancel()
	a.aims.one.Unlock()
	if err == nil {
		err = a.keep(func(c *Config) {
			c.Accounts = slices.Clone(c.Accounts)
			for i := range c.Accounts {
				if x := &c.Accounts[i]; x.ID == account && slices.Contains(x.Sees, model) { // a person may have changed that meanwhile
					x.Aims = append(without(x.Aims, model), found)
				}
			}
		})
	}
	a.aims.mu.Lock()
	a.aims.silent[k] = err != nil
	delete(a.aims.run, k)
	a.aims.mu.Unlock()
	close(end)
	return err
}

// tryAim asks in each way until one passes. An error says that nothing is known.
func tryAim(ctx context.Context, x agent.Account, model string) (agent.Outcome, error) {
	names := []string{}
	for _, b := range aimButtons {
		names = append(names, b.name)
	}
	best := agent.Outcome{Model: model, Of: len(aimButtons)}
	for _, way := range []string{agent.Scale, agent.Pixels} {
		one, cancel := context.WithTimeout(ctx, aimTime)
		spots, err := agent.Aim(one, x, model, aimPicture, names, pointing(way))
		cancel()
		if errors.Is(err, agent.ErrNoAnswer) {
			return best, err
		}
		hits, off := score(spots, way) // none, if it did not say where
		if hits > best.Hits {
			best.Hits, best.Off = hits, off
		}
		if hits >= aimPass {
			best.Way = way
			break
		}
	}
	best.At = time.Now().UnixMilli()
	return best, nil
}

// score counts the places inside their button, and how far off the furthest of
// those is.
func score(spots []agent.Spot, way string) (hits, off int) {
	for i, s := range spots {
		b, x, y := aimButtons[i], s.X*aimWide/aimSmall, s.Y*aimWide/aimSmall
		if way == agent.Scale {
			x, y = s.X*aimWide/1000, s.Y*aimHigh/1000
		}
		dx, dy := math.Abs(x-b.x), math.Abs(y-b.y)
		if dx <= b.width/2 && dy <= b.height/2 {
			hits++
			off = max(off, int(math.Ceil(max(dx, dy))))
		}
	}
	return hits, off
}

func without(list []agent.Outcome, model string) []agent.Outcome {
	return slices.DeleteFunc(slices.Clone(list), func(o agent.Outcome) bool { return o.Model == model })
}

// outcome is what is known of how an own model points.
func outcome(x agent.Account, model string) (agent.Outcome, bool) {
	i := slices.IndexFunc(x.Aims, func(o agent.Outcome) bool { return o.Model == model })
	if i < 0 {
		return agent.Outcome{}, false
	}
	return x.Aims[i], true
}

// aimAll tests the own models that read images and were never tested.
func (a *App) aimAll() {
	for _, x := range a.Config().Accounts {
		for _, m := range x.Sees {
			if _, ok := outcome(x, m); !ok && x.Kind == wire.Own {
				go a.aim(x.ID, m)
			}
		}
	}
}

// aimState is what the window shows of it. It goes nowhere else, so it is not
// with the accounts, which the server gets too.
func (a *App) aimState() []map[string]any {
	list := a.Config().Accounts
	a.aims.mu.Lock()
	defer a.aims.mu.Unlock()
	out := []map[string]any{}
	for _, x := range list {
		if x.Kind != wire.Own {
			continue
		}
		for _, m := range x.Sees {
			o, known := outcome(x, m)
			k := aimed{x.ID, m}
			out = append(out, map[string]any{"account": x.ID, "model": m, "known": known, "way": o.Way, "hits": o.Hits, "of": o.Of, "off": o.Off,
				"busy": a.aims.run[k] != nil, "silent": a.aims.silent[k]})
		}
	}
	return out
}
