// Package memory tells how much memory a computer has left.
package memory

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"strings"
)

// Room is the memory of a computer, in bytes.
type Room struct {
	Free  uint64 // what programs can still get, without swapping
	Total uint64
}

var errUnknown = errors.New("this computer does not say how much memory is free")

// Read reads the format of /proc/meminfo.
func Read(r io.Reader) (Room, error) {
	var m Room
	in := bufio.NewScanner(r)
	for in.Scan() {
		f := strings.Fields(in.Text())
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			m.Total = kb << 10
		case "MemAvailable:":
			m.Free = kb << 10
		}
	}
	if m.Total == 0 || m.Free == 0 {
		return Room{}, errUnknown
	}
	return m, in.Err()
}
