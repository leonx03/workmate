package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

// The rest is tested in internal/release. In a session the program ends before it asks,
// reads or makes anything, whatever else is so.
func TestASessionCannotStartThis(t *testing.T) {
	t.Setenv("WORKMATE_AGENT", "test")
	o, err := owner()
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	o.Out, o.Window = &said, true
	o.Dir, o.Temp = t.TempDir(), t.TempDir()
	o.Line = func(string) (string, error) { t.Error("it asks something"); return "", errors.New("no") }
	o.Secret = func(string) ([]byte, error) { t.Error("it asks a password"); return nil, errors.New("no") }
	if code := o.Run(t.Context(), nil); code != 2 || !strings.Contains(said.String(), "a session started this") {
		t.Errorf("%d: %s", code, &said)
	}
	if all, err := os.ReadDir(o.Dir); err != nil || len(all) != 0 {
		t.Errorf("it made %v, %v", all, err)
	}
}
