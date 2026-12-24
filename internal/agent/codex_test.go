package agent

import (
	"slices"
	"strings"
	"testing"
)

// TestCodexTrustsNoFolder: a name that is in its settings twice makes Codex stop.
func TestCodexTrustsNoFolder(t *testing.T) {
	const untrusted = `={trust_level="untrusted"}`
	for name, x := range map[string]struct {
		j    Job
		want string
	}{
		"a folder without git":      {Job{Folder: "/home/me/shop"}, `projects={"/home/me/shop"` + untrusted + `}`},
		"linked to itself":          {Job{Folder: "/home/me/shop", Linked: "/home/me/shop"}, `projects={"/home/me/shop"` + untrusted + `}`},
		"a copy of a linked folder": {Job{Folder: "/copies/1", Linked: "/home/me/shop"}, `projects={"/copies/1"` + untrusted + `,"/home/me/shop"` + untrusted + `}`},
		"on Windows":                {Job{Folder: `C:\my "shop"`, Linked: `C:\my "shop"`}, `projects={"C:\\my \"shop\""` + untrusted + `}`},
		"no folder":                 {Job{}, `projects={}`},
	} {
		args := codexArgs(x.j)
		i := slices.IndexFunc(args, func(s string) bool { return strings.HasPrefix(s, "projects=") })
		if i < 1 || args[i-1] != "-c" || args[i] != x.want {
			t.Errorf("%s: %q, want %s", name, args, x.want)
		}
	}
}
