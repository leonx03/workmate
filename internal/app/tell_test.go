package app

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// slowFirst keeps the first message about folders waiting, so that the next one
// could overtake it, and remembers what arrived last.
type slowFirst struct {
	mu   sync.Mutex
	n    int
	last string
}

func (s *slowFirst) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/api/app/folders" {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.n++
		first := s.n == 1
		s.mu.Unlock()
		if first {
			time.Sleep(200 * time.Millisecond)
		}
		s.mu.Lock()
		s.last = string(b)
		s.mu.Unlock()
	}
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

func TestTheServerKeepsTheNewestRules(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &slowFirst{}
	a, err := Open(Options{Dir: filepath.Join(dir, "app"), Client: &http.Client{Transport: s}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	a.setLink(Linked)
	shop := wire.Folder{Path: filepath.Join(dir, "shop"), Sandbox: true}
	a.keep(func(c *Config) { c.Folders = []wire.Folder{shop} })
	var wg sync.WaitGroup
	wg.Go(func() { a.tellFolders(t.Context()) })
	time.Sleep(50 * time.Millisecond) // the first one is on its way
	shop.Direct = true
	a.keep(func(c *Config) { c.Folders = []wire.Folder{shop} })
	wg.Go(func() { a.tellFolders(t.Context()) })
	wg.Wait()
	if s.n != 2 || !strings.Contains(s.last, `"direct":true`) {
		t.Errorf("after %d messages the server has %s", s.n, s.last)
	}
}
