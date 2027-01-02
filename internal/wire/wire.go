// Package wire holds what the app, the server and the page say to each other.
package wire

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/keeper/talk"
	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/sift"
)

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
	Got     = "got"     // the computer took an answer, or begins or ends with a message; ID says which, and OK that its turn begins now
	Branch  = "branch"  // Text is the branch the session's own copy is on, Folder where that copy is, Detail what it was made from
	PRs     = "prs"     // the pull requests of the session, all of them each time
	Archive = "archive" // a person put the session away, or took it back; OK says which
	Shared  = "shared"  // the session shared the file Text in Folder; ID is that of the file
	Tasks   = "tasks"   // the list of steps of a session, all of it each time
	Stands  = "stands"  // how far a piece of work is, as its coordinator says: Work, all of it each time
	Lost    = "lost"    // a line on disk that could not be read
	Turned  = "turn"    // Turn says what the turn that ends now took; Done or Stopped follows

	// How full the conversation is, and what is done about it.
	Measured   = "measured"   // Context says how full it is
	Compact    = "compact"    // a person wants a summary; Text says what must stay
	Compacting = "compacting" // the agent is making one
	Compacted  = "compacted"  // Text is the summary, if the agent shows it, or why there is none; OK says which
)

// GaveBack says that the agent got again what was asked of the session, because its conversation was
// shortened or began anew. Text is exactly what it got, and More how many messages stand in that
// after the first one. From is the session that wrote the first one, if no person did. Without OK it
// did not get it yet, and Why says the reason.
const GaveBack = "gaveback"

// AskAgain is the question of an app for what was asked of a session, because the agent of this
// account and model just shortened its conversation. Again is the answer, or nothing.
type AskAgain struct {
	Session string `json:"session"`
	Account string `json:"account"`
	Model   string `json:"model,omitempty"`
}

// Again is what an agent gets again: Text, and as in a GaveBack how many messages stand in it after
// the first one and who leads. Files says that one of them came with files, and the app then says
// where those are.
type Again struct {
	Text  string `json:"text"`
	More  int    `json:"more,omitempty"`
	From  string `json:"from,omitempty"`
	Files bool   `json:"files,omitempty"`
}

// MostAgain is how many characters such a text has at most, with what the app adds. Claude Code
// leaves out the end of 12,000.
const MostAgain = 9000

// Halt is a person who stops what a session does. The server keeps it before the
// computer hears of it, so that nothing of that goes on after a crash. ID is that of the
// Stop, if it is for a turn that the agent began by itself.
const Halt = "halt"

// Landing is a pull request that a session wants merged once its checks are green, or
// how that ended: Event.Landing says it, all of it each time. The app waits and merges;
// the server can refuse. As a Command it says that the one named ID waits no more.
const Landing = "landing"

// Moved is the folder of a session that got another place on its computer, by the Move
// with this ID. Folder is the folder now, Detail where its own copy is now, if it has one
// there, and Text the new title, if the title had the name of the folder in it. Only the
// server writes it.
const Moved = "moved"

// Has stands before the ID of a Got when a message is on the computer, but has
// to wait there. The server keeps it until its turn begins.
const Has = "has:"

// How far a message of a person is that comes while the agent works. The app tells it, with the
// ID of the message as in a Got, and only of one that came with Joins. Until Read, or the Got
// with which a turn of its own begins, the server keeps the message and sends it again.
const (
	// Given is written before the agent gets the message. OK says that it can still be taken
	// back, and Cuts that Send now can. The last one counts, so the app says it again when that
	// changes. From here on an agent can have read it, so after a cut it comes with Twice.
	Given = "given"

	// Read is where the model read the message, in the turn that runs: its place in the
	// conversation. That turn has one end, however many messages joined it.
	Read = "read"
)

// What a person asks about messages that wait, in the log and as a Command. The server writes it
// down first. As a Command it has an ID of its own, and Only names the messages. The app answers
// with a Got: that kind, a colon and that ID, and OK if it did it. The server asks it again over
// each new line until then, so the app does it once for each ID. It comes after those messages.
const (
	// TakeBack takes the message ID back. In the log it is asked with an Order, and ends with OK, or
	// with OrderLate as Why. Of a message that a person stopped, the app says it by itself, with the
	// ID of the message: the model never gets that.
	TakeBack = "back"

	// SendNow lets the model read the messages in Names at once.
	SendNow = "now"
)

// Why of a TakeBack or SendNow.
const (
	OrderLate    = "late"    // the app did not do it: the model read the message just before, or it was not there
	OrderStopped = "stopped" // nobody took the message back by itself: a Stop did, so it can be sent again
)

// Past is what a step is to this version that only a server from before Read has to see; see
// Event.Past. It is also what stays of a message that a person took back: nobody gets its words.
const Past = "past"

// Unread is a waiting message, as the glossary calls it: a person sent it while the session is
// at work, and the model has not read it yet. The server makes the list, in the order in which they are read.
type Unread struct {
	ID    string `json:"id"` // of the message, as its step has it
	Seq   int64  `json:"seq"`
	Why   string `json:"why,omitempty"`   // it waits for the end of the turn: one of the words below. Empty if it is read right after the step that runs
	Given bool   `json:"given,omitempty"` // the agent has it
	Back  bool   `json:"back,omitempty"`  // it can be taken back, so also changed
	Now   bool   `json:"now,omitempty"`   // Send now can let the model read it at once

	// Somebody pressed already, on whatever device, so Back and Now are off.
	Taking  bool `json:"taking,omitempty"`  // it is being taken back, and the app has to say whether that is in time
	Sending bool `json:"sending,omitempty"` // Send now was asked, and the model did not read it yet
	Late    bool `json:"late,omitempty"`    // the app should have answered that by now; the server goes on trying

	Order string `json:"-"` // of the two, what the app did not answer yet
}

// Why a message waits for the end of the turn, for Unread.Why. The app can say it too, in the
// Why of a Got with Has or a Given, because it knows more of its agent. That goes before what
// the server thinks.
const (
	UnreadModel   = "model"   // it is for another account, model or effort
	UnreadCommand = "command" // it begins with a /
	UnreadCompact = "compact" // a person asked for a summary, and that is being made
	UnreadBehind  = "behind"  // one before it waits for a turn of its own, and the order stays
	UnreadOlder   = "older"   // Workmate or the agent on that computer is older
	UnreadUpdate  = "update"  // Workmate is being updated there
)

// UnreadWhys are those words.
var UnreadWhys = []string{UnreadModel, UnreadCommand, UnreadCompact, UnreadBehind, UnreadOlder, UnreadUpdate}

// How a turn was cut off, for Event.Cut.
const (
	CutOff  = "cut"  // between two steps
	CutOpen = "open" // while a command, a change or a question was open, or perhaps one was

	// CutUpdate is by Workmate itself, for its own update: between two steps, or in the
	// middle of one if a person updates at once, and then the text says which. Detail
	// holds what the agent has to hear of that. It goes on by itself.
	CutUpdate = "update"

	// CutLimit is of a User alone: the turn before it ended on the usage limit of its
	// account, and goes on with this.
	CutLimit = "limit"
)

// Limited says that the turn that ended just before it did so on the usage limit of its
// account: Event.Limited, all of it each time. A later one says what changed since. Only
// the server makes these steps.
const Limited = "limited"

// AtLimit is a turn that ended on a usage limit, and what becomes of it.
type AtLimit struct {
	Account string `json:"account"` // that reached it
	Kind    string `json:"kind"`    // of that account
	Model   string `json:"model"`
	Name    string `json:"name,omitempty"`  // of the limit, as in Limit; empty if nobody said
	Only    bool   `json:"only,omitempty"`  // it holds for this model and no other
	At      int64  `json:"at"`              // when the turn ended, in Unix milliseconds
	Until   int64  `json:"until,omitempty"` // when the limit starts again, or nothing if nobody knows
	Goes    int64  `json:"goes,omitempty"`  // when the turn goes on by itself, or nothing if that is not known
	Why     string `json:"why,omitempty"`   // it does not go on by itself: one of the words below
	Seq     int64  `json:"seq,omitempty"`   // in a row: place of the step that began this wait, or with which it began to need a person

	// Held says that no turn ended on the limit: Workmate itself had a message for this
	// session, after an update or a restart of the app, while the account was used up.
	Held bool `json:"held,omitempty"`
}

// Why a turn does not go on by itself after a limit.
const (
	LimitUnknown = "unknown" // nobody knows when the limit starts again; once that is known, it does
	LimitOpen    = "open"    // a command, a change or a question may have been open
	LimitAgain   = "again"   // it did so before, and ended on a limit again before it did anything
	LimitBarred  = "barred"  // no account may do this work there now; once one may again, it does
)

// LongWait is how long a turn waits at most without a person who has to know.
const LongWait = 6 * time.Hour

// ByItself reports whether the turn goes on without a person.
func (x *AtLimit) ByItself() bool { return x != nil && x.Why == "" }

// MayGo reports whether the turn can still go on without a person: now, or once it is
// known when, or once an account may do this work again.
func (x *AtLimit) MayGo() bool {
	return x != nil && (x.Why == "" || x.Why == LimitUnknown || x.Why == LimitBarred)
}

// Long reports whether a person has to know of the wait: it is a long one, or the turn
// does not go on by itself.
func (x *AtLimit) Long() bool {
	return x != nil && (x.Why != "" || x.Goes-x.At > LongWait.Milliseconds())
}

// Reads reports whether a tool only reads, so that it does no harm to use it twice.
func Reads(tool string) bool {
	switch tool {
	case "Read", "Glob", "Grep", "ToolSearch":
		return true
	}
	return false
}

// Asked says in the conversation of a coordinator that a session under it asks a person
// something, and a later one how that ended: Event.Asked. It is only for a page. Only the
// server makes these steps, no model gets them, and they change nothing of the session.
const Asked = "asked"

// AskMark says which question that is. Its words stay in the session that asks, so that
// one that is deleted leaves none behind: the server adds them on the way to a page.
type AskMark struct {
	Session string `json:"session"` // that asks
	ID      string `json:"id"`
	Seq     int64  `json:"seq"`               // of the question in that session
	How     string `json:"how,omitempty"`     // it ended; empty while it is open
	By      string `json:"by,omitempty"`      // the device that answered
	Private bool   `json:"private,omitempty"` // a page only hears that something waited
}

// Same reports whether two marks are about one question. A later turn can use its name again.
func (m AskMark) Same(x AskMark) bool {
	return m.Session == x.Session && m.ID == x.ID && m.Seq == x.Seq
}

// How a question ended, for AskMark.How.
const (
	AskApproved = "approved"
	AskRefused  = "refused"
	AskLeft     = "left" // nobody answered in time
	AskGone     = "gone" // it is not open any more, and nobody answered it
)

// Told says in the conversation of a coordinator that a person wrote to a session under it
// from there, and a later one how that ended: Event.Told. Like Asked, only the server makes
// these steps, they are only for a page, and they change nothing of the session.
const Told = "told"

// ReplyMark says which message that is. Its words stay in the session that got it.
type ReplyMark struct {
	Session string `json:"session"`           // that got it
	Seq     int64  `json:"seq"`               // of the message in that session
	End     int64  `json:"end,omitempty"`     // of the step there that ended its turn
	How     string `json:"how,omitempty"`     // it ended; empty until then
	Shows   bool   `json:"shows,omitempty"`   // the page that sent it shows the answer, as the message says
	Pressed string `json:"pressed,omitempty"` // a person pressed this and wrote nothing, as the message says
	Private bool   `json:"private,omitempty"` // a page only hears that something was written; never stored

	// The rest is only made on the way to a page, and never stored. Event.Text is then the answer.
	ID   string `json:"id,omitempty"`   // of the message, so that a page that lost the reply of the server knows that it went
	Says string `json:"says,omitempty"` // what of the answer is there, once it ended
	Why  string `json:"why,omitempty"`  // it went wrong, and how
}

// What a person can press to let a session go on, for Event.Pressed and ReplyMark.Pressed. Neither
// approves anything.
const (
	PressedAsk = "ask" // Ask again: it may ask once more what nobody answered
	PressedOn  = "on"  // Go on
)

// What a person can press in the state of a Lead that is at work, for Event.Pressed. It is no work of
// theirs, so who leads that session stays the same, and it may join the turn that runs.
const (
	PressedStruck = "struck" // they struck something out, or took that back
	PressedKeep   = "keep"   // bring your state up to date

	PressedTake = "take" // the first message of a Lead that they let take over from another one

	// PressedTool is of an Answer and of the message that Workmate writes after it: a person turned a tool on
	// with a card, and the session goes on with what it was doing. Detail is the name of the tool.
	PressedTool = "tool"
)

// What a page gets of the answer to a reply, for ReplyMark.Says. An older server says nothing.
const (
	SaysAll     = "all"     // the last text of that turn
	SaysPart    = "part"    // the begin of it, because it is long
	SaysNothing = "nothing" // the turn had no text
	SaysUnsure  = "unsure"  // it is not certain which words are the answer, so there are none
)

// ShowsAnswers is what a page says with a reply if it shows the answer to that. Anything else counts as
// a page that does not.
const ShowsAnswers = "answers"

// How the turn of a reply ended, for ReplyMark.How.
const (
	ReplyDone    = "done"
	ReplyFailed  = "failed"  // it went wrong, or was cut off
	ReplyStopped = "stopped" // somebody stopped it halfway, or the session is gone
	ReplyUndone  = "undone"  // it ended before an agent did anything with it
)

// What a Coordinator keeps outside its conversation. Only the server makes these steps.
const (
	KeptState = "state"   // where it is, in Text, all of it each time
	Decided   = "decided" // Decision, all of it each time: one with the same ID takes the place of the one before
)

// What a Lead keeps outside its conversation, besides its list of steps. Only the server makes these.
const (
	KeptLine = "line"   // Line. It never changes: a later one can take its place
	Struck   = "struck" // By struck out what ID names, or with OK unset took that back; Text is the begin of it, for the page
)

// A Lead can take over from an earlier one. Only the server makes these steps. The first write of the new
// one has all that it got, with Took behind that. From that write on it leads the sessions of the earlier
// one, which leads nothing any more: that follows from Took alone, and Passed only says so there.
const (
	WasAsked = "wasasked" // in the new one: what was asked of an earlier one, at its own time. From, if the session that leads it wrote it; Files has only names; Why is set if a person stopped the work on it, with OK if that had not begun
	Took     = "took"     // in the new one: Took, and By let it
	Passed   = "passed"   // in the earlier one: From took over, with the title Text, and By let it
)

// Takeover says from which Lead a new one took over.
type Takeover struct {
	From  string   `json:"from"`
	Title string   `json:"title,omitempty"` // as it was then
	At    int64    `json:"at,omitempty"`
	Older []string `json:"older,omitempty"` // those that led before that one, the last one first

	// The rest is only in the step, and no page gets it. Kept is when the state was last brought up to
	// date, Heard, Faults and Checks are what the earlier one was told, and Lands what waited for it.
	Kept   int64     `json:"kept,omitempty"`
	Heard  []HeardOf `json:"heard,omitempty"`
	Faults []Fault   `json:"faults,omitempty"`
	Checks []Checked `json:"checks,omitempty"`
	Lands  []Land    `json:"lands,omitempty"`
	Words  []string  `json:"words,omitempty"` // as Event.Words, of what it kept
}

// ForPage is that without the rest.
func (x Takeover) ForPage() *Takeover {
	return &Takeover{From: x.From, Title: x.Title, At: x.At, Older: x.Older}
}

// HeardOf is how far a supervisor was told of a session: see About, Upto, Waits and Under.
type HeardOf struct {
	Session string `json:"session"`
	About   int64  `json:"about,omitempty"`
	Upto    int64  `json:"upto,omitempty"`
	Waits   int64  `json:"waits,omitempty"`
	Under   int64  `json:"under,omitempty"`
}

