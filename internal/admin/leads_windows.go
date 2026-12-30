package admin

import "os"

// Leads is leads, for another program that the app looks at and then starts. The error is
// about the helper, so who asks gives one of its own.
func Leads(path string, held *os.File) error { return leads(path, held) }
