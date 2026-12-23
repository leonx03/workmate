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
	State    string `json:"state"`
	Updated  int64  `json:"updated"`
	Last     int64  `json:"last"` // Seq of the last event
}

// Command goes from the server to the app.
type Command struct {
	Type    string `json:"type"` // User, Answer or "stop"
	Session string `json:"session"`
	ID      string `json:"id,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Agent   string `json:"agent,omitempty"`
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
	Claude  bool     `json:"claude"`
}

// Computer is a linked computer, as the page shows it.
type Computer struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	OS      string   `json:"os"`
	Online  bool     `json:"online"`
	Folders []string `json:"folders"`
	Claude  bool     `json:"claude"`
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