// TakeOver is what a page sends to let a new Lead take over. ID is the name of the new one, so that the
// same press counts once.
type TakeOver struct {
	ID      string `json:"id"`
	Account string `json:"account"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Share   bool   `json:"share"` // what a local model saw may go to an outside one
}

// The parts of the state of a Lead, for Line.Part.
const (
	LineDecided = "decided" // what was decided, with why
	LineAvoid   = "avoid"   // what not to do again, with why
	LineAfter   = "after"   // what comes after the list of steps
)

// LineParts are these, in the order in which they show.
var LineParts = []string{LineDecided, LineAvoid, LineAfter}

// Line is one line of the state of a Lead.
type Line struct {
	ID       string `json:"id,omitempty"` // k1, k2 and so on, by the server; never used twice
	Part     string `json:"part"`
	Text     string `json:"text"`
	Why      string `json:"why,omitempty"`
	Replaces string `json:"replaces,omitempty"` // the ID of the line of which it takes the place
}

// Keeps is what the row of a Lead says of its state. It has no word of that.
type Keeps struct {
	N       int64 `json:"n,omitempty"`     // Seq of the last step that changed it
	At      int64 `json:"at,omitempty"`    // the lead last brought it up to date, or its list; 0 if it never did
	Since   int64 `json:"since,omitempty"` // while it is at work: now less Since is how long it worked after that
	Decided int   `json:"decided,omitempty"`
	Avoid   int   `json:"avoid,omitempty"`
	After   int   `json:"after,omitempty"`

	// Held is how many changes the server could not store yet. It is made for a page, and never stored.
	Held int `json:"held,omitempty"`
}

// MostSilent is after how long at work without a word about its state that of a Lead is out of date, in
// milliseconds.
const MostSilent = 45 * 60 * 1000

// LeadState is all of that state for a page, without the steps: those are Session.Tasks. No session gets
// it but the lead itself, and that as text.
type LeadState struct {
	N     int64       `json:"n,omitempty"` // as in Keeps
	Asked []AskedLine `json:"asked"`       // from old to new
	Lines []StateLine `json:"lines"`       // from new to old, without those that another one took the place of, unless they are struck out
	Held  []Line      `json:"held,omitempty"`
	List  bool        `json:"list,omitempty"` // the list of steps is not stored either
}

// AskedLine is a message that counts as what was asked.
type AskedLine struct {
	ID    string   `json:"id"`  // m and its Seq, for StrikeOut
	Seq   int64    `json:"seq"` // of the message
	At    int64    `json:"at"`
	Text  string   `json:"text"`
	Cut   bool     `json:"cut,omitempty"` // it is longer
	Files []string `json:"files,omitempty"`
	Led   bool     `json:"led,omitempty"` // the session that leads this one wrote it
	Off   string   `json:"off,omitempty"` // the device that struck it out

	Before bool `json:"before,omitempty"` // an earlier lead was asked this, so it is not in this conversation
}

// StateLine is a Line as it is now.
type StateLine struct {
	Line
	At   int64  `json:"at"`
	Off  string `json:"off,omitempty"`  // the device that struck it out
	Over bool   `json:"over,omitempty"` // another one took its place, so it stays struck out
}

// StrikeOut is what a page sends to strike out a line or a message of the state, or to take that back.
type StrikeOut struct {
	ID  string `json:"id"`
	Off bool   `json:"off"`
}

// LeftChoice is a step about a choice that a Coordinator left for the user: Event.Choice. The
// first one with an ID holds the choice, and a later one what became of it. The message with
// which a person answers closes it by itself: Event.Answers. Only the server makes this step,
// and it goes to no model.
const LeftChoice = "choice"

// Choice is a question with a few answers, that waits without holding up a turn. It gives no
// right: what needs approval still asks for it.
type Choice struct {
	ID       string   `json:"id"` // c1, c2 and so on, by the server; never used twice
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	Advice   int      `json:"advice,omitempty"`  // the number of an option, from 1
	Why      string   `json:"why,omitempty"`     // of that advice; or why it was taken back
	Session  string   `json:"session,omitempty"` // the thread that it is about
	File     string   `json:"file,omitempty"`    // the ID of a shared file that belongs to it
	Name     string   `json:"name,omitempty"`    // of that file
	Folder   string   `json:"folder,omitempty"`  // of that file: shared again it has another ID, but the same place
	Own      bool     `json:"own,omitempty"`     // written on a local model, and no person let an outside one have it since

	How  string `json:"how,omitempty"`  // it ended; empty while it is open
	By   string `json:"by,omitempty"`   // the device that answered
	Left bool   `json:"left,omitempty"` // its thread is deleted, and was on an outside model then

	// For a page, never stored. Of a Private one it gets no words, and not how it ended.
	Private bool   `json:"private,omitempty"`
	Seq     int64  `json:"seq,omitempty"`    // of its first step
	At      int64  `json:"at,omitempty"`     // of that step
	Answer  int64  `json:"answer,omitempty"` // the Seq of the message that answered it
	Option  int    `json:"option,omitempty"` // that it chose, from 1; 0 is words of their own
	Words   string `json:"words,omitempty"`  // those words
	Lets    string `json:"lets,omitempty"`   // while it is open: its thread is a Lead that is locked, and an answer with this mark lets that go on
	Lock    string `json:"lock,omitempty"`   // of the answer: see AnswerTo.Lock
}

// How a choice ended, for Choice.How.
const (
	ChoiceAnswered = "answered"
	ChoiceTaken    = "taken" // the coordinator took it back
	ChoiceGone     = "gone"  // its thread is deleted, and nobody may see any more what it was
)

// AnswerTo says to which Choice a message is the answer. The words are here and not in
// Event.Text, because who may have them can change: the server adds them on the way.
type AnswerTo struct {
	ID     string `json:"id"`
	Option int    `json:"option,omitempty"` // from 1; 0 is words of their own
	Words  string `json:"words,omitempty"`  // those
	With   bool   `json:"with,omitempty"`   // the question has to stand with it: another open one was about the same thread
	Lets   string `json:"lets,omitempty"`   // the mark of the lock that the card showed; see Choice.Lets
	Lock   string `json:"lock,omitempty"`   // what became of that lock, by the server: LockLifted or LockLeft; empty if the card showed none
}

// What an answer did with the lock that its card showed.
const (
	LockLifted = "lifted"
	LockLeft   = "left" // something changed meanwhile, so it is as it was
)

// Showed is the place in the conversation of a Coordinator where a person asked what waits for them: a
// page draws the list there. It says nothing else, and holds nothing of what waited. Only the server
// makes this step, and no model gets it.
const Showed = "showed"

// Counted says in a Lead that a person wrote to the Coordinator right above it, with the message ID: the
// messages in a row without a person count from there again. Without OK that message was taken back before
// a model got it, so it counts no more. It is no message. Only the server makes this step, and no model
// and no page gets it.
//
// It lifts a lock only with Event.Lifted: then that message answered a Choice about this Lead. From there
// the Lead waits for a message, and hears nothing of what it missed. Without an ID the step says that this
// wait is over, because the Lead gave out work itself.
const Counted = "counted"

// Quiet says behind the end of a turn of a Coordinator that the turn brought nothing for the
// user, so a page leaves it out of sight: Event.Quiet. The server decides that by a fixed rule,
// and only the server makes this step. No model gets it, and nothing of the turn changes.
const Quiet = "quiet"

// QuietTurn says which turn that is.
type QuietTurn struct {
	First int64 `json:"first"` // the Got with which it began
	Last  int64 `json:"last"`  // its Done
}

// Decision is what a person decided, in their own words.
type Decision struct {
	ID    string   `json:"id"`              // d1, d2 and so on, by the server
	About string   `json:"about"`           // the question or the subject, as the coordinator says it
	Words string   `json:"words"`           // of the person, exactly, with the lines that they hang on
	Place [][2]int `json:"place,omitempty"` // where those are in the message: first the words, then what they hang on
	Part  bool     `json:"part,omitempty"`  // not all that they lean on fits, so they can mean something else
	More  bool     `json:"more,omitempty"`  // the message says more than these words, which can change what they mean
	Seq   int64    `json:"seq"`             // of the message they are in
	At    int64    `json:"at"`              // of that message
	Done  int64    `json:"done,omitempty"`  // when it was put away
	Why   string   `json:"why,omitempty"`   // and the reason
}

// Remembered is what a coordinator keeps, for a person to read.
type Remembered struct {
	Decisions []Decision `json:"decisions"` // that count, by the time they were said
	State     string     `json:"state,omitempty"`
	At        int64      `json:"at,omitempty"`   // of the state
	Open      []Unkept   `json:"open"`           // the oldest first
	Left      int        `json:"left,omitempty"` // older messages that are not in it
	Noes      int        `json:"noes,omitempty"` // and older times that they refused something
}

// Unkept is what a person wrote or refused, from which no decision was kept.
type Unkept struct {
	Seq     int64  `json:"seq"`
	At      int64  `json:"at"`
	Text    string `json:"text"`             // or what they refused
	Before  string `json:"before,omitempty"` // what the coordinator said just before a short one
	Refused bool   `json:"refused,omitempty"`
}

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
	Place    string   `json:"place,omitempty"`  // where the agent works: Sandbox or Direct
	Apart    bool     `json:"apart,omitempty"`  // of a Created: the session has no linked folder
	Here     bool     `json:"here,omitempty"`   // only a person at the computer itself may approve this
	Kinds    []string `json:"kinds,omitempty"`  // of an Ask: what a person can approve with it for later, as in package kinds
	Why      string   `json:"why,omitempty"`    // of an Ask: the reason that it asks, in one plain sentence; of a Got with Has or a Given: see Unread
	Keep     string   `json:"keep,omitempty"`   // of an Answer: how long the kinds are approved, if not once; of an Ask: how long a person can choose
	Wide     bool     `json:"wide,omitempty"`   // of an Ask about the desktop: it can be answered with ThisComputer
	Nobody   bool     `json:"nobody,omitempty"` // of an Answer: the time was over before a person said anything, so the step was left out
	Turn     *Turn    `json:"turn,omitempty"`
	Minutes  int      `json:"minutes,omitempty"` // of an Answer about the desktop: how long
	Role     string   `json:"role,omitempty"`    // of a supervisor
	From     string   `json:"from,omitempty"`    // the session that a message comes from, if not from a person
	About    int64    `json:"about,omitempty"`   // of a report: the Seq of the message in From that it is about
	Upto     int64    `json:"upto,omitempty"`    // of a report: the Seq of the last event in From that can be in it
	Faults   []Fault  `json:"faults,omitempty"`  // of a message about sessions that work for it: what is wrong with their pull requests
	Cut      string   `json:"cut,omitempty"`     // of a Stopped: a turn was cut off, and how; of a User: that turn goes on with this
	Behind   bool     `json:"behind,omitempty"`  // of a Tool or Result: a command that goes on in the background
	Alone    bool     `json:"alone,omitempty"`   // of a Text, Tool or Ask: in a turn that the agent began by itself while a message waited for it, also if it took that along. Of a Halt: it is only about such a turn, without a message
	Of       string   `json:"of,omitempty"`      // of an Ask about a tool of outside: its ID and the sum of the action, so that a yes is for exactly that
	Cuts     bool     `json:"cuts,omitempty"`    // of a Got with Has, or a Given: the agent can let go of its step for this message, so Send now works
	Parent   string   `json:"parent,omitempty"`  // of a Tool, Result or Ask: the step that began the subagent it is of, always the outermost one
	Tasks    []Task   `json:"tasks,omitempty"`
	Line     *Line    `json:"line,omitempty"`
	Work     *Work    `json:"work,omitempty"`
	Files    []File   `json:"files,omitempty"`   // that a person added to a message
	Asks     []string `json:"asks,omitempty"`    // of a Stopped for an update, or a Done: the questions that this does not close. After a Done those are of subagents that go on, or if no agent got the message, of what goes on beside it
	Under    []Ending `json:"under,omitempty"`   // of a report: what From could not hear itself, so this is for that too
	Lands    []string `json:"lands,omitempty"`   // of a message about a Land that ended: the ID of each that it tells of
	Threads  []string `json:"threads,omitempty"` // of a message by Workmate: every session that it is about, for the page; From is only one of them
	Waits    int64    `json:"waits,omitempty"`   // of a message that From waits for a usage limit: the Seq of that wait
	Again    int64    `json:"again,omitempty"`   // of a message that a person sent again, or that Workmate tells again after a Stop took it back: the Seq of the one that was not carried out
	Via      string   `json:"via,omitempty"`     // of a message of a person: the coordinator from whose conversation they wrote it, which goes on leading; see Reply
	Pressed  string   `json:"pressed,omitempty"` // of a message of a person: they pressed this, and the text is of Workmate
	Shows    bool     `json:"shows,omitempty"`   // of a Reply: the page that sent it shows the answer in that conversation too; it gives no right

	Limited  *AtLimit   `json:"limited,omitempty"`
	Landing  *Land      `json:"landing,omitempty"`
	Decision *Decision  `json:"decision,omitempty"`
	Asked    *AskMark   `json:"asked,omitempty"`
	Told     *ReplyMark `json:"told,omitempty"`
	Choice   *Choice    `json:"choice,omitempty"`
	Answers  *AnswerTo  `json:"answers,omitempty"` // of a message of a person
	Quiet    *QuietTurn `json:"quiet,omitempty"`
	Took     *Takeover  `json:"took,omitempty"`

	Card *ToolCard `json:"card,omitempty"` // of an Ask of an agent that misses a tool; no model gets it
	Anew bool      `json:"anew,omitempty"` // with PressedTool: in a new conversation of the agent

	// Fine is of a message by Workmate to a Coordinator: all that it tells went well, and nothing is
	// left out of it. Only the server says so, when it writes the message; no page and no model gets it.
	Fine bool `json:"fine,omitempty"`

	// Counts is of a message of a person to a Coordinator: it counts for the leads right under that one too;
	// see Counted. Only the server says so, when it writes the message; no page and no model gets it.
	Counts bool `json:"counts,omitempty"`

	// Lifted is of a Counted; see there.
	Lifted bool `json:"lifted,omitempty"`

	// Closes is of the message that made a list of steps one line, and of the Got or Read with which its
	// turn began. The server adds it when it gives that step to a page, and never keeps it.
	Closes *ShutList `json:"closes,omitempty"`

	More  int      `json:"more,omitempty"`  // of a GaveBack
	Order string   `json:"order,omitempty"` // of a TakeBack or SendNow: the ID with which the app gets it
	Names []string `json:"names,omitempty"` // of a SendNow, or of a Halt: the messages that wait and that it is about, each as in a Got

	// Past is of a Got and a Done that follow a Read or a TakeBack in the same write. A server from
	// before those knows only so that the message was dealt with, and does not send it again.
	Past bool `json:"past,omitempty"`

	// Raw is the whole step, if the server did not know its kind.
	Raw json.RawMessage `json:"raw,omitempty"`

	// Checks are, of a PRs, those that ended with this step, which only the store says. Of a
	// message to a lead they are the ends that it tells of.
	Checks []Checked `json:"checks,omitempty"`

	// Src and N number the events of one run of the app, so that sending
	// them twice does no harm.
	Src string `json:"src,omitempty"`
	N   int64  `json:"n,omitempty"`

	Along []ToolAlong `json:"along,omitempty"` // of a Created: the tools that the session which started it gave it

	// Words are all sessions of which a message with From can have words: that one, and those that wrote in its
	// turn when it sent this. A message of before this has none, and then nobody knows. The store writes it.
	Words []string `json:"words,omitempty"`
}

// ByWorkmate reports whether a message tells a supervisor of something
// that happened. It is no work. By alone does not say so: a person can give a
// device that name, but what a person writes has no From.
func (ev Event) ByWorkmate() bool {
	return ev.About > 0 || ev.Waits > 0 || len(ev.Faults)+len(ev.Lands)+len(ev.Checks) > 0 || ev.From != "" && ev.By == Self
}

// OfState reports whether a person pressed this in the state of a Lead.
func (ev Event) OfState() bool {
	return ev.Kind == User && (ev.Pressed == PressedStruck || ev.Pressed == PressedKeep)
}

// Reply reports whether a person wrote this message from the conversation of the coordinator
// that the session is under. Then the session stays with who leads it.
func (ev Event) Reply() bool {
	return ev.Kind == User && ev.Via != "" && ev.From == "" && ev.Cut == ""
}

// Unanswered reports whether an Answer is none of a person: nobody was there in time,
// it was taken back, or it ended with long work.
func (ev Event) Unanswered() bool {
	return !ev.OK && (ev.Nobody || ev.By == "cancelled" || ev.By == "the user")
}

// What an agent hears of a step that a rule refuses has one of these in it. The server knows such a step
// by that, so that work with one in it is not taken for work in which all went well.
const (
	NotAllowed  = "not allowed in this folder"
	NotReadable = "This is outside what this session may read"
)

// NobodyText is what an agent hears of a step that was left out because nobody
// answered. It must never read as a word of the user.
const NobodyText = "Nobody answered within 10 minutes, so this did not run. The user did not refuse it, and did not approve it. " +
	"Do not ask for the same again and do not reach the same in a way that avoids the question. " +
	"Do another part, or leave this out, and say in your last message what you left out."

// LateText is what a person reads who answers after that.
const LateText = "Nobody answered in time, so this step was left out. Write in the session if it still has to happen."

// Ending is one end of a turn of a session.
type Ending struct {
	Session string `json:"session"`
	Seq     int64  `json:"seq"`
}

// How long an answer counts, besides once.
const (
	ThisSession = "session"
	Always      = "always" // in the folder with the rules, for the account; also a thing that a Change is about

	// ThisComputer is for a question about the desktop with Wide: for every program that
	// Workmate allows, until a person takes it back or the session ends. It is only in memory.
	ThisComputer = "computer"
)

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
	Dir        string   `json:"dir,omitempty"`    // where that copy is: on the computer, or in the sandbox
	Base       string   `json:"base,omitempty"`   // what the copy was made from, for a person
	Place      string   `json:"place,omitempty"`  // empty is Direct, from before there was a choice
	Apart      bool     `json:"apart,omitempty"`  // it has no linked folder, from the start; Folder is then one of its own
	PRs        []PR     `json:"prs,omitempty"`
	State      string   `json:"state"`
	At         int64    `json:"at,omitempty"`      // it came to its state
	Context    *Context `json:"context,omitempty"` // as last measured
	Compacting bool     `json:"compacting,omitempty"`
	Packing    int64    `json:"packing,omitempty"` // since when it is compacting, in Unix milliseconds
	Queued     bool     `json:"queued,omitempty"`  // running, but no agent took the message yet
	Cut        bool     `json:"cut,omitempty"`     // its last turn was cut off, and can go on
	Parked     bool     `json:"parked,omitempty"`  // running, but its agent was stopped for an update, and goes on after that
	Archived   bool     `json:"archived,omitempty"`
	Updated    int64    `json:"updated"`
	Last       int64    `json:"last"`             // Seq of the last event
	Role       string   `json:"role,omitempty"`   // Coordinator or Lead, from the start; only a person starts a Coordinator
	Parent     string   `json:"parent,omitempty"` // the session that started this one
	Tasks      []Task   `json:"tasks,omitempty"`
	List       *List    `json:"list,omitempty"`     // which list Tasks is, if there is one; never changed, only replaced
	Keeps      *Keeps   `json:"keeps,omitempty"`    // of a Lead; nil from an older server; never changed, only replaced
	Work       *Work    `json:"work,omitempty"`     // of a session with which a piece of work began; never changed, only replaced
	Landings   []Land   `json:"landings,omitempty"` // that it asked for and that still wait; never changed, only replaced
	Now        *Now     `json:"now,omitempty"`      // made by the server; never changed, only replaced
	Need       *Need    `json:"need,omitempty"`     // made by the server for a page; nil from an older one
	Unheard    bool     `json:"unheard,omitempty"`  // made by the server for a page: its computer does not have yet that a person stopped it
	Halted     bool     `json:"halted,omitempty"`   // made by the server for a page: it is at rest because somebody stopped it, and goes on after a message
	LeftOut    int      `json:"leftOut,omitempty"`  // steps that did not run because nobody answered, since a person wrote in it or put it away

	// Limit is there while the last turn waits for a usage limit. Its state is Failed
	// then, so an older page shows it as stopped. Never changed, only replaced.
	Limit *AtLimit `json:"limit,omitempty"`

	// Took is of a Lead that took over from an earlier one; never changed. Next is of that earlier one:
	// the Lead that leads in its place now. The store finds it each time, and so Parent too: of a session
	// that a Lead started, it is the one that leads it now.
	Took *Takeover `json:"took,omitempty"`
	Next string    `json:"next,omitempty"`

	// Undone are the last messages of a person that no agent carried out, the oldest
	// first. Never changed, only replaced.
	Undone []Undone `json:"undone,omitempty"`

	// Unread are the messages of a person that wait while it is at work. Never changed, only
	// replaced. An older server has none, also if there are.
	Unread []Unread `json:"unread,omitempty"`

	// Choices has the thread of each open Choice of a Coordinator, or an empty text for one
	// that is about none. Never changed, only replaced.
	Choices []string `json:"choices,omitempty"`

	// Shown is the end of the last turn of a Coordinator that shows, if one after it is Quiet. If the
	// answer to a reply came after that end, it is the place of the mark of that.
	Shown int64 `json:"shown,omitempty"`

	// Answered is the place of the last mark in a Coordinator that brought the user an answer to a reply,
	// or an error. The server uses it for what is new; no page gets it.
	Answered int64 `json:"-"`

	// Until says of each open question that does not wait without end when it is
	// refused, by its ID and in Unix milliseconds. The server makes it for a page.
	Until map[string]int64 `json:"until,omitempty"`

	// Along are the tools that the one which started it gave it, from the start; never changed. What it can
	// do with them, package toolbox says.
	Along []ToolAlong `json:"along,omitempty"`

	Asker  string `json:"-"` // the session that hears how this work ends: the last message came from it, or it started this Lead
	Aside  bool   `json:"-"` // the last message in this Lead came from a person, and is no part of that work
	Wrote  bool   `json:"-"` // a person wrote in it, and the supervisor gave it no work since
	Alone  int    `json:"-"` // messages in a row that did not come from a person
	Awaits bool   `json:"-"` // an answer to the Coordinator lifted its lock, and it hears nothing before a message comes; see Counted
	Halter string `json:"-"` // who stopped it since the last message
	Asks   int64  `json:"-"` // Seq of its newest open question, or 0
	Ended  int64  `json:"-"` // Seq of the step with which it came to rest
	Chosen int64  `json:"-"` // Seq of its newest open Choice, or 0
}

// Undone is a message that ended before it was carried out, and that a person can send
// again. It goes once that happened, or once the conversation went on.
type Undone struct {
	Seq  int64  `json:"seq"`            // of the message
	End  int64  `json:"end"`            // of the step that ended it, which says why
	Sent bool   `json:"sent,omitempty"` // an agent can have seen it, so part of the work can be done
	Did  bool   `json:"did,omitempty"`  // an agent did something with it
	By   string `json:"by,omitempty"`   // who stopped it: a device, or the role of the supervisor; empty if nobody did
}

// MostUndone is how many of them a session keeps.
const MostUndone = 20

// BrokeOff is what a person reads of a turn that ended by itself, without a reason.
const BrokeOff = "The agent stopped halfway. Send a message to go on."

// Problem gives what went wrong in words for a person. What Claude Code notes there for
// itself is left out; before that was so, it was kept in conversations too.
func Problem(text string) string {
	if !strings.Contains(text, "[ede_diagnostic]") && !strings.Contains(text, "ended: ") {
		return text
	}
	said, inner := []string{}, false
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		how, is := strings.CutPrefix(t, "ended: ")
		if is = is && (how == "success" || strings.HasPrefix(how, "error_")) && !strings.Contains(how, " "); is || strings.Contains(t, "[ede_diagnostic]") {
			inner = true
		} else {
			said = append(said, l)
		}
	}
	if !inner {
		return text
	}
	return cmp.Or(strings.TrimSpace(strings.Join(said, "\n")), BrokeOff)
}

// Supervised reports whether a session does work that another session gave it, and no person
// wrote in it since. Only then its questions do not wait without end. That is not what
// Aside says: a report of a session of its own ends that, and is no new work.
func (x Session) Supervised() bool { return x.Parent != "" && x.Asker != "" && !x.Wrote }

// Need says that a session needs a person.
type Need struct {
	Kind string `json:"kind"`
	Seq  int64  `json:"seq"` // of the step that began it, so the same thing is never new twice

	// Wait is for a desktop, which can wait more than once in one step: the number that
	// the app gave this wait. The same number is the same wait, and a higher one is new.
	Wait int64 `json:"wait,omitempty"`

	// Since is for one that is stuck but did not stop: its agent gave no sign of
	// life since then. In Unix milliseconds.
	Since int64 `json:"since,omitempty"`

	// Held is for a supervisor: reports for it wait until its account has room, and that
	// takes long or nobody knows how long. It says how, as for a turn that waits.
	Held *AtLimit `json:"held,omitempty"`
}

// Kinds of Need.
const (
	NeedAsk   = "ask"   // it asks something
	NeedStuck = "stuck" // it stopped, and nobody else goes on with it; or its agent gives no sign of life
	NeedReady = "ready" // it has finished
	NeedKey   = "key"   // the key change that it asked for waits for a person
)

// Roles of a session that leads others, a supervisor. It can start and follow sessions
// in its own folder and the folders in it.
//
// A Lead was called manager before. That word stays in what is kept and in what goes
// between app, server and page: an older one of those refuses a role that it does not
// know. Nobody sees it; RoleName gives the word to show.
const (
	Coordinator = "coordinator" // for all work in a folder
	Lead        = "manager"     // for one goal, step by step, with a list of tasks
)

// RoleName is the word for a role that people and agents read.
func RoleName(role string) string {
	if role == Lead {
		return "lead"
	}
	return role
}

// List says which list of steps a session has. The agent gives the whole list each time; the server
// decides whether that is the same one.
type List struct {
	ID   int64 `json:"id"`             // Seq of the step that kept it first
	Shut bool  `json:"shut,omitempty"` // a message came after it, so a page shows it as one line
}

// ShutList is a list of steps as it was when a message made it one line.
type ShutList struct {
	ID    int64  `json:"id"` // as in List
	Tasks []Task `json:"tasks"`
}

// Task is one step of the work of a session, as its agent says it.
type Task struct {
	Text  string `json:"text"`
	Done  string `json:"done,omitempty"` // how to see that it is finished
	State string `json:"state"`
	Note  string `json:"note,omitempty"` // what came out of it

	// The server keeps these. What an app sends in them does not count.
	Since int64 `json:"since,omitempty"` // it came to its state
	MS    int64 `json:"ms,omitempty"`    // how long it was busy, until Since
}

// TaskStates are the states of a Task.
var TaskStates = []string{"todo", "busy", "done", "stuck"}

// Work is how far a piece of work is, as its coordinator said. That a session of it
// works, asks or stopped, and how its pull request is, Workmate sees by itself.
type Work struct {
	Step string   `json:"step"` // one of the WorkSteps
	At   int64    `json:"at"`   // when that was said
	With []Helper `json:"with,omitempty"`
}

// Helper is another session on the same piece of work.
type Helper struct {
	ID string `json:"id"`
	As string `json:"as"` // the step that it was named with last: with WorkReview it is a reviewer
	At int64  `json:"at"` // when it was
}

// Steps of a piece of work.
const (
	WorkBuilding = "building"
	WorkReady    = "ready" // for a review
	WorkReview   = "review"
	WorkFixing   = "fixing"
)

// WorkSteps are all of them.
var WorkSteps = []string{WorkBuilding, WorkReady, WorkReview, WorkFixing}

// SupervisorAsk is what the agent of a supervisor asks of the server.
type SupervisorAsk struct {
	Session string `json:"session"` // that leads
	Do      string `json:"do"`      // look, archived (with Text: a part of the title), folders, read, start, manage (start a Lead), takeover (start a Lead that takes over from To), send, stop, archive, pr, merge (pr, for a Lead), tasks, step, back, state, decide, choice, nothing (with Why: this turn has nothing for the user), waiting (the user sees what waits for them), AskKey, HintKey or StopKey (with Text), or AskPrivate (with Text and Form) or StopPrivate
	To      string `json:"to,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Place   string `json:"place,omitempty"`
	Account string `json:"account,omitempty"` // its name
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Skill   string `json:"skill,omitempty"`
	Title   string `json:"title,omitempty"`
	Text    string `json:"text,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Number  int    `json:"number,omitempty"`
	Commit  string `json:"commit,omitempty"` // for pr and merge: the last one of the pull request, as GitHub says now
	Tasks   []Task `json:"tasks,omitempty"`
	Lines   []Line `json:"lines,omitempty"` // for tasks, of a Lead: new lines for its state. Without Tasks its list stays as it is

	Step string   `json:"step,omitempty"` // one of the WorkSteps
	With []string `json:"with,omitempty"` // other sessions that do it

	// For decide: what a Coordinator keeps, or with Done puts away. For state that is Text.
	About string `json:"about,omitempty"`
	Words string `json:"words,omitempty"`
	Done  string `json:"done,omitempty"` // the ID of a Decision, or of a Choice
	Why   string `json:"why,omitempty"`

	// For choice, with To and Why. With Done it takes one back.
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	Advice   int      `json:"advice,omitempty"` // the number of an option, from 1
	File     string   `json:"file,omitempty"`   // the name of a shared file

	// For back: a Coordinator reads its own conversation. Without Find and From it gets
	// what is kept, and with Open what a person wrote that no Decision covers.
	Open bool   `json:"open,omitempty"`
	Find string `json:"find,omitempty"` // words
	From int64  `json:"from,omitempty"` // the Seq to read on from; with Find, the one to look before
	Skip int    `json:"skip,omitempty"` // bytes of the step From that it has already

	OK bool `json:"ok,omitempty"` // a person approved what SupervisorAnswer.Ask said

	Give []ToolGive `json:"give,omitempty"` // for start and manage: the tools for the new session. An older server gives none

	Form []laid.Question `json:"form,omitempty"` // for AskPrivate: the questions, with their choices
}

// SupervisorAnswer is the answer. With Ask nothing happened yet: a person has to approve.
type SupervisorAnswer struct {
	Text   string `json:"text"`
	Ask    string `json:"ask,omitempty"`
	Folder string `json:"folder,omitempty"` // of the session with the pull request
	Lines  bool   `json:"lines,omitempty"`  // the server took the lines that came along; an older one leaves them out and does not say so

	// What Ask is about: the work leaves the sandbox of the supervisor, or
	// a session on a local model tells an outside model something. An older server says
	// neither.
	Leaves bool `json:"leaves,omitempty"`
	Tells  bool `json:"tells,omitempty"`

	// StartsLead says that Ask is about a Lead. That alone asks nothing where agents
	// go on by themselves.
	StartsLead bool `json:"leads,omitempty"`

	// Over is the Coordinator that started the Lead that wants to merge. The app
	// goes by the rights of both.
	Over string `json:"over,omitempty"`

	// Along are the tools that Ask names. After a yes nothing more than these goes along.
	Along []ToolAlong `json:"along,omitempty"`
}

// PR is a pull request on GitHub.
type PR struct {
	Repo   string `json:"repo"` // owner/name
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Checks string `json:"checks,omitempty"` // of the last commit, while the pull request is open

	// These too are only there while it is open, and not from an older app.
	Commit string  `json:"commit,omitempty"` // the last one
	Merge  string  `json:"merge,omitempty"`  // MergeReady, MergeConflicts, or empty for anything else
	Runs   []Check `json:"runs,omitempty"`   // each check of that commit, what needs attention first
	More   int     `json:"more,omitempty"`   // checks that did not fit
}

// Same reports whether two are equal in all.
func (p PR) Same(q PR) bool {
	a, b := p.Runs, q.Runs
	p.Runs, q.Runs = nil, nil
	return slices.Equal(a, b) && reflect.DeepEqual(p, q)
}

// Fault is a commit of a PR of which the checks failed, or that has conflicts.
type Fault struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Commit string `json:"commit"`
}

// Fault gives what is wrong with the last commit. An older app does not say which
// one that is, so then nobody can know whether it is new.
func (p PR) Fault() (f Fault, is bool) {
	return Fault{p.Repo, p.Number, p.Commit}, p.Commit != "" && (p.Checks == ChecksFailed || p.Merge == MergeConflicts)
}

// Checked is how the checks of a commit of a PR ended.
type Checked struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Commit string `json:"commit"`
	State  string `json:"state"` // ChecksPassed or ChecksFailed
}

// Checked gives how the checks of the last commit ended, if they did. One that failed is
// enough for that. They only passed if none waits or runs any more, and at least one did
// more than being skipped.
func (p PR) Checked() (c Checked, is bool) {
	c = Checked{p.Repo, p.Number, p.Commit, p.Checks}
	if p.Commit == "" || p.State == Merged || p.State == Closed {
		return c, false
	}
	if p.Checks != ChecksPassed {
		return c, p.Checks == ChecksFailed
	}
	passed := len(p.Runs) == 0 && p.More > 0 // no name did fit
	for _, r := range p.Runs {
		if r.State != ChecksPassed && r.State != ChecksSkipped {
			return c, false
		}
		passed = passed || r.State == ChecksPassed
	}
	return c, passed
}

// Land is a pull request that goes in by itself once the checks of one commit are
// green. Another commit is another Land.
type Land struct {
	ID     string   `json:"id"`
	Repo   string   `json:"repo"` // owner/name
	Number int      `json:"number"`
	Commit string   `json:"commit"`           // the only one that may go in
	Base   string   `json:"base"`             // the branch that it goes into
	Since  int64    `json:"since"`            // when the server let it begin, in Unix milliseconds
	State  string   `json:"state"`            // one of the states below
	Why    string   `json:"why,omitempty"`    // it ended, in one sentence
	With   string   `json:"with,omitempty"`   // the session that has the pull request, as the server said
	Fault  bool     `json:"fault,omitempty"`  // it ended because the checks of Commit failed, or it has conflicts
	Failed []string `json:"failed,omitempty"` // names of failed checks; they come from the repository
	Unsure bool     `json:"unsure,omitempty"` // it ended, and nobody knows whether it was merged
}

// States of a Land. Only the first two are open. The app says all but the first.
const (
	LandAsked     = "asked" // the server let it begin, and does not know yet that it waits; in no row
	LandWaits     = "waiting"
	LandMerged    = "merged"
	LandEnded     = "ended"     // nothing was merged, unless it is Unsure, and the session that asked hears why
	LandCancelled = "cancelled" // the same, but that session knows it already
)

// MaxLands is how many can wait for one session.
const MaxLands = 20

// MayLand is what the app asks the server just before it merges, with the ID of the
// Land. Without an ID it asks whether one may begin to wait.
type MayLand struct {
	Session string `json:"session"` // that asked for it
	ID      string `json:"id,omitempty"`
	Kept    bool   `json:"kept,omitempty"` // the server took the step with which it began to wait
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Commit  string `json:"commit"` // the last one, as GitHub says now
	Base    string `json:"base"`   // the same
}

// Landable is the answer. Anything else than LandGo is no.
type Landable struct {
	Do     string `json:"do"`
	Why    string `json:"why,omitempty"`
	ID     string `json:"id,omitempty"`     // of the Land that may begin; the server knows no others
	Since  int64  `json:"since,omitempty"`  // of that Land, by the clock of the server
	Folder string `json:"folder,omitempty"` // of the session with the pull request
	With   string `json:"with,omitempty"`   // that session
	Over   string `json:"over,omitempty"`   // as in SupervisorAnswer
}

// What a Landable says.
const (
	LandGo   = "go"
	LandHold = "hold" // not now: ask again later, or do not begin
	LandOver = "over" // never
)

// Check is one of the checks (CI) of a PR.
type Check struct {
	Name  string `json:"name"` // comes from the repository
	State string `json:"state"`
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

// Whether a PR can be merged.
const (
	MergeReady     = "ready" // nothing is in the way
	MergeConflicts = "conflicts"
)

// How the checks (CI) of a PR are doing: all together, or one Check.
const (
	ChecksRunning = "running"
	ChecksPassed  = "passed"
	ChecksFailed  = "failed"
	ChecksWaiting = "waiting" // only of one Check: it did not begin
	ChecksSkipped = "skipped" // the same: it had nothing to say
)

// Context is how full a conversation is, in tokens as the agent counts them.
type Context struct {
	Used  int `json:"used"`
	Size  int `json:"size,omitempty"`  // of the window of the model; 0 if nobody knows
	Stop  int `json:"stop,omitempty"`  // where the agent summarises by itself
	Fixed int `json:"fixed,omitempty"` // of Used: instructions and tools
	Tools int `json:"tools,omitempty"` // of Used: what tools were given and gave back
}

// Turn is what one turn took. It holds measurements only, never what was said.
// Times are in milliseconds. Start, Model, Tools, Asked and Compact add up to
// the whole turn; Prep and Queue came before it.
type Turn struct {
	Prep    int64 `json:"prep,omitempty"`    // the copy of the folder, the sandbox and starting the program
	Queue   int64 `json:"queue,omitempty"`   // waiting for the turn before it
	Start   int64 `json:"start,omitempty"`   // the agent itself, until it is ready
	Model   int64 `json:"model,omitempty"`   // waiting for the model, and its answer
	Tools   int64 `json:"tools,omitempty"`   // tools at work
	Asked   int64 `json:"asked,omitempty"`   // waiting for a person
	Compact int64 `json:"compact,omitempty"` // making a summary
	First   int64 `json:"first,omitempty"`   // from the begin to the first sign of the model
	Silent  int64 `json:"silent,omitempty"`  // the longest time without a sign of life, while nothing ran that explains it

	In     int `json:"in,omitempty"`     // tokens to the model, over all requests
	Cached int `json:"cached,omitempty"` // of In: what the provider still knew
	Out    int `json:"out,omitempty"`
	Calls  int `json:"calls,omitempty"` // requests to the model

	Retries   int    `json:"retries,omitempty"` // of those, after a fault
	RetryWait int64  `json:"retryWait,omitempty"`
	Retry     string `json:"retry,omitempty"` // the last fault, as the provider calls it

	Asks    int `json:"asks,omitempty"`    // questions to a person
	Allowed int `json:"allowed,omitempty"` // what the rights of the folder allowed without a question
	Denied  int `json:"denied,omitempty"`

	Memory uint64 `json:"memory,omitempty"` // the most it used, in bytes, with all that the agent started
	Name   string `json:"name,omitempty"`   // of the model that answered
	Agent  string `json:"agent,omitempty"`  // the version of Claude Code or Codex
	Halted bool   `json:"halted,omitempty"` // a person stopped it
	Own    bool   `json:"own,omitempty"`    // Workmate itself wanted this one: a summary

	Others []string `json:"others,omitempty"` // models that worked beside it, for example for a helper; only told of a folder that is kept for some models
}

// Report is the diagnosis of a session. Like Turn it holds no text of the
// conversation, so it can be shown to others.
type Report struct {
	Turns []Diagnosis `json:"turns"` // the last ones, the newest first
	Count int         `json:"count"` // of all turns
	Bad   int         `json:"bad"`   // of those that went wrong
	Total Turn        `json:"total"` // of all turns
	Tools []ToolUse   `json:"tools"` // of all turns, the longest first

	Shortened Shortened `json:"shortened"`
}

// Shortened is how often the agent made a summary of its conversation, and what came of giving back
// what was asked. AtOnce, Late and Not add up to Times.
type Shortened struct {
	Times  int `json:"times"`
	AtOnce int `json:"atOnce"`
	Late   int `json:"late"` // after it failed first, or with a later message
	Not    int `json:"not"`  // also if there was nothing to give, or the app or the agent cannot do it
	Chars  int `json:"chars"`
}

// Diagnosis is one turn of a Report.
type Diagnosis struct {
	Seq       int64     `json:"seq"` // of the message
	At        int64     `json:"at"`
	Account   string    `json:"account"`
	Model     string    `json:"model"` // as it was chosen
	Effort    string    `json:"effort,omitempty"`
	End       string    `json:"end"`            // one of the Ends
	Why       string    `json:"why,omitempty"`  // it went wrong: one of the Whys
	MS        int64     `json:"ms"`             // without the time of a person
	Turn      *Turn     `json:"turn,omitempty"` // nothing from an app that did not measure yet
	Tools     []ToolUse `json:"tools,omitempty"`
	Refused   int       `json:"refused,omitempty"` // by a person
	Context   *Context  `json:"context,omitempty"` // at the end
	Compacted int       `json:"compacted,omitempty"`
}

// How a turn ended.
const (
	EndOK      = "ok"
	EndBad     = "bad"
	EndHalted  = "halted" // by a person
	EndWorking = "working"
)

// Why a turn went wrong.
const (
	WhyLimit   = "limit"   // the plan or the rate is used up
	WhyBusy    = "busy"    // the provider has too much to do
	WhySignIn  = "signin"  // the account is not signed in
	WhyFull    = "full"    // the conversation does not fit the model
	WhyNetwork = "network" // the model cannot be reached
	WhyRestart = "restart" // Workmate or the computer restarted
	WhyMemory  = "memory"  // the computer was almost out of memory
	WhyStart   = "start"   // the agent never began
	WhyCrash   = "crash"   // the agent stopped halfway
	WhyOther   = "other"
)

// ToolUse is how one tool was used.
type ToolUse struct {
	Name string `json:"name"`
	N    int    `json:"n"`
	Bad  int    `json:"bad,omitempty"`
	MS   int64  `json:"ms"`
	Max  int64  `json:"max"` // the longest one
}

// Fleet is how one model did over the last days, on one computer.
type Fleet struct {
	Computer string         `json:"computer"`
	Account  string         `json:"account"`
	Model    string         `json:"model"`
	Sessions int            `json:"sessions"`
	Turns    int            `json:"turns"`
	Whys     map[string]int `json:"whys"`   // what went wrong, and how often
	Median   int64          `json:"median"` // of the time of a turn, without that of a person
	Slow     int64          `json:"slow"`   // nine of ten turns were faster
	First    int64          `json:"first"`  // median, until the first sign of the model
	Total    Turn           `json:"total"`

	Shortened Shortened `json:"shortened"`
}

// Room is what a person chose for the conversations of one model.
type Room struct {
	Manual bool `json:"manual,omitempty"` // only summarise when a person asks
	Limit  int  `json:"limit,omitempty"`  // tokens at which to summarise; 0 leaves it to the agent
	Size   int  `json:"size,omitempty"`   // of the window, if the server of an own model does not say
}

// Start is what a new session in a folder begins with, unless a person chooses
// something else. What is empty goes as usual. It gives no rights.
type Start struct {
	Place   string `json:"place,omitempty"`   // Sandbox or Direct
	Role    string `json:"role,omitempty"`    // Coordinator or Lead
	Kind    string `json:"kind,omitempty"`    // of the account that has the model
	Account string `json:"account,omitempty"` // only of an own model: its server, by name
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// Seat goes by itself, apart from the rest: without one, that of the nearest
	// folder around it that has one counts, or else that of the computer. It
	// also counts for a session that another one starts.
	Seat *Seat `json:"seat,omitempty"`
}

// Seat is the account that a person set for new sessions. It goes by kind and
// name, which are the same on every computer. Empty is Automatic.
type Seat struct {
	Kind string `json:"kind,omitempty"` // Claude or OpenAI
	Name string `json:"name,omitempty"`
}

// Forget is the Command to clean up after a session that was deleted. The app
// confirms it with Got, once it did.
const Forget = "forget"

// Command goes from the server to the app.
type Command struct {
	Type    string   `json:"type"` // User, Compact, Answer, Narrow, Forget, Look, Make, Rename, Repos, Arrive, Arrivals, Serve, Pausing, Landing, ChangeKey, LookPrivate, DoPrivate, TakeBack, SendNow or "stop"
	Session string   `json:"session"`
	ID      string   `json:"id,omitempty"`
	Folder  string   `json:"folder,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	Account string   `json:"account,omitempty"`
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
	Agent   string   `json:"agent,omitempty"`
	Room    *Room    `json:"room,omitempty"`
	History string   `json:"history,omitempty"` // for an agent that is new in the session
	Text    string   `json:"text,omitempty"`
	OK      bool     `json:"ok,omitempty"`
	Keep    string   `json:"keep,omitempty"`
	Minutes int      `json:"minutes,omitempty"`
	Nobody  bool     `json:"nobody,omitempty"` // of an Answer or FarAnswer: nobody gave it in time; never with OK
	Place   string   `json:"place,omitempty"`
	Cut     *Cut     `json:"cut,omitempty"`
	Far     *Far     `json:"far,omitempty"`
	Role    string   `json:"role,omitempty"`  // of the session
	Only    []string `json:"only,omitempty"`  // of a stop, a TakeBack or a SendNow: the messages that it is about, each as in a Got; of a stop, empty is all that the session does
	Files   []File   `json:"files,omitempty"` // with a message; the app fetches what is in them
	Pause   *Pause   `json:"pause,omitempty"`
	Anew    bool     `json:"anew,omitempty"`   // of a message: a new conversation begins with it, see PressedTool; History is then what was said before
	Tooled  bool     `json:"tooled,omitempty"` // of a message: a person just turned a tool on, so an agent without it may not take this
	On      bool     `json:"on,omitempty"`     // of a message: a turn that was cut off or stopped for an update goes on with it
	Apart   bool     `json:"apart,omitempty"`  // the session has no linked folder; Folder is then its own one, as Apart says
	Joins   bool     `json:"joins,omitempty"`  // of a message: a person sent it, so it may join the turn that runs, if that has its account, model and effort. Only the server knows who sent it. Without this it waits for the turn
	Parent  bool     `json:"parent,omitempty"` // of a message: another session started this one. Only the server knows that; an older one does not say it
	Twice   bool     `json:"twice,omitempty"`  // of a message: an agent had it before and did not say that it read it. Text begins with a line about that
	About   int64    `json:"about,omitempty"`  // of UseDesk: the Run that a DeskStop is about, or the Wait of another word; an older server gives none

	Arrive *Arriving `json:"arrive,omitempty"`
	By     string    `json:"by,omitempty"` // of a UseAdmin: the device of the person

	Key *KeyWord `json:"key,omitempty"` // of a ChangeKey

	Again *Again `json:"again,omitempty"` // with a message: what the agent did not get back since the last summary

	Rename *Renaming `json:"rename,omitempty"` // of a Rename, and of a Look about one

	Order *PrivateOrder `json:"order,omitempty"` // of a DoPrivate

	Tool *ToolWord `json:"tool,omitempty"` // of a UseTool
}

