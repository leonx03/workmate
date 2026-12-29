package seal

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHere(t *testing.T) {
	file := filepath.Join(t.TempDir(), "user")
	h, err := NewHere(file)
	if err != nil {
		t.Fatal(err)
	}
	one, err := h.Lock([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	two, _ := h.Lock([]byte(secret))
	if bytes.Contains(one, []byte(secret)) || bytes.Equal(one, two) {
		t.Errorf("it shows something: %q", one)
	}
	again, err := OpenHere(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Open(one); err != nil || string(got) != secret {
		t.Errorf("%q, %v", got, err)
	}
	for _, other := range [][]byte{nil, {}, {1}, []byte(secret), one[:len(one)-1], append([]byte{2}, one[1:]...)} {
		if got, err := again.Open(other); err == nil || got != nil {
			t.Errorf("%q gives %q", other, got)
		}
	}
	if Can != (runtime.GOOS == "windows") {
		t.Error("only the sign-in of Windows is enough for a vault")
	}
	if list, _ := os.ReadDir(filepath.Dir(file)); Can && len(list) > 0 {
		t.Error("Windows needs no file")
	}
}
