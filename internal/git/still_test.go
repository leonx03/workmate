package git

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// saysBusy is another side that says three times that it is busy, and each time waits for
// the test.
const saysBusy = "for i in 1 2 3; do echo busy >&2; echo x > busy$i; while [ ! -e go$i ]; do sleep 0.1; done; done"

// stillClock is the clock by which something stands still. Only the test moves it, so a slow
// computer is never taken for a git that stands still.
type stillClock struct {
	mu        sync.Mutex
	now, ends time.Duration
	over      func() // nil once it was called or stopped
}

func newStillClock(t *testing.T) *stillClock {
	c, was := &stillClock{}, stillTimer
	stillTimer = func(over func()) resetter {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.ends, c.over = c.now+still, over
		return c
	}
	t.Cleanup(func() { stillTimer = was })
	return c
}

func (c *stillClock) Reset(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ends = c.now + d
	return c.over != nil
}

func (c *stillClock) Stop() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.over != nil
	c.over = nil
	return was
}

func (c *stillClock) time() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// fresh says that something moved since the clock did.
func (c *stillClock) fresh() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over != nil && c.ends-c.now == still
}

func (c *stillClock) passes(d time.Duration) {
	c.mu.Lock()
	over := c.over
	if c.now += d; c.now < c.ends {
		over = nil
	} else {
		c.over = nil
	}
	c.mu.Unlock()
	if over != nil {
		over()
	}
}

// keepsBusy is beside a git with saysBusy in this folder. Each time that it moved, most of the
// limit passes. Together that is more than twice the limit.
func (c *stillClock) keepsBusy(ctx context.Context, dir string) {
	for i := range 3 {
		n := strconv.Itoa(i + 1)
		if !comesTrue(ctx, func() bool { return isThere(filepath.Join(dir, "busy"+n)) && c.fresh() }) {
			c.passes(still)    // so that a git that nobody sees moving ends, and the test fails
			for ; i < 3; i++ { // the other side of a sending goes on by itself, so it has to end too
				os.WriteFile(filepath.Join(dir, "go"+strconv.Itoa(i+1)), nil, 0o600)
			}
			return
		}
		c.passes(still * 3 / 4)
		os.WriteFile(filepath.Join(dir, "go"+n), nil, 0o600)
	}
}

// standsStill has the whole limit pass once this file is there.
func (c *stillClock) standsStill(ctx context.Context, began string) {
	comesTrue(ctx, func() bool { return isThere(began) })
	c.passes(still)
}

func comesTrue(ctx context.Context, is func() bool) bool {
	for end := time.Now().Add(time.Minute); !is(); {
		if ctx.Err() != nil || time.Now().After(end) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

func isThere(path string) bool { _, err := os.Lstat(path); return err == nil }
