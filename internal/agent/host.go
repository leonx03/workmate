// Package agent runs Claude Code and Codex and turns what they say into events.
package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	keepIdle     = 10 * time.Minute // an agent without work stops after this
	haltTime     = 10 * time.Second // to end a turn when asked, before the agent itself is ended
	mostIdle     = 4                // and the longest idle one sooner, if there are more; not counting those with long work
	leaveTime    = 10 * time.Second // for an agent to stop by itself
	maxOutput    = 8 << 10          // of a tool result, what is kept
	measureEvery = 15 * time.Second // how often to look in a long turn how full the conversation is
	maxInput     = 256 << 10        // of a tool input; a longer one is refused
)

// Host runs at most one agent per session.
type Host struct {
	Claude string   // the claude program; empty means: look for it
	Codex  string   // the same for codex
	Env    []string // extra environment, for tests
	Emit   func(session string, ev wire.Event)

	// Decide says whether an agent may do something: wire.Yes, wire.Asks or
	// wire.No. Without it, a person is asked everything.
	Decide func(session string, a Action) string

	// Kinds says of what that is asked a person could approve the kind.
	Kinds func(session string, a Action) []string

	// Why says in one plain sentence, without the point at its end, why something
	// asks, or why a command is refused if there is more to say than that.
	Why func(session string, a Action) string

	// Real says where a path leads, for the question about it. It opens nothing on
	// another computer that this session may not open.
	Real func(session, path string) string

	// After gives what has to be looked at once a person said yes, or nothing. If
	// that says no, the agent gets a no. If it gives places, the action is really
	// about those, and the person is asked once more. It can be asked again for the same
	// action, because only that is kept with a question.
	After func(session string, a Action) Afterwards

	// Keeper writes down what is asked, for an update. Without it such questions close.
	Keeper Keeper

	Tools []Tool                                                       // of Workmate itself
	Call  func(session, use, tool string, input json.RawMessage) Reply // use names it, for AnsweredOr

	// Begin is called when the turn of a message begins, before the agent can
	// have it. What it gives comes before the message. With an error the agent does
	// not get the message. If a conversation begins with it, first is what that has as
	// Notes; else there is none. It is called again if that agent did not get the message and
	// a new one does; what it gives then takes the place of what it gave before.
	Begin func(session, id string, first *string) (before string, err error)

	// Dropped gives back the messages that waited for a turn of an agent that
	// went away. A newer one may not begin before them, so it is called before any can. It may
	// not call the Host.
	Dropped func(session string, ids []string)

	// Reach lets messages of a person join the turn that runs; see join.go. Without it each one
	// waits for the end of that. It is told how far such a message is, before the agent gets it
	// and each time that this changes. With an error the agent does not get it, as with Begin.
	// Read says that the model reads one now, between the events around that. If the turn had no
	// message it is about this one from there on. Back says that the model never gets one that a
	// person stopped, if Interrupt could not say so yet. None of these three may call the Host.
	Reach func(session, id string, r Reach) error
	Read  func(session, id string)
	Back  func(session, id string)

	// GiveBack gives what was asked of a session, for its agent after a summary of the
	// conversation; see given.go. It ends with its context. Without it nothing is given.
	GiveBack func(ctx context.Context, session string) (Again, error)

	// Mark is the same at each start of the app, and differs from that of
	// other apps. What an earlier one left behind is found by it.
	Mark string

	Holder Holder // for agents directly on this computer

	// Private says that these are the agents of private threads. They hear what their sandbox
	// is, and nothing that they say goes to the log.
	Private bool
	// Bare agents have the tools of Workmate and none of their own: no commands and no files.
	Bare bool

	Thinks, Looks time.Duration // for tests: instead of thinkTime and lookEvery
	trial         *trial        // for tests

	GiveTime, GiveEvery time.Duration // the same, instead of giveTime and giveEvery

	mu      sync.Mutex
	all     map[string]*run
	closing atomic.Bool
	stage   atomic.Int32 // for an update; see pause.go
	since   atomic.Int64 // when it began to hold
	beside  atomic.Int64 // how many questions there were beside the work; see look.go

	talks sync.Map // the last conversation of each session, as a talk

	holding holding
}

// trial lets a test stand between the sessions and their agents.
type trial struct {
	made  func(process) process // gives what a session gets instead of the agent that would start
	heard func(line []byte)     // is told of each line, just before it is handled
}

// Action is what an agent wants to do.
type Action struct {
	What  string   // wire.Write, wire.Run, wire.Net, or something else that is always asked
	Paths []string // the files, if it says which
	Far   string   // for Glob: the folder that a pattern goes to, if that can be another one than it says

	Command string // for wire.Run
	Power   bool   // that is for PowerShell
	Dir     string // where it runs, if that is not the folder of the session
	Now     string // where it surely runs, as the program of the agent says; nothing if that is not known
	URL     string // for wire.Net
	Host    string // for wire.Net: what a command in the sandbox wants to reach

	Conversation string // of Claude Code, as the program itself calls it

	// Temp is the folder for temporary files that only this session has, and that its agent
	// started with. Nothing means that the agent has the ordinary one. It is only there for
	// Host.Decide, Host.Kinds and Host.Why, and never stored: an older app would not know it.
	Temp string `json:"-"`

	// Led is for Host.After alone: where each path led that was not opened, as the person
	// saw it. After fills it, and goes by it when it gets the same action again.
	Led map[string]string
}

// Tool is something an agent can ask of Workmate.
type Tool struct {
	Name, Description string
	Input             map[string]any // JSON schema
	Pictures          bool           // it can answer with one
	Always            bool           // the model sees what it is for without a search

	Brief string // a line on when to use it, which the agent gets at its start, beside its notes

	Say func(input json.RawMessage) string // what a person sees of a use, if not the usual

	Sum string // of what it is, for one that can change under the same name
}

// Reply is what a tool of Workmate answers. A picture only goes to the agent,
// never into an event.
type Reply struct {
	Text  string
	OK    bool
	Image []byte // a JPEG, or nothing
}

// Place is where an agent runs, if that is not on the computer itself.
type Place interface {
	Agent(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error)
	Close()
}

// Account is one place where models come from, on this computer.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`          // wire.Claude, wire.OpenAI or wire.Own
	Dir  string `json:"dir"`           // where the agent keeps its sign-in; empty is its own choice
	URL  string `json:"url,omitempty"` // of a server with own models
	Key  string `json:"key,omitempty"` // for that server, if it wants one

	Sees []string  `json:"sees,omitempty"` // own models that read pictures, by their full names
	Aims []Outcome `json:"aims,omitempty"` // how those point; it stays on this computer

	Start string `json:"start,omitempty"` // the script or program that starts that server
	Args  string `json:"args,omitempty"`  // what it gets, with spaces between
	Sum   string `json:"sum,omitempty"`   // of that file, as the person chose it

	Sandbox bool `json:"sandbox,omitempty"` // it signed in for the sandbox too, where the sign-in stays
}

// Job says where and how the agent of a session runs.
type Job struct {
	Session      string
	Message      string // its own name for what the agent gets now
	Folder       string
	Linked       string // the folder that Folder is a copy of, if it is one
	Account      Account
	Model        string        // empty is the first choice of the account
	Effort       string        // the same
	Conversation string        // to go on with
	History      string        // what was said before, for a new conversation
	Notes        string        // what the user wants it to know
	Latest       func() string // if set, Notes as they are by now, for when a new agent gets them
	// Files puts the files of its skills ready, in that sandbox if it is in one.
	Files func(context.Context, Place) error
	// Unsent hears that the message did not go out after that, before the end of its turn is
	// told. It may not call the Host.
	Unsent  func()
	Tools   []Tool    // of Workmate, on top of those that every session has
	Boxed   bool      // it works in a sandbox, and never outside one
	Box     Place     // that sandbox, if the agent has to start; Send takes it over
	Room    wire.Room // when to summarise
	Local   bool      // the work stays on this computer: no push, no GitHub
	Added   []File    // files that came with the message
	Again   *Again    // what comes before the message, unless the agent got it since the last summary
	Earlier string    // the folder with those of earlier messages, if there are any
	Hidden  []string  // files and folders that the agent may not read; a name in it can be a pattern
	Copies  []string  // patterns of more that it leaves out of a search
	Rules   string    // the file for these, if they are too long for its command line
	Only    bool      // it works with Model and no other; that is its full name then. See only.go
	Since   time.Time // when the message came in, to measure from
	Joins   bool      // a person sent the message, so it may join the turn that runs
	Anew    bool      // a new conversation begins with this message; History is what was said before
	Tooled  bool      // a person just turned a tool on, so an agent that does not have it yet may not take this

	// Temp makes the folder for temporary files of this session, and says where it is. It is asked
	// before each start of an agent directly on this computer, and without a lock, because it can
	// take a moment. Nothing means that this agent starts with the ordinary one, as without Temp.
	Temp func() string
	temp *string // what it said, for the agent that starts next
}

