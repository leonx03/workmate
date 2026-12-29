package app

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// names are those of a place that stays closed: the real one, and the one it is
// looked for, which can be a link that a person put there after moving it. Some
// disks and shares do not say the real one. Then it is what following the links
// gives, as that is how a path there is found too.
func names(place string) []string {
	out := ownNames(place)
	if nameOf(place) == "" {
		if real, err := filepath.EvalSymlinks(place); err == nil {
			out = with(out, real)
		}
	}
	return out
}

// allNames gives the names of a path to compare with what is closed: see leads.
func allNames(path string) []string {
	out, _ := leads(path, 3)
	return out
}

// ownNames is allNames for a place that the user chose, and no agent. Such a place is
// on another computer only if its text says so, and that saves a look at each link.
func ownNames(path string) []string {
	places := ordinary(path)
	out, _ := leadsFrom(path, 3, len(places) == 0 || theirs(places[0]))
	return out
}

func theirs(path string) bool {
	s, ok := shareOf(path)
	return ok && !s.linux() && !mine(s.host)
}

// leads finds the names of a path, the best one first: that of Windows, what the app
// itself makes of it if Windows gives none, the path as it is, and where each of
// these is on a disk of this computer. It is sure if one of these surely says
// where the path leads.
func leads(path string, deep int) (out []string, sure bool) {
	_, away := elsewhere(path)
	return leadsFrom(path, deep, away)
}

