// Command workmate-release is for the owner of the project: it shows the draft of a
// release, checks it, asks for a password, signs it and makes it a release. The first
// time it makes the keys. All that it does is in internal/release.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/release"
)

func main() {
	o, err := owner()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	in := int(os.Stdin.Fd())
	before, _ := term.GetState(in)
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		cancel()
		if before != nil {
			term.Restore(in, before) // a password can be half typed
		}
		os.RemoveAll(o.Temp)
		fmt.Println("\nStopped. Start again to see how far it was.")
		os.Exit(1)
	}()
	code := o.Run(ctx, os.Args[1:])
	os.RemoveAll(o.Temp)
	if o.Window && !o.Session() { // a double-click made this window, and it goes with the program
		line("\nPress Enter to close this. ")
	}
	os.Exit(code)
}

func owner() (*release.Owner, error) {
	settings, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &release.Owner{
		Session: agent.InSession,
		Window:  term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())),
		Out:     os.Stdout,
		Line:    line,
		Secret:  secret,
		GH:      release.GitHub,
		Dir:     filepath.Join(settings, "workmate-release"),
		Temp:    filepath.Join(os.TempDir(), "workmate-release-"+rand.Text()),
	}, nil
}

// line reads no further than the end of the line: what comes after it can be a password.
func line(ask string) (string, error) {
	fmt.Print(ask)
	var b strings.Builder
	one := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(one)
		if n == 1 && one[0] == '\n' {
			return strings.TrimSuffix(b.String(), "\r"), nil
		} else if n == 1 {
			b.WriteByte(one[0])
		}
		if errors.Is(err, io.EOF) {
			return "", errors.New("nothing more can be typed here")
		} else if err != nil {
			return "", err
		}
	}
}

func secret(ask string) ([]byte, error) {
	fmt.Print(ask)
	defer fmt.Println()
	return term.ReadPassword(int(os.Stdin.Fd()))
}
