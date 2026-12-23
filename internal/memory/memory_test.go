package memory

import (
	"runtime"
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	m, err := Read(strings.NewReader("MemTotal:       1000 kB\nMemFree:  1 kB\nMemAvailable:    500 kB\n"))
	if err != nil || m.Total != 1000<<10 || m.Free != 500<<10 {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := Read(strings.NewReader("nothing")); err == nil {
		t.Error("nothing counts as memory")
	}
}

func TestNow(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip()
	}
	if m, err := Now(); err != nil || m.Free == 0 || m.Free > m.Total || m.Total < 1<<28 {
		t.Fatalf("%+v %v", m, err)
	}
}
