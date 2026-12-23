package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

// The program file for Windows must carry the icon as it is now: Wails looks
// for number 3, and the linker takes the file by its name.
func TestTheProgramFileCarriesTheIcon(t *testing.T) {
	ico, err := os.ReadFile("icon.ico")
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		res, err := os.ReadFile("icon_windows_" + arch + ".syso")
		if err != nil {
			t.Fatal(err)
		}
		for i := range int(binary.LittleEndian.Uint16(ico[4:])) {
			e := ico[6+16*i:]
			size, from := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
			if !bytes.Contains(res, ico[from:from+size]) {
				t.Errorf("%s: the icon of %d pixels is not in it; see icon.js", arch, e[0])
			}
		}
	}
}
