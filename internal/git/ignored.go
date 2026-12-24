package git

import (
	"context"
	"path/filepath"
)

// OnlyIgnored reports whether git ignores a folder, and holds no file in it.
func OnlyIgnored(ctx context.Context, dir string) bool {
	up, name := filepath.Dir(dir), filepath.Base(dir)
	if _, err := run(ctx, up, "check-ignore", "-q", "--", name+"/"); err != nil {
		return false
	}
	held, err := run(ctx, up, "ls-files", "--", ":(icase,literal)"+name)
	return err == nil && held == ""
}
