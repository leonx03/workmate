// Package admin runs commands with the rights of an administrator of Windows,
// through a small helper that a person set up once.
//
// The helper is a program of its own in Program Files, started by a scheduled task
// that a person approved. It takes commands over a named pipe, only from Workmate.
// That stops mistakes and other users. It is no wall against a hostile program of
// the same user, which can change Workmate itself.
package admin

import (
	"errors"
	"time"
)

// Version is what the helper and the app speak with each other. An app that needs a
// newer one asks a person to set the helper up again.
const Version = 1

const (
	// RunTime is how long one command may take, and Output how much of what it says
	// is kept, from the end.
	RunTime = 10 * time.Minute
	Output  = 32 << 10
)

var (
	ErrRefused = errors.New("in the prompt of Windows somebody chose No")
	ErrNoAdmin = errors.New("this Windows account has no administrator rights of its own")
	ErrNotSet  = errors.New("the helper is not set up on this computer")
	ErrOld     = errors.New("the helper on this computer is from another version of Workmate, so it has to be set up again")
	ErrSystem  = errors.New("administrator rights are only for Windows")
)

// Task is one command for the helper.
type Task struct {
	Session string `json:"session"`
	Command string `json:"command"`
	Dir     string `json:"dir"`
}

// Line is one command in the log of the helper.
type Line struct {
	Task
	At      time.Time     `json:"at"`
	Took    time.Duration `json:"took,omitempty"`
	Running bool          `json:"running,omitempty"` // it was written down before it began
	Problem string        `json:"problem,omitempty"`
}

// hello is the first line of the helper on each connection.
type hello struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
}

// ask is the one line that the app says back. Body is signed together with the nonce,
// so it counts once.
type ask struct {
	Body []byte `json:"body"`
	Sign []byte `json:"sign"`
}

// body is what an ask is about: a command, or to hold the helper. It works for as long
// as somebody holds it.
type body struct {
	Hold bool  `json:"hold,omitempty"`
	Run  *Task `json:"run,omitempty"`
}

type answer struct {
	Text    string `json:"text"`
	Problem string `json:"problem,omitempty"`
}

// conf is what a person approved at the setup. It stands where only an administrator
// can write.
type conf struct {
	Version int    `json:"version"`
	User    string `json:"user"` // the SID
	App     string `json:"app"`  // the program file that may ask
	Key     []byte `json:"key"`  // the public key of that Workmate
}
