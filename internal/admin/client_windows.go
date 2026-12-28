package admin

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// Held is a helper that runs, for as long as the app holds it.
type Held struct {
	c     caller
	close func()
	done  chan struct{}
}

type caller struct {
	pipe string
	file string // the helper itself, so that nobody else answers in its place
	key  ed25519.PrivateKey
}

// Start starts the helper through its task, without a prompt, and holds it.
func Start(ctx context.Context, key ed25519.PrivateKey) (*Held, error) {
	if c, err := approved(); err != nil {
		return nil, err
	} else if c.Version != Version {
		return nil, ErrOld
	}
	dir, err := place()
	if err != nil {
		return nil, err
	}
	// Again after a while: Windows does not start a second one while the last one stops.
	run := func() error { _, err := schtasks("/run", "/tn", task); return err }
	return caller{pipeName, filepath.Join(dir, program), key}.hold(ctx, run)
}

// hold starts the helper and waits until it answers, for at most fifteen seconds.
func (c caller) hold(ctx context.Context, run func() error) (*Held, error) {
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var ran time.Time
	for {
		if time.Since(ran) > 3*time.Second {
			if err := run(); err != nil {
				return nil, err
			}
			ran = time.Now()
		}
		l, err := c.ask(ctx, body{Hold: true})
		if err == nil {
			if err = l.get(ctx, &answer{}); err == nil {
				h := &Held{c: c, done: make(chan struct{})}
				over := make(chan struct{})
				h.close = sync.OnceFunc(func() { close(over) })
				go h.watch(l, over)
				return h, nil
			}
			windows.CloseHandle(l.h)
		}
		if errors.Is(err, ErrOld) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the helper does not answer: %w", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (h *Held) watch(l line, over chan struct{}) {
	defer close(h.done)
	defer windows.CloseHandle(l.h)
	for {
		select {
		case <-over:
			return
		case <-time.After(5 * look):
		}
		if _, err := l.waiting(); err != nil {
			return
		}
	}
}

// Done is closed when the helper is gone.
func (h *Held) Done() <-chan struct{} { return h.done }

// Close lets the helper go. It stops, with all that it still runs.
func (h *Held) Close() { h.close(); <-h.done }

// Run runs one command as administrator. When ctx ends, the command is stopped with
// all that it started.
func (h *Held) Run(ctx context.Context, t Task) (string, error) {
	l, err := h.c.ask(ctx, body{Run: &t})
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(l.h)
	var a answer
	if err := l.get(ctx, &a); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("the helper stopped: %w", err)
	}
	if a.Problem != "" {
		return a.Text, errors.New(a.Problem)
	}
	return a.Text, nil
}

// ask opens the pipe, looks who answers there, and sends one signed message.
func (c caller) ask(ctx context.Context, b body) (line, error) {
	name, err := windows.UTF16PtrFromString(c.pipe)
	if err != nil {
		return line{}, err
	}
	var h windows.Handle
	for {
		// Whoever answers may not act as the user.
		h, err = windows.CreateFile(name, mayUse, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			break
		}
		select {
		case <-ctx.Done():
			return line{}, ctx.Err()
		case <-time.After(look):
		}
	}
	if err != nil {
		return line{}, err
	}
	l := line{h}
	if err := c.say(ctx, l, b); err != nil {
		windows.CloseHandle(h)
		return line{}, err
	}
	return l, nil
}

func (c caller) say(ctx context.Context, l line, b body) error {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(l.h, &pid); err != nil {
		return err
	}
	if file, err := fileOf(pid); err != nil {
		return err
	} else if !strings.EqualFold(file, c.file) {
		return errors.New("another program answers in the place of the helper")
	}
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var hi hello
	if err := l.get(short, &hi); err != nil {
		return err
	}
	if hi.Version != Version {
		return ErrOld
	}
	text, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return l.put(ask{text, ed25519.Sign(c.key, signed(hi.Nonce, text))})
}

// Log gives the last commands, the newest first.
func Log(most int) ([]Line, error) {
	dir, err := place()
	if err != nil {
		return nil, err
	}
	list, err := readLog(filepath.Join(dir, logged), most)
	if err != nil || len(list) >= most {
		return list, err
	}
	old, err := readLog(filepath.Join(dir, logged+".old"), most-len(list))
	// One that ran while the log was renamed began in the old one and ended in the new one.
	old = slices.DeleteFunc(old, func(x Line) bool {
		return x.Running && slices.ContainsFunc(list, func(y Line) bool { return y.At.Equal(x.At) && y.Session == x.Session })
	})
	return append(list, old...), err
}

func readLog(file string, most int) ([]Line, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	var list []Line
	in := bufio.NewScanner(f)
	in.Buffer(nil, 2*mostLine)
	for in.Scan() {
		var x Line
		if json.Unmarshal(in.Bytes(), &x) != nil {
			continue
		}
		if !x.Running { // the line of its beginning goes away for that of its end
			for i := len(list) - 1; i >= 0; i-- {
				if list[i].Running && list[i].At.Equal(x.At) && list[i].Session == x.Session {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
		}
		list = append(list, x)
	}
	if n := len(list) - most; n > 0 {
		list = list[n:]
	}
	out := make([]Line, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		out = append(out, list[i])
	}
	return out, in.Err()
}
