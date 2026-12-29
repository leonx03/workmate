package packed

import (
	"bytes"
	"testing"
)

// A program of a release can be larger than the one that holds agents. Its pack is opened
// up to the size that is known of it, and never without one.
func TestOpensUpToASize(t *testing.T) {
	large := make([]byte, most+5)
	large[most] = 1
	pack, err := Pack(large)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := OpenTo(pack, int64(len(large))); err != nil || !bytes.Equal(b, large) {
		t.Errorf("its own size: %d bytes, %v", len(b), err)
	}
	for _, size := range []int64{int64(len(large)) - 1, 1000, 1, 0, -1} {
		if b, err := OpenTo(pack, size); err == nil {
			t.Errorf("up to %d: got %d bytes", size, len(b))
		}
	}
	for _, n := range []int{1, 1024, least, least + 1} {
		pack, err := Pack(large[:n])
		if err != nil {
			t.Fatal(err)
		}
		if b, err := OpenTo(pack, int64(n)); err != nil || len(b) != n {
			t.Errorf("one of %d: %d bytes, %v", n, len(b), err)
		}
		if b, err := OpenTo(pack, int64(n)-1); err == nil {
			t.Errorf("one of %d, up to one less: %d bytes", n, len(b))
		}
	}
	if _, err := Open(pack); err == nil {
		t.Error("a program that holds agents can be that large")
	}
	if b, err := OpenTo(pack[:len(pack)-1], int64(len(large))); err == nil {
		t.Errorf("a pack that is cut off gave %d bytes", len(b))
	}
}
