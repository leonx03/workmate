//go:build !windows

package desk

import "context"

// StartHands begins to use the mouse and keyboard.
func StartHands(context.Context, Watcher, May) (*Hands, error) { return nil, errSystem }

// Locked is why nobody can use the screen now.
func Locked() error { return errSystem }