// errNoTemp says that an agent has to start, and that nobody asked for its temporary folder yet.
var errNoTemp = errors.New("its temporary folder is not known yet")

// ErrNoBox says that the agent has to start in a sandbox, but got none.
var ErrNoBox = errors.New("the sandbox of this session is gone")

// Command makes a command of the agent in the sandbox of a job.
func (j Job) Command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return j.Box.Agent(ctx, j.Folder, boxEnv(j.Account), args...)
}

const closed = "Workmate stopped the agent on this computer"

type run struct {
	host    *Host
	session string
	folder  string
	account Account
	notes   string
	latest  func() string // gives those as they are by now, until the agent gets them
	anew    bool          // it began without a conversation
	tools   []Tool
	group   process // the agent and all that it started
	p       protocol
	box     Place
	model   string // it started with
	only    bool   // it works with that one and no other; see Job.Only
	size    int    // of an own model, as a person gave it
	temp    string // the folder for temporary files that it started with, if that is its own; never changes

	mu      sync.Mutex // guards stdin and the fields below, and those of p
	stdin   io.WriteCloser
	feed    *feed               // the same, also once stdin is closed; never changes
	upto    int64               // of the feed: where the message of this turn ends
	again   *turn               // this turn, as long as a new agent could get it
	laying  *laying             // what has to be ready before the message of this turn goes out
	asks    map[string]question // that are open
	stale   bool                // its next message needs a new agent
	leaves  string              // why it goes as soon as it is at rest, if it does; see Bind
	turns   int                 // messages not answered yet
	begun   bool                // the current turn is going on
	ending  atomic.Bool         // Workmate ends it now
	queue   []turn              // of those, the ones that wait for the current turn
	joined  []*waiting          // messages for the current turn that the model did not read yet; not in turns
	now     turn                // the current or last one
	context wire.Context        // how full the conversation is
	told    int                 // what the server knows of that
	low     int                 // what was left after the last summary
	over    bool                // a turn ended after which a summary may come
	idle    *time.Timer
	held    int       // messages that are being made ready for it
	began   time.Time // when it last got work or finished it
	halted  bool      // a person stopped this turn
	halts   int       // how often that happened
	ended   string    // why Workmate stopped it, if it did

	under []request // the tools of Workmate that are under way, in the order that they came

	gauge gauge
	pause pausing
	given giving
	work  sync.Mutex // held while something that the agent asks is handled; taken before mu
	heard int64      // bytes of what the agent said that were handled; work guards this and the next two
	deaf  bool       // nothing more is heard here: the agent said all, or another app goes on with it
	wrong bool       // it answered with another model than its only one: what it still says does not count

	gone chan struct{} // closed when the program has ended
}

// Afterwards is what is only looked at after a yes; see Host.After.
type Afterwards func() (really []string, ok bool)

// question waits for a person.
type question struct {
	rest  bool            // a person can answer it for the rest of the session
	raw   json.RawMessage // what p needs to answer
	kinds []string        // that a person can approve with it
	here  bool            // only at this computer it can be approved
	done  chan Said       // for a question of Workmate itself, instead of p
	alone bool            // the same, but its tool only begins after the answer; see asker
	act   *Action         // what after is about, if there is one: after can be made from it again
	after Afterwards      // it gives the last word on a yes
	looks bool            // that is going on now, after a yes
	hash  string          // of all that was shown; see Same
	got   *Said           // the answer, if that waits until the update is over
	ev    wire.Event      // the question itself, to ask it anew
	name  string          // what the agent calls it, if it was asked anew
	no    string          // what the agent hears of a tool of Workmate after a no, if that is all that the tool does then

	helper bool   // a tool asks it that a subagent uses
	step   string // of the agent that waits for it, if it is not one of Workmate itself
	within bool   // it is in the middle of a step that runs
	text   string
	at     time.Time
}

// Said is an answer to a question.
type Said struct {
	OK      bool `json:"ok"`
	Minutes int  `json:"minutes,omitempty"`
	Rest    bool `json:"rest,omitempty"` // for the rest of the session, which a person chose with a button of its own

	// All is for every program that Workmate allows, see wire.ThisComputer. It is only in
	// memory, so an answer that is written down never has it.
	All bool `json:"-"`

	// Nobody says that no person gave it in time. It is a no, whatever OK says, but
	// who asked never hears that the user refused.
	Nobody bool `json:"nobody,omitempty"`
}

type turn struct {
	id                  string // of the message, if Begin has to hear of it
	text, model, effort string
	before              string   // what Begin gave, at the start of text
	images              []string // as data URLs, for an agent that cannot open them itself
	room                wire.Room
	compact             bool      // make a summary; text says what must stay
	own                 bool      // Workmate itself wants that, so nobody waits for its end
	wakes               bool      // no turn at all: the agent only has to be there
	job                 *Job      // to start a new agent with, if this one ends before it got the message
	again               *Again    // the Again of that job, also for the agent that is started for this message
	since, said         time.Time // when the message came in, and when the agent could have it
	joins               bool      // it may join the turn that runs
	told                *Reach    // what the app knows of that
	with                []string  // the messages that the model read halfway this turn
	shut                bool      // no message joins this turn any more
}

// protocol is what differs between the agents. All but handle are called with
// the lock of the run held.
type protocol interface {
	begin(t turn) error
	answer(id string, asked json.RawMessage, ok bool) error
	interrupt() error
	alone() bool                                                // reports whether it began this turn by itself while a message waited
	wake() error                                                // begins without a turn
	look(id, question string) error                             // asks something beside the work; the answer goes to looked
	unlook(id string)                                           // nobody waits for that answer any more
	note(text string)                                           // tells the agent in its turn what was ended for an update
	leave(id string, asked json.RawMessage, about string) error // refuses, because nobody answered, and says so
	missed(about string)                                        // tells the agent in its turn that nobody answered a question in the middle of a step
	handle(line []byte, emit func(wire.Event))                  // without the lock
}

// find looks for the program of an agent.
func find(name, set string) (string, error) {
	if set != "" {
		return set, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	// A program started from the desktop often lacks the shell's path, or has
	// that of before the installation.
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, dir := range []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, "AppData", "Local", "Programs", "OpenAI", "Codex", "bin")} {
			if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return p, nil
			}
		}
	}
	return "", errors.New(map[string]string{"claude": "Claude Code", "codex": "Codex"}[strings.TrimSuffix(name, ".exe")] + " is not installed on this computer")
}

// Lacks gives the programs of agents that are not on this computer. It looks for them as
// before each turn.
func (h *Host) Lacks() []string {
	out := []string{}
	for _, x := range [][2]string{{"claude", h.Claude}, {"codex", h.Codex}} {
		if _, err := find(x[0], x[1]); err != nil {
			out = append(out, x[0])
		}
	}
	return out
}

func (h *Host) program(kind string) (string, error) {
	if kind == wire.OpenAI {
		return find("codex", h.Codex)
	}
	return find("claude", h.Claude)
}

// env is the environment of an agent. A key that happens to be set would win
// from the account that was chosen, so those do not come along.
func (h *Host) env(a Account) []string {
	return append(append(slices.DeleteFunc(os.Environ(), func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return slices.Contains([]string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_OAUTH_TOKEN",
			"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL",
			"OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}, strings.ToUpper(name)) || changesModel(strings.ToUpper(name))
	}), h.Env...), accountEnv(a, a.Dir, a.URL, a.Key)...)
}

