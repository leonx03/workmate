//go:build !windows

package app

import "errors"

func pinned(string, [32]byte) (func(), error) { return nil, errors.ErrUnsupported }
