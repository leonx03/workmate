package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// madeUpRegistry is a registry in a file of its own. Nothing of it is in that of this computer.
func madeUpRegistry(t *testing.T) registry.Key {
	t.Helper()
	at, err := windows.UTF16PtrFromString(filepath.Join(t.TempDir(), "registry"))
	if err != nil {
		t.Fatal(err)
	}
	var k registry.Key
	load := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegLoadAppKeyW")
	if code, _, _ := load.Call(uintptr(unsafe.Pointer(at)), uintptr(unsafe.Pointer(&k)), registry.ALL_ACCESS, 0, 0); code != 0 {
		t.Fatal(windows.Errno(code))
	}
	t.Cleanup(func() { k.Close() })
	return k
}

func TestTheDisksOfWSL(t *testing.T) {
	k, dir := madeUpRegistry(t), t.TempDir()
	if got := disksIn(k); len(got) != 0 {
		t.Errorf("without WSL: %q", got)
	}
	usual, named := filepath.Join(dir, "usual", "ext4.vhdx"), filepath.Join(dir, "named", "other.vhdx")
	for _, file := range []string{usual, named} {
		folder(t, filepath.Dir(file))
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, values := range map[string]map[string]string{
		"{usual}":    {"BasePath": `\\?\` + filepath.Dir(usual)},
		"{named}":    {"BasePath": filepath.Dir(named), "VhdFileName": "other.vhdx"},
		"{old}":      {"BasePath": folder(t, dir, "old")}, // keeps its files in a folder
		"{no place}": {"DistributionName": "made-up"},
	} {
		one, _, err := registry.CreateKey(k, name, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		for what, is := range values {
			if err := one.SetStringValue(what, is); err != nil {
				t.Error(err)
			}
		}
		one.Close()
	}
	got := disksIn(k)
	slices.Sort(got)
	if want := []string{named, usual}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