func accountEnv(a Account, dir, url, key string) (env []string) {
	switch {
	case a.Kind == wire.OpenAI:
		env = append(env, "CODEX_HOME="+dir)
	case dir != "":
		env = append(env, "CLAUDE_CONFIG_DIR="+dir)
	}
	if a.Kind != wire.OpenAI { // it would keep a memory of its own, that nobody approved
		env = append(env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
			// The rights are about the model that a person chose, so Claude Code
			// does not choose another: not for a subagent, whatever is asked for
			// it, and not when the model refuses.
			"CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1", "CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK=1")
	}
	if a.Kind == wire.Own {
		if key == "" {
			key = "none"
		}
		env = append(env, "ANTHROPIC_BASE_URL="+url, "ANTHROPIC_AUTH_TOKEN="+key, "ANTHROPIC_API_KEY=",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_ATTRIBUTION_HEADER=0",
			"API_FORCE_IDLE_TIMEOUT=0", // an own computer may think for long
			// It would load tools when they are needed, with a kind of content
			// that the templates of own models refuse. It drops that from an
			// earlier conversation too.
			"ENABLE_TOOL_SEARCH=false")
	}
	return env
}

// localEnv makes git refuse to push anywhere, and GitHub's own program go
// without the sign-in, also from a script. This is not a wall: directly on the
// computer a program can undo it.
func localEnv() []string {
	// One setting in the way that git itself hands it on. The numbered names
	// have "key" in them, and Codex can keep such a variable from its commands.
	refuse := strings.TrimSpace(os.Getenv("GIT_CONFIG_PARAMETERS") + " 'url.only-on-this-computer://.pushInsteadOf='")
	return []string{"GIT_CONFIG_PARAMETERS=" + refuse, "GH_CONFIG_DIR=" + filepath.Join(os.TempDir(), "workmate-no-github"),
		"GH_TOKEN=only-on-this-computer", "GITHUB_TOKEN=only-on-this-computer"}
}

// Hold keeps the agent of a session from being let go for want of work, until
// letGo. That may be called more than once.
func (h *Host) Hold(session string) (letGo func()) {
	r := h.get(session)
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	r.held++
	r.mu.Unlock()
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.held--; r.held == 0 && r.turns == 0 && r.stdin != nil {
			r.restLater() // the time may have passed meanwhile
		}
	})
}

// Live returns the sessions that are busy.
func (h *Host) Live() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []string{}
	for id, r := range h.all {
		r.mu.Lock()
		if r.turns > 0 {
			out = append(out, id)
		}
		r.mu.Unlock()
	}
	return out
}

// Working says whether a turn of a session still has to tell its end.
func (h *Host) Working(session string) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turns > 1 || r.turns == 1 && !r.now.own
}

// During gives what tells whether the turn that a session has now still goes on. One that a
// person stopped does not, also if its agent did not end it yet. Without an agent it holds until
// there is one.
func (h *Host) During(session string) (goes func() bool) {
	r := h.get(session)
	if r == nil {
		return func() bool { return h.get(session) == nil }
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	began := r.began // the end of a turn changes it too
	return func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.stdin != nil && !r.halted && r.began.Equal(began)
	}
}

// Send gives a message to the agent of a session and starts it if needed.
func (h *Host) Send(j Job, text string) error {
	text, images, err := j.withFiles(text)
	if err != nil {
		if j.Box != nil {
			j.Box.Close()
		}
		return err
	}
	return h.give(j, turn{id: j.Message, text: text, images: images, model: j.Model, effort: j.Effort, room: j.Room, since: j.Since, joins: j.Joins && j.Message != ""})
}

func (h *Host) give(j Job, t turn) error {
	if !j.Boxed {
		h.getHolder()
	}
	for {
		h.mu.Lock()
		err := h.giveLocked(j, t)
		h.mu.Unlock()
		if err != errNoTemp {
			return err
		}
		temp := j.Temp() // only for an agent that starts, and while no other session waits for it
		j.temp = &temp
	}
}

func (h *Host) giveLocked(j Job, t turn) error {
	r := h.all[j.Session]
	if j.History == "" { // else that has it all
		t.again = j.Again
	}
	used := false
	defer func() {
		if j.Box != nil && !used {
			j.Box.Close()
		}
	}()
	if t.wakes && r != nil && r.say(&t) == nil {
		return nil
	}
	if r != nil && r.isStale() {
		if !r.rest(startsAnew) {
			return errors.New("the rights of this folder changed; send this again when the answer is finished")
		}
		r = nil
	}
	if r != nil && (r.box != nil) != j.Boxed {
		return errors.New("a session cannot move into or out of the sandbox")
	}
	if r != nil && r.account.ID != j.Account.ID {
		if !r.rest(startsAnew) {
			return ErrOther
		}
		r = nil
	}
	// Other notes need a new start. An agent at work keeps those it has, and so
	// does one in a sandbox without a new one to start in.
	if r != nil && !r.has(j.Notes) && j.Boxed == (j.Box != nil) && r.rest(startsAnew) {
		r = nil
	}
	// Neither does an agent hear later of a tool that came or went.
	if r != nil && !r.hasTools(h, j.Tools) && j.Boxed == (j.Box != nil) && r.rest(startsAnew) {
		r = nil
	}
	if r != nil && j.Account.Kind == wire.Own && j.Conversation != "" && (r.size != j.Room.Size || r.model != j.Model) && r.rest(startsAnew) {
		r = nil // it only hears at its start how much the model holds
	}
	if j.Anew {
		j.Conversation = ""
	}
	if r != nil && (r.only != j.Only || r.unlike(&j)) && r.rest(startsAnew) {
		r = nil // nor which model its helpers use. One at work first ends its turn; see begin
	}
	if r != nil {
		same := j
		same.Box = nil // that is only for now
		t.job = &same
		if err := r.say(&t); err == nil || errors.As(err, &notBegun{}) {
			return err
		}
		t.job = nil // the end of a new agent tells what is wrong with it
	}
	if j.Temp != nil && j.temp == nil && !j.Boxed && j.Box == nil {
		return errNoTemp // who gives it comes back with that, and then all above is looked at again
	}
	// The message can be older than the conversation: it left the server before
	// that heard its name, and the agent before this one is gone.
	if j.Anew {
		h.talks.Delete(j.Session)
	} else if j.Conversation == "" {
		j.Conversation = h.talk(j.Session, j.Account.ID)
	}
	t.text, t.before = strings.TrimPrefix(t.text, t.before), "" // Begin is asked again
	r, err := h.start(j)
	if err != nil {
		return err
	}
	used = true
	if h.all == nil {
		h.all = map[string]*run{}
	}
	h.all[j.Session] = r
	if t.wakes {
		return r.wake()
	}
	if j.Conversation == "" && j.History != "" {
		said := j.History
		if j.Earlier != "" {
			said += "\n\n" + EarlierFiles(j.Earlier)
		}
		why := "This conversation began with another model."
		if j.Anew {
			why = "This is a new conversation in the same session, because a conversation of Codex only learns its tools when it begins. The files are as they were."
		}
		t.text = why + " This is what was said so far:\n\n" + said + "\n\n---\n\nThe new message:\n\n" + t.text
	}
	return r.say(&t)
}

// EarlierFiles says where the files of earlier messages are.
func EarlierFiles(folder string) string {
	return "(The files that were added earlier are in " + folder + ", each in a folder of its own.)"
}

func (h *Host) start(j Job) (*run, error) {
	// The agent can stop after Ready said that it runs. It must not start on
	// the computer itself then, where the rights of a sandbox are too wide.
	if j.Boxed != (j.Box != nil) {
		return nil, ErrNoBox
	}
	r := &run{host: h, session: j.Session, folder: j.Folder, account: j.Account, model: j.Model, only: j.Only, notes: j.Notes, latest: j.Latest, anew: j.Conversation == "", tools: slices.Concat(h.Tools, j.Tools), box: j.Box, asks: map[string]question{}, gone: make(chan struct{})}
	args := codexArgs(j)
	env := h.envOf(j)
	if j.Account.Kind == wire.OpenAI {
		r.p = newCodex(r, j)
	} else {
		c := &claude{r: r, model: j.Model, effort: j.Effort}
		if j.Conversation == "" {
			c.used, c.each = &tally{}, map[string]tally{}
		}
		r.p = c
		args = claudeArgs(j)
		if h.Bare {
			args = append(args, "--tools", "")
		}
		args = fitting(j, args)
		if j.Account.Kind == wire.Own {
			more, size := ownModel(j.Account, j.Model, j.Room.Size)
			env = append(env, more...)
			r.size, c.unsized = j.Room.Size, size == 0
		}
	}
	if j.Box == nil && j.temp != nil {
		r.temp = *j.temp
		env = withTemp(env, j.Account.Kind, r.temp, runtime.GOOS == "windows")
	}
	p, err := h.process(j, env, args)
	if err != nil {
		return nil, err
	}
	if h.trial != nil {
		p = h.trial.made(p)
	}
	if err := p.start(); err != nil {
		return nil, err
	}
	p.started()
	r.group = p
	r.feed = &feed{to: p}
	r.feed.fresh.Store(true)
	r.stdin = r.feed
	go r.read(p)
	return r, nil
}

