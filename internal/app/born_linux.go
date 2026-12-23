package app

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// born tells when a process began, so that its number cannot be taken for that
// of a later one. It is 0 if the process is not there.
func born(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// The name is between brackets and can hold anything.
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(f) < 20 || f[0] == "Z" {
		return 0
	}
	n, _ := strconv.ParseInt(f[19], 10, 64)
	return n
}
