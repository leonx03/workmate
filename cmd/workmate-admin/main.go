// workmate-admin runs commands with administrator rights for Workmate, on Windows.
package main

import (
	"os"

	"github.com/leonx03/workmate/internal/admin"
)

func main() { os.Exit(admin.Main(os.Args[1:])) }
