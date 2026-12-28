package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

// The handler for updates knows nothing of devices, so an app with the server inside
// gives nobody a way to let one in.
func TestOnlyUpdates(t *testing.T) {
	d := newNet(t)
	h := d.srv.UpdateHandler()
	ask := func(method, path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}
	if code := ask("GET", "/update"); code != http.StatusOK {
		t.Fatalf("an update: %d", code)
	}
	for _, path := range []string{"/", "/devices", "/devices/x", "/api/me", "/api/devices", "/api/live", "/api/sessions", "/update/devices", "/update/../devices"} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if code := ask(method, path); code != http.StatusNotFound && !(strings.Contains(path, "..") && code/100 == 3) {
				t.Errorf("%s %s: %d", method, path, code)
			}
		}
	}
}

func TestTheSocketOfUpdates(t *testing.T) {
	dir, err := os.MkdirTemp("", "wm") // the path of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	os.WriteFile(AdminSocket(dir), []byte("from a crash"), 0o666)
	ln, err := ListenAdmin(dir)
	if err != nil {
		t.Fatal(err)
	}
	if i, err := os.Lstat(AdminSocket(dir)); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", i, err)
	}
	ln.Close()
	if _, err := os.Lstat(AdminSocket(dir)); err == nil {
		t.Error("its file stays behind")
	}
}
