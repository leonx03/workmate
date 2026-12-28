package packed

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"
)

// An app that lacks the holder, or carries another one than the source gives, does not pass.
func TestAnAppCarriesThisHolder(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	some := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(r.Uint32() >> 28) // it packs well, as a program does
		}
		return b
	}
	program, rest := some(200_000), some(300_000)
	pack, err := Pack(program)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Pack(program); err != nil || !bytes.Equal(pack, again) {
		t.Errorf("the same program is packed in two ways: %v", err)
	}
	if got, err := Open(pack); err != nil || !bytes.Equal(got, program) {
		t.Errorf("another program comes out: %v", err)
	}
	if err := Check(slices.Concat(rest, pack, rest), program); err != nil {
		t.Error(err)
	}
	other := slices.Clone(program)
	other[len(other)/2]++
	for name, x := range map[string]struct{ app, program []byte }{
		"without one":              {rest, program},
		"with one from before":     {slices.Concat(rest, pack, rest), other},
		"with a part of it":        {slices.Concat(rest, pack[:len(pack)-1]), program},
		"with one that is changed": {slices.Concat(rest, pack[:9], []byte{pack[9] + 1}, pack[10:]), program},
	} {
		if Check(x.app, x.program) == nil {
			t.Errorf("an app %s passes", name)
		}
	}
	for _, bad := range [][]byte{pack[:len(pack)/2], []byte("no pack at all")} {
		if _, err := Open(bad); err == nil {
			t.Error("a broken pack opens")
		}
	}
}
