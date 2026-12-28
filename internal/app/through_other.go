//go:build !windows

package app

import "errors"

func pinned(string, [32]byte) (string, func(), error) { return "", nil, errors.ErrUnsupported }
