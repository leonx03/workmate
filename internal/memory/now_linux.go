package memory

import "os"

// Now looks at this computer.
func Now() (Room, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return Room{}, err
	}
	defer f.Close()
	return Read(f)
}
