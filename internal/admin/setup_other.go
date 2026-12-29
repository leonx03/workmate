//go:build !windows

package admin

import (
	"context"
	"crypto/ed25519"
)

// Here says whether this system can have the helper.
const Here = false

func Folder() string                                                   { return "" }
func Ready(app string, key ed25519.PublicKey) error                    { return ErrSystem }
func Setup(helper, app string, key ed25519.PublicKey) error            { return ErrSystem }
func Remove(helper string) error                                       { return ErrSystem }
func Log(most int) ([]Line, error)                                     { return nil, nil }
func Start(ctx context.Context, key ed25519.PrivateKey) (*Held, error) { return nil, ErrSystem }

// Held is a helper that runs.
type Held struct{}

func (*Held) Run(ctx context.Context, t Task) (string, error) { return "", ErrSystem }
func (*Held) Done() <-chan struct{}                           { return nil }
func (*Held) Close()                                          {}

// Main is the program of the helper, which does nothing here.
func Main(args []string) int { return 1 }
