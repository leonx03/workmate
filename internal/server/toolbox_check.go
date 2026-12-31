//go:build check

package server

import "github.com/leonx03/workmate/internal/toolbox"

// ToolsBy lets each server that opens after this, also one inside an app, connect to the services
// of tools in another way. Only a build for the checks has it, and only that one can reach a
// made-up service on this computer. With nil it is the usual way again.
func ToolsBy(way *toolbox.Way) { toolWay = way }
