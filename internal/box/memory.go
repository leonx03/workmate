package box

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	mem "github.com/leonx03/workmate/internal/memory"
)

// Room looks at the memory of the machine that Docker runs in, if that is
// another one than this computer: on Windows it is a virtual machine. The name
// of a running sandbox is needed for Docker Desktop, and may be empty.
func (e *Engine) Room(ctx context.Context, name string) (m mem.Room, other bool, err error) {
	e.mu.Lock()
	path := slices.Clone(e.path)
	e.mu.Unlock()
	if runtime.GOOS == "linux" || path == nil {
		return m, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	look := []string{"cat", "/proc/meminfo"}
	if len(path) > 1 { // through WSL, where the last word is docker
		path = append(path[:len(path)-1], look...)
	} else if name != "" {
		path = append(path, append([]string{"exec", name}, look...)...)
	} else {
		return m, false, nil
	}
	c := exec.CommandContext(ctx, path[0], path[1:]...)
	c.WaitDelay = time.Second
	quiet(c)
	out, err := run(c, nil)
	if err != nil {
		return m, true, err
	}
	m, err = mem.Read(bytes.NewReader(out))
	return m, true, err
}

// Name is what Docker calls this sandbox.
func (b *Box) Name() string { return b.name }

// Use tells how much memory sandboxes use, by name. One that just ended is
// not in it.
func (e *Engine) Use(ctx context.Context, names ...string) (map[string]uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Without names, because one that is gone would fail the others.
	out, err := run(e.command(ctx, "stats", "--no-stream", "--format", "{{.Name}} {{.MemUsage}}"))
	if err != nil {
		return nil, err
	}
	all := map[string]uint64{}
	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) > 1 && slices.Contains(names, f[0]) {
			if n := size(f[1]); n > 0 {
				all[f[0]] = n
			}
		}
	}
	return all, nil
}

// size reads what Docker writes, such as 113.4MiB.
func size(s string) uint64 {
	i := strings.IndexFunc(s, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
	if i < 0 {
		return 0
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	unit := slices.Index([]string{"B", "KiB", "MiB", "GiB", "TiB"}, s[i:])
	if err != nil || unit < 0 {
		return 0
	}
	return uint64(n * float64(uint64(1)<<(10*unit)))
}
