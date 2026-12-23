// Package wire holds what the app, the server and the page say to each other.
package wire

// Kinds of Event. A session is the list of its events and nothing else.
const (
	Created = "created" // the session itself: Text is the title
	User    = "user"    // a message from a person
	Text    = "text"    // a finished piece of the agent's answer
	Delta   = "delta"   // a piece of an unfinished answer; shown, never stored
	Tool    = "tool"    // the agent uses a tool
	Result  = "result"  // what the tool gave back; ID is that of the tool
	Ask     = "ask"     // the agent waits for approval
	Answer  = "answer"  // a person approved or refused; ID is that of the ask
	Done    = "done"    // the turn ended; Text holds an error, if any
	Stopped = "stopped" // the agent went away in the middle of a turn
	Agent   = "agent"   // ID is the agent's own name for the conversation
	Got     = "got"     // the computer took a message or answer; ID says which
	Branch  = "branch"  // Text is the branch the session's own copy is on
	PRs     = "prs"     // the pull requests of the session, all of them each time
	Archive = "archive" // a person put the session away, or took it back; OK says which
	Lost    = "lost"    // a line on disk that could not be read

	// How full the conversation is, and what is done about it.
	Measured   = "measured"   // Context says how full it is
	Compact    = "compact"    // a person wants a summary; Text says what must stay
	Compacting = "compacting" // the agent is making one
	Compacted  = "compacted"  // Text is the summary, if the agent shows it, or why there is none; OK says which
)

// Event is one step in a session.
type Event struct {
	Seq      int64    `json:"seq,omitempty"` // place in the session, from 1
	At       int64    `json:"at,omitempty"`  // Unix milliseconds
	Kind     string   `json:"kind"`
	ID       string   `json:"id,omitempty"`
	Text     string   `json:"text,omitempty"`
	Tool     string   `json:"tool,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	OK       bool     `json:"ok,omitempty"`
	By       string   `json:"by,omitempty"`
	MS       int64    `json:"ms,omitempty"`
	Computer string   `json:"computer,omitempty"`
	Folder   string   `json:"folder,omitempty"`
	Account  string   `json:"account,omitempty"`
	Model    string   `json:"model,omitempty"`
	Effort   string   `json:"effort,omitempty"` // how long the model may think; empty is its own choice
	Auto     bool     `json:"auto,omitempty"`   // Workmate chose the account, because a person asked for that
	Own      bool     `json:"own,omitempty"`    // the model is on an own computer
	PRs      []PR     `json:"prs,omitempty"`
	Before   int      `json:"before,omitempty"` // tokens, of a summary
	After    int      `json:"after,omitempty"`
	Context  *Context `json:"context,omitempty"`
	Place    string   `json:"place,omitempty"` // where the agent works: Sandbox or Direct
	Here     bool     `json:"here,omitempty"`  // only a person at the computer itself may approve this

	// Src and N number the events of one run of the app, so that sending
	// them twice does no harm.
	Src string `json:"src,omitempty"`
	N   int64  `json:"n,omitempty"`
}

// States of a session.
const (
	Idle    = "idle"
	Running = "running"
	Asking  = "asking"
	Failed  = "failed"
)

// Session is one row in the list.
type Session struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Computer   string   `json:"computer"`
	Folder     string   `json:"folder"`
	Account    string   `json:"account"`
	Model      string   `json:"model"`
	Effort     string   `json:"effort"`
	Auto       bool     `json:"auto"`
	Own        bool     `json:"own"`
	Branch     string   `json:"branch,omitempty"` // of its own copy of the folder
	Place      string   `json:"place,omitempty"`  // empty is Direct, from before there was a choice
	PRs        []PR     `json:"prs,omitempty"`
	State      string   `json:"state"`
	Context    *Context `json:"context,omitempty"` // as last measured
	Compacting bool     `json:"compacting,omitempty"`
	Queued     bool     `json:"queued,omitempty"` // running, but no agent took the message yet
	Archived   bool     `json:"archived,omitempty"`
	Updated    int64    `json:"updated"`
	Last       int64    `json:"last"` // Seq of the last event
}

// PR is a pull request on GitHub.
type PR struct {
	Repo   string `json:"repo"` // owner/name
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Checks string `json:"checks,omitempty"` // of the last commit, while the pull request is open
}

// States of a PR.
const (
	Draft    = "draft"
	Review   = "review" // waits for a review
	Approved = "approved"
	Changes  = "changes" // a reviewer asked for changes
	Merged   = "merged"
	Closed   = "closed" // without merging
)

// How the checks (CI) of a PR are doing.
const (
	ChecksRunning = "running"
	ChecksPassed  = "passed"
	ChecksFailed  = "failed"
)

// Context is how full a conversation is, in tokens as the agent counts them.
type Context struct {
	Used  int `json:"used"`
	Size  int `json:"size,omitempty"`  // of the window of the model; 0 if nobody knows
	Stop  int `json:"stop,omitempty"`  // where the agent summarises by itself
	Fixed int `json:"fixed,omitempty"` // of Used: instructions and tools
	Tools int `json:"tools,omitempty"` // of Used: what tools were given and gave back
}

// Room is what a person chose for the conversations of one model.
type Room struct {
	Manual bool `json:"manual,omitempty"` // only summarise when a person asks
	Limit  int  `json:"limit,omitempty"`  // tokens at which to summarise; 0 leaves it to the agent
	Size   int  `json:"size,omitempty"`   // of the window, if the server of an own model does not say
}

// Forget is the Command to clean up after a session that was deleted. The app
// confirms it with Got, once it did.
const Forget = "forget"

// Command goes from the server to the app.
type Command struct {
	Type    string `json:"type"` // User, Compact, Answer, Narrow, Forget or "stop"
	Session string `json:"session"`
	ID      string `json:"id,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Room    *Room  `json:"room,omitempty"`
	History string `json:"history,omitempty"` // for an agent that is new in the session
	Text    string `json:"text,omitempty"`
	OK      bool   `json:"ok,omitempty"`
	Place   string `json:"place,omitempty"`
	Cut     *Cut   `json:"cut,omitempty"`
	Far     *Far   `json:"far,omitempty"`
}

