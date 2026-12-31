//go:build !windows

package desk

// Listen begins to notice a person.
func Listen() (*Person, error) { return nil, errSystem }