// Mark is the kind of Command that only shows that the line works. It goes over the line
// as a comment: MarkLine, with the number that the app gave.
const (
	Mark     = "mark"
	MarkLine = ": mark "
)

// Pausing is the kind of Command about an update of Workmate, for which the app
// brings all sessions to a safe point.
const Pausing = "pause"

// Pause says what the app has to do for an update.
type Pause struct {
	ID   string   `json:"id"` // of the update
	Do   string   `json:"do"` // one of the words below
	Only []string `json:"only,omitempty"`
	By   string   `json:"by,omitempty"`
}

// What a Pause can ask.
const (
	PauseGather = "gather" // begin; or, for the same update, try holding again
	PauseStop   = "stop"   // end the long work in Only, because By says so
	PauseLift   = "lift"   // all goes on
	PauseQuit   = "quit"   // close, now that all is parked, to be replaced
)

// Paused is how far the app is with that. Older servers do not know it, and then
// the app lets all go on.
type Paused struct {
	ID    string              `json:"id"`
	Run   string              `json:"run"`
	Phase string              `json:"phase"`           // UpdateGathering, UpdateHolding or UpdateParked
	Tries int                 `json:"tries,omitempty"` // how often holding was in vain, since a person last looked
	Steps []Step              `json:"steps"`           // what it waits for
	Ended map[string][]string `json:"ended,omitempty"` // by session: the long work that was ended for this update
	Looks bool                `json:"looks,omitempty"` // the sessions look at their long work, so a person only has to where Step.Person says so
	Ask   string              `json:"ask,omitempty"`   // a session that does not know: who leads it? Then nothing else in here counts
	Now   bool                `json:"now,omitempty"`   // a person updates at once: nothing is waited for, and what runs is cut off
}

