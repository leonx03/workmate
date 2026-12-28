//go:build windows

// Workmate-holder keeps the agents of this computer going while Workmate is replaced. The
// app starts it. What it does and does not do is in internal/holder.
package main

import (
	"os"

	"github.com/leonx03/workmate/internal/holder"
)

func main() { os.Exit(holder.Main(os.Args[1:], os.Stdout)) }
