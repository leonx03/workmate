package wire

// Now is what a session does in its turn, or did in the last one. The server
// makes it from the steps; an app never sends it.
type Now struct {
	Since int64  `json:"since"`           // the turn began
	Ended int64  `json:"ended,omitempty"` // 0 while it goes on
	Tool  string `json:"tool,omitempty"`  // the newest step of the session itself without a result, or what its open question is about
	Text  string `json:"text,omitempty"`  // of that step; after the end why it stopped, or the beginning of its last answer
	From  int64  `json:"from,omitempty"`  // since when; of an open question, since that was asked
	Subs  []Sub  `json:"subs,omitempty"`
	More  int    `json:"more,omitempty"` // subagents that did not fit
}

// Sub is one subagent.
type Sub struct {
	ID    string `json:"id"`   // of the step that began it
	Name  string `json:"name"` // what it is for
	State string `json:"state"`
	Since int64  `json:"since"`
	Ended int64  `json:"ended,omitempty"`
	Said  string `json:"said,omitempty"` // the beginning of its report, or why it failed
	Tool  string `json:"tool,omitempty"` // what it does now, as in Now
	Text  string `json:"text,omitempty"`
	From  int64  `json:"from,omitempty"`
	For   string `json:"for,omitempty"` // the text of the Task that was busy when it began, if exactly one was
}

// States of a Sub.
const (
	SubRunning = "running"
	SubAsking  = "asking"
	SubDone    = "done"
	SubFailed  = "failed"
	SubStopped = "stopped" // its session ended before it did
)

// Subagent is the Tool of the step that begins one, and that ends with its report.
const Subagent = "Agent"