// envOf is the environment that the agent of a job starts with.
func (h *Host) envOf(j Job) (env []string) {
	if j.Box != nil {
		env = boxEnv(j.Account)
	} else {
		env = h.env(j.Account)
		if j.Local {
			env = append(env, localEnv()...)
		}
	}
	return append(env, onlyEnv(j)...)
}

// withTemp gives an environment the temporary folder of a session, or leaves it as it is without
// one. Programs look for that in these variables, and both agents give them to what they start.
// Claude Code has one of its own beside them, because on macOS it does not go by TMPDIR; see
// https://code.claude.com/docs/en/env-vars, 2027-01-02. Windows does not look at capitals, so there
// what was set goes however it is written.
func withTemp(env []string, kind, dir string, windows bool) []string {
	if dir == "" {
		return env
	}
	is := func(e, name string) bool {
		have, _, _ := strings.Cut(e, "=")
		return have == name || windows && strings.EqualFold(have, name)
	}
	names := []string{"TMPDIR"}
	if windows {
		names = []string{"TEMP", "TMP"}
		if slices.ContainsFunc(env, func(e string) bool { return is(e, "TMPDIR") && len(e) > len("TMPDIR=") }) {
			names = append(names, "TMPDIR")
		}
	}
	if kind != wire.OpenAI {
		names = append(names, "CLAUDE_CODE_TMPDIR")
	}
	env = slices.DeleteFunc(slices.Clone(env), func(e string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return is(e, name) })
	})
	for _, name := range names {
		env = append(env, name+"="+dir)
	}
	return env
}

// say gives the agent a message, or keeps it until the current turn is over.
// One message at a time means one end per message. What comes before the message is
// in t afterwards, for a new agent if this one is gone.
func (r *run) say(t *turn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stdin == nil {
		return errStopped
	}
	if t.wakes {
		return nil
	}
	t.said = time.Now()
	if t.since.IsZero() {
		t.since = t.said
	}
	if r.turns > 0 {
		if t.joins && r.host.joins() {
			return r.comes(t)
		}
		r.queue = append(r.queue, *t)
		r.turns++
		return nil
	}
	return r.startLocked(t)
}

// measure starts the gauge for a turn, before the agent can say anything.
func (r *run) measure(t turn) {
	if t.said.IsZero() { // a summary that Workmate wants itself
		t.since, t.said = time.Now(), time.Now()
	}
	r.gauge.begin(t.said.Sub(t.since), time.Since(t.said), t.own)
}

// notBegun says that a turn may not begin. Another agent would not help.
type notBegun struct{ error }

func (e notBegun) Unwrap() error { return e.error }

// Refused is what Begin gives if only this message may not begin. The agent stays then, with
// all that it still runs.
type Refused struct {
	Why  error
	Tell func() // for a message that waited: it does not come again, and this tells why. Called without a lock
}

func (e Refused) Error() string { return e.Why.Error() }
func (e Refused) Unwrap() error { return e.Why }

// has reports whether the agent has these notes.
func (r *run) has(notes string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notes == notes
}

// renew takes the notes as they are by now, if the agent did not get them yet. The
// caller holds the lock.
func (r *run) renew() {
	if r.latest != nil {
		r.notes = r.latest()
	}
}

// begin tells that a turn begins, unless Workmate itself wanted it. After that the agent
// gets its notes, if it did not have those yet.
func (r *run) begin(t *turn) error {
	if t.job != nil && r.unlike(t.job) {
		return notBegun{errUnlike}
	}
	if r.latest != nil && t.job != nil { // not the message that the agent was started for
		r.latest = t.job.Latest
	}
	r.renew()
	if t.id != "" && r.host.Begin != nil {
		var first *string
		if r.anew && r.host.talk(r.session, r.account.ID) == "" {
			first = &r.notes
		}
		before, err := r.host.Begin(r.session, t.id, first)
		if err != nil {
			return notBegun{err}
		}
		t.text, t.before = before+t.text, before
	}
	if again := r.before(t); again != "" {
		if t.before == "" {
			again += itsMessage
		}
		t.text, t.before = again+t.text, again+t.before
	}
	r.laying = nil
	if r.box != nil && t.job != nil && t.job.Files != nil { // a new sandbox has them already
		r.lays(t.job.Files, t.job.Unsent)
	}
	r.latest = nil
	return nil
}

func (r *run) startLocked(t *turn) error {
	if r.host.stage.Load() == holds {
		r.queue = append(r.queue, *t)
		r.turns++
		r.reaches()
		return nil
	}
	if err := r.begin(t); err != nil {
		return err
	}
	r.measure(*t)
	r.gives(*t)
	if err := r.p.begin(*t); err != nil {
		r.again = nil // who gave it gives it to a new agent
		return err
	}
	r.now, r.over = *t, false
	r.now.images = nil // they are large, and an agent can rest for long
	r.turns, r.begun, r.began = 1, true, time.Now()
	if r.idle != nil {
		r.idle.Stop()
	}
	return nil
}

// gives keeps the message of a turn until that ends, or until its agent does.
func (r *run) gives(t turn) {
	r.upto, r.again = math.MaxInt64, nil // nothing of it went out yet
	if t.job != nil {
		r.again = &t
	}
}

// sendTurn sends the message of a turn itself. The caller holds the lock.
func (r *run) sendTurn(v any) error {
	var err error
	if x := r.laying; x != nil {
		err = r.sendAfter(x, v)
	} else {
		err = r.sendLocked(v)
	}
	if r.feed != nil {
		r.upto = r.feed.came()
	}
	return err
}

// restLater begins the time after which an agent without work goes, or lets it go now if
// it may not stay.
func (r *run) restLater() {
	if r.leaves != "" && r.restLocked(r.leaves) {
		return
	}
	r.began = time.Now()
	if r.idle != nil {
		r.idle.Stop()
	}
	r.idle = time.AfterFunc(keepIdle, r.rested)
	if c, ok := r.p.(*codex); ok {
		c.askCommands()
	}
}

