package main

import _ "embed"

// The program file carries the same icon, in icon_windows_*.syso.
//
//go:embed icon.ico
var icon []byte
