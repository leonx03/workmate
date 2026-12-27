// Command workmate-update replaces the app, the server or both while sessions are
// at work, and puts the old ones back if the new ones do not work. A person
// starts it, never a session. All that it does is in internal/replace.
package main

import (
	"os"

	"github.com/leonx03/workmate/internal/replace"
)

func main() { os.Exit(replace.Main(os.Args[1:], os.Stdin, os.Stdout)) }
