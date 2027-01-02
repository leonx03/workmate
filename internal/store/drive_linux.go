package store

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DriveOf gives the drive that a file or folder is really on, also behind a link. What its name
// puts on the network is not opened.
func DriveOf(path string) (Drive, error) {
	table, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return Drive{}, err
	}
	if !mountOf(string(table), path).disk() {
		return Drive{}, errNoDrive
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return Drive{}, err
	}
	m := mountOf(string(table), path)
	if !m.disk() || takenOut("/sys", m.source) {
		return Drive{}, errNoDrive
	}
	return Drive{Name: m.at, ID: m.id(), at: m.at}, nil
}

func (d Drive) there() bool {
	table, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	m := mountOf(string(table), d.at)
	return m.at == d.at && m.id() == d.ID
}

// mount is a line of /proc/self/mountinfo.
type mount struct{ number, at, kind, source string }

// id is the same for each place where a disk is mounted, also a part of it.
func (m mount) id() string { return m.number + " " + m.source }

// disk reports whether it is on a disk of this computer: not on the network, not in memory and
// not in the computer around this one.
func (m mount) disk() bool {
	return strings.HasPrefix(m.source, "/dev/") || m.kind == "zfs" || m.kind == "overlay"
}

// mountOf finds what a path is on. Of two at one place the last one counts.
func mountOf(table, path string) (on mount) {
	for line := range strings.Lines(table) {
		before, after, ok := strings.Cut(line, " - ")
		was, is := strings.Fields(before), strings.Fields(after)
		if !ok || len(was) < 5 || len(is) < 2 {
			continue
		}
		if at := unescaped(was[4]); len(at) >= len(on.at) && (at == "/" || path == at || strings.HasPrefix(path, at+"/")) {
			on = mount{number: was[2], at: at, kind: is[0], source: unescaped(is[1])}
		}
	}
	return on
}

// unescaped gives back what Linux writes as a number in that table, such as \040 for a space.
func unescaped(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// takenOut reports whether a disk is made to be taken out. A part of a disk does not say it, but
// the disk around it does.
func takenOut(sys, source string) bool {
	if real, err := filepath.EvalSymlinks(source); err == nil {
		source = real
	}
	at, err := filepath.EvalSymlinks(filepath.Join(sys, "class", "block", filepath.Base(source)))
	if err != nil {
		return false
	}
	for _, dir := range []string{at, filepath.Dir(at)} {
		if b, err := os.ReadFile(filepath.Join(dir, "removable")); err == nil {
			return strings.TrimSpace(string(b)) == "1"
		}
	}
	return false
}