// Offer is a new version that a person put ready on a computer. Only the window there
// can begin with it.
type Offer struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"` // its commit, if that is known
	At      int64  `json:"at"`                // Unix milliseconds

	// Only of a release, and only once its signature was right. An older app sends none of it.
	Name   string   `json:"name,omitempty"`   // such as 2026.12.28
	News   []string `json:"news,omitempty"`   // the first of what is new since the version that runs: text of others
	More   int      `json:"more,omitempty"`   // how many lines there are besides those
	Docker bool     `json:"docker,omitempty"` // the server in Docker on that computer is replaced too
}

// What an Offer says at most of what is new: the lines, and the letters of each.
const (
	OfferLines   = 3
	OfferLetters = 160
)

// EndedText comes before the long work that was ended for an update, for the agent
// that began it.
const EndedText = "This was ended for the update. Look how far it got, and start it again if it is still needed, only for what is left:"

// Phases of an update.
const (
	UpdateGathering = "gathering" // all go on, but no new long work begins
	UpdateHolding   = "holding"   // no new step begins
	UpdateParked    = "parked"    // of the app: every agent was stopped at a safe point
	UpdateReady     = "ready"     // the same, and nothing else goes through the server
	UpdateDone      = "done"
	UpdateOff       = "off"
)

// What a person can press in the window of the computer that is updated, and nowhere
// else.
const (
	UpdateStart = "start" // once all steps are done
	UpdateNow   = "now"   // at once
)

// Step is one thing that an update waits for.
type Step struct {
	ID      string `json:"id"`
	Session string `json:"session,omitempty"`
	Kind    string `json:"kind"`
	Tool    string `json:"tool,omitempty"`
	Text    string `json:"text,omitempty"`
	Since   int64  `json:"since"`          // Unix milliseconds
	Sign    int64  `json:"sign,omitempty"` // the last sign of life

	Asked  string `json:"asked,omitempty"`  // the session that last looked at this long work
	Said   string `json:"said,omitempty"`   // what it found: one of the words below, or nothing clear
	Why    string `json:"why,omitempty"`    // in its own words
	Person bool   `json:"person,omitempty"` // no session in charge knows, so a person has to choose
}

// What a session can find of long work.
const (
	LookWorks   = "works"   // it goes on well, and ends by itself
	LookStuck   = "stuck"   // it gets nowhere
	LookEndless = "endless" // it goes on well, never ends by itself, and can be started again
	LookKeep    = "keep"    // the same, but it cannot be started again
	LookUnsure  = "unsure"
)

// Kinds of Step. The first two are long work.
const (
	StepHelper     = "helper"     // another agent that a session started
	StepBackground = "background" // a command that goes on beside the conversation
	StepRuns       = "step"       // of the agent itself
	StepQuestion   = "question"   // in the middle of a step that runs, so it needs its answer
	StepWriting    = "writing"    // the agent thinks or writes
	StepSummary    = "summary"
	StepTidying    = "tidying" // what Workmate itself does for a session
	StepFar        = "far"     // something for a session on another computer
)

// Long reports whether a kind of step is long work.
func Long(kind string) bool { return kind == StepHelper || kind == StepBackground }

// UseDesk is the Command about the desktop that a session uses. Text is one of
// the words below. With an ID the app confirms it, as a Got, as soon as it has it.
const (
	UseDesk    = "desk"
	DeskStop   = "stop"
	DeskResume = "resume" // after a person used the mouse
	DeskSkip   = "skip"   // the step that waits for a yes
	DeskTake   = "take"   // from the session that has it now
	DeskAll    = "all"    // gives what ThisComputer gives, before there is a question; it is sent once, and never kept

	// DeskApprove lets the one step happen that waits with DeskReview. About has to be the Wait
	// that the person saw. It is sent once, and never kept.
	DeskApprove = "approve"
)

// DeskTool is the Tool of the question about the desktop, and DeskUse that of
// each use of it.
const (
	DeskTool = "Desk"
	DeskUse  = "mcp__workmate__use_desktop"
)

// DeskTimes are the minutes that a person can approve.
var DeskTimes = []int{10, 30}

// DeskHours reports whether minutes are whole hours that a person can approve a
// program for in a session, over its turns.
func DeskHours(minutes int) bool { return minutes >= 60 && minutes <= 24*60 && minutes%60 == 0 }

