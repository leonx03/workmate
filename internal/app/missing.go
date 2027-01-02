package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/rights"
)

var missingEvery = time.Minute // a test does not wait that long

// missing is what the server knows of folders that are not on this disk, and of those
// that stay after their session was deleted.
type missing struct {
	mu         sync.Mutex
	gone, left told
}

type told struct {
	list  []string
	known bool // the server has it
}

// notFound lists the folders that are linked, have a session or were deleted,
// and are not on the disk. Of folders in each other it gives the outer one. It
// only looks: a disk that is not connected looks the same as a folder that went.
func (a *App) notFound() []string {
	cfg := a.Config()
	cfg.Folders = a.moves.here(cfg.Folders)
	look, own := []string{}, map[string]bool{}
	for _, f := range cfg.Folders {
		look = append(look, f.Path)
	}
	for _, x := range cfg.Deleted {
		look = append(look, x.Path)
	}
	a.works.mu.Lock()
	for _, w := range a.works.all {
		if w.Folder != "" {
			look = append(look, w.Folder)
			own[w.Folder] = own[w.Folder] || w.Apart
		}
	}
	a.works.mu.Unlock()
	slices.SortFunc(look, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	out := []string{}
	for _, path := range slices.Compact(look) {
		if rights.Around(cfg.Folders, path) == nil && !own[path] || slices.ContainsFunc(out, func(up string) bool { return within(up, path) }) {
			continue
		}
		if notThere(path) {
			out = append(out, path)
		}
	}
	return out
}

func notThere(path string) bool {
	st, err := os.Stat(path)
	return err != nil && !errors.Is(err, fs.ErrPermission) || err == nil && !st.IsDir()
}

// tellMissing tells the server which folders are not there, and which stay without a
// session, if that changed. An older server does not know these messages, and then
// nothing is marked.
func (a *App) tellMissing(ctx context.Context, again bool) {
	m := &a.missing
	m.mu.Lock()
	defer m.mu.Unlock()
	if again {
		m.gone.known, m.left.known = false, false
	}
	if a.LinkState() != Linked {
		return
	}
	tell := func(t *told, to string, now []string) {
		if t.known && slices.Equal(t.list, now) {
			return
		}
		if b, err := json.Marshal(now); err == nil {
			t.list, t.known = now, a.post(ctx, to, b) == nil
		}
	}
	tell(&m.gone, "/api/app/missing", a.notFound())
	tell(&m.left, "/api/app/left", a.leftOwn())
}

func (a *App) watchMissing(ctx context.Context) {
	for ctx.Err() == nil {
		a.tellDrives(ctx)
		pause(ctx, missingEvery)
		a.settleOpened(ctx)
		a.tellMissing(ctx, false)
	}
}