// leadsFrom is leads. What is on another computer is not opened for this.
func leadsFrom(path string, deep int, away bool) (out []string, sure bool) {
	sure = !away
	// Windows names no stream that is still to be made, but it does name its file.
	for _, p := range with([]string{path}, tidy(strings.ReplaceAll(path, "/", `\`))) {
		if sure {
			var name string
			name, sure = final(p)
			out = with(out, name)
		}
	}
	if !sure {
		places := ordinary(path)
		sure = len(places) > 0
		for _, p := range places {
			to, ok := followed(p)
			sure = sure && ok
			out = with(out, to)
			out = with(out, ordinary(to)...)
		}
		out = with(out, places...)
	}
	out = with(out, path)
	for _, name := range slices.Clone(out) {
		out = with(out, tidy(name))
	}
	for _, name := range slices.Clone(out) {
		s, ok := shareOf(name)
		if !ok {
			continue
		}
		places, not := s.here()
		if not || deep == 0 && len(places) > 0 { // links and shares that lead to each other
			sure = false
			continue
		}
		for _, p := range places {
			more, ok := leads(p, deep-1)
			sure = sure && ok
			out = with(out, more...)
		}
	}
	return out, sure
}

// tidy leaves out what Windows does not count as the name of a file: a stream of
// it, and points and spaces at the end.
func tidy(path string) string {
	disk := filepath.VolumeName(path)
	parts := strings.Split(path[len(disk):], `\`)
	for i, part := range parts {
		part, _, _ = strings.Cut(part, ":")
		if short := strings.TrimRight(part, ". "); short != "" {
			part = short
		}
		parts[i] = part
	}
	return disk + strings.Join(parts, `\`)
}

// away reports whether a path is on the network, by its text or by its drive.
func away(path string) bool {
	_, ok := shareOf(path)
	return ok || driveOf(filepath.VolumeName(path)+`\`) == windows.DRIVE_REMOTE
}

// ordinary writes a path as one with the letter of a drive, or as one on a share,
// without a look at what is there. It gives each way that it knows, and nothing if
// the path has none. With a letter comes what that stands for, as two can stand for
// the same disk.
func ordinary(path string) []string { return ways(path, 8) }

// ways is ordinary with a limit, as letters can stand for each other. If it is not
// known where a letter leads, the path with that letter is no answer either.
func ways(path string, deep int) []string {
	if deep == 0 {
		return nil
	}
	p := stepped(path)
	if s, ok := shareOf(p); ok {
		return []string{`\\` + strings.Join(append([]string{s.host, s.name}, s.rest...), `\`)}
	}
	for _, device := range devices {
		if rest, ok := strings.CutPrefix(p, device); ok {
			if p = allOf.ReplaceAllLiteralString(rest, ""); len(p) > 4 && strings.EqualFold(p[:4], `UNC\`) {
				return []string{`\` + p[3:]}
			}
			break
		}
	}
	if volume, rest, _ := strings.Cut(p, `\`); len(volume) > 7 && strings.EqualFold(volume[:7], "Volume{") {
		out := []string{}
		for _, at := range foldersOf(volume) {
			out = with(out, ways(filepath.Join(at, rest), deep-1)...)
		}
		return out
	}
	if len(p) < 2 || !letter(p[:1]) || p[1] != ':' || len(p) > 2 && p[2] != '\\' {
		return nil
	}
	p = filepath.Clean(p[:2] + `\` + p[2:])
	device := deviceOf(p[:2])
	if to, ok := strings.CutPrefix(device, `\??\`); ok { // a letter for a folder
		if strings.EqualFold(to[:min(2, len(to))], p[:2]) {
			return nil
		}
		out := ways(`\\?\`+strings.TrimSuffix(to, `\`)+p[2:], deep-1)
		if len(out) == 0 {
			return nil
		}
		return with(out, p)
	}
	if driveOf(p[:3]) == windows.DRIVE_REMOTE {
		m := mapped.FindStringSubmatch(device)
		if m == nil {
			return nil
		}
		return []string{`\` + strings.TrimSuffix(m[1], `\`) + p[2:], p}
	}
	if device == "" {
		return []string{p}
	}
	return []string{p, device + p[2:]}
}

// devices are what can stand before the name of a device.
var devices = []string{`\\?\`, `\\.\`, `\??\`}

// stepped takes the steps up out of a path that begins with a device, as Windows does:
// they can lead out of the drive or the share that stands first.
func stepped(name string) string {
	p := strings.ReplaceAll(name, "/", `\`)
	for _, device := range devices {
		if rest, ok := strings.CutPrefix(p, device); ok && strings.Contains(rest, `\..`) {
			return device + strings.ReplaceAll(path.Clean(strings.ReplaceAll(rest, `\`, "/")), "/", `\`)
		}
	}
	return p
}

// allOf are longer names for where the letters of drives are.
var allOf = regexp.MustCompile(`(?i)^(?:global\\|globalroot\\(?:global\?\?|\?\?|dosdevices)\\)+`)

// mapped finds the share in what a letter for it stands for.
var mapped = regexp.MustCompile(`(?i)^\\Device\\(?:[^\\]+\\)*;?[a-z]:[0-9a-f]*(\\[^\\]+\\[^\\]+.*)$`)

// deviceOf gives what the letter of a drive stands for, or nothing. A test puts
// another one in its place, as for some others here.
var deviceOf = func(drive string) string {
	in, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return ""
	}
	b := make([]uint16, 1024)
	if n, err := windows.QueryDosDevice(in, &b[0], uint32(len(b))); err != nil || n == 0 {
		return ""
	}
	return windows.UTF16ToString(b)
}

// foldersOf gives where a volume can be found.
func foldersOf(volume string) []string {
	in, err := windows.UTF16PtrFromString(`\\?\` + volume + `\`)
	if err != nil {
		return nil
	}
	b, n := make([]uint16, 1024), uint32(0)
	if windows.GetVolumePathNamesForVolumeName(in, &b[0], uint32(len(b)), &n) != nil || int(n) > len(b) {
		return nil
	}
	return strings.FieldsFunc(string(utf16.Decode(b[:n])), func(r rune) bool { return r == 0 })
}

// followed reads the links on the way of an ordinary path itself, junctions too. It
// does not look at what is on the network. It is not sure if it cannot read one, or
// if something is there of which it does not find the name on the disk.
func followed(path string) (to string, sure bool) {
	path, sure = walked(path)
	if !sure || path[1] != ':' || away(path) {
		return path, sure
	}
	if real, err := realPath(path); err == nil { // the names on the disk
		return real, true
	}
	_, err := os.Lstat(path)
	return path, errors.Is(err, os.ErrNotExist)
}

// elsewhere says whether a path leads to another computer, and to what there. It asks
// nothing of that computer: it reads the text, the links on the disks here, and what
// Windows knows of letters and shares. A Linux on this computer is not another one.
func elsewhere(path string) (to string, yes bool) { return leadsAway(path, 3) }

func leadsAway(path string, deep int) (to string, yes bool) {
	places := ordinary(path)
	if len(places) == 0 {
		return filepath.Clean(path), onNet(path)
	}
	at, _ := walked(places[0])
	if at != places[0] && at != tidy(places[0]) { // by way of a link
		path = at
		if places = ordinary(at); len(places) == 0 {
			return at, onNet(at)
		}
	}
	s, ok := shareOf(places[0])
	if !ok || s.linux() || deep == 0 {
		return filepath.Clean(path), false
	}
	if !mine(s.host) {
		return filepath.Clean(path), true
	}
	in, _ := s.here()
	for _, p := range in {
		if to, yes := leadsAway(p, deep-1); yes {
			return to, true
		}
	}
	return filepath.Clean(path), false
}

// onNet reports whether something without an ordinary name is on the network. A device
// that is not known to be a disk of this computer counts as that.
func onNet(path string) bool {
	p, device := stepped(path), false
	for _, x := range devices {
		if rest, ok := strings.CutPrefix(p, x); ok {
			p, device = rest, true
		}
	}
	p = allOf.ReplaceAllLiteralString(p, "")
	if len(p) > 1 && p[1] == ':' && letter(p[:1]) {
		return driveOf(p[:2]+`\`) == windows.DRIVE_REMOTE || strings.HasPrefix(deviceOf(p[:2]), `\??\`)
	}
	return strings.HasPrefix(p, `\\`) || device && !onDisk(p)
}

// onDisk reports whether what follows the sign of a device is on a disk of this
// computer: by the full name of that, or by what Windows says of a shorter one.
func onDisk(p string) bool {
	name, rest, _ := strings.Cut(p, `\`)
	if strings.EqualFold(name, "globalroot") {
		return diskDevice.MatchString(`\` + rest)
	}
	return name != "" && diskDevice.MatchString(deviceOf(name))
}

var diskDevice = regexp.MustCompile(`(?i)^\\device\\(?:harddisk|cdrom)[^\\]*(?:\\|$)`)

// samePlace reports whether two paths are the same one, by what is known here.
func samePlace(a, b string) bool {
	all := func(path string) []string {
		to, _ := elsewhere(path)
		return with([]string{filepath.Clean(path), to}, ordinary(to)...)
	}
	names := all(b)
	return slices.ContainsFunc(all(a), func(x string) bool {
		return slices.ContainsFunc(names, func(y string) bool { return strings.EqualFold(x, y) })
	})
}

// saidName is the name that another computer gives something, if that is another one.
func saidName(path string) string {
	name, _ := final(path)
	if slices.ContainsFunc(append(ordinary(path), path), func(p string) bool { return sameName(p, name) }) {
		return ""
	}
	return name
}

// walked is followed up to the last link, without a look at the names on the disk.
func walked(path string) (to string, sure bool) {
	for range 64 { // links can go round
		if path[1] != ':' || away(path) { // a share, or what a letter stands for
			return path, true
		}
		path = tidy(path) // a stream has no name of its own on the disk
		at, next := path[:2]+`\`, ""
		parts := strings.FieldsFunc(path[2:], func(r rune) bool { return r == '\\' })
		for i, part := range parts {
			at = filepath.Join(at, part)
			st, err := os.Lstat(at)
			if errors.Is(err, os.ErrNotExist) {
				break // the rest is still to be made
			} else if err != nil {
				return path, false
			}
			if !linked(st.Mode()) {
				continue
			}
			to, err := os.Readlink(at)
			if err != nil {
				return path, false
			}
			if strings.HasPrefix(to, `\`) && !strings.HasPrefix(to, `\\`) {
				to = path[:2] + to
			} else if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(at), to)
			}
			next = strings.TrimSuffix(to, `\`) + `\` + strings.Join(parts[i+1:], `\`)
			break
		}
		if next == "" {
			return path, true
		}
		places := ordinary(next)
		if len(places) == 0 {
			return next, false
		}
		path = places[0]
	}
	return path, false
}

// final is the name that Windows itself gives a path: through each junction and
// symbolic link on the way, also to another disk. EvalSymlinks does not follow a
// junction. It is only for comparing with what is closed; the rights of folders go
// by the names that a person sees. Of what is still to be made it is that of the
// nearest folder around it, with the rest behind it. It is not sure if something
// on the way is there but has no name, or if nothing has one. A link that leads
// nowhere is not there either.
func final(path string) (name string, sure bool) {
	rest, sure := "", true
	for at := path; ; {
		if name := nameOf(at); name != "" {
			return filepath.Join(name, rest), sure
		}
		if sure && !away(at) {
			_, err := os.Stat(at)
			sure = errors.Is(err, os.ErrNotExist)
		}
		up := filepath.Dir(at)
		if up == at {
			return path, false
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
	if short := strings.TrimPrefix(name, `\\?\`); len(short) > 1 && short[1] == ':' {
		return short
	}
	return name // a volume without a letter
}

// diskAt gives the disk that a path is on, also if that has its place in a folder.
func diskAt(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	b := make([]uint16, max(len(path)+1, windows.MAX_PATH))
	if err := windows.GetVolumePathName(p, &b[0], uint32(len(b))); err != nil {
		return "", err
	}
	return strings.ToLower(windows.UTF16ToString(b)), nil
}

// otherName gives what a path is really called, if that is something else. sure says that all of
// its names are known.
func otherName(path string) (name string, sure bool) {
	names, sure := leads(path, 3)
	for _, name := range names {
		if !sameName(name, path) {
			return name, sure
		}
	}
	return "", sure
}
