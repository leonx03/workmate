package main

import (
	"embed"
	"path"

	"github.com/leonx03/workmate/internal/packed"
)

//go:generate go run ../../internal/packed/make

// In here is the program that holds agents, if go generate ran before the build.
//
//go:embed holder
var holderFiles embed.FS

// holder gives that program, packed, or nothing if this build has none.
func holder() []byte {
	b, _ := holderFiles.ReadFile("holder/" + path.Base(packed.File))
	return b
}
