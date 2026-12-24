//go:build !windows

package desk

import "os/exec"

// Here says whether this system has a desktop that can be used.
const Here = false

func Programs() ([]Program, error)    { return nil, errSystem }
func Front() (Window, error)          { return Window{}, errSystem }
func At(x, y int) (Window, error)     { return Window{}, errSystem }
func Raise(p Program) (Window, error) { return Window{}, errSystem }
func resident() bool                  { return false }
func quiet(*exec.Cmd)                 {}
func tie(*exec.Cmd) (func(), error)   { return func() {}, nil }