// Desktop is how a session uses the desktop of its computer. The server keeps
// it in memory only, with the last picture.
type Desktop struct {
	Program string `json:"program"`
	Task    string `json:"task"`
	Now     string `json:"now,omitempty"`    // what it does; with DeskEnded why, if no person did it; with DeskPaused why, if DeskDive did not say it
	Until   int64  `json:"until"`            // Unix milliseconds; 0 without an end of its own
	State   string `json:"state"`            // one of the states below; empty means that it is over
	By      string `json:"by,omitempty"`     // with DeskTaken: the session that has it
	Asks    bool   `json:"asks,omitempty"`   // with DeskPaused: it seems that nobody is there, so a person has to hear of it
	Card    bool   `json:"card,omitempty"`   // with DeskPaused: nobody clicked the card of DeskDive in time, so the step was not done
	Itself  bool   `json:"itself,omitempty"` // with DeskPaused: it goes on by itself, so nobody has to do anything
	Back    int64  `json:"back,omitempty"`   // with Itself: when that is, in Unix milliseconds of its computer; 0 while a person is busy there
	Left    int64  `json:"left,omitempty"`   // with Back: how many milliseconds that is from now, for who has another clock
	Wait    int64  `json:"wait,omitempty"`   // number of this wait for a person, higher than of the one before; an older app gives none
	Shot    int64  `json:"shot,omitempty"`   // number of the last picture; the server gives it
	Run     int64  `json:"run,omitempty"`    // number of this use, higher than of the one before; an older app gives none
	Wide    bool   `json:"wide,omitempty"`   // the session may use every program that Workmate allows, see ThisComputer
	Press   string `json:"press,omitempty"`  // with DeskReview: the keys that wait for a yes, such as Ctrl+W
	Type    string `json:"type,omitempty"`   // with DeskReview: all of the text that waits for one
	Missed  bool   `json:"missed,omitempty"` // the last step got a yes and was not done, because the window was another one by then, or looked different

	Unheard string `json:"unheard,omitempty"` // a word that a person pressed, and that the app does not have after some seconds; the server gives it
}

// States of a Desktop.
const (
	DeskLive   = "live"
	DeskPaused = "paused" // a person uses the mouse or keyboard, or may have taken over
	DeskStuck  = "stuck"  // the last steps changed nothing
	DeskReview = "review" // a step waits for a yes, see DeskApprove; without Press and Type it is DeskDive that wants a click at the computer itself
	DeskTaken  = "taken"  // by another session
	DeskOver   = "over"   // the time
	DeskEnded  = "ended"  // by a person
	DeskRest   = "rest"   // nothing happens, and what ThisComputer gave still counts. No driver runs then
)

// What a session can do on another computer, or on its own outside its folder.
const (
	FarLook  = "look"  // read a text file, or list a folder
	FarGet   = "get"   // copy a file to the shared files of the session's folder
	FarRun   = "run"   // run a command and give its output
	FarStart = "start" // start something that goes on
)

// Serve is the kind of Command that starts or stops the own server of an account.
// OK says which. What is started is a choice of that computer alone.
const Serve = "serve"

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

	// Free says that agents go on by themselves where the session runs, and that it
	// works directly there or a person let it out of the sandbox. An older server or
	// app leaves it out, and then each step asks.
	Free bool `json:"free,omitempty"`

	// Who works in that session, by name: this computer has accounts of its own.
	Kind    string `json:"kind,omitempty"`
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"`
	Real    string `json:"real,omitempty"` // the full name of the model at work, as the app of the session says it; empty is not known
}

