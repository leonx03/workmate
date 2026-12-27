package app

import (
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
	out := []string{nameOf(place)}
	if out[0] == "" {
		out[0] = final(place)
		if real, err := filepath.EvalSymlinks(place); err == nil {
			out = append(out, real)
		}
	}
	if !slices.ContainsFunc(out, func(name string) bool { return strings.EqualFold(name, place) }) {
		out = append(out, place)
	}
	return out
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
