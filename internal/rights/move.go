package rights

import (
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// Rebase gives a path the place that it has after a folder went from one place to another.
// It goes by whole parts, for the paths of any system. What is not in that folder stays as
// it is.
func Rebase(from, to, path string) string {
	if !Within(from, path) {
		return path
	}
	up, _ := plain(from)
	// By the parts and not by the length: in small letters a name can be longer.
	rest, slash := path, "/"
	if !strings.HasPrefix(up, "/") || strings.HasPrefix(from, `\\`) {
		slash = `/\`
	}
	for range strings.Count(up, "/") {
		rest = rest[strings.IndexAny(rest, slash)+1:]
	}
	i := strings.IndexAny(rest, slash)
	if i < 0 {
		return to
	}
	return strings.TrimRight(to, slash) + rest[i:]
}

// Rename gives the rules of a folder, and of those in it, after it got another name in the
// same folder. All else that they say stays. Only one that was open for one repository
// closes, by itself: that yes was for the folder at that place.
func Rename(list []wire.Folder, from, to string) []wire.Folder {
	now := Clone(list)
	for _, f := range list {
		if IsOnly(&f) && Within(from, f.Path) {
			shutIn(now, f.Path)
		}
	}
	for i := range now {
		now[i].Path = Rebase(from, to, now[i].Path)
	}
	return now
}