// rested comes when an agent had no work for that time.
func (r *run) rested() {
	r.lookLeft()
	if !r.keeps() {
		r.rest("")
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turns == 0 && r.stdin != nil {
		since := r.began
		r.restLater()
		r.began = since // it goes on resting: the longest idle one goes first
	}
}

// finish ends a turn, and begins the next one. A problem is what went wrong, if
// anything did.
func (r *run) finish(problem string, emit func(wire.Event)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if problem != "" && r.ending.Load() {
		return // cut off, and read says so
	}
	if r.halted {
		problem = "" // who stopped it knows why it ended
	}
	own := r.now.own
	r.over = !r.now.compact && !r.halted && (problem == "" || strings.Contains(strings.ToLower(problem), "too long"))
	if r.begun { // else nobody saw it begin, and what is counted still waits
		r.turns = max(r.turns-1, 0)
	}
	r.again = nil
	r.aside(func() {
		r.dropAsks()
		r.forget()
	})
	for _, x := range slices.Clone(r.joined) {
		r.returns(x)
	}
	spent, took := r.gauge.end()
	spent.Halted, r.halted = r.halted, false
	r.begun, r.now.shut = false, false
	// Told before the next turn begins, and with the lock held: the end closes
	// the questions before it, so none of the next turn may come first.
	emit(wire.Event{Kind: wire.Turned, Turn: &spent})
	if !own {
		emit(wire.Event{Kind: wire.Done, MS: took, Text: problem, Asks: r.stillAsks()})
	}
	r.began = time.Now()
	if r.turns == 0 {
		r.restLater()
		go r.host.Trim(mostIdle)
	} else {
		r.next()
		r.more()
	}
}

var errStopped = errors.New("the agent stopped")

func (r *run) send(v any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sendLocked(v)
}

func (r *run) sendLocked(v any) error {
	if r.stdin == nil {
		return errStopped
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.stdin.Write(append(b, '\n'))
	return err
}

func (h *Host) get(session string) *run {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.all[session]
}

// locked is get with the lock of the run held, for what ends an agent or its turn. An
// agent that ended gives its message to a new one with both locks held, so this comes
// before that and is seen there, or it finds the new one.
func (h *Host) locked(session string) *run {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.all[session]
	if r != nil {
		r.mu.Lock()
	}
	return r
}

// Answer approves or refuses an open question. It reports whether the
// question was still open. Some questions can only be approved here, at this
// computer; a refusal counts from everywhere.
func (h *Host) Answer(session, id string, ok, here bool) bool {
	return h.AnswerFor(session, id, ok, here, 0, false)
}

// AnswerFor is Answer for a question that a person answers with a time, or for
// the rest of the session.
func (h *Host) AnswerFor(session, id string, ok, here bool, minutes int, rest bool) bool {
	return h.AnswerWith(session, id, Said{OK: ok, Minutes: minutes, Rest: rest}, here)
}

// AnswerWith is Answer with all that a person chose.
func (h *Host) AnswerWith(session, id string, got Said, here bool) bool {
	got.Rest, got.All = got.Rest && got.OK, got.All && got.OK
	return h.answer(session, id, got, here, false)
}

// LeaveOut refuses an open question because nobody answered it in time, and tells
// that to who asked. If a person answered just before, that stands.
func (h *Host) LeaveOut(session, id string) bool {
	return h.answer(session, id, Said{Nobody: true}, false, false)
}

// ToolOf gives the Tool of a question that waits for a person, or nothing if that is not open.
func (h *Host) ToolOf(session, id string) string {
	r := h.get(session)
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if q, is := r.asks[id]; is && q.got == nil {
		return q.ev.Tool
	}
	return ""
}

// Offers reports whether an open question of Workmate itself can be answered for
// the rest of the session.
func (h *Host) Offers(session, id string) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asks[id].rest
}

// OffersAll reports whether an open question can be answered with wire.ThisComputer.
func (h *Host) OffersAll(session, id string) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asks[id].ev.Wide
}

// Lose takes a question back because its answer cannot be kept. That is a no for who
// waits, but nobody gave it; see Answered.
func (h *Host) Lose(session, id string) bool {
	return h.answer(session, id, Said{}, false, true)
}

func (h *Host) answer(session, id string, got Said, here, lost bool) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	asked, open := r.asks[id]
	if !open || asked.looks || asked.got != nil || got.OK && asked.here && !here {
		return false
	}
	if h.stage.Load() == holds && !lost && asked.keeps(h) {
		got.All = false // what waits for the end of an update never gives that
		asked.got = &got
		r.asks[id] = asked
		h.Keeper.Keep(session, asked.kept(id)) // if this fails, it is tried again when the agent is stopped
		return true
	}
	if !lost && h.Keeper != nil && h.Keeper.Clean(session) != nil && got.OK {
		r.askAnew(id, asked) // else an earlier yes for the same could count too, after a start of the app
		return true
	}
	return r.give(id, asked, got, lost)
}

// askAnew asks a question once more, because the yes to it cannot count. It gets
// another ID: this one has its answer. The caller holds the lock.
func (r *run) askAnew(id string, q question) {
	delete(r.asks, id)
	q.name, q.got, q.ev.ID = cmp.Or(q.name, id), nil, newAsk()
	if x := r.asker(id); x != nil {
		x.ask = q.ev.ID
	}
	r.asks[q.ev.ID] = q
	r.host.Emit(r.session, q.ev)
}

// newAsk names a question that is not one of an agent.
func newAsk() string { return "workmate-" + strings.ToLower(rand.Text()) }

// release passes on an answer that waited. The caller holds the lock.
func (r *run) release(id string, q question) {
	// Gone from disk first, so that it never counts once more.
	if k := r.host.Keeper; k != nil && k.Drop(r.session, id) != nil && q.got.OK {
		r.askAnew(id, q)
	} else {
		r.give(id, q, *q.got, false)
	}
}

// give passes an answer on to who asked. The caller holds the lock.
func (r *run) give(id string, asked question, got Said, lost bool) bool {
	if x := r.asker(id); x != nil && x.begin != nil {
		delete(r.asks, id)
		r.asksChanged()
		r.goesOn(x, asked, got)
		return true
	}
	if asked.alone { // it stays here until its tool is there, and one that is lost is a no
		asked.got = &got
		r.asks[id] = asked
		return true
	}
	delete(r.asks, id)
	r.asksChanged()
	if asked.done != nil {
		if lost {
			close(asked.done)
		} else {
			asked.done <- got
			if got.Nobody && asked.within { // the step only sees that it cannot go on
				r.p.missed(aboutAsk(asked.ev))
			}
		}
		return true
	}
	r.mark(asked.step, stepShown)
	if got.OK && !got.Nobody {
		r.mark(asked.step, stepGoes)
	}
	return r.settle(id, asked, got) == nil
}

// aboutAsk says in one line what a question is about.
func aboutAsk(ev wire.Event) string {
	return cut(strings.TrimSuffix(ev.Tool+": "+strings.Join(strings.Fields(cmp.Or(ev.Text, ev.Detail)), " "), ": "), 300)
}

// settle gives the agent its answer, a yes only after what is still to be looked at.
// That can take long, so nobody waits for it. The caller holds the lock.
func (r *run) settle(id string, q question, got Said) error {
	name := cmp.Or(q.name, id)
	if got.Nobody {
		return r.p.leave(name, q.raw, aboutAsk(q.ev))
	}
	if !got.OK || q.after == nil {
		return r.p.answer(name, q.raw, got.OK)
	}
	q.looks = true
	r.asks[id] = q // so that it is known when the agent does not need it any more
	go func() {
		really, ok := q.after()
		r.mu.Lock()
		defer r.mu.Unlock()
		if now, open := r.asks[id]; !open || !now.looks {
			return
		}
		if ok && len(really) > 0 {
			q.looks, q.kinds, q.ev.Kinds = false, nil, nil // a yes is only for this time
			for _, p := range really {
				q.ev.Detail += "\nthis is really: " + p
			}
			if q.hash != "" {
				q.hash = r.same(append([]string{q.hash}, really...)...)
			}
			r.mark(q.step, stepAsked)
			r.askAnew(id, q)
			r.asksChanged()
			return
		}
		delete(r.asks, id)
		r.asksChanged()
		r.p.answer(name, q.raw, ok)
	}()
	return nil
}

// after gives what is looked at once a person said yes, and the action that it can be
// made from again. Mostly there is neither.
func (r *run) after(a Action) (Afterwards, *Action) {
	if r.host.After == nil {
		return nil, nil
	}
	if a.Led == nil {
		a.Led = map[string]string{}
	}
	if look := r.host.After(r.session, a); look != nil {
		return look, &a
	}
	return nil, nil
}

func (r *run) real(path string) string {
	if r.host.Real != nil {
		return r.host.Real(r.session, path)
	}
	real, _ := filepath.EvalSymlinks(path)
	return real
}

// Ask puts a question of Workmate itself in a session and waits for the
// answer. Without a turn that waits for it, the answer is no.
func (h *Host) Ask(session string, ev wire.Event) bool {
	got, _ := h.Answered(session, ev)
	return got.OK
}

// Answered is Ask, and gives all of the answer: also the time that the person chose
// with it, or that nobody was there in time. A turn that ends takes its questions
// back, and one can be lost; then there is no answer at all.
func (h *Host) Answered(session string, ev wire.Event) (got Said, answered bool) {
	return h.AnsweredOr(session, "", ev, "")
}

// AnsweredOr is Answered for a tool that does nothing after a no but give the agent
// these words. Then another app can do that for it. Use is what Call got, so that a question
// of a subagent is known as one: that stays open when the turn ends.
func (h *Host) AnsweredOr(session, use string, ev wire.Event, no string) (got Said, answered bool) {
	got, answered = h.askedIn(session, use, ev, false, no)
	got.OK, got.Rest = got.OK && !got.Nobody, got.Rest && ev.Keep == wire.ThisSession
	got.All = got.All && got.OK && ev.Wide
	return got, answered
}