// FarStep is what the computer that carries out a Far says about it.
type FarStep struct {
	Do     string `json:"do"` // take, ask, answer or done
	ID     string `json:"id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Text   string `json:"text,omitempty"`
	Detail string `json:"detail,omitempty"`
	Why    string `json:"why,omitempty"` // of ask: the reason, as in Event
	OK     bool   `json:"ok,omitempty"`
	By     string `json:"by,omitempty"`
}

// File is one of the shared files of a folder, or one that a person added to a
// message. The server keeps it.
type File struct {
	ID      string `json:"id"`
	Folder  string `json:"folder,omitempty"` // its name, as in rights.Name
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	At      int64  `json:"at,omitempty"`
	By      string `json:"by,omitempty"`
	Session string `json:"session,omitempty"` // that made it, or that has the message
	Type    string `json:"type,omitempty"`    // of an image in a message, such as image/png
	Device  string `json:"device,omitempty"`  // that brought it, while there is no message yet
	Own     bool   `json:"own,omitempty"`     // that session was on a local model
}

// PrivateFile is the Tool of the question whether an outside model may read a file that a
// session on a local model shared. The question stays in the conversation of the one that asks, so
// only its Detail, which is for the person, has the name of the file.
const (
	PrivateFile = "Private file"
	privateText = "a file from a session on a local model, "
)

// PrivateName stands in the place of the name of such a file.
func PrivateName(id string) string { return "private-" + id }

// PrivateText is the Text of that question.
func PrivateText(id string) string { return privateText + PrivateName(id) }

// olderWords are those of a question from when a session on a local model was still called private.
// Kept conversations have them, and an older app still asks with them.
var olderWords = strings.NewReplacer(
	"a file from a private session, ", privateText,
	"This file comes from a private session with an own model.", "This file comes from a session on a local model.",
	"This file comes from a private session", "This file comes from a session on a local model",
	"This session is private, and ", "This session is on a local model, and ",
	"This comes from a private session.", "This comes from a session on a local model.",
	" (private), in ", " (on a local model), in ",
)

// Reworded gives a question in the words of now, to compare it: the same question is then
// the same, whatever version asked it.
func (e Event) Reworded() Event {
	e.Text, e.Detail, e.Why = olderWords.Replace(e.Text), olderWords.Replace(e.Detail), olderWords.Replace(e.Why)
	return e
}

// Unnamed gives a question as an outside model hears it: without the name of a file from a
// session on a local model, and without that of another session if it does not say whether that
// one is on a local model.
func (e Event) Unnamed() Event {
	switch {
	case e.Tool == PrivateFile:
		if e.Text = olderWords.Replace(e.Text); !strings.HasPrefix(e.Text, privateText) {
			e.Text = "a file from a session on a local model"
		}
	case e.Tool == "Sessions" && strings.HasPrefix(e.Text, "Send a message to the session \""):
		e.Text = "a message to another session, and which one is not told"
	}
	return e
}

// Look is the Command to tell which folders are in Folder. Make also makes one
// there first, called Text. The app answers with Looked, under the same ID.
const (
	Look = "look"
	Make = "make"
)

// Looked is what the app found on its disk.
type Looked struct {
	ID      string  `json:"id"`
	Path    string  `json:"path,omitempty"` // of the folder that was made
	Folders []Entry `json:"folders"`
	Repo    bool    `json:"repo,omitempty"` // the folder is in a repository, so what is in it does not show
	About   *About  `json:"about,omitempty"`
	GitHub  *GitHub `json:"github,omitempty"` // of Repos
	Problem string  `json:"problem,omitempty"`

	Rename json.RawMessage `json:"rename,omitempty"` // of a Look with AskRename: what the app shows in its own window
}

// Rename is the Command to give Folder another name, for a person on a linked phone. Its ID is that
// of the Wish at the server. The app decides whether it can be.
const Rename = "rename"

// AskRename is the Text of a Look that asks what that would mean. An app that does not say Renames
// knows neither.
const AskRename = "rename"

// Renaming is what a person asks then. There is only a name in it and never a path, so by its form
// it cannot move anything.
type Renaming struct {
	Name string `json:"name,omitempty"`
	Back string `json:"back,omitempty"` // instead of a name: the ID of the Move that is put back
	Saw  string `json:"saw,omitempty"`  // of a press: the ID that the app gave the look that the person saw
}

// Wish is a Rename that a person asked on a phone, as the server keeps it.
type Wish struct {
	ID       string `json:"id"` // the page makes it, and the same one twice is one wish; the Move has it too
	Computer string `json:"computer"`
	Folder   string `json:"folder"`
	Name     string `json:"name"`
	Back     string `json:"back,omitempty"`
	By       string `json:"by"`               // the device
	Device   string `json:"device,omitempty"` // its ID: if it is removed, what did not begin yet ends
	At       int64  `json:"at"`
	Phase    string `json:"phase"`
	Why      string `json:"why,omitempty"`  // of WishNot
	More     bool   `json:"more,omitempty"` // of WishNot: more is lost than the person saw, so they have to look again
}

// How far a Wish is.
const (
	WishAsked = "asked" // the app did not begin. If that takes too long the server takes it back
	WishHeld  = "held"  // the server holds the folder, and only the app knows how it ends
	WishDone  = "done"
	WishNot   = "not" // nothing changed
)

// Repos is the Command to tell which repositories the sign-in of a computer can reach,
// for a new folder in Folder. With a Text it is about that one, as owner/name. The app
// answers with Looked, and nobody keeps or logs what is in it.
const Repos = "repos"

// GitHub is that list. What went wrong is in it, because the page then still offers
// something else.
type GitHub struct {
	Signed bool       `json:"signed"` // a sign-in was found
	Repos  []OnGitHub `json:"repos"`  // the last used ones first
	More   bool       `json:"more,omitempty"`
	Owners []Owner    `json:"owners,omitempty"` // for whom a new one can be made; the person first

	// Here says in which folder a repository of the list is already, by owner/name in
	// small letters. Those in Coming are still being fetched to there. With Part not all
	// folders could be looked at.
	Here   map[string]string `json:"here,omitempty"`
	Coming []string          `json:"coming,omitempty"`
	Part   bool              `json:"part,omitempty"`

	Problem string `json:"problem,omitempty"`
}

// OnGitHub is one repository there.
type OnGitHub struct {
	Name    string `json:"name"` // owner/name
	About   string `json:"about,omitempty"`
	Private bool   `json:"private,omitempty"`
	Old     bool   `json:"old,omitempty"` // archived
	Fork    bool   `json:"fork,omitempty"`
	Pushed  int64  `json:"pushed,omitempty"` // the last push, in Unix milliseconds
	Size    int64  `json:"size,omitempty"`   // in kilobytes, as GitHub counts
	Push    bool   `json:"push,omitempty"`   // the sign-in may push to it
}

// Owner is who can have repositories there.
type Owner struct {
	Name string `json:"name"`
	Org  bool   `json:"org,omitempty"`
}

// MostArrivals is how many starts can wait for their folder at the same time.
const MostArrivals = 20

// Get is the repository that a new folder is for.
type Get struct {
	Repo   string `json:"repo"`             // owner/name
	New    bool   `json:"new,omitempty"`    // it is made now; else it is there
	Public bool   `json:"public,omitempty"` // of a new one: everybody can see it. Only the window of that computer asks that
}

// Arrival is a start of a session in a folder that is still to come: the clone of a
// repository, or a new one. The server keeps it until the session exists. This is what
// all pages get; the rest is in Waiting.
type Arrival struct {
	ID       string   `json:"id"` // of the session too, once that is there
	N        int64    `json:"n"`  // goes up with each word of a person, who names the one that they saw
	Computer string   `json:"computer"`
	Folder   string   `json:"folder"` // the new one
	Get      Get      `json:"get"`
	Bare     bool     `json:"bare,omitempty"` // a person chose to go on without GitHub
	Title    string   `json:"title"`          // the first line of the task
	Step     string   `json:"step,omitempty"` // what happens now; empty until the computer began
	Problem  *Trouble `json:"problem,omitempty"`
	Made     Made     `json:"made"`
}

// Waiting is all of it, for a page that shows it.
type Waiting struct {
	Arrival
	By      string   `json:"by"`
	At      int64    `json:"at"` // somebody pressed it then
	Text    string   `json:"text"`
	Files   []File   `json:"files,omitempty"`
	Account string   `json:"account"`
	Model   string   `json:"model"`
	Effort  string   `json:"effort"`
	Place   string   `json:"place"`
	Role    string   `json:"role,omitempty"`
	Ways    []string `json:"ways"`             // which words for it count now
	Window  bool     `json:"window,omitempty"` // to try again needs the window of that computer
}

// The words of a person for an arrival.
const (
	WayAgain = "again" // do what is not there yet
	WayOther = "other" // with another repository or folder
	WayThere = "there" // in the folder that has the repository already
	WayBare  = "bare"  // in the new folder, without GitHub
	WayStop  = "stop"
	WayLeave = "leave" // throw it away
)

// The steps of an arrival.
const (
	StepGet    = "get"    // a repository that is there
	StepFolder = "folder" // that a new one begins with
	StepCreate = "create" // on GitHub
	StepSend   = "send"   // the first commit
	StepLink   = "link"
	StepStart  = "start" // the session; the folder is there
	StepStop   = "stop"
)

// Made is what is there already.
type Made struct {
	Folder bool `json:"folder,omitempty"` // on that computer; until Linked it cannot push
	Repo   bool `json:"repo,omitempty"`   // the new one, on GitHub; nobody takes that away again
	Sent   bool `json:"sent,omitempty"`   // with the first commit
	Linked bool `json:"linked,omitempty"`
}

// Trouble is why an arrival does not go on. Nothing is tried again before a person says so.
type Trouble struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Until int64  `json:"until,omitempty"` // of TroubleLimit: GitHub takes requests again then, in Unix milliseconds
	At    string `json:"at,omitempty"`    // of TroubleHere: the folder that has it, if that is there
}

// The kinds of trouble.
const (
	TroubleSignIn  = "signin"   // no sign-in to GitHub, or it does not work
	TroubleSignOn  = "signon"   // an organisation wants a single sign-on first
	TroubleOffline = "offline"  // GitHub cannot be reached
	TroubleLimit   = "limit"    // GitHub asks to wait
	TroubleMissing = "missing"  // not found, or this sign-in may not see it
	TroubleBroke   = "broke"    // getting it broke off
	TroubleFull    = "full"     // the disk is
	TroubleName    = "name"     // it holds a file name that this computer cannot have
	TroubleTaken   = "taken"    // something else is at the place
	TroublePlace   = "place"    // no project can come there
	TroubleShut    = "unlinked" // the folder around it does not go to GitHub
	TroubleHere    = "here"     // the repository is in Workmate already
	TroubleExists  = "exists"   // the name is on GitHub, with work in it or seen by others
	TroubleRefused = "refused"  // no new repository for this owner
	TroubleSend    = "send"     // sending the first commit broke off
	TroubleWindow  = "window"   // only the window of that computer can say yes to this, and did not
	TroubleStopped = "stopped"
	TroubleSession = "session" // the folder is there, but the session cannot start
	TroubleOther   = "other"
)

// Arrive is the Command to work on an arrival, and Arrivals the one that names in Only
// all that the server has for a computer. What it does not name is over.
const (
	Arrive   = "arrive"
	Arrivals = "arrivals"
)

// Arriving is what the app has to do. It decides itself whether that may be: Phone only
// makes it less.
type Arriving struct {
	ID     string `json:"id"`
	N      int64  `json:"n"`
	Do     string `json:"do"`
	Folder string `json:"folder,omitempty"`
	Get    Get    `json:"get"`
	Phone  bool   `json:"phone,omitempty"` // a person with a linked phone asked; else the window of that computer has to say so itself
}

// What an Arriving can ask.
const (
	ArriveGet   = "get"
	ArriveBare  = "bare"  // only the folder
	ArriveStop  = "stop"  // and tell what is there
	ArriveLeave = "leave" // throw away what no person needs
	ArriveOver  = "over"  // the session is there; forget the rest
)

// Arrived is what the app tells of an arrival. With another number than the last one it
// changes nothing.
type Arrived struct {
	ID      string   `json:"id"`
	N       int64    `json:"n"`
	Step    string   `json:"step,omitempty"`
	Made    Made     `json:"made"`
	Problem *Trouble `json:"problem,omitempty"`
	There   bool     `json:"there,omitempty"` // the folder is ready for the session
	Left    bool     `json:"left,omitempty"`  // after ArriveLeave
}

// The Text of a Look that also asks what the folder has to do with GitHub. An
// app from before that gives an answer without About.
const (
	AskGitHub = "github"
	AskUnsent = "unsent" // the same, and what is only on that computer
)

// About is what a folder has to do with git and GitHub, for the page of it.
type About struct {
	Git       bool     `json:"git"`                 // a repository itself
	In        bool     `json:"in,omitempty"`        // a part of one
	Top       string   `json:"top,omitempty"`       // the folder of that one
	Repos     []string `json:"repos,omitempty"`     // where it is on GitHub
	Elsewhere string   `json:"elsewhere,omitempty"` // if it is only at another place: the address, without a sign-in
	Unsent    bool     `json:"unsent,omitempty"`    // no branch of the one on GitHub is known here
	Holds     bool     `json:"holds,omitempty"`     // there are repositories in it, and it is none itself
	Empty     bool     `json:"empty,omitempty"`
	Problem   string   `json:"problem,omitempty"` // it could not be seen where it is linked to
	Only      *Only    `json:"only,omitempty"`    // if that was asked
}

// Only is the work in a repository that no remote has, by what is known on the
// computer. No server is asked.
type Only struct {
	Files    int     `json:"files,omitempty"`    // that are in no commit
	Skipped  string  `json:"skipped,omitempty"`  // filters that were not started, so Files can be too high
	Branches []Ahead `json:"branches,omitempty"` // the one with the most first
	More     int     `json:"more,omitempty"`     // branches that are not in the list
	Problem  string  `json:"problem,omitempty"`  // it could not be seen

	// Sessions are those with a copy of it, or at work in it. An older app does
	// not say, and that is not the same as none.
	Sessions []string `json:"sessions"`
}

// Ahead is a branch with the number of its commits that no remote has. Without
// a name those are on no branch.
type Ahead struct {
	Name    string `json:"name"`
	Commits int    `json:"commits"`
}

// Entry is one folder in another one.
type Entry struct {
	Name string `json:"name"`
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
	Rights   []Folder  `json:"rights"`            // of the linked folders; nothing from an older app
	Far      bool      `json:"far"`               // sessions elsewhere may ask things of this computer
	Doing    []string  `json:"doing"`             // each Far that it is at work on
	Cut      *int64    `json:"cut"`               // the last narrowing this computer knows of
	Looks    bool      `json:"looks"`             // it knows Look and Make
	Gets     bool      `json:"gets"`              // it knows Repos, Arrive and Arrivals
	Renames  bool      `json:"renames,omitempty"` // it knows Rename and AskRename
	Moves    bool      `json:"moves,omitempty"`   // a person can move a folder in its window, and nowhere else
	Files    bool      `json:"files"`             // it takes files with a message; an older app would drop them
	AnyFiles bool      `json:"anyFiles"`          // of any size and number; an older app takes MaxAdded and MostAdded
	VPN      bool      `json:"vpn"`               // sandboxes go through a VPN, except in folders where that is off
	Memory   *Memory   `json:"memory,omitempty"`
	Drives   []Drive   `json:"drives,omitempty"` // those that it depends on; nothing from an older app

	Run    string `json:"run,omitempty"`    // this start of the app, and no other
	Pauses bool   `json:"pauses,omitempty"` // it knows Pausing
	Paused string `json:"paused,omitempty"` // the update that it is getting ready for

	Keeps bool     `json:"keeps,omitempty"` // it takes answers while it is getting ready, and keeps open questions over an update
	Open  []string `json:"open,omitempty"`  // of those, the questions before a turn

	Apart *Apart `json:"apart,omitempty"` // sessions without a linked folder; nothing from an app that does not know them

	Nobody bool `json:"nobody,omitempty"` // it knows an answer that nobody gave; an older app would tell its agent that the user refused

	Offer *Offer `json:"offer,omitempty"`

	Keys bool `json:"keys,omitempty"` // it knows ChangeKey, and its door is open

	Admin *Admin `json:"admin,omitempty"` // nothing where it cannot be, or from an app that does not know it

	Uses []string `json:"uses,omitempty"` // sessions that use its desktop now, also in a pause

	Wide bool `json:"wide,omitempty"` // it knows ThisComputer and DeskAll, and does not run as administrator

	Presses bool `json:"presses,omitempty"` // it confirms a UseDesk and a "stop", and knows what About is

	Private bool `json:"private,omitempty"` // it knows LookPrivate, and a private thread can be on it

	Joins bool `json:"joins,omitempty"` // it can let a message join the turn that runs, and tells of it with Given and Read. It knows TakeBack and SendNow

	Tools int `json:"tools,omitempty"` // the ToolRules that it knows

	Orders bool `json:"orders,omitempty"` // it knows DoPrivate, and its door of private threads is open for reading
	Closed bool `json:"closed,omitempty"` // nothing lets an agent work directly on it now; not told as long as that door is shut
	Takes  bool `json:"takes,omitempty"`  // with Orders: it knows PrivateTake
	Sites  bool `json:"sites,omitempty"`  // with Orders: it knows PrivateOpen

	Again bool `json:"again,omitempty"` // it gives an agent again what was asked after a summary, and knows Command.Again
}

// Admin is how administrator rights stand on a computer with Windows.
type Admin struct {
	Ready    bool               `json:"ready"`             // a person set the helper up, so it can be switched on from elsewhere too
	Never    string             `json:"never,omitempty"`   // why it cannot be on, if so
	Busy     bool               `json:"busy,omitempty"`    // it is being switched on
	Problem  string             `json:"problem,omitempty"` // why the last time did not work
	All      *AdminOn           `json:"all,omitempty"`     // for all sessions, also new ones
	Sessions map[string]AdminOn `json:"sessions"`          // where it is on, or off while it is on for all
}

// AdminOn is one switch that is on; or, with Off, one that a person set to off while it
// is on for all.
type AdminOn struct {
	Until int64  `json:"until,omitempty"` // Unix milliseconds; 0 is until a person switches it off
	Off   bool   `json:"off,omitempty"`
	By    string `json:"by,omitempty"`
}

// AdminWord is what a person says about it. Without a Session it is about all of them.
type AdminWord struct {
	Session string `json:"session,omitempty"`
	Do      string `json:"do"`
	Minutes int    `json:"minutes,omitempty"`
}

// UseAdmin is the Command with that. Text is one of the words below.
const (
	UseAdmin     = "admin"
	AdminTurnOn  = "on"
	AdminTurnOff = "off"
	AdminNone    = "none" // off everywhere
	AdminDrop    = "drop" // the session was archived or deleted
)

// AdminMinutes are the times that a person can choose; 0 has no end.
var AdminMinutes = []int{0, 60, 4 * 60, 8 * 60}

// Apart says who may work directly on a computer without a linked folder. Only a
// person in the window of that computer changes it: no Change or Cut does, and
// nothing that a server sends.
type Apart struct {
	In       string   `json:"in"`       // the folder in which each of those sessions gets one of its own
	Accounts []string `json:"accounts"` // their IDs; without any it is off

	Free []string `json:"free,omitempty"` // those whose commands go on by themselves there, and that may ask for the desktop
}

// Ping says every few seconds that the app is there. Another one than that has no
// body, and says nothing of the sessions. It can ask for a Mark, with a number as mark in
// the address. The answer is then 202 if that comes on the line, and 200 if the server is
// still busy to begin that line. An older server gives 204, as without a mark.
type Ping struct {
	// Silent are the sessions whose agent gives no sign of life for too long, all
	// of them each time, with since when in Unix milliseconds.
	Silent map[string]int64 `json:"silent"`

	// Addrs are the addresses of the computer now, if they changed since the app last said
	// them. An older server passes over it, and hears of them with the next Hello.
	Addrs []string `json:"addrs,omitempty"`
}

// Memory is that of a computer with agents, in bytes.
type Memory struct {
	Free  uint64            `json:"free"`
	Total uint64            `json:"total"`
	Use   map[string]uint64 `json:"use"` // by session, for those with a running agent
}

// Drive is a disk in a computer on which Workmate depends there. The app posts all of them to
// /api/app/disk when that is news.
type Drive struct {
	Name  string    `json:"name"` // as that computer names it, such as C: or /
	Free  int64     `json:"free"` // in bytes, as Total
	Total int64     `json:"total"`
	Level string    `json:"level,omitempty"` // GettingFull or AlmostFull; nothing if there is room
	On    []OnDrive `json:"on"`
}

// How low a drive is.
const (
	GettingFull = "getting"
	AlmostFull  = "almost"
)

// OnDrive is something of Workmate that is on a drive.
type OnDrive struct {
	What   string `json:"what"`             // one of the words below
	Folder string `json:"folder,omitempty"` // its path, with OnFolder
}

// What can be on a drive.
const (
	OnSettings = "settings" // those of the app
	OnFolder   = "folder"   // a linked folder that is in no other one there, with the copies in it
	OnTemp     = "temp"     // the temporary folder
	OnApart    = "apart"    // the folder of sessions without a linked one
	OnWSL      = "wsl"      // the disk of WSL; the app does not know whether the server is in there
	OnServer   = "server"   // the data of the server; only from a server that is not in an app
)

// ShownDrive is a drive as the pages get it.
type ShownDrive struct {
	Drive
	Closed bool `json:"closed,omitempty"` // a person hid or closed it at this level, on any device
}

// DriveNews goes to the pages as "drives": all drives of one computer, as State would have them.
type DriveNews struct {
	Computer string       `json:"computer"` // empty for that with the data of the server
	Drives   []ShownDrive `json:"drives"`
}

// Where an agent may work.
const (
	Sandbox = "sandbox" // in a container that only sees its own copy
	Direct  = "direct"  // on the computer itself, without a wall
)

// Folder is a linked folder with its rights. They live on the computer that
// has the folder, and only that computer can widen them. They also count in the
// folders in it, up to the next one with rights of its own.
type Folder struct {
	Path    string          `json:"path"`
	Root    bool            `json:"root,omitempty"` // the one folder in which all work goes
	Sandbox bool            `json:"sandbox"`
	Direct  bool            `json:"direct"`
	Local   bool            `json:"local,omitempty"` // nothing goes to GitHub from here
	NoVPN   bool            `json:"noVpn,omitempty"` // its sandboxes go around the VPN of this computer, if it has one
	Who     map[string]Rule `json:"who"`             // by account; about who is not in it, a person is asked

	// Without Local, the one repository on GitHub that work from here can go to, as
	// owner/name; empty is any. With Local it is the one that this folder was open for.
	OnlyFor string `json:"onlyFor,omitempty"`

	// With Local: only the folder around it was unlinked, and nobody did that to this one.
	// It takes and gives no rights. Where it is not known, it is not said.
	LocalAround bool `json:"localAround,omitempty"`

	// Per account, by the full name of a model: where one differs from its
	// account, and which ones there were when the account got its yes.
	Models map[string]map[string]string `json:"models,omitempty"`
	Known  map[string][]string          `json:"known,omitempty"`
	Repos  []string                     `json:"repos,omitempty"` // on GitHub, as owner/name; each has a clone in the folder

	// Per account, the kinds of things that a person approved for good. Under the
	// empty name is what counts for all accounts: merging in a project.
	Always map[string][]string `json:"always,omitempty"`

	// Per account, who switched auto mode off, for as long as it is off.
	Off map[string]Off `json:"off,omitempty"`

	// What a person set in this folder. All else follows the folder around it, or
	// the setting of the computer, but is filled in above, so that nobody has to
	// know this to read the rights. Per account: Who, Write, Run, Net, Push,
	// Desk and Auto. Under the empty name: Others, and Place with Sandbox and Direct behind
	// it as they were chosen, because the setting can allow less than that.
	Set map[string][]string `json:"set,omitempty"`
}

// How agents work on a computer, for all folders, accounts and models. It is
// kept on that computer, and only a person there can set it to ModeAuto.
const (
	ModeAuto    = "auto"    // they go on by themselves
	ModeAsk     = "ask"     // they ask first
	ModeSandbox = "sandbox" // they go on by themselves, but only in the sandbox
)

// Off says how auto mode went off.
type Off struct {
	By string `json:"by"` // a device; empty if a person approved it in a session
	At int64  `json:"at"` // Unix milliseconds
}

// Levels of a right.
const (
	Yes  = "yes"
	Asks = "ask" // each time
	No   = "no"
)

// Rule is what one account may do in a folder, apart from reading there.
type Rule struct {
	Use   string `json:"use,omitempty"` // whether it may work there; empty is yes, and ask is once per session
	Write string `json:"write"`
	Run   string `json:"run"`
	Net   string `json:"net"`
	Push  string `json:"push"`
	Desk  string `json:"desk,omitempty"` // see the screen and use the mouse and keyboard: ask, or no, which empty is too
}

// What a Change can be about.
const (
	Link  = "link"    // the folder itself: yes or no
	Who   = "account" // an account in the folder, or one of its models: yes, ask or no
	Write = "write"
	Run   = "run"
	Net   = "net"
	Push  = "push"
	Desk  = "desk"  // the desktop of the computer: ask or no
	VPN   = "vpn"   // sandboxes in the folder go through the VPN: yes or no
	Repo  = "repo"  // a repository on GitHub that belongs to the folder: yes or no
	Local = "local" // the work stays on this computer, away from GitHub: yes or no

	Others = "others" // only the accounts that may work here now may do so, and no later one: yes or no
	Auto   = "auto"   // commands directly on the computer go on; only to let it follow, as it is set with Always
	Place  = "place"  // where sessions work; only to let it follow, as it is set with Sandbox and Direct
	Rules  = "rules"  // all that was set in the folder; only to let it follow
)

// Change is one step in the setup. Besides the ones above, What can be Sandbox
// or Direct. With Who, a right, Others, Auto, Place and Rules, an empty To takes
// away what a person set, so that it follows the setting again.
type Change struct {
	Folder  string `json:"folder"`
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"` // with Who: only this model; To is then empty for the same as the account
	Repo    string `json:"repo,omitempty"`  // owner/name
	Allow   string `json:"allow,omitempty"` // with Always: the kind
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
	Folder  string `json:"folder"`         // its name, as in rights.Name
	Path    string `json:"path,omitempty"` // of the one folder to unlink; another can have the same name
	Kind    string `json:"kind,omitempty"`
	Account string `json:"account,omitempty"` // its name
	Model   string `json:"model,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Allow   string `json:"allow,omitempty"`
	What    string `json:"what"`
	To      string `json:"to"`
	More    int    `json:"more,omitempty"` // so many of the same choice of models still follow, and an app does them as one change; an older one does each alone
}

// Self is the Tool of a step that Workmate does itself, not an agent.
const Self = "Workmate"

// Kinds of Note.
const (
	Instructions = "instructions" // agents always get these, in full
	Skill        = "skill"        // a way of working, for when it is needed
	MemoryNote   = "memory"       // what earlier sessions learned
)

// Note is one version of a text that a person wants agents to know. The server
// keeps it, and only a person changes it.
type Note struct {
	Kind   string `json:"kind"`
	Folder string `json:"folder"`         // its name, as in rights.Name; empty is every folder
	Name   string `json:"name,omitempty"` // empty for instructions
	About  string `json:"about,omitempty"`
	Text   string `json:"text,omitempty"`
	Gone   bool   `json:"gone,omitempty"` // this version removes it

	// Moved is with Gone, if nobody removed it: it went along with its folder, and has this
	// name as its Folder now. Another computer that has the folder too keeps its file. The
	// app says moved=1 when it asks for all notes, or it does not hear of these, and with went
	// how many of them it has.
	Moved string `json:"moved,omitempty"`

	// Models says who gets a skill, if not every model: "claude", "chatgpt" or
	// "local" for a kind of account, or a part of the name of a model.
	Models []string `json:"models,omitempty"`

	// Files come with a skill, such as scripts that its text names.
	Files []NoteFile `json:"files,omitempty"`

	N       int64  `json:"n"` // of this version, over all notes
	At      int64  `json:"at"`
	By      string `json:"by"`
	Session string `json:"session,omitempty"` // if an agent proposed it there
}

// AllNotes is what the app gets to keep the files in its folders up to date.
type AllNotes struct {
	N     int64  `json:"n"`     // of the last version
	New   bool   `json:"new"`   // since the version that was asked about
	Notes []Note `json:"notes"` // also those that were removed
}

// What an app asks with a MoveAsk.
const (
	MoveLook  = "look"   // what goes along, who loses that, and what is in the way; changes nothing
	MoveHold  = "hold"   // nothing new begins there from now on, if nothing is in the way
	MoveDone  = "done"   // the folder is at its new place, so all that the server has of it follows
	MoveLetGo = "let go" // it stays where it is; without an ID this is about all that this computer holds
	MoveBusy  = "busy"   // the app is still at work on a Wish that it did not ask a hold for yet
	MoveLeft  = "left"   // a person leaves the new name as it is, so nobody offers the old one any more
)

// MoveAsk is about a folder of the computer that asks, which gets another name or place.
type MoveAsk struct {
	Do   string `json:"do"`
	ID   string `json:"id"`             // the app makes it, and the same one twice is one move
	From string `json:"from,omitempty"` // paths, of a look and a hold
	To   string `json:"to,omitempty"`
	Back string `json:"back,omitempty"` // of those too: the ID of the move that this one puts back, so only what went along then goes

	// Of MoveDone, how the linked folders are now, as in Hello, and what the app says of
	// folders that are not there and that stay; nothing means that this did not change.
	Folders []Folder `json:"folders,omitzero"`
	Missing []string `json:"missing,omitzero"`
	Left    []string `json:"left,omitzero"`

	// Of a hold: this app lets nothing begin in the folder after it, until it knows Moving.Last. Else the
	// server takes nothing away there while it is held, and says so.
	Knows bool   `json:"knows,omitempty"`
	Cut   int64  `json:"cut,omitempty"` // the last narrowing that the app knows
	Was   string `json:"was,omitempty"` // the ID of the computer when it asked for the hold; it can have been removed and let in again

	Wish bool        `json:"wish,omitempty"` // of a hold: it is for the Wish with this ID, so without that one nothing is held
	Not  *NotRenamed `json:"not,omitempty"`  // of a let go: why. Without it an app that stopped halfway says so
}

// NotRenamed is why nothing changed, for a person who asked it on a phone.
type NotRenamed struct {
	Why  string `json:"why,omitempty"`
	More bool   `json:"more,omitempty"` // see Wish
}

// Move is a folder that got another place, or is about to.
type Move struct {
	ID       string   `json:"id"`
	Computer string   `json:"computer"` // it holds the folder, and removing that computer ends it
	From     string   `json:"from"`     // paths
	To       string   `json:"to"`
	Name     string   `json:"name"` // as in rights.Name, before and after
	As       string   `json:"as"`
	At       int64    `json:"at"`
	Held     bool     `json:"held,omitempty"` // it did not happen yet, and until then nothing begins there
	Along    Along    `json:"along"`
	Others   []HasToo `json:"others,omitempty"`
	Back     string   `json:"back,omitempty"` // the earlier one that it puts back
	Over     bool     `json:"over,omitempty"` // a person left the new name, so nothing offers the old one
}

// MostMoves is how many of those that happened a server keeps.
const MostMoves = 50

// Along is how much goes along by the name of a folder, with the folders in it.
type Along struct {
	Instructions int `json:"instructions,omitempty"`
	Skills       int `json:"skills,omitempty"`
	Memory       int `json:"memory,omitempty"`
	Files        int `json:"files,omitempty"`  // shared ones
	Starts       int `json:"starts,omitempty"` // what new sessions begin with
	Tools        int `json:"tools,omitempty"`  // choices whether a tool is on there
}

// HasToo is a folder with the same name elsewhere, that loses what goes along.
type HasToo struct {
	Computer string `json:"computer"` // it can be the same one, with another disk for example
	Path     string `json:"path"`
	Sure     bool   `json:"sure,omitempty"` // it is linked there itself, or that computer found it; else it can be there
	Off      bool   `json:"off,omitempty"`  // so nobody can look
}

// What can be in the way of a Move at the server.
const (
	WaySession = "session" // one is at work there
	WayArrival = "arrival" // a start from GitHub waits there
	WayUpdate  = "update"  // Workmate is being updated on that computer
	WayFar     = "far"     // that computer carries out something for a session, often one on another computer
	WayNote    = "note"    // there is a note with another text under the new name
	WayStart   = "start"   // new sessions begin with something else under the new name
	WayTool    = "tool"    // the new name has choices for tools already, and the app there does not know that those have to wait
	WayName    = "name"    // the old and the new name are in each other, because two folders have one name
)

// InWay is one thing in the way. Of a session it has no title, so that it tells nothing of
// one on a local model.
type InWay struct {
	What   string `json:"what"`
	ID     string `json:"id,omitempty"`     // of the session or arrival, or of the session that a far is for
	Kind   string `json:"kind,omitempty"`   // of the note
	Name   string `json:"name,omitempty"`   // of the note
	Folder string `json:"folder,omitempty"` // the new name, of a note or start
}

// Moving is the answer to a MoveAsk.
type Moving struct {
	Move
	Done  bool    `json:"done,omitempty"`  // it happened, now or before
	Cut   int64   `json:"cut,omitempty"`   // of a hold: the app has to know this narrowing before it goes on
	Last  *int64  `json:"last,omitempty"`  // the last narrowing that the server keeps for this computer, or 0: before it knows that one, nothing begins there. An older server does not say it
	InWay []InWay `json:"inWay,omitempty"` // then nothing is held

	// Of a look and a hold: what there is already under the new name, and who has that name. All of
	// it counts here too after that. An older server only says it of a look.
	Joins    Along    `json:"joins,omitzero"`
	JoinedBy []HasToo `json:"joinedBy,omitempty"`

	Stays []Stays `json:"stays,omitempty"` // of one that puts another one back. An older server does not say it

	Before []HasToo `json:"before,omitempty"` // of that too: who had the old name when the folder lost it

	// Of a look and a hold: the tools that have a choice under the new name already. In the folder each of
	// them waits for a person in the window of its computer. An older server says WayTool.
	Tools []ToolThere `json:"tools,omitempty"`
}

// ToolThere is one of those.
type ToolThere struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Stays is something that was under the present name of a folder before the folder got that name. It stays
// there if the folder gets its old name back, also if somebody changed it since.
type Stays struct {
	Kind   string `json:"kind"`           // of a note, or "start", "file" or "tool"
	Name   string `json:"name,omitempty"` // of a note, file or tool
	Folder string `json:"folder"`         // the name that it stays under
}

// NoteFile is a text file beside a skill.
type NoteFile struct {
	Path string `json:"path"` // with "/", from the folder of the skill
	Text string `json:"text"`
}

// NoteChange is a new version of a note. Was is the N of the version that the
// person saw, or 0 if there was none.
type NoteChange struct {
	Note
	Was int64 `json:"was"`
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
	Runs     string  `json:"runs,omitempty"`    // of an own server that Workmate can start: how it is, such as RunsOn
	Usual    string  `json:"-"`                 // the full name of the one in Models that works if nobody names one; empty is not known. Only the app needs it
	Unseen   bool    `json:"unseen,omitempty"`  // the app just started, and did not look at it yet

	// Here says of an own server that it is on the computer of this app itself. Without it nobody
	// knows, also not from an older app.
	Here bool `json:"here,omitempty"`

	Private []Privately `json:"private,omitempty"` // the local models that may work privately; only the window of that computer changes it
}

// Privately is a local model that may work privately, by its full name.
type Privately struct {
	Model string `json:"model"`
	On    string `json:"on,omitempty"` // the other computer that it is on, if a person called one their own
}

// How an own server is, that Workmate can start.
const (
	RunsOff      = "off"
	RunsStarting = "starting" // it does not answer yet, or is still loading its model
	RunsOn       = "on"
	RunsOutside  = "outside" // it runs, but Workmate did not start it and does not stop it
)

// Model is one model of an account.
type Model struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Real    string   `json:"real,omitempty"`    // the full name, if ID is a short one
	Efforts []string `json:"efforts,omitempty"` // the levels it knows, from low to high
	Effort  string   `json:"effort,omitempty"`  // the usual one, if the agent says so
	Size    int      `json:"size,omitempty"`    // of its window in tokens, if its server says so
	Older   bool     `json:"older,omitempty"`   // there is a newer one of its family
	Images  string   `json:"images,omitempty"`  // Yes or No: whether it can see images; empty if nobody says so
	Sees    bool     `json:"sees,omitempty"`    // it can read pictures; about an own model, a person said so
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
	Seen    int64    `json:"seen,omitempty"` // when it was last there, in milliseconds; 0 while it is, or if that is not known
	Folders []string `json:"folders"`

	// Also while it is off, as it was last: which folders are linked, null if
	// that is not known, and which are not on its disk.
	Linked  []string `json:"linked"`
	Missing []string `json:"missing,omitempty"`

	// The same for the folders of deleted sessions without a linked one that stay,
	// because something is in them.
	Left []string `json:"left,omitempty"`

	Accounts []Account `json:"accounts"`
	Rights   []Folder  `json:"rights"`
	Far      bool      `json:"far"`
	Looks    bool      `json:"looks,omitempty"`    // it can tell which folders are on its disk
	Gets     bool      `json:"gets,omitempty"`     // it can begin a session in a repository from GitHub
	Renames  bool      `json:"renames,omitempty"`  // a phone can ask it for another name of a folder
	Moves    bool      `json:"moves,omitempty"`    // a person can move a folder in its window; another device only says so
	AnyFiles bool      `json:"anyFiles,omitempty"` // with a message it takes files of any size
	VPN      bool      `json:"vpn,omitempty"`      // it has one for its sandboxes
	Memory   *Memory   `json:"memory,omitempty"`
	Seat     Seat      `json:"seat"`            // for new sessions, where no folder has its own
	Apart    *Apart    `json:"apart,omitempty"` // nothing while it is off, or from an app that does not know it
	Offer    *Offer    `json:"offer,omitempty"`
	Admin    *Admin    `json:"admin,omitempty"` // nothing while it is off, or where it cannot be
	Wide     bool      `json:"wide,omitempty"`  // a session on it can get what ThisComputer gives

	Drives []ShownDrive `json:"drives,omitempty"` // nothing while it is off, or from an app that does not tell them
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
	Sessions  []Session        `json:"sessions"`
	Computers []Computer       `json:"computers"`
	Devices   []Device         `json:"devices"`
	Files     []File           `json:"files"`
	Rooms     map[string]Room  `json:"rooms,omitempty"`  // by kind of account and model, as in "claude/opus"
	Starts    map[string]Start `json:"starts,omitempty"` // by the name of the folder
	Notes     []Note           `json:"notes"`            // without their texts
	Arrivals  []Arrival        `json:"arrivals,omitempty"`
	Moves     []Move           `json:"moves,omitempty"`  // of folders: the last ones, the oldest first, and those that are held
	Wishes    []Wish           `json:"wishes,omitempty"` // for another name of a folder: those that go on, and the last ones that ended

	Desktops map[string]Desktop `json:"desktops,omitempty"` // by session

	Tools int `json:"tools,omitempty"` // another number after each change of a tool; the page then asks for them

	Drives []ShownDrive `json:"drives,omitempty"` // that with the data of the server, if it is not in an app
}

// ToolRules is the number that app and server tell each other. It is one higher with each version
// that adds a rule for tools. A tool with a rule that one of them does not know is off there.
const ToolRules = 6

// ToolAlong is a tool that a session got from the one that started it. That is no yes: toolbox.May looks at
// each call whether who gave it still has it.
type ToolAlong struct {
	Tool  string `json:"tool"`            // its ID
	Reads bool   `json:"reads,omitempty"` // only what reads
}

// ToolGive is a tool that a session wants to give along.
type ToolGive struct {
	Name  string `json:"name"`           // as the agent called it
	Tool  string `json:"tool,omitempty"` // its ID, if the agent has that tool here itself
	Reads bool   `json:"reads,omitempty"`
}

// AskTool is the Tool of a question of an agent that misses a tool. Its Text is what the agent called
// that, and nothing in it says whether there is such a tool.
const AskTool = "Ask for a tool"

// The kinds of a ToolCard.
const (
	CardNeed  = "need"  // the tool is there, and something stops it for this session
	CardNone  = "none"  // there is no such tool
	CardCodex = "codex" // it is on, and a conversation of Codex only learns its tools when it begins
)

// ToolCard is what a person sees when an agent misses a tool. Workmate makes it from its own list and rules.
// Of the agent are only Said and Why, as one line of plain text.
type ToolCard struct {
	Is       string   `json:"is"`
	Tool     string   `json:"tool,omitempty"`  // its ID
	Name     string   `json:"name,omitempty"`  // of the tool, or of a service that Workmate knows
	Said     string   `json:"said"`            // how the agent called it
	Why      string   `json:"why,omitempty"`   // what the agent wants with it
	Left     bool     `json:"left,omitempty"`  // it gave something that looks like an address, which was left out
	Named    string   `json:"named,omitempty"` // whether a person named it in this session: yes, no, or nothing if that cannot be told
	Led      bool     `json:"led,omitempty"`   // the work of this turn came from another session
	Computer string   `json:"computer"`        // the name of the one where it can be turned on
	Folder   string   `json:"folder"`
	Account  string   `json:"account"`
	Model    string   `json:"model"`
	Direct   bool     `json:"direct,omitempty"` // it works outside the sandbox
	Stops    []string `json:"stops,omitempty"`  // the reasons, as in package toolbox
	Just     bool     `json:"just,omitempty"`   // a person can turn it on for only this session
	More     bool     `json:"more,omitempty"`   // and for its folder or this computer
	Whole    *ToolAll `json:"whole,omitempty"`  // what goes on with it if this computer has no yes for the tool yet
	Does     []Doing  `json:"does,omitempty"`   // what the session may do with it then
	Phone    bool     `json:"phone,omitempty"`  // a person can do that on a phone too, with a ToolWord. A plain yes never counts
	Sum      string   `json:"sum,omitempty"`    // of all that was shown: a yes is for exactly that
}

// UseTool is the kind of a Command with what a person on a phone wants of a tool in a session: see ToolWord. Only
// an app that knows ToolRules of 5 gets it, and it answers with a ToolSaid. ID is of this request, and By the
// name of the phone.
const UseTool = "tool"

// What a ToolWord does. Turning off is not in it: the server does that itself.
const (
	ToolOn   = "on"   // in this session, from the line above its conversation
	ToolYes  = "yes"  // to a card
	ToolLook = "look" // it only asks for the card as it is now
)

// ToolWord is what a person chose on a phone, with what they saw. The app looks at all of it in its own half.
type ToolWord struct {
	Do    string   `json:"do"`
	Tool  string   `json:"tool,omitempty"`  // its ID
	Seen  int      `json:"seen,omitempty"`  // the number of the tool as they saw it
	Stops []string `json:"stops,omitempty"` // what stood there as the reason that it is off
	Ask   string   `json:"ask,omitempty"`   // the ID of the question with the card
	Sum   string   `json:"sum,omitempty"`   // of the card
	How   string   `json:"how,omitempty"`   // for this session, or in a new conversation
}

// ToolSaid is the answer of the app to a UseTool.
type ToolSaid struct {
	ID      string    `json:"id"`
	Code    int       `json:"code"` // of HTTP
	Problem string    `json:"problem,omitempty"`
	Card    *ToolCard `json:"card,omitempty"`
}

// ToolAll is where a tool is on by its rules.
type ToolAll struct {
	Folders []string `json:"folders"`
	Not     []string `json:"not,omitempty"`
	Who     []string `json:"who"`
}

// Doing are the actions of one kind with the same choice.
type Doing struct {
	Group string   `json:"group"`
	Use   string   `json:"use"`
	Names []string `json:"names"`
}

// ToolCall is one action of a tool that a session wants. The app makes the ID, sends this once,
// and then only asks how it ended.
type ToolCall struct {
	ID      string          `json:"id"`
	Session string          `json:"session"`
	Tool    string          `json:"tool"`
	Action  string          `json:"action"`
	Sum     string          `json:"sum"`             // of the action, as the session has it
	Use     string          `json:"use"`             // the choice that the app went by
	Round   int             `json:"round,omitempty"` // of the sign-in in the list that the app went by. An app from before this says none
	Input   json.RawMessage `json:"input"`
	Most    int             `json:"most,omitempty"`  // characters of the answer, if fewer than usual
	By      []string        `json:"by,omitempty"`    // the sessions to whose half the app looked too, see toolbox.Offer
	Again   bool            `json:"again,omitempty"` // a person said yes, knowing that the same may have been done already
}

// Peer is who is at the other end of a connection. The network vouches for
// it; nothing in it comes from the request itself.
type Peer struct {
	ID    string // never changes and is never reused
	Name  string
	Owner string
	Addr  string

	// Person is true for the window of an app that is its own server: who sits there
	// may do what a phone may. Only the connection says so, never the request.
	Person bool
}

// ---- Changing a key ----

// KeyChanges is the door of all of this: if it says no, the tool is not offered and the app and
// the server refuse each request about it. Now it says yes, and still nothing of it shows for a
// computer without a keeper or without a vault: see hasKeys in internal/app.
const KeyChanges = true

var keyChangesInTest atomic.Bool

func KeyChangesOpen() bool { return KeyChanges || keyChangesInTest.Load() }

// OpenKeyChanges opens the door for one test. TestOnlyTestsOpenTheDoor looks that no program
// calls it.
func OpenKeyChanges(t interface {
	Helper()
	Cleanup(func())
}) {
	t.Helper()
	was := keyChangesInTest.Swap(true)
	t.Cleanup(func() { keyChangesInTest.Store(was) })
}

// ChangeKey is the kind of Command with a word of a person about a key change: Key.
const ChangeKey = "key change"

// LookPrivate is the kind of Command after which an app asks which of its private threads are over,
// with PrivateHere. It names none itself, and only an app with Hello.Private gets it.
const LookPrivate = "look private"

// ---- Starting a private thread ----

// PrivateDoor is the door of private threads: for which work one can start. As long as a kind is not
// in it, the server and the app refuse each start and each other request for that, and no agent gets or
// hears of the tool. Who finishes a kind adds it here.
const PrivateDoor = PrivateKeys

const (
	PrivateKeys    = 1 << iota // choosing while a key changes (task 14 of #343)
	PrivateReading             // reading files, for a person or for a thread that asks (task 16)

	PrivateAny = PrivateKeys | PrivateReading
)

var privatesInTest atomic.Bool

// PrivatesOpen says whether one of these kinds can start.
func PrivatesOpen(kinds int) bool { return PrivateDoor&kinds != 0 || privatesInTest.Load() }

// OpenPrivates opens the door for one test. TestOnlyTestsOpenTheDoor looks that no program calls it.
func OpenPrivates(t interface {
	Helper()
	Cleanup(func())
}) {
	t.Helper()
	was := privatesInTest.Swap(true)
	t.Cleanup(func() { privatesInTest.Store(was) })
}

// What a thread that leads can ask with a SupervisorAsk. An older server knows neither, and refuses.
const (
	AskPrivate  = "ask private"
	StopPrivate = "stop private"
)

const (
	MostPrivateTask  = 4000 // characters, of one that another thread asks for
	MostPrivateFiles = 20   // for each time that a person says yes
)

// Whether something of a private thread can get out by an agent that works directly on the computer of
// the thread, or on that of the server. What is not known counts as that it can.
const (
	WordPrivate  = "private"
	WordShielded = "shielded"
)

// DoPrivate is the kind of Command with something that a person wants of a private thread: Order.
// Only an app with Hello.Orders gets it.
const DoPrivate = "do private"

// PrivateOrder says what. The words for Do are below.
type PrivateOrder struct {
	Do      string          `json:"do"`
	Thread  string          `json:"thread"`
	Account string          `json:"account,omitempty"`
	Model   string          `json:"model,omitempty"`
	Talk    string          `json:"talk,omitempty"` // how its agent calls the conversation so far
	File    *PrivateChosen  `json:"file,omitempty"` // for a start: what the person chose
	Word    string          `json:"word,omitempty"` // for a start: Private or Shielded, as that person saw it
	Text    string          `json:"text,omitempty"`
	Form    []laid.Question `json:"form,omitempty"`  // that it can answer
	Last    int64           `json:"last,omitempty"`  // to look: the number of the last step that the server has
	Out     *PrivateOut     `json:"out,omitempty"`   // to take
	Site    *PrivateSite    `json:"site,omitempty"`  // to open or shut
	Sites   []string        `json:"sites,omitempty"` // for PrivateOnly: the IDs of what the server knows as open
}

// PrivateChosen is a file as it was when a person chose it in the window of its computer.
type PrivateChosen struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	At   int64  `json:"at,string"` // when it was last written, in Unix nanoseconds: too large for a number of a page
}

const (
	PrivateStart = "start"
	PrivateSay   = "say"
	PrivateStop  = "stop" // the answer that it works on
	PrivateLook  = "look" // tell with a PrivateState how it is
	PrivateTake  = "take" // a word of a person who takes something out: Out. Only an app with Hello.Takes gets it

	// These are about a site for the commands of a thread. Only an app with Hello.Sites gets them.
	PrivateOpen = "open" // a word of a person: Site
	PrivateShut = "shut" // the one of Site.ID, or without that any of this thread
	PrivateOnly = "only" // after each new connection, about no thread: all but Sites is shut
)

// PrivateSite is one site on the internet that a person opens for the commands of one private thread.
type PrivateSite struct {
	ID     string `json:"id"`               // of this yes; the server gives it
	Site   string `json:"site,omitempty"`   // as SiteName takes it
	Answer bool   `json:"answer,omitempty"` // only until an answer is finished: this one, or else the next. SiteTime counts too
}

// SiteTime is how long a site is open at most. The app counts it, also while the server is away.
const SiteTime = time.Hour

// PrivateSited is what an app says of such a site. First that it can be opened, or why not: it opens it
// only once the server took that. Then, once, that it is shut again.
type PrivateSited struct {
	ID      string `json:"id"`
	Thread  string `json:"thread"`
	Shut    bool   `json:"shut,omitempty"`
	Problem string `json:"problem,omitempty"` // for the person
}

// PrivateSiteStep is the kind of the step in the store of a private thread that says which site a person
// opened: Text, and with OK only until an answer is finished. An app cannot send one.
const PrivateSiteStep = "site"

// notSites are the last parts of names that are not for sites on the internet.
var notSites = []string{"localhost", "local", "localdomain", "internal", "intranet", "private", "corp", "home", "lan", "arpa", "onion", "workmate"}

// SiteName says whether a text is the whole name of one site, in the plain form in which it counts:
// small letters, and a name in another script as its xn-- form. It is no address and no part of a name.
func SiteName(name string) bool {
	parts := strings.Split(name, ".")
	last := parts[len(parts)-1]
	if len(name) > 253 || len(parts) < 2 || len(last) < 2 || last[0] < 'a' || slices.Contains(notSites, last) {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' || strings.Trim(p, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	return true
}

// PrivateOut is one word of a person who takes a file or the commits of now out of a private thread. The
// answer is a PrivateOutcome. First comes a check, and then the yes for just what that looked at.
type PrivateOut struct {
	ID     string `json:"id,omitempty"` // of this question; the server gives it
	Do     string `json:"do"`
	File   string `json:"file,omitempty"`   // the ID of one from the list
	Look   string `json:"look,omitempty"`   // the ID of the check that the person saw
	Folder string `json:"folder,omitempty"` // for commits: the project that gets the branch
	Anyway bool   `json:"anyway,omitempty"` // also if something was found, or if nobody could look
}

const (
	OutFiles   = "files"   // list them
	OutFile    = "file"    // check one
	OutCommits = "commits" // check those of now
	OutTake    = "take"    // take out what was checked
)

// PrivateOutcome is what came of that. It never has a value in it that the check found, and also no name
// that has one. The server passes it on to who asked and keeps nothing of it.
type PrivateOutcome struct {
	ID      string `json:"id,omitempty"`
	Problem string `json:"problem,omitempty"` // for the person

	Files []PrivateOutFile `json:"files,omitempty"` // the last written first
	More  int              `json:"more,omitempty"`  // files or places that are left out here

	Look    string        `json:"look,omitempty"`
	Name    string        `json:"name,omitempty"`
	Size    int64         `json:"size,omitempty"`
	Commits int           `json:"commits,omitempty"`
	Held    []PrivateHeld `json:"held,omitempty"`    // nothing if nothing was found
	Folders []string      `json:"folders,omitempty"` // the projects that can get a branch

	// All that the check saw, also what is left out of Held.
	All   []sift.Found `json:"all,omitempty"`   // how many of each kind, without a line, the gravest first
	Blind int          `json:"blind,omitempty"` // places in which it could not look
	Apart int          `json:"apart,omitempty"` // other repositories that do not come along

	Took   bool   `json:"took,omitempty"`
	Branch string `json:"branch,omitempty"` // that has the commits now
}

// PrivateOutFile is a file in the sandbox of a private thread.
type PrivateOutFile struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"` // nothing if the check holds that back
	Size  int64  `json:"size"`
	At    int64  `json:"at"`
	Given bool   `json:"given,omitempty"` // a person gave it to the thread
}