// What a session can do on another computer, or on its own outside its folder.
const (
	FarLook  = "look"  // read a text file, or list a folder
	FarGet   = "get"   // copy a file to the shared files of the session's folder
	FarRun   = "run"   // run a command and give its output
	FarStart = "start" // start something that goes on
)

// Kinds of Command about a Far.
const (
	FarDo     = "far"        // carry it out
	FarAnswer = "far-answer" // a person answered its question on a phone
	FarStop   = "far-stop"   // nobody waits for it any more
)

// Far is something that a session asks of a computer.
type Far struct {
	ID      string `json:"id,omitempty"`
	Session string `json:"session"`
	To      string `json:"to"` // name of the computer
	Do      string `json:"do"`
	Path    string `json:"path,omitempty"`    // the file, or the folder to work in
	Command string `json:"command,omitempty"` // for the shell there
	Reason  string `json:"reason,omitempty"`  // as the agent says it
	For     string `json:"for,omitempty"`     // which session asks, as the server says it

	// Who works in that session, by name: this computer has accounts of its own.
	Kind    string `json:"kind,omitempty"`
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"`
}

// FarStep is what the computer that carries out a Far says about it.
type FarStep struct {
	Do     string `json:"do"` // take, ask, answer or done
	ID     string `json:"id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Text   string `json:"text,omitempty"`
	Detail string `json:"detail,omitempty"`
	OK     bool   `json:"ok,omitempty"`
	By     string `json:"by,omitempty"`
}

// File is one of the shared files of a folder. The server keeps it.
type File struct {
	ID      string `json:"id"`
	Folder  string `json:"folder"` // its name, as in rights.Name
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	At      int64  `json:"at"`
	By      string `json:"by"`
	Session string `json:"session,omitempty"` // that made it
	Own     bool   `json:"own,omitempty"`     // that session was private
}

// Posted is one event from the app, with the session it belongs to.
type Posted struct {
	Session string `json:"session"`
	Event   Event  `json:"event"`
}

// Hello is what the app says when it connects.
type Hello struct {
	Name    string   `json:"name"`
	OS      string   `json:"os"`
	Version string   `json:"version"`
	Folders []string `json:"folders"`
	Live    []string `json:"live"`  // sessions with a running agent
	Addrs   []string `json:"addrs"` // addresses of this computer

	Accounts []Account `json:"accounts"`
	Rights   []Folder  `json:"rights"` // of the linked folders; nothing from an older app
	Far      bool      `json:"far"`    // sessions elsewhere may ask things of this computer
	Doing    []string  `json:"doing"`  // each Far that it is at work on
	Cut      *int64    `json:"cut"`    // the last narrowing this computer knows of
	Memory   *Memory   `json:"memory,omitempty"`
}

// Memory is that of a computer with agents, in bytes.
type Memory struct {
	Free  uint64            `json:"free"`
	Total uint64            `json:"total"`
	Use   map[string]uint64 `json:"use"` // by session, for those with a running agent
}

// Where an agent may work.
const (
	Sandbox = "sandbox" // in a container that only sees its own copy
	Direct  = "direct"  // on the computer itself, without a wall
)

// Folder is a linked folder with its rights. They live on the computer that
// has the folder, and only that computer can widen them.
type Folder struct {
	Path    string          `json:"path"`
	Sandbox bool            `json:"sandbox"`
	Direct  bool            `json:"direct"`
	Who     map[string]Rule `json:"who"` // by account; who is not in it may not work here
}

// Levels of a right.
const (
	Yes  = "yes"
	Asks = "ask" // each time
	No   = "no"
)

// Rule is what one account may do in a folder, apart from reading there.
type Rule struct {
	Write string `json:"write"`
	Run   string `json:"run"`
	Net   string `json:"net"`
	Push  string `json:"push"`
}

// What a Change can be about.
const (
	Link  = "link"    // the folder itself: yes or no
	Who   = "account" // an account in the folder: yes or no
	Write = "write"
	Run   = "run"
	Net   = "net"
	Push  = "push"
)

// Change is one step in the setup. Besides the ones above, What can be Sandbox
// or Direct.
type Change struct {
	Folder  string `json:"folder"`
	Account string `json:"account,omitempty"`
	What    string `json:"what"`
	To      string `json:"to"`
}

// Narrow is the command that takes a right away, given on another device.
const Narrow = "narrow"

// Cut is a narrowing that counts on every computer with the folder. Computers
// have their own paths and accounts, so it goes by name.
type Cut struct {
	N       int64  `json:"n"`
	At      int64  `json:"at"`
	By      string `json:"by"`
	Folder  string `json:"folder"` // the last part of the path
	Kind    string `json:"kind,omitempty"`
	Account string `json:"account,omitempty"` // its name
	What    string `json:"what"`
	To      string `json:"to"`
}

// Kinds of Account.
const (
	Claude = "claude" // Claude Code, with a subscription
	OpenAI = "openai" // Codex, with a subscription
	Own    = "own"    // an own server with open models
)

// Account is one place where models come from, such as a seat of a team. The
// sign-in itself never leaves the computer.
type Account struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	SignedIn bool    `json:"signedIn"`
	Problem  string  `json:"problem,omitempty"`
	Models   []Model `json:"models"`
	Plan     string  `json:"plan,omitempty"`
	Limits   []Limit `json:"limits,omitempty"`
	Checked  int64   `json:"checked,omitempty"` // Unix milliseconds
	Sandbox  bool    `json:"sandbox"`           // it can work in the sandbox: it signed in there, or needs no sign-in
}

// Model is one model of an account.
type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Efforts []string `json:"efforts,omitempty"` // the levels it knows, from low to high
	Effort  string   `json:"effort,omitempty"`  // the usual one, if the agent says so
	Size    int      `json:"size,omitempty"`    // of its window in tokens, if its server says so
	Older   bool     `json:"older,omitempty"`   // there is a newer one of its family
}

// Limit is how much of a plan is used up in one period.
type Limit struct {
	Name   string  `json:"name"` // as the provider calls it, such as five_hour
	Used   float64 `json:"used"` // percent
	Resets string  `json:"resets,omitempty"`
}

// Computer is a linked computer, as the page shows it.
type Computer struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	OS      string   `json:"os"`
	Online  bool     `json:"online"`
	Folders []string `json:"folders"`

	Accounts []Account `json:"accounts"`
	Rights   []Folder  `json:"rights"`
	Far      bool      `json:"far"`
	Memory   *Memory   `json:"memory,omitempty"`
}

// Device is anything that was, or wants to be, linked.
type Device struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Owner    string `json:"owner"`
	Computer bool   `json:"computer"`
	Waiting  bool   `json:"waiting"`
}

// State is everything the page needs besides the events of one session.
type State struct {
	Sessions  []Session       `json:"sessions"`
	Computers []Computer      `json:"computers"`
	Devices   []Device        `json:"devices"`
	Files     []File          `json:"files"`
	Rooms     map[string]Room `json:"rooms,omitempty"` // by kind of account and model, as in "claude/opus"
}

// Peer is who is at the other end of a connection. The network vouches for
// it; nothing in it comes from the request itself.
type Peer struct {
	ID    string // never changes and is never reused
	Name  string
	Owner string
	Addr  string
}
