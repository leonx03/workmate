package filetest

import "runtime/debug"

// NoGC is for a program of a test that waits for its standard input while it also does
// something else, such as a made-up agent. It calls this before it reads.
//
// In Go 1.27 a collection of garbage that begins just when a read does can wait for that
// read, and everything else in the program waits for the collection. If the test first
// wants to see what the program does, nothing more comes to read, and both wait for ever.
// Go repaired this after 1.27, in stopTheWorldWithSema. Until we have that, a program that
// does so little can keep its garbage.
func NoGC() { debug.SetGCPercent(-1) }
