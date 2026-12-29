package git

import (
	"context"
	"path/filepath"
	"strings"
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

// Ignores tells which of these paths in a repository or copy git ignores, and does not keep
// all the same.
func Ignores(ctx context.Context, top string, paths []string) (map[string]bool, error) {
	list := strings.Join(paths, "\x00") + "\x00"
	return askIgnored(ctx, top, nil, []byte(list))
}
