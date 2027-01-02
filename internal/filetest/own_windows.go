package filetest

import "os"

// own is always so: on Windows each person has a folder for temporary files that others cannot
// write to.
func own(os.FileInfo) bool { return true }
