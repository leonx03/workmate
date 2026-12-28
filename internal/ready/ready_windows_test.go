package ready

import (
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/store"
)

// Without this the button would go away for a moment, and a press would hear that the
// version is not ready any more.
func TestItIsReadPastAFileInUse(t *testing.T) {
	was := moment
	moment = time.Minute
	defer func() { moment = was }()
	dir := t.TempDir()
	if err := (Offer{ID: "a", App: File{Path: "a"}, New: File{"b", "c"}, Program: File{"d", "e"}}).Write(dir); err != nil {
		t.Fatal(err)
	}
	went := filepath.Join(dir, "replace.json")
	if err := store.WriteFile(went, []byte(`{"offer":"a","left":"the old app"}`)); err != nil {
		t.Fatal(err)
	}
	for path, reads := range map[string]func() bool{
		Path(dir): func() bool { x, err := Read(dir); return err == nil && x != nil },
		went:      func() bool { return Last(dir).Left != "" },
	} {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(100*time.Millisecond, func() { windows.CloseHandle(h) })
		if !reads() {
			t.Errorf("%s was in use for a moment, and counts as not there", filepath.Base(path))
		}
	}
}
