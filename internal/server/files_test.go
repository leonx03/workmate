package server

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// Shared files go to the other name of their folder, and none of them is lost by it.
func TestSharedFilesGoAlong(t *testing.T) {
	dir := t.TempDir()
	f, err := openFiles(dir, 1000)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{} // by ID
	put := func(folder, name string) {
		t.Helper()
		x, err := f.put(wire.File{Folder: folder, Name: name}, true, strings.NewReader(folder+" "+name))
		if err != nil {
			t.Fatal(err)
		}
		texts[x.ID] = folder + " " + name
	}
	put("shop", "a.txt")
	put("shopping", "a.txt")
	put("store", "A.TXT")
	put("store", "a (2).txt")
	put("shop/deep", "b")
	put("store/deep", "c")
	put("shop", "a (2).txt")

	look := func(when string, want ...string) {
		t.Helper()
		again, err := openFiles(dir, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for where, x := range map[string]*files{"now": f, "after a restart": again} {
			got, list := map[string]bool{}, x.all()
			for _, y := range list {
				got[y.Folder+" "+y.Name] = true
				in, err := os.Open(filepath.Join(dir, y.ID))
				if err != nil {
					t.Errorf("%s, %s: %+v %v", when, where, y, err)
					continue
				}
				b, _ := io.ReadAll(in)
				in.Close()
				if string(b) != texts[y.ID] {
					t.Errorf("%s, %s: %+v has %q", when, where, y, b)
				}
			}
			is := map[string]bool{}
			for _, y := range want {
				is[y] = true
			}
			if len(list) != len(texts) || !maps.Equal(got, is) {
				t.Errorf("%s, %s: %v, want %v", when, where, got, want)
			}
		}
	}
	went := []string{"store a (3).txt", "shopping a.txt", "store A.TXT", "store a (2).txt", "store/deep b", "store/deep c", "store a (2) (2).txt"}
	for _, when := range []string{"once", "twice the same"} {
		if err := f.move("shop", "store", nil); err != nil {
			t.Fatal(err)
		}
		look(when, went...)
	}
}
