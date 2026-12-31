//go:build check

package agent

// InBoxes gives the agents of a kind of account more environment in the sandbox, for the checks.
// Claude Code finds the made-up model by that, because for its own accounts it takes no address.
func InBoxes(kind string, env ...string) { boxMore = map[string][]string{kind: env} }
