// Workmate-keeper changes one key at a service, and is the only part of Workmate that
// ever has it. What it does and does not do is in internal/keeper.
package main

import (
	"os"

	"github.com/leonx03/workmate/internal/keeper"
)

func main() { os.Exit(keeper.Main(os.Args[1:], os.Stdin, os.Stdout)) }