// PrivateHeld is a place where the check found something, or where it could not look.
type PrivateHeld struct {
	In     string       `json:"in"`
	Commit string       `json:"commit,omitempty"`
	Name   string       `json:"name,omitempty"` // of the file, unless the check holds that back
	Found  []sift.Found `json:"found,omitempty"`
	Blind  bool         `json:"blind,omitempty"`
	More   int          `json:"more,omitempty"` // lines with something that are left out here
}

const (
	HeldName    = "name"
	HeldFile    = "file"
	HeldMessage = "message"
	HeldPeople  = "people" // the author, the committer and what else is with a commit
	HeldModule  = "module" // another repository that a commit points to
)

// PrivateState is how a thread is at the app.
type PrivateState struct {
	Thread string `json:"thread"`
	Word   string `json:"word"`
	Why    string `json:"why,omitempty"`  // only for a person
	Last   int64  `json:"last,omitempty"` // that of the PrivateLook that it answers
}

const (
	PrivateBegins = "begins" // the app wants to start it now, if it still may
	PrivateBegan  = "began"
	PrivateRests  = "rests" // it began, and does nothing now
	PrivateFailed = "failed"
	PrivateSilent = "silent" // the last message did not reach it
	PrivateEnded  = "ended"  // it was open, and is over for good
)

