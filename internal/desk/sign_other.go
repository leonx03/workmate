//go:build !windows

package desk

// Sign is a line of text on the screen.
type Sign struct{}

// NewSign makes one, that shows once it has something to say.
func NewSign() (*Sign, error) { return nil, errSystem }

// Say changes the text.
func (*Sign) Say(string) {}

// Close takes it away.
func (*Sign) Close() {}
