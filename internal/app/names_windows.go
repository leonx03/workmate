package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

// names are those of a place that stays closed: the real one, and the one it is
// looked for, which can be a link that a person put there after moving it. Some
// disks and shares do not say the real one. Then it is what following the links
// gives, as that is how a path there is found too.
func names(place string) []string {
	out := allNames(place)
	if nameOf(place) == "" {
		if real, err := filepath.EvalSymlinks(place); err == nil {
			out = with(out, real)
		}
	}
	return out
}

// allNames gives the names of a path to compare with what is closed, the best one
// first: that of Windows, what its links say if Windows gives none, the path
// itself, and where each of these is on a disk of this computer.
func allNames(path string) []string { return namesTo(path, 3) }

func namesTo(path string, deep int) (out []string) {
	if name := nameOf(path); name != "" {
		out = append(out, name)
	} else {
		out = with(out, final(path))
		if nameless(path) {
			out = with(out, followed(path))
		}
	}
	out = with(out, path)
	if deep == 0 { // links and shares that lead to each other
		return out
	}
	for _, name := range slices.Clone(out) {
		if s, ok := shareOf(name); ok {
			places, _ := s.here()
			for _, p := range places {
				out = with(out, namesTo(p, deep-1)...)
			}
		}
	}
	return out
}

func with(list []string, more ...string) []string {
	for _, name := range more {
		if !slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, name) }) {
			list = append(list, name)
		}
	}
	return list
}

// away reports whether a path is on the network, by its text or by its drive.
func away(path string) bool {
	_, ok := shareOf(path)
	return ok || driveOf(filepath.VolumeName(path)+`\`) == windows.DRIVE_REMOTE
}

// nameless reports whether something on the way is there, but Windows gives no name
// for it. What is still to be made has none either, nor has a link that leads
// nowhere, and that says nothing.
func nameless(path string) bool {
	for at := path; !away(at) && nameOf(at) == ""; at = filepath.Dir(at) {
		if _, err := os.Stat(at); !errors.Is(err, os.ErrNotExist) {
			return true
		}
		if at == filepath.Dir(at) {
			break
		}
	}
	return false
}

// followed reads the links on the way of a path itself, junctions too. It does not
// look at what is on the network.
func followed(path string) string {
	for range 64 { // links can go round
		next := ""
		at := filepath.VolumeName(path) + `\`
		if len(at) < 2 || away(path) {
			return path
		}
		parts := strings.FieldsFunc(path[len(at)-1:], func(r rune) bool { return r == '\\' || r == '/' })
		for i, part := range parts {
			at = filepath.Join(at, part)
			st, err := os.Lstat(at)
			if err != nil {
				break // the rest is still to be made
			}
			if !linked(st.Mode()) {
				continue
			}
			to, err := os.Readlink(at)
			if err != nil {
				continue // not a link after all
			}
			if strings.HasPrefix(to, `\`) && !strings.HasPrefix(to, `\\`) {
				to = filepath.VolumeName(at) + to
			} else if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(at), to)
			}
			next = filepath.Join(append([]string{to}, parts[i+1:]...)...)
			break
		}
		if next == "" {
			if real, err := filepath.EvalSymlinks(path); err == nil { // the names on the disk
				return real
			}
			return path
		}
		path = next
	}
	return path
}

// final is the name that Windows itself gives a path: through each junction and
// symbolic link on the way, also to another disk. EvalSymlinks does not follow a
// junction. It is only for comparing with what is closed; the rights of folders go
// by the names that a person sees. Of what is not there, or does not say its name,
// it is that of the nearest folder around it, with the rest behind it.
func final(path string) string {
	rest := ""
	for at := path; ; {
		if name := nameOf(at); name != "" {
			return filepath.Join(name, rest)
		}
		up := filepath.Dir(at)
		if up == at {
			return path
		}
		rest, at = filepath.Join(filepath.Base(at), rest), up
	}
}

// nameOf asks Windows for the name of something, or gives nothing. It opens it
// without the right to read what is in it. A test puts another one in its place.
var nameOf = func(path string) string {
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(in, 0, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	b := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &b[0], uint32(len(b)), 0)
	if err == nil && int(n) > len(b) { // the length that it needs
		b = make([]uint16, n)
		n, err = windows.GetFinalPathNameByHandle(h, &b[0], n, 0)
	}
	if err != nil || int(n) > len(b) {
		return ""
	}
	name := windows.UTF16ToString(b[:n])
	if share, ok := strings.CutPrefix(name, `\\?\UNC\`); ok {
		return `\\` + share
	}
	return strings.TrimPrefix(name, `\\?\`)
}