// AnswerTool is the tool with which a private thread gives a PrivateAnswer.
const AnswerTool = "give_answer"

// PrivateAnswer is what a thread answers to the questions of the one that asked. Whoever reads the
// PrivateAnswered is that thread, and nobody else.
type PrivateAnswer struct {
	Thread  string        `json:"thread"`
	Answers []laid.Answer `json:"answers"`
}

type PrivateAnswered struct {
	Text string `json:"text"`
	OK   bool   `json:"ok"`
}

// What an app tells about a private thread goes by requests of its own. They say "thread", so that
// one of these is never taken for a request about an ordinary session, or the other way around.

// PrivateSteps are finished steps for the store of private threads.
type PrivateSteps struct {
	Thread string  `json:"thread"`
	Steps  []Event `json:"steps"`
}

// PrivateOver asks to delete what the server has of a thread. The answer is a PrivateDone. With
// Last the app has cleared up all of its own, and the server forgets the ID too.
type PrivateOver struct {
	Thread string `json:"thread"`
	Last   bool   `json:"last,omitempty"`
}

// PrivateDone says whether all is gone. If not, the server goes on with it, and the app asks again.
// Later is the answer about each thread that the server does not know, as long as there is one whose
// key is away: if it is that one, and of this computer, the server deletes it once the key is there.
type PrivateDone struct {
	Done  bool `json:"done"`
	Later bool `json:"later,omitempty"`
}

// PrivateHere names the threads that an app still has something of. The answer is a PrivateHere with
// those that are over.
type PrivateHere struct {
	Threads []string `json:"threads"`
}

// PrivateUses asks whether an ordinary session uses the server of a model, or is about to: one on that
// computer with one of these accounts, or one on another computer whose model can be there.
type PrivateUses struct {
	Accounts []string `json:"accounts"` // all of that computer that have this server
}

// PrivateUsed is the answer to that.
type PrivateUsed struct {
	Used bool `json:"used"`
}

// The step for which an update waits as long as a private thread is at work or is being cleared up.
// It is the same for one and for more, and says nothing else.
const (
	PrivateStepID   = StepTidying + "-private"
	PrivateStepText = "finish a private thread. The update waits until that rests, or a person stops it"
)

// What a thread can ask about a key change, as the Do of a SupervisorAsk. An older server
// does not know them, and refuses.
const (
	AskKey  = "key ask"  // Text says which key, for the person
	HintKey = "key hint" // Text helps the person with a question
	StopKey = "key stop"
)

// MostHint is how many characters such a Text may have.
const MostHint = 1000

// How far a key change is.
const (
	KeyAsked   = "asked"   // a thread asked for it, and a person has to say yes
	KeyAtWork  = "work"    // the keeper is at Step
	KeyWaits   = "waits"   // for an answer of a person: Why, or which of the Keys
	KeyHolds   = "holds"   // the keeper has the only copy of the new key and waits for a person, without end
	KeyAlone   = "alone"   // a keeper of before the app started again is still busy; Loses says what goes if a person ends it
	KeyClears  = "clears"  // something may be left at the service or in the vault, and goes once Needs is there
	KeyRevokes = "revokes" // the new key is ready, and a person says whether the old one goes
	KeyOver    = "over"    // only this line stays
)

// A KeyChange is what a person sees of one, on a device that may approve or in the window of
// that computer. It has the names, dates and numbers of keys, so nobody else gets it: no
// thread, and no computer with agents. A key itself is never in it.
type KeyChange struct {
	ID       string `json:"id"`
	N        int64  `json:"n"` // goes up with each step. A word of a person names the one that they saw
	Computer string `json:"computer,omitempty"`
	State    string `json:"state"`
	At       int64  `json:"at"`              // it began, in Unix milliseconds
	Since    int64  `json:"since"`           // it came to its State
	Until    int64  `json:"until,omitempty"` // it stops by itself then, if there is no answer

	Session string `json:"session,omitempty"` // the thread that asked; none if a person began it
	About   string `json:"about,omitempty"`   // what that thread wrote. Nobody checked it
	Hint    string `json:"hint,omitempty"`    // the same, for the question that is open

	Card  string `json:"card,omitempty"`
	Vault string `json:"vault,omitempty"` // its name
	// Step is 1 to 8. In KeyRevokes and KeyOver it is the furthest that something was done at, also
	// if a keeper was at an earlier one after that, to clear up.
	Step int `json:"step,omitempty"`
	// Unbegun says in KeyRevokes that the last try stopped before it asked the service to revoke
	// anything. Why is of the try before it.
	Unbegun bool `json:"unbegun,omitempty"`

	Ask  laid.Ask    `json:"ask,omitempty"` // which of the eight questions it is, if it is one
	Why  talk.Reason `json:"why,omitempty"`
	Keys []talk.Key  `json:"keys,omitempty"` // to choose from
	Old  *talk.Key   `json:"old,omitempty"`  // the one to revoke. A yes gives it back as it is
	New  string      `json:"new,omitempty"`  // the number of the new key at the service
	Name string      `json:"name,omitempty"` // its name there and in the vault, while something may be left
	// Under goes with Name, and says what a person may do with what has it. Empty is that nobody
	// knows, so then too nobody is told to remove it.
	Under string `json:"under,omitempty"`
	Loses string `json:"loses,omitempty"` // what is lost if a person throws the new key away, or ends the keeper

	// Rolled says that the service gave the old key another value instead of making a second
	// key. So the value from before may not work any more, and the new one can be the only one
	// that does. That stays so once it is over, when Why can be empty.
	Rolled bool `json:"rolled,omitempty"`

	// Shuts says, while the new key is not safe yet, that agents wait for that. It is empty where
	// none may work directly.
	Shuts string `json:"shuts,omitempty"`

	// Needs is what the next yes needs and what is not there: a vault, or what only the window
	// of that computer takes.
	Needs   []string `json:"needs,omitempty"`
	Problem string   `json:"problem,omitempty"` // why the last word of a person was not done
	// May is what that yes can take too, and what can stay empty: NeedsManager. Without it
	// clearing up can come to where it needs it, and then it asks once more.
	May []string `json:"may,omitempty"`
	// Unread says that the app could not read what it kept of this one, or of all of them, and
	// what a person has to look at now. Of all of them there is no End.
	Unread string `json:"unread,omitempty"`

	End  laid.End `json:"end,omitempty"`
	Says string   `json:"says,omitempty"` // End in words
	Left bool     `json:"left,omitempty"` // something may still be at the service or in the vault

	Help *KeyHelp `json:"help,omitempty"` // the local model that a person let choose the old key
}

// KeyHelp is a local model that chooses in a key change, in a private thread of its own. It only
// does so if Workmate asks which key it is, and only until a person takes that over.
type KeyHelp struct {
	Account string `json:"account"`
	Model   string `json:"model"`          // its full name, which a person switched on
	On      string `json:"on,omitempty"`   // the other computer that it is on
	Word    string `json:"word,omitempty"` // Private or Shielded, as the person saw it who let it choose

	// In a KeyChange: how far it is, and if it stopped without a choice why. The model wrote none of that.
	Is  string `json:"is,omitempty"`
	Why string `json:"why,omitempty"`
}

const (
	HelpWaits   = "waits"   // nobody has to choose yet
	HelpChooses = "chooses" // the model looks at the keys now
	HelpAsks    = "asks"    // the question that is open is one of the model. Workmate itself saw no such thing
	HelpChose   = "chose"   // the old key is the one that it chose
	HelpLeft    = "left"    // it does not choose any more, so a person does
)

// Works says whether its private thread can be there.
func (h KeyHelp) Works() bool { return h.Is == HelpChooses || h.Is == HelpAsks }

// PrivateKey asks the server for the private thread of a key change, which has to be one where that
// model chooses now. The answer is a PrivateOver with its ID.
type PrivateKey struct {
	Change  string `json:"change"`
	Account string `json:"account"`
	Model   string `json:"model"`
	Word    string `json:"word"`
}

// What can be under the Name of a key change.
const (
	UnderNew  = "new"  // the new key, which was ready. Only the made-up value of step 1 can be left, under that name with -try behind it
	UnderRest = "rest" // surely no key that was ready, so it may go
)

// What a yes can need.
const (
	NeedsPassword = "password" // of the vault, because agents may work directly on that computer
	NeedsManager  = "manager"  // the key that may make keys, because it was typed
	NeedsMade     = "made"     // the new key, because a person made it and pasted it
	NeedsVault    = "vault"    // the vault was removed; a person adds it again under the same name
)

// What a person can say about a key change.
const (
	KeyStart  = "start"  // yes, with Card, Vault and Item; without an ID it is a new one
	KeyRefuse = "refuse" // no
	KeyPick   = "pick"   // Number is the key to replace
	KeyMyself = "myself" // the model stops choosing, and a person does it
	KeyAgain  = "again"  // try once more
	KeyStop   = "stop"
	KeyDrop   = "drop"   // throw away the only copy of the new key; Loses said what that does
	KeyClear  = "clear"  // clear up now
	KeyLeave  = "leave"  // do not clear up any more
	KeyRevoke = "revoke" // Yes is the old key, as it was shown
	KeyKeep   = "keep"   // the old key stays
	KeyForget = "forget" // take the line away
)

// A KeyWord is one of these. It has no place for a key, a sign-in or a password: those are
// only typed in the window of the computer itself, and never go through the server.
type KeyWord struct {
	ID       string `json:"id,omitempty"`
	N        int64  `json:"n,omitempty"`
	Computer string `json:"computer,omitempty"`
	Do       string `json:"do"`

	Card  string `json:"card,omitempty"`
	Vault string `json:"vault,omitempty"` // its ID
	// Item is where the key that may make keys stands in the vault: the link that the password
	// manager gives for an item, or its number behind that of the vault. Where a person makes
	// the keys it is the old key, at a KeyRevoke.
	Item  string `json:"item,omitempty"`
	Which string `json:"which,omitempty"` // the name or number of the old key, if the person knows it

	Number string    `json:"number,omitempty"`
	Yes    *talk.Key `json:"yes,omitempty"`

	Help *KeyHelp `json:"help,omitempty"` // with a KeyStart: a local model chooses the old key, and not this person
}

// KeyState is all that a computer has of this.
type KeyState struct {
	Changes  []KeyChange  `json:"changes"`
	Vaults   []KeyVault   `json:"vaults"`
	Services []KeyService `json:"services"`
	Problem  string       `json:"problem,omitempty"` // why the last start of a person, that no thread asked for, did not begin
	Spoke    int64        `json:"spoke,omitempty"`   // when a person last said something in the window there, in Unix milliseconds, since the app started
	Late     string       `json:"late,omitempty"`    // the app cannot write down how far it is, or read what there is, and goes on trying

	// Helpers are the local models that a person can let choose. Closed says that no agent may work
	// directly on that computer. Word is what a private thread there would be by that: the server
	// says it, because it also counts where that one is.
	Helpers []KeyHelp `json:"helpers,omitempty"`
	Closed  bool      `json:"closed,omitempty"`
	Word    string    `json:"word,omitempty"`
}

type KeyVault struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Reads string `json:"reads,omitempty"`
	Word  bool   `json:"word,omitempty"` // a use needs its password
}

// A KeyService is what a person sees of a card before they say yes.
type KeyService struct {
	Card     string       `json:"card"`
	Name     string       `json:"name"`
	Site     string       `json:"site"`
	Hand     bool         `json:"hand,omitempty"` // a person makes and revokes the keys there
	Manager  string       `json:"manager"`        // which key may make keys
	Cannot   []string     `json:"cannot"`
	Requests []KeyRequest `json:"requests"` // all that are ever made
}

type KeyRequest struct {
	Does   string `json:"does"` // list, rights, make, try or revoke
	Method string `json:"method"`
	Path   string `json:"path"`
}

// KeyTell is what the thread that asked gets to hear: one of the texts of internal/laid, by
// its number.
type KeyTell struct {
	ID      string   `json:"id"`
	Session string   `json:"session"`
	N       int      `json:"n,omitempty"` // of a question: the first or the second
	Ask     laid.Ask `json:"ask,omitempty"`
	End     laid.End `json:"end"` // without an Ask. AtWork is that it began
}