func (h *Host) askedIn(session, use string, ev wire.Event, within bool, no string) (got Said, answered bool) {
	r := h.get(session)
	if r == nil {
		return Said{}, false
	}
	ev.Kind, ev.ID, ev.Alone = wire.Ask, newAsk(), r.p != nil && r.p.alone()
	q := question{ev: ev, here: ev.Here, kinds: ev.Kinds, rest: ev.Keep == wire.ThisSession, done: make(chan Said, 1), within: within, no: no, text: ev.Tool + ": " + ev.Text, at: time.Now()}
	if !within {
		shown := []string{ev.Tool, ev.Text, ev.Detail, ev.Why, ev.Keep, fmt.Sprint(ev.Here)}
		if ev.Of != "" { // else it is the same as before there was one, for a question that was kept
			shown = append(shown, ev.Of)
		}
		q.hash = r.same(shown...)
	}
	r.mu.Lock()
	if r.stdin == nil || r.turns == 0 && (within || !h.joins() || !r.helped()) {
		r.mu.Unlock()
		return Said{}, false
	}
	if h.joins() && !within {
		ev.Parent = r.helperAsks(use)
		q.helper, q.ev = ev.Parent != "", ev
	}
	if got, ok := r.said(q.hash); ok {
		r.mu.Unlock()
		return got, true
	}
	if got, ok := r.answered(q.hash); ok {
		r.mu.Unlock()
		return got, true
	}
	r.asks[ev.ID] = q
	r.asksChanged()
	h.Emit(session, ev)
	r.mu.Unlock()
	got, answered = <-q.done
	return got, answered
}

// dropAsks forgets the open questions, because nobody waits for them any more.
func (r *run) dropAsks() {
	for _, q := range r.asks {
		if q.done != nil {
			close(q.done)
		}
	}
	// What was never carried is gone: its line was held, and ends with the turn.
	r.under = slices.DeleteFunc(r.under, func(x request) bool { return x.what == "" })
	for i := range r.under { // the same for a tool that did not begin yet, and a yes is gone too
		x := &r.under[i]
		if x.yes = nil; x.begin == nil {
			continue
		}
		no := tooLate
		if x.ask != "" {
			no = r.asks[x.ask].no
		}
		x.ask = ""
		x.begins(&Reply{Text: no})
	}
	clear(r.asks)
	r.asksChanged()
}

// tooLate is what a tool of Workmate says that only waited for another one.
const tooLate = "This did not run, because the turn ended."

// decide says whether an agent may do something without asking a person.
func (r *run) decide(a Action) string {
	if r.host.Decide == nil {
		return wire.Asks
	}
	a.Temp = r.temp
	return r.host.Decide(r.session, a)
}

func (r *run) kinds(a Action) []string {
	if r.host.Kinds == nil {
		return nil
	}
	a.Temp = r.temp
	return r.host.Kinds(r.session, a)
}

func (r *run) why(a Action) string {
	if r.host.Why == nil {
		return ""
	}
	a.Temp = r.temp
	return r.host.Why(r.session, a)
}

// KindsOf returns the kinds of an open question.
func (h *Host) KindsOf(session, id string) []string {
	r := h.get(session)
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asks[id].got != nil {
		return nil
	}
	return r.asks[id].kinds
}

// Ready reports whether the agent of a session runs and can take a message, with
// these notes and tools or while it is at work. An agent hears of its tools only at its start.
func (h *Host) Ready(session, account, notes string, tools []Tool) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stdin != nil && !r.stale && r.account.ID == account && (r.turns > 0 || r.notes == notes && r.hasTools(h, tools))
}

// hasTools reports whether an agent has these tools beside those of each session, as they are now.
func (r *run) hasTools(h *Host, tools []Tool) bool {
	return slices.EqualFunc(r.tools, slices.Concat(h.Tools, tools), func(a, b Tool) bool { return a.Name == b.Name && a.Sum == b.Sum })
}

// ErrOther says that a message has to wait for the agent of another account.
var ErrOther = errors.New("the other account is still busy with this session")

// Has reports whether the agent of a session is there and of this account.
func (h *Host) Has(session, account string) bool {
	r := h.get(session)
	return r != nil && r.account.ID == account
}

// Uses reports whether an agent of this account is there, at work or not.
func (h *Host) Uses(account string) bool {
	return slices.ContainsFunc(h.runs(), func(r *run) bool { return r.account.ID == account })
}

// Beside tells whether a session has an agent of another account, and whether that is at work,
// so that Leave would not let it go.
func (h *Host) Beside(session, account string) (is, busy bool) {
	r := h.locked(session)
	if r == nil {
		return false, false
	}
	defer r.mu.Unlock()
	rests := r.turns == 0 || r.turns == 1 && r.begun && r.now.own
	return r.account.ID != account, r.held > 0 || !rests
}

// Leave ends the agent of a session, unless it is at work, and waits until it is
// gone: until then, what it left running still goes by the rights of the
// session. It reports whether no agent is left.
func (h *Host) Leave(ctx context.Context, session string) bool {
	r := h.locked(session)
	if r == nil {
		return true
	}
	rests := r.restLocked(startsAnew)
	r.mu.Unlock()
	if !rests {
		return false
	}
	select {
	case <-r.gone:
		return true
	case <-ctx.Done():
		return false
	}
}

// Vacate lets every agent go that is directly on this computer, and waits until they are gone
// with all that they started: until then one can still begin a turn by itself. It says no if one
// has a turn or left something running, and that one stays. Whoever calls it keeps new ones from
// starting. One in a sandbox is no matter.
func (h *Host) Vacate(ctx context.Context) bool {
	for {
		list := slices.DeleteFunc(h.runs(), func(r *run) bool { return r.box != nil })
		if len(list) == 0 {
			return true
		}
		// Once more after that: one that ended by itself can have a new one in its place.
		if !vacate(ctx, list) {
			return false
		}
	}
}

