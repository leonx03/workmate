package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Problem says why there is no connection to the server.
type Problem struct {
	Text  string `json:"text"`  // the cause and what to do, for a person
	At    int64  `json:"at"`    // when it last went wrong
	Since int64  `json:"since"` // how long there is no connection
}

// badStatus is an answer of the server that is not what was asked for.
type badStatus int

func (s badStatus) Error() string { return fmt.Sprint("server: status ", int(s)) }

func (a *App) setLink(s string) {
	a.mu.Lock()
	was := a.link
	a.link = s
	if s != Connecting {
		a.problem = nil
	} else if was != Connecting {
		a.down = time.Now()
	}
	a.mu.Unlock()
	if was == Linked && s != Linked {
		a.deskLost()
	}
	if was != s {
		a.journal.write(map[string]string{Connecting: "link down", Waiting: "waits for approval", Linked: "link up"}[s])
	}
}

var (
	lineLate = 4 * time.Second // that nothing may come on the line while marks are under way
	lineGone = silence         // that nothing may come on it at all
)

const (
	mostLate = 2   // silent lines, before marks do not count any more
	goodRow  = 300 // marks in time, about ten minutes, that make up for one silent line
)

// patience is how long the app waits for a mark. What stands between it and the server can
// keep back what comes, and then another line is no better.
type patience struct {
	mu   sync.Mutex
	late int // silent lines that nothing made up for, at most mostLate
	good int // marks in time since then
}

// limit is lineLate, twice that after a silent line, which is still less than between two
// ticks of the server, and 0 if only lineGone counts.
func (p *patience) limit() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.late == mostLate {
		return 0
	}
	return lineLate << p.late
}

func (p *patience) silent() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.late, p.good = min(p.late+1, mostLate), 0
}

// came is told how long a mark took.
func (p *patience) came(after time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.good++; after >= lineLate {
		p.good = 0
	} else if p.good == goodRow {
		p.late, p.good = max(p.late-1, 0), 0
	}
}

// downlink is the line on which the server sends its commands, as the app hears it. It
// can fall silent without an error, while the server still answers all else.
type downlink struct {
	from  io.Reader
	came  func()                    // something did
	anew  context.CancelFunc        // lets the app make another line
	since atomic.Pointer[time.Time] // the app hears nothing since then; nil while it carries out what came
}

// Read keeps how long the app waits. Any part of a message is a sign of life.
func (l *downlink) Read(p []byte) (int, error) {
	now := time.Now()
	l.since.Store(&now)
	n, err := l.from.Read(p)
	if l.since.Store(nil); n > 0 {
		l.came()
	}
	return n, err
}

func (l *downlink) silent(limit time.Duration) bool {
	at := l.since.Load()
	return at != nil && time.Since(*at) >= limit
}

// marked is called when a mark came on the line. What the server sent before it was
// carried out by then, so also what a person pressed.
func (a *App) marked(b []byte) {
	n, _ := strconv.ParseInt(string(b), 10, 64)
	a.desks.mu.Lock()
	t := a.desks.task
	a.desks.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.marks) > 0 && t.marks[0].UnixMilli() <= n {
		a.patience.came(time.Since(t.marks[0]))
		if t.marks[0].After(t.sure) {
			t.sure = t.marks[0]
		}
		t.marks = t.marks[1:]
		t.mute.Store(false)
	}
}

// LinkState says how the connection is doing.
func (a *App) LinkState() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.link
}

// LinkProblem says what went wrong last, while there is no connection.
func (a *App) LinkProblem() *Problem {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.problem
}

// afresh forgets what went wrong, because the app now tries something else.
func (a *App) afresh() {
	a.mu.Lock()
	a.problem, a.down = nil, time.Now()
	a.mu.Unlock()
}

