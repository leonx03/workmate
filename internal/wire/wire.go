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
)

// Event is one step in a session.
type Event struct {
	Seq      int64  `json:"seq,omitempty"` // place in the session, from 1
	At       int64  `json:"at,omitempty"`  // Unix milliseconds
	Kind     string `json:"kind"`
	ID       string `json:"id,omitempty"`
	Text     string `json:"text,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Detail   string `json:"detail,omitempty"`
	OK       bool   `json:"ok,omitempty"`
	By       string `json:"by,omitempty"`
	MS       int64  `json:"ms,omitempty"`
	Computer string `json:"computer,omitempty"`
	Folder   string `json:"folder,omitempty"`
	Account  string `json:"account,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"` // how long the model may think; empty is its own choice
	Auto     bool   `json:"auto,omitempty"`   // Workmate chose the account, because a person asked for that
	Own      bool   `json:"own,omitempty"`    // the model is on an own computer
	PRs      []PR   `json:"prs,omitempty"`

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
	ID       string `json:"id"`
	Title    string `json:"title"`
	Computer string `json:"computer"`
	Folder   string `json:"folder"`
	Account  string `json:"account"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Auto     bool   `json:"auto"`
	Own      bool   `json:"own"`
	Branch   string `json:"branch,omitempty"` // of its own copy of the folder
	PRs      []PR   `json:"prs,omitempty"`
	State    string `json:"state"`
	Queued   bool   `json:"queued,omitempty"` // running, but no agent took the message yet
	Archived bool   `json:"archived,omitempty"`
	Updated  int64  `json:"updated"`
	Last     int64  `json:"last"` // Seq of the last event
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

// Forget is the Command to clean up after a session that was deleted. The app
// confirms it with Got, once it did.
const Forget = "forget"

// Command goes from the server to the app.
type Command struct {
	Type    string `json:"type"` // User, Answer, Forget or "stop"
	Session string `json:"session"`
	ID      string `json:"id,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Agent   string `json:"agent,omitempty"`
	History string `json:"history,omitempty"` // for an agent that is new in the session
	Text    string `json:"text,omitempty"`
	OK      bool   `json:"ok,omitempty"`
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
}

// Model is one model of an account.
type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Efforts []string `json:"efforts,omitempty"` // the levels it knows, from low to high
	Effort  string   `json:"effort,omitempty"`  // the usual one, if the agent says so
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
	Sessions  []Session  `json:"sessions"`
	Computers []Computer `json:"computers"`
	Devices   []Device   `json:"devices"`
}

// Peer is who is at the other end of a connection. The network vouches for
// it; nothing in it comes from the request itself.
type Peer struct {
	ID    string // never changes and is never reused
	Name  string
	Owner string
	Addr  string
}
