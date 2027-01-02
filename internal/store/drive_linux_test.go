package store

import (
	"os"
	"path/filepath"
	"testing"
)

const madeUpMounts = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw
23 22 0:5 / /dev rw - devtmpfs udev rw
24 22 0:30 / /tmp rw - tmpfs tmpfs rw
25 22 8:17 / /data rw - ext4 /dev/sdb1 rw
26 25 8:17 /part /srv/part rw - ext4 /dev/sdb1 rw
27 22 0:40 / /data/team rw - nfs4 files:/team rw
28 22 8:33 / /with\040space rw master:2 - ext4 /dev/sdc1 rw
29 22 8:49 / /twice rw - ext4 /dev/sdd1 rw
30 29 8:65 / /twice rw - ext4 /dev/sde1 rw
31 22 0:50 / /pool rw - zfs tank/home rw
32 22 0:60 / /windows rw - 9p C:\134 rw
a line that says nothing
`

func TestWhatAPathIsOn(t *testing.T) {
	for path, want := range map[string]struct {
		at, id string
		disk   bool
	}{
		"/home/me/shop":   {"/", "8:2 /dev/sda2", true},
		"/database":       {"/", "8:2 /dev/sda2", true}, // not in /data
		"/data":           {"/data", "8:17 /dev/sdb1", true},
		"/srv/part/x":     {"/srv/part", "8:17 /dev/sdb1", true}, // the same disk
		"/with space/x":   {"/with space", "8:33 /dev/sdc1", true},
		"/twice/x":        {"/twice", "8:65 /dev/sde1", true},
		"/pool/x":         {"/pool", "0:50 tank/home", true},
		"/tmp/x":          {"/tmp", "0:30 tmpfs", false},
		"/data/team/shop": {"/data/team", "0:40 files:/team", false},
		"/windows/shop":   {"/windows", `0:60 C:\`, false},
	} {
		if m := mountOf(madeUpMounts, path); m.at != want.at || m.id() != want.id || m.disk() != want.disk {
			t.Errorf("%s: %+v, a disk: %v", path, m, m.disk())
		}
	}
	if m := mountOf("", "/x"); m.disk() {
		t.Errorf("without a table: %+v", m)
	}
}

func TestADriveThatCanBeTakenOut(t *testing.T) {
	sys := t.TempDir()
	for disk, says := range map[string]string{"sda": "0\n", "sdb": "1\n"} {
		part := filepath.Join(sys, "devices", disk, disk+"1")
		if err := os.MkdirAll(part, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(part), "removable"), []byte(says), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(sys, "class", "block"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, at := range []string{part, filepath.Dir(part)} {
			if err := os.Symlink(at, filepath.Join(sys, "class", "block", filepath.Base(at))); err != nil {
				t.Fatal(err)
			}
		}
	}
	for source, want := range map[string]bool{"/made-up/sda": false, "/made-up/sda1": false, "/made-up/sdb": true, "/made-up/sdb1": true, "tank/home": false} {
		if got := takenOut(sys, source); got != want {
			t.Errorf("%s: %v", source, got)
		}
	}
}
