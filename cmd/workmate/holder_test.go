package main

import (
	"os"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/packed"
)

// The checks and the README make the holder and then the app that carries it, in one way. The
// checks look at that app before anybody can take it from there.
func TestTheHolderIsBuiltFirst(t *testing.T) {
	const makes, builds = "go generate ./cmd/workmate", "CGO_ENABLED=0"
	in := func(name string) string {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r", "")
	}
	order := func(name, text string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			_, after, ok := strings.Cut(text, part)
			if !ok {
				t.Errorf("%s has no %q, or not in this order: %q", name, part, parts)
				return
			}
			text = after
		}
	}
	checks, script, readme := in(".github/workflows/build.yml"), in("check/build.sh"), in("README.md")
	order("the README", readme, "| Windows, in PowerShell | `"+makes+"; $env:"+builds+"; go build ")
	_, windows, _ := strings.Cut(checks, "\n  windows-build:\n")
	order("the script", script, "\nwindows)\n", "\n  "+makes+"\n  "+builds+" go build ", `-o "$out/workmate.exe" ./cmd/workmate`,
		"\n  go run ./internal/packed/make \"$out/workmate.exe\"\n", "\n  ;;\n")
	order("the build for Windows", windows, "\n          sh check/build.sh windows\n          "+carries+"=1 go test ", "-run '^TestTheHolderInThisBuild$' -v ./cmd/workmate\n", "actions/upload-artifact")
	if n := strings.Count(checks+script+in(".github/workflows/release.yml"), makes); n != 1 {
		t.Errorf("the checks make the holder in %d places", n)
	}
}

// carries is set where the holder was made just before, so this build has to have it.
const carries = "WORKMATE_TEST_PACKED"

// What this build carries is a whole holder, or nothing.
func TestTheHolderInThisBuild(t *testing.T) {
	b := holder()
	if len(b) == 0 && os.Getenv(carries) != "" {
		t.Fatal("this build carries no holder, and it was made")
	}
	if len(b) == 0 {
		t.Log("this build carries no holder")
		return
	}
	program, err := packed.Open(b)
	if err != nil || !strings.HasPrefix(string(program), "MZ") {
		t.Errorf("it carries %d bytes that are no program: %v", len(program), err)
	}
}
