package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	agentNeeds  = 1 << 30          // free memory that a new agent gets, before it is known what it uses
	blame       = 2 << 30          // an agent that uses less is not why memory runs out
	settles     = 30 * time.Second // after this it counts for what it uses
	memoryEvery = 5 * time.Second
	coarse      = 32 << 20 // smaller changes are no news
)

// spare is how much memory Workmate leaves free for everything else.
func spare(total uint64) uint64 { return min(max(total/8, 1<<30), 4<<30) }

// waiting is the line of sessions whose agent waits for memory.
type waiting struct {
	mu    sync.Mutex
	line  []string
	waits map[string]context.CancelFunc
	fresh map[string]time.Time // agents that started a moment ago, by session
	most  map[string]uint64    // that a session used in this turn, for its diagnosis
	now   *wire.Memory         // what the server knows, or is about to
}

// stop takes a session out of the line.
func (w *waiting) stop(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cancel := w.waits[session]; cancel != nil {
		cancel()
	}
}

// starts is told that the agent of a session starts now.
func (w *waiting) starts(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fresh[session] = time.Now()
}

// starting counts the agents that started a moment ago.
func (w *waiting) starting() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	maps.DeleteFunc(w.fresh, func(_ string, t time.Time) bool { return time.Since(t) > settles })
	return uint64(len(w.fresh))
}

// peak returns the most that a session used, and begins anew.
func (w *waiting) peak(session string) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.most[session]
	delete(w.most, session)
	return n
}

func (w *waiting) first(session string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.line[0] == session
}

// waitForRoom waits until there is memory for one more agent. Idle agents go
// first, but none with work in the background if there is enough once those that just
// started count for what they use. It fails only if a person or the end of the app stops it.
func (a *App) waitForRoom(ctx context.Context, session string, boxed bool) error {
	w := &a.memory
	a.update.leave(session)
	defer a.update.enter(ctx, session)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.mu.Lock()
	w.line = append(w.line, session)
	w.waits[session] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.line = slices.DeleteFunc(w.line, func(s string) bool { return s == session })
		delete(w.waits, session)
	}()
	return a.waitUntil(ctx, session, "wait for free memory", func() (why string, ok bool) {
		if !w.first(session) {
			return othersFirst, false
		}
		why, settling := a.short(ctx, boxed)
		if why == "" {
			w.starts(session)
			return "", true
		}
		if a.opt.Agent.MakeRoom(ctx, !settling) {
			return "", false // it needs a moment to go
		}
		return why, false
	})
}

// waitUntil waits until look says that the agent of a session can start. It looks again each
// roomEvery, and why it waits shows in the conversation as a step with this text. Who calls it left the
// update, so that does not wait for it, and enters again after it.
func (a *App) waitUntil(ctx context.Context, session, text string, look func() (why string, ok bool)) error {
	told := ""
	say := func(ev wire.Event) {
		ev.ID, ev.At = told, time.Now().UnixMilli()
		a.record(session, ev)
	}
	for {
		if err := ctx.Err(); err != nil {
			if told != "" {
				say(wire.Event{Kind: wire.Result, Text: "Stopped before there was room."})
			}
			return err
		}
		if a.update.held() { // the same message comes again if this app is replaced
			if told != "" {
				say(wire.Event{Kind: wire.Result, OK: true, Text: "Workmate is being updated. This goes on after that."})
				told = ""
			}
			a.update.enter(ctx, session)
			a.update.leave(session)
			continue
		}
		why, ok := look()
		if ok {
			if told != "" {
				say(wire.Event{Kind: wire.Result, OK: true, Text: "There is room now."})
			}
			return nil
		}
		if told == "" && why != "" {
			told = store.NewID()
			say(wire.Event{Kind: wire.Tool, Tool: wire.Self, Text: text, Detail: why + " The agent starts by itself once there is room. Stop takes the message back."})
		}
		pause(ctx, roomEvery)
	}
}

// roomEvery is how often a session that waits for room looks again.
var roomEvery = time.Second

const othersFirst = "Other sessions wait for memory too, and were first."

// noRoom says why an agent for which it is not worth waiting cannot start now, or
// nothing if it can.
func (a *App) noRoom(ctx context.Context, boxed bool) string {
	a.memory.mu.Lock()
	others := len(a.memory.line) > 0
	a.memory.mu.Unlock()
	if others {
		return othersFirst
	}
	why, _ := a.short(ctx, boxed)
	return why
}