func vacate(ctx context.Context, list []*run) bool {
	lookAll(list)
	busy := func(r *run) bool {
		return r.turns > 0 || r.held > 0 || r.stdin != nil && (len(r.pause.looks) > 0 || len(r.long()) > 0)
	}
	for _, r := range list {
		r.mu.Lock()
		no := busy(r)
		r.mu.Unlock()
		if no {
			return false
		}
	}
	for _, r := range list {
		r.mu.Lock()
		rests := !busy(r) && r.restLocked(startsAnew) // it can have begun just now
		r.mu.Unlock()
		if !rests {
			return false
		}
	}
	for _, r := range list {
		select {
		case <-r.gone:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// Renew lets a session start a new agent at its next message, because what
// holds for the current one changed. With a reason it also stops at once.
func (h *Host) Renew(session, why string) {
	if r := h.locked(session); r != nil {
		r.stale = true
		stops := why != "" && !r.restLocked(why)
		if stops {
			r.endLocked(why)
		}
		r.mu.Unlock()
		if stops {
			r.kill()
		}
	}
}

// Bind lets no agent of a session stay that is not held to one model; see Job.Only. One at
// rest ends now, because it can begin a turn by itself. One at work ends with its turn.
// The next message starts one that goes on with the conversation. Why is told if long
// work ends with it.
func (h *Host) Bind(session, why string) {
	r := h.locked(session)
	if r == nil {
		return
	}
	ends := false
	if !r.only {
		r.leaves = why
		// One that is made ready for a message is at rest too, but does not go by itself.
		if ends = r.turns == 0 && !r.restLocked(why); ends {
			r.endLocked(why)
		}
	}
	r.mu.Unlock()
	if ends {
		r.kill()
	}
}

func (r *run) isStale() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stale
}

// asksChanged keeps the time that the agent waits for a person out of the
// time that a turn took.
func (r *run) asksChanged() { r.gauge.asking(r.waitsForPerson()) }

func (r *run) waitsForPerson() (n int) {
	for _, q := range r.asks {
		if !q.looks {
			n++
		}
	}
	return n
}

// withdraw closes a question that the agent does not need any more.
func (r *run) withdraw(id string, emit func(wire.Event)) {
	r.mu.Lock()
	r.drop(id)
	for x, q := range r.asks {
		if q.name == id {
			id = x
			break
		}
	}
	q, open := r.asks[id]
	if q.got != nil {
		r.host.Keeper.Drop(r.session, id)
	}
	delete(r.asks, id)
	if open {
		r.asksChanged()
	}
	r.mu.Unlock()
	if open && !q.looks { // that one has its answer
		emit(wire.Event{Kind: wire.Answer, ID: id, By: "cancelled"})
	}
}

// Interrupt ends the current turn. The conversation stays, also if the agent
// does not listen and has to end itself.
//
// With names, only the turns of those messages end. The ones that still wait for
// their turn are given back. If there are any, a turn that the agent began by itself ends
// too: who pressed Stop then saw only that it was at work. Of those that the agent has
// already, Back tells it.
func (h *Host) Interrupt(session string, only ...string) (back []string) {
	if r := h.locked(session); r != nil {
		defer r.mu.Unlock()
		if len(only) > 0 {
			r.queue = slices.DeleteFunc(r.queue, func(t turn) bool {
				if t.id == "" || !slices.Contains(only, t.id) {
					return false
				}
				back = append(back, t.id)
				return true
			})
			r.turns -= len(back)
		}
		kept, has := r.stops(only)
		back = append(kept, back...)
		if len(only) > 0 {
			its := r.begun && r.now.id == "" && !r.now.own && (len(back) > 0 || has)
			if r.turns == 0 || !its && !r.now.about(only) {
				r.unjoins()
				r.more() // what came after those
				return back
			}
		}
		if !r.begun { // what waits only waits for an update
			for _, t := range r.queue {
				if t.id != "" {
					back = append(back, t.id)
				}
			}
			r.queue, r.turns = nil, 0
			return back
		}
		r.halt()
	}
	return back
}

// halt stops the current turn. The caller holds the lock.
func (r *run) halt() {
	if r.halted = r.turns > 0; r.halted {
		r.halts++
		n := r.halts
		time.AfterFunc(haltTime, func() {
			r.mu.Lock()
			still := r.halted && r.halts == n
			r.mu.Unlock()
			if still {
				r.stop("The agent did not stop by itself, so Workmate ended it. Send a message to go on.")
			}
		})
	}
	r.p.interrupt()
	r.reaches()
}

// Knows reports whether one of these messages waits for the agent of a session, or is
// what its turn is about.
func (h *Host) Knows(session string, ids ...string) bool {
	r := h.locked(session)
	if r == nil {
		return false
	}
	defer r.mu.Unlock()
	return r.turns > 0 && r.now.about(ids) || slices.ContainsFunc(r.queue, func(t turn) bool { return slices.Contains(ids, t.id) }) ||
		r.waiter(func(x *waiting) bool { return slices.Contains(ids, x.id) }) != nil
}

// Stop ends the agent of a session, and waits until it is gone.
func (h *Host) Stop(session string) {
	if r := h.end(session, closed); r != nil {
		<-r.gone
	}
}

// Close stops all agents and what they started. It says nothing of the turns
// that this cuts off: the server marks those when the app is there again. Only
// what a person stopped is told, or it would go on by itself then, and long work
// that ends.
func (h *Host) Close() {
	h.closing.Store(true)
	defer h.closesHolder()()
	h.mu.Lock()
	halted := []*run{}
	for _, r := range h.all {
		r.mu.Lock()
		if r.halted {
			halted = append(halted, r)
		}
		r.mu.Unlock()
		r.stop(closed)
	}
	h.mu.Unlock()
	defer h.closeHolder()
	late := time.After(2 * time.Second)
	for _, r := range halted {
		select {
		case <-r.gone:
		case <-late:
			return
		}
	}
}

func (r *run) stop(why string) {
	r.mu.Lock()
	r.endLocked(why)
	r.mu.Unlock()
	r.kill()
}

// endLocked says that the agent ends now, and why.
func (r *run) endLocked(why string) {
	r.leavesOff()
	r.loses(why)
	r.ended = why
	r.ending.Store(true)
}

func (r *run) kill() {
	if r.box != nil {
		r.box.Close()
	}
	r.group.kill()
}

// End stops the agent of a session at once, and tells why.
func (h *Host) End(session, why string) { h.end(session, why) }

func (h *Host) end(session, why string) *run {
	r := h.locked(session)
	if r != nil {
		r.endLocked(why)
		r.mu.Unlock()
		r.kill()
	}
	return r
}

// Idle counts the agents without work, and Busy the ones with it.
func (h *Host) Idle() int { return len(h.idle()) }
func (h *Host) Busy() (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.all {
		r.mu.Lock()
		if r.turns > 0 || r.held > 0 && r.stdin != nil {
			n++
		}
		r.mu.Unlock()
	}
	return n
}

// idle lists the agents without work, the longest idle one first.
func (h *Host) idle() []*run {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.idleLocked()
}

func (h *Host) idleLocked() []*run {
	since := map[*run]time.Time{}
	for _, r := range h.all {
		r.mu.Lock()
		if r.turns == 0 && r.held == 0 && r.stdin != nil {
			since[r] = r.began
		}
		r.mu.Unlock()
	}
	return slices.SortedFunc(maps.Keys(since), func(a, b *run) int { return since[a].Compare(since[b]) })
}

// Trim lets idle agents go until at most keep are left, the longest idle one
// first. It returns how many went. Those with long work stay and do not count, or
// they would push out one that just finished, before its summary and its commits.
func (h *Host) Trim(keep int) (n int) {
	list := h.idle()
	if len(list) <= keep {
		return 0
	}
	lookAll(list)
	h.mu.Lock() // so that none of them gets a message meanwhile
	defer h.mu.Unlock()
	list = slices.DeleteFunc(h.idleLocked(), (*run).keeps)
	for _, r := range list[:max(len(list)-keep, 0)] {
		if r.rest("") {
			n++
		}
	}
	return n
}

// MakeRoom lets one idle agent go because memory is short, the longest idle one
// first. One with long work only goes if there is no other, and not before all that
// were let go are gone: so no more work ends than has to. Without work it never goes.
// It reports whether there can be more room now.
func (h *Host) MakeRoom(ctx context.Context, work bool) bool {
	lookAll(h.idle())
	h.mu.Lock()
	list := h.idleLocked()
	if i := slices.IndexFunc(list, func(r *run) bool { return !r.keeps() }); i >= 0 || len(list) == 0 {
		defer h.mu.Unlock()
		return i >= 0 && list[i].rest("")
	}
	if !work {
		h.mu.Unlock()
		return false
	}
	r, went := h.leavingLocked(), true
	if r == nil {
		r = list[0]
		went = r.rest("This computer was short of memory, and no other agent could make room.")
	}
	h.mu.Unlock()
	if went {
		select {
		case <-r.gone:
		case <-ctx.Done():
		}
	}
	return went
}

// leavingLocked finds an agent that was let go and is not gone yet.
func (h *Host) leavingLocked() *run {
	for _, r := range h.all {
		r.mu.Lock()
		leaves := r.stdin == nil && r.turns == 0 && r.held == 0
		r.mu.Unlock()
		if leaves {
			return r
		}
	}
	return nil
}

// Memory tells how much each agent uses, with all that it started. What works
// in a sandbox is not in it.
func (h *Host) Memory() map[string]uint64 {
	h.mu.Lock()
	all := map[string]process{}
	for id, r := range h.all {
		if r.box == nil {
			all[id] = r.group
		}
	}
	h.mu.Unlock()
	return memories(all)
}

// Sweep stops what an app that crashed left behind. No agent may run yet.
func (h *Host) Sweep() {
	if h.Mark != "" {
		sweep(h.Mark)
	}
}

const startsAnew = "The session needed a new agent."

// rest lets an agent without work go. The next message resumes it. Why is told if
// long work ends with it.
func (r *run) rest(why string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.restLocked(why)
}

func (r *run) restLocked(why string) bool {
	if r.held > 0 {
		return false
	}
	if r.turns == 1 && r.begun && r.now.own {
		// Only its own summary is not finished, and nobody has to wait for that.
		go r.stop("another agent goes on with this session")
		return true
	}
	if r.turns > 0 {
		return false
	}
	if r.stdin != nil {
		r.loses(why)
		r.stdin.Close()
		r.stdin = nil
		if r.box != nil { // its sandbox takes memory, so that does not wait long
			time.AfterFunc(3*time.Second, r.box.Close)
		}
		time.AfterFunc(leaveTime, r.group.kill)
	}
	return true
}

// talk is a conversation, as the agent itself names it.
type talk struct{ account, id string }

// talk gives the conversation that an account has in a session, if its agent named it
// since the app started.
func (h *Host) talk(session, account string) string {
	if last, ok := h.talks.Load(session); ok && last.(talk).account == account {
		return last.(talk).id
	}
	return ""
}

// emit tells what the agent does.
func (r *run) emit(ev wire.Event) {
	if ev.Kind == wire.Result && !ev.OK && r.ending.Load() {
		return // ended together with its agent: nobody knows how far it got
	}
	r.track(&ev)
	r.tell(ev)
}

func (r *run) tell(ev wire.Event) {
	if ev.Kind == wire.Agent {
		r.host.talks.Store(r.session, talk{r.account.ID, ev.ID})
	}
	r.gauge.see(&ev)
	r.host.Emit(r.session, ev)
}

func (r *run) read(out io.Reader) {
	emit := r.emit
	in := bufio.NewReaderSize(out, 64<<10)
	holder, _ := out.(interface{ handled(upto int64) }) // it keeps what was not handled
	for {
		raw, err := in.ReadBytes('\n')
		r.work.Lock()
		if r.deaf {
			r.work.Unlock()
			return // another app goes on with it, from the first byte that was not handled here
		}
		if line := bytes.TrimSpace(raw); len(line) > 0 && !r.wrong {
			r.feed.fresh.Store(false)
			if r.host.trial != nil {
				r.host.trial.heard(line)
			}
			r.p.handle(line, emit)
		}
		r.heard += int64(len(raw))
		r.deaf = err != nil
		upto := r.heard
		r.work.Unlock()
		if holder != nil {
			holder.handled(upto)
		}
		if err != nil {
			break
		}
	}
	ended := r.group.wait()
	r.group.kill() // commands in the background can outlive their agent
	if r.box != nil {
		r.box.Close()
	}
	r.mu.Lock()
	r.leavesOff()
	upto, makes := r.upto, (func() string)(nil)
	if r.again != nil {
		makes = r.again.job.Temp
	}
	r.mu.Unlock()
	lacks, temp := r.feed.lacks(upto), "" // without the lock, because it can take a moment
	if lacks && r.box == nil && !r.host.closing.Load() {
		r.host.getHolder() // for the new agent; the same
		if makes != nil {
			temp = makes()
		}
	}
	// Both locks from here until a new agent has the message: see locked. A newer message
	// waits for that too, so it cannot come first.
	r.host.mu.Lock()
	r.mu.Lock()
	busy, why := r.begun, r.ended
	rests := !busy
	r.loses("The agent stopped by itself.") // unless that was told already
	own := r.now.own
	again := r.again
	if !busy || !lacks || r.upto != upto || r.halted || r.ending.Load() || r.host.stage.Load() == holds || r.stale {
		again = nil // stale: what a new agent has to know changed since its job was made
	}
	if again == nil {
		r.host.mu.Unlock() // what is told now holds up no other session
	}
	left := []string{}
	for _, x := range r.joined { // it can have read one of these and not said so, and then the app does
		switch {
		case x.settles(true):
		case !x.stop:
			left = append(left, x.id)
		case r.host.Back != nil:
			r.host.Back(r.session, x.id)
		}
	}
	r.joined = nil
	for _, t := range r.queue {
		if t.id != "" {
			left = append(left, t.id)
		}
	}
	r.stdin, r.turns, r.begun, r.queue = nil, 0, false, nil
	cut := "" // for what a person stopped, or a summary, there is nothing to go on with
	if !r.halted && !r.now.compact {
		cut = wire.CutOff
		if r.gauge.loose() {
			cut = wire.CutOpen
		}
	}
	spent, took := r.gauge.end()
	spent.Halted = r.halted
	if c, ok := r.p.(*claude); ok && busy && c.over && !r.halted { // the turn was over, but for what it did not read
		emit(wire.Event{Kind: wire.Turned, Turn: &spent})
		emit(wire.Event{Kind: wire.Done, MS: took, Text: c.problem})
		busy = false
	}
	if busy && r.pause.parking && !r.halted && !r.now.compact {
		r.parked(&spent)
		busy = false
	} else if r.pause.atOnce && !r.halted {
		for _, x := range r.cutOff() {
			r.pause.lose = append(r.pause.lose, x+" (cut off, because the user updated Workmate at once; nobody knows how far it came)")
		}
		if busy {
			why = "Workmate was updated at once, so this summary was not made. Ask for it again if you still want it."
		}
	}
	if rests && !r.host.closing.Load() { // no end of a turn closes these
		for _, id := range r.stillAsks() {
			r.host.Emit(r.session, wire.Event{Kind: wire.Answer, ID: id, By: "cancelled"})
		}
	}
	r.dropAsks()
	tell := func() {
		if why == "" && r.box != nil && ended.code == 128+9 {
			why = "Something ended the agent at once. Most likely its sandbox ran out of memory."
		}
		if why == "" {
			why = wire.Problem(ended.last)
		}
		if why == "" {
			why = "the agent stopped"
			if ended.err != "" {
				why += ": " + ended.err
			}
		}
		emit(wire.Event{Kind: wire.Turned, Turn: &spent})
		if own {
			emit(wire.Event{Kind: wire.Compacted, Auto: true, Text: why})
		} else {
			emit(wire.Event{Kind: wire.Stopped, Text: why, Cut: cut})
		}
	}
	if busy && again == nil && (r.halted || !r.host.closing.Load()) { // told with the lock held, as in finish
		tell()
	}
	if len(left) > 0 && r.host.Dropped != nil && !r.host.closing.Load() {
		r.host.Dropped(r.session, left) // with the lock, as in givesBack: a newer message may not begin before that
	}
	r.mu.Unlock()
	if again == nil {
		r.host.mu.Lock()
	}
	if r.host.all[r.session] == r {
		delete(r.host.all, r.session)
	}
	// It did nothing with a message that it did not get whole, so a new one gets it. In
	// a sandbox that cannot start here, and then a person lets it go on.
	if again != nil && !r.host.closing.Load() {
		job := *again.job
		job.temp = &temp
		if again.job = nil; r.host.giveLocked(job, *again) != nil {
			tell()
		}
	}
	r.host.mu.Unlock()
	close(r.gone)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + fmt.Sprintf("\n… %d more bytes", len(s)-n)
}

// tail remembers the end of what a program writes.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2000 {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-2000:]...)
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}

// boxNote tells an agent about the sandbox, so that it does not have to find
// out. It is no wall.
const boxNote = `You work in a sandbox that Workmate made: a container with its own copy of the user's repository. ` +
	`Only commits leave it. After each turn Workmate puts the new commits of the current branch in the user's repository, so commit finished work and stay on this branch. ` +
	`There is no sign-in here: to push, use the push tool of Workmate, not git push. For issues and pull requests of this repository use gh api; to mark a pull request as ready: gh api -X POST repos/OWNER/NAME/pulls/NUMBER/ready. ` +
	`A command that uses the internet waits until the user allows that host, and fails if they do not. ` +
	`A file outside the repository you can only read with read_outside, which asks the user. ` +
	`If you need other rights, propose them with propose_setup.`

// privateNote is the same for a private thread.
const privateNote = `You work in a closed sandbox that Workmate made: a container that belongs to this conversation alone. ` +
	`It has no internet, no GitHub and no repository of the user, and nothing that you make leaves it by itself. ` +
	`If the user chose files, they are in ` + box.Files + `, each in a folder with its number. ` +
	`Do not try to install, download, push or share something: that cannot work here.`

// bareNote is for one without tools of its own.
const bareNote = `You work in a closed sandbox that Workmate made. You have only the tools of Workmate that you see, and no files, no commands and no internet. ` +
	`Do what the first message asks with those tools, and nothing else.`

// brief is what an agent gets to know on top of what it knows itself.
func (r *run) brief() string {
	parts := []string{}
	switch {
	case r.box == nil:
	case r.host.Bare:
		parts = append(parts, bareNote)
	case r.host.Private:
		parts = append(parts, privateNote)
	default:
		parts = append(parts, boxNote)
	}
	for _, t := range r.tools {
		if t.Brief != "" {
			parts = append(parts, t.Brief)
		}
	}
	if r.notes != "" {
		parts = append(parts, r.notes)
	}
	return strings.Join(parts, "\n\n")
}

// boxEnv is what an agent in a sandbox needs to know. Its key, if any, stays
// outside: the way out of the sandbox adds it.
func boxEnv(a Account) []string {
	where := "http://" + box.OwnHost
	if u, err := url.Parse(a.URL); err == nil {
		where += u.Path
	}
	return append(accountEnv(a, box.Login, where, ""), boxMore[a.Kind]...)
}

// boxMore is only there in a build for the checks: see box_check.go.
var boxMore map[string][]string
