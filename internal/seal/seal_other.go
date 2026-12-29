//go:build !windows

package seal

// Can says whether this system has a way to do it.
const Can = false

func lock([]byte) ([]byte, error) { return nil, ErrNone }
func open([]byte) ([]byte, error) { return nil, ErrNone }
