package server

import (
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
)

// The app can say that the disk is full, and does not only see a number.
func TestAFullDiskIsSaid(t *testing.T) {
	for _, x := range []struct {
		err  error
		want int
	}{
		{&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, 507},
		{errors.Join(errStorage, syscall.ENOSPC), 507},
		{errStorage, 500},
	} {
		w := httptest.NewRecorder()
		fail(w, x.err)
		if w.Code != x.want || strings.Contains(w.Body.String(), "full") != (x.want == 507) {
			t.Errorf("%v: %d %s", x.err, w.Code, w.Body)
		}
	}
}
