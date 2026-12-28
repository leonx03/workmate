// Make builds the program that holds agents and packs it, for the app that is built after
// that. People and the checks do it in one way:
//
//	go generate ./cmd/workmate
//
// With the file of an app behind it, it makes nothing, and looks whether that app carries
// what the source gives:
//
//	go run ./internal/packed/make bin/workmate.exe
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/leonx03/workmate/internal/packed"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	out, err := exec.Command("go", "env", "GOMOD").Output() // go generate runs in the folder of the app
	if err != nil {
		return err
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	program, err := packed.Build(root)
	if err != nil {
		return err
	}
	if len(args) > 0 {
		app, err := os.ReadFile(args[0])
		if err == nil {
			err = packed.Check(app, program)
		}
		if err == nil {
			fmt.Printf("%s carries the program that holds agents, as the source gives it\n", args[0])
		}
		return err
	}
	pack, err := packed.Pack(program)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(packed.File)), pack, 0o600); err != nil {
		return err
	}
	fmt.Printf("the program that holds agents: %d bytes, %d packed\n", len(program), len(pack))
	return nil
}
