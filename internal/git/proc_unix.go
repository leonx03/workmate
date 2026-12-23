//go:build !windows

package git

import "os/exec"

func quiet(*exec.Cmd) {}
