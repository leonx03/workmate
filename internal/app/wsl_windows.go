package app

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// wslDisks gives the files in which WSL keeps the Linuxes of this user. It reads only what is
// noted about them, so it starts no WSL and no Docker.
func wslDisks() []string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Lxss`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	return disksIn(k)
}

func disksIn(k registry.Key) (out []string) {
	names, _ := k.ReadSubKeyNames(-1)
	for _, name := range names {
		one, err := registry.OpenKey(k, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		dir, _, _ := one.GetStringValue("BasePath")
		file, _, _ := one.GetStringValue("VhdFileName")
		one.Close()
		path := filepath.Join(strings.TrimPrefix(dir, `\\?\`), cmp.Or(file, "ext4.vhdx"))
		if st, err := os.Stat(path); dir != "" && err == nil && !st.IsDir() { // an old one has no such file
			out = append(out, path)
		}
	}
	return out
}
