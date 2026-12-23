//go:build !linux && !windows

package memory

// Now looks at this computer.
func Now() (Room, error) { return Room{}, errUnknown }