// short says why there is no room for one more agent, or nothing if there is.
// One agent may always run, or a small computer could do nothing at all. Settling is
// that only the part kept for those that just started is lacking.
func (a *App) short(ctx context.Context, boxed bool) (why string, settling bool) {
	starting := a.memory.starting()
	if starting == 0 && a.opt.Agent.Busy()+a.opt.Agent.Idle() == 0 {
		return "", false
	}
	for _, m := range a.rooms(ctx, boxed) {
		need := spare(m.Total) + (starting+1)*agentNeeds
		if m.Free >= need {
			continue
		}
		if why == "" {
			why, settling = fmt.Sprintf("%s is free of %s, and one more agent needs %s to be free.", inGB(m.Free), inGB(m.Total), inGB(need)), true
		}
		settling = settling && m.Free >= need-starting*agentNeeds
	}
	return why, settling
}

func inGB(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

// rooms looks at the memory that an agent would use: that of this computer
// and, for a sandbox on Windows, that of the machine in which Docker runs.
// What cannot be read holds nothing up.
func (a *App) rooms(ctx context.Context, boxed bool) (list []memory.Room) {
	if m, err := a.opt.Memory(); err == nil {
		list = append(list, m)
	}
	if boxed {
		name := ""
		for _, name = range a.boxNames() {
			break
		}
		if m, other, err := a.opt.Sandbox.Room(ctx, name); err == nil && other {
			list = append(list, m)
		}
	}
	return list
}

// boxNames gives the running sandboxes by session, by the name in Docker.
func (a *App) boxNames() map[string]string {
	a.boxes.mu.Lock()
	defer a.boxes.mu.Unlock()
	out := map[string]string{}
	for session, b := range a.boxes.all {
		if !b.Over() {
			out[session] = b.Name()
		}
	}
	return out
}

// Memory is how the memory of this computer is doing, or nothing if it does not say.
func (a *App) Memory() *wire.Memory {
	a.memory.mu.Lock()
	defer a.memory.mu.Unlock()
	return a.memory.now
}

// watchMemory tells what each session uses, and steps in when a computer is
// almost out of memory: idle agents go, then one by one those that only have
// something in the background, and if that is not enough, the session that uses most.
func (a *App) watchMemory(ctx context.Context) {
	low := 0
	for ctx.Err() == nil {
		use := a.measureMemory(ctx)
		if boxes := a.boxNames(); !a.almostOut(ctx, false) && (len(boxes) == 0 || !a.almostOut(ctx, true)) {
			low = 0
		} else if a.opt.Agent.Trim(0) == 0 && !a.opt.Agent.MakeRoom(ctx, true) {
			// Twice in a row, so that a short peak does no harm.
			if low++; low > 1 {
				low = 0
				a.endLargest(use)
			}
		}
		pause(ctx, memoryEvery)
	}
}

func (a *App) almostOut(ctx context.Context, boxed bool) bool {
	return slices.ContainsFunc(a.rooms(ctx, boxed), func(m memory.Room) bool { return m.Free < spare(m.Total)/2 })
}

func (a *App) endLargest(use map[string]uint64) {
	most := ""
	for session, n := range use {
		if n > use[most] {
			most = session
		}
	}
	// Ending small ones would cost work and give nothing back.
	if use[most] < blame {
		return
	}
	log.Printf("almost out of memory: a session with %s was stopped", inGB(use[most]))
	a.opt.Agent.End(most, "This computer was almost out of memory, and this session used the most: "+inGB(use[most])+". Its files are still there.")
}

// measureMemory tells how much each session with an agent uses, also to the
// server if that is news.
func (a *App) measureMemory(ctx context.Context) map[string]uint64 {
	use := a.opt.Agent.Memory()
	if use == nil {
		use = map[string]uint64{}
	}
	if boxes := a.boxNames(); len(boxes) > 0 {
		if all, err := a.opt.Sandbox.Use(ctx, slices.Collect(maps.Values(boxes))...); err == nil {
			for session, name := range boxes {
				if n := all[name]; n > 0 {
					use[session] = n
				}
			}
		}
	}
	a.memory.mu.Lock()
	if a.memory.most == nil {
		a.memory.most = map[string]uint64{}
	}
	for session, n := range use {
		a.memory.most[session] = max(a.memory.most[session], n)
	}
	a.memory.mu.Unlock()
	m, err := a.opt.Memory()
	if err != nil {
		return use
	}
	now := &wire.Memory{Free: m.Free / (4 * coarse) * (4 * coarse), Total: m.Total, Use: map[string]uint64{}}
	for session, n := range use {
		now.Use[session] = (n + coarse - 1) / coarse * coarse
	}
	a.memory.mu.Lock()
	was := a.memory.now
	a.memory.now = now
	a.memory.mu.Unlock()
	// Without agents, what is free changes all the time and interests nobody.
	if was == nil || !reflect.DeepEqual(was.Use, now.Use) || len(use) > 0 && was.Free != now.Free {
		if b, err := json.Marshal(now); err == nil && a.LinkState() == Linked {
			go a.post(ctx, "/api/app/memory", b)
		}
	}
	return use
}