// failed keeps why the server could not be reached.
func (a *App) failed(err error) {
	state, cfg, text := "", a.Config(), ""
	switch {
	case cfg.Home == HomeAsk:
		return // there is nothing to reach yet
	case cfg.Home == HomeHere:
		if errors.Is(err, errNotOpen) {
			return // connect tries to open it, and knows why that does not work
		}
		text = causeHere(err)
	default:
		if a.opt.Network != nil {
			state = a.opt.Network()
		}
		text = cause(err, state, cfg.Server)
	}
	a.mu.Lock()
	if a.link != Connecting {
		a.mu.Unlock()
		return
	}
	news := a.problem == nil || a.problem.Text != text
	a.problem = &Problem{Text: text, At: time.Now().UnixMilli(), Since: a.down.UnixMilli()}
	a.mu.Unlock()
	if news {
		a.journal.write("error: " + text)
	}
}

// outOfRoom breaks the link if the server inside this app cannot store what happens. It
// comes back once the disk takes it, and until then the window says why.
func (a *App) outOfRoom(err error) {
	if ofDisk(err, true) != "" && a.Config().Home == HomeHere && a.LinkState() == Linked {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.relink()
	}
}

// cause puts an error in plain words, and says no more than what is known. The
// error itself stays out of it: it can hold the whole address that was asked
// for, with what this computer tells the server.
func cause(err error, network, server string) string {
	switch network {
	case "", "Running":
	case "NoStart":
		return "The part of Workmate for Tailscale does not start on this computer."
	case "NeedsLogin":
		return "This computer is not signed in to Tailscale. Sign in to reach your server."
	case "NeedsMachineAuth":
		return "This computer waits for approval in Tailscale. Approve it in the list of machines there."
	default:
		return "This computer is not on your Tailscale network yet. Check its internet connection."
	}
	var status badStatus
	var name *net.DNSError
	var wait net.Error
	var words *json.SyntaxError
	disk := ofDisk(err, false)
	switch {
	case errors.As(err, &status) && status == http.StatusNotFound:
		return fmt.Sprintf("What answers at %q does not know what Workmate asks for (404). Check the name of the server in Settings.", server)
	case errors.As(err, &status) && status == http.StatusForbidden:
		return fmt.Sprintf("What answers at %q refuses this computer (403). Check the name of the server in Settings, and whether this computer is still in your Tailscale network.", server)
	case disk != "":
		return disk
	case errors.As(err, &status):
		return fmt.Sprintf("The server answers with an error (%d). Its log may say why.", int(status))
	case errors.As(err, &words):
		return fmt.Sprintf("Something answers as %q, but not as a Workmate server. Check the name of the server in Settings.", server)
	case errors.As(err, &name) && name.IsNotFound:
		return fmt.Sprintf("The name %q is not found. Check the name of the server in Settings, and the internet connection of this computer.", server)
	case errors.As(err, &name):
		return fmt.Sprintf("The name %q could not be looked up. Check the internet connection of this computer.", server)
	// The network of Tailscale's library only has words for these two.
	case errors.Is(err, syscall.ECONNREFUSED), strings.Contains(err.Error(), "connection was refused"):
		return "The computer of the server is on, but refuses the connection. Check that the Workmate server runs there."
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), errors.As(err, &wait) && wait.Timeout(), strings.Contains(err.Error(), "operation timed out"):
		return "The server does not answer. Check that its computer is on and the Workmate server runs there, and that this computer has internet."
	}
	return "The connection to the server failed. Check that the Workmate server runs, and that this computer has internet."
}

// logSize is how large the log may get. The one before it stays beside it.
const logSize = 128 << 10

// journal is a small log for when something is wrong: start, stop, the
// connection and its errors. Nothing of a conversation, and no keys.
type journal struct {
	mu   sync.Mutex
	path string
}

func (j *journal) write(text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	line := time.Now().Format(time.RFC3339) + " " + strings.ReplaceAll(text, "\n", " ") + "\n"
	if st, err := os.Stat(j.path); err == nil && st.Size()+int64(len(line)) > logSize {
		if os.Rename(j.path, strings.TrimSuffix(j.path, filepath.Ext(j.path))+".old.log") != nil {
			os.Truncate(j.path, 0) // rather empty than without end
		}
	}
	f, err := os.OpenFile(j.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return // the app works without it
	}
	defer f.Close()
	f.WriteString(line)
}
