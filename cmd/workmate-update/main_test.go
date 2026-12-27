package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("RUN_THE_PROGRAM") != "" {
		main()
	}
	os.Exit(m.Run())
}

// The rest is tested in internal/replace. Without words it does nothing but say how
// it is used, with the code for that.
func TestSaysHowItIsUsed(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), self)
	c.Env = append(os.Environ(), "RUN_THE_PROGRAM=1")
	out, err := c.Output()
	var code *exec.ExitError
	if !errors.As(err, &code) || code.ExitCode() != 2 || !strings.Contains(string(out), "-replace") {
		t.Errorf("%v\n%s", err, out)
	}
}
