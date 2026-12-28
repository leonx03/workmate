//go:build !windows

package main

func holder() []byte { return nil } // only Windows has it
