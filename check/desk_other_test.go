//go:build check && !windows

package check

import (
	"testing"

	"github.com/leonx03/workmate/internal/desk"
)

func ownCard(*testing.T, *desk.Driver) {} // DeskDive only runs on Windows

func withHands(*testing.T) {}
