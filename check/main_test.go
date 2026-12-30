//go:build check

package check

import (
	"os"
	"testing"

	"github.com/leonx03/workmate/internal/filetest"
)

func TestMain(m *testing.M) {
	// The app updates its agents when it starts, and lets that go on after its own end. In
	// the empty home folder of a test that is a whole new Claude Code.
	os.Setenv("DISABLE_UPDATES", "1")
	os.Exit(filetest.Own(m.Run))
}
