package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// What is of a session itself, outside its folder. Only Workmate and the program
// of the agent say what that is, never the model.

// ownPlace reports whether a path, directly on the computer, is a file that
// Workmate put ready for this session, or output that the agent kept for it.
// With run it is about starting the file.
func (a *App) ownPlace(session string, w work, act agent.Action, path string, run bool) bool {
	if w.Place == wire.Sandbox || !filepath.IsAbs(path) {
		return false
	}
	return a.ownSkill(session, path) || !run && a.ownOutput(w, act.Conversation, path)
}

// ownFile reports whether a path, directly on the computer, is in the folder for
// the loose files of this session, beside its copy. It does not have to be there
// yet. Nothing on the way may be a link, and names of git are not its own. What a
// person added to a message stays as it was given, so that is not either.
func (a *App) ownFile(session string, w work, path string) bool {
	if w.Place == wire.Sandbox || session == "" || filepath.Base(session) != session || !filepath.IsAbs(path) {
		return false
	}
	dir, err := takenAt(w.Folder, session)
	if err != nil {
		return false
	}
	real, err := a.realOf(w, path)
	if err != nil || real == dir || !within(dir, real) {
		return false
	}
	for at := real; within(dir, at) || at == filepath.Dir(dir); at = filepath.Dir(at) {
		if st, err := os.Lstat(at); err == nil && linked(st.Mode()) {
			return false
		}
	}
	rel, _ := filepath.Rel(dir, real)
	names := strings.Split(filepath.ToSlash(rel), "/")
	added := func(id string) bool { return strings.EqualFold(id, names[0]) }
	return !slices.ContainsFunc(names, protected) && !slices.ContainsFunc(w.Added, added)
}

// ownSkill reports whether something is in the folder of the session's skills,
// or that folder itself.
// That folder is looked for from the one of Workmate itself, so it cannot be a
// link to another place. In a folder with a link in it, a program could go on.
func (a *App) ownSkill(session, path string) bool {
	rel, err := filepath.Rel(a.opt.Dir, a.skillsAt(session, wire.Direct))
	if err != nil || filepath.Base(session) != session || !filepath.IsLocal(session) || session == "." {
		return false
	}
	dir := strings.Split(filepath.ToSlash(rel), "/")
	part := below(a.opt.Dir, path)
	if len(part) < len(dir) || !slices.Equal(part[:len(dir)], dir) {
		return false
	}
	return filepath.WalkDir(path, func(_ string, x os.DirEntry, err error) error {
		if err == nil && linked(x.Type()) {
			err = os.ErrInvalid
		}
		return err
	}) == nil
}

var conversation = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// ownOutput reports whether a file is output that Claude Code kept for this
// conversation: a long answer of a tool, next to its sign-in, or what a task in
// the background says, in the folder for temporary files. The conversation
// itself and all else there is not part of it.
func (a *App) ownOutput(w work, id, path string) bool {
	if !conversation.MatchString(id) {
		return false
	}
	if dir := a.claudeDir(w.Account); dir != "" {
		if part := below(dir, path); len(part) == 5 && part[0] == "projects" && part[2] == id && part[3] == "tool-results" {
			return true
		}
	}
	part := below(os.TempDir(), path)
	return len(part) == 5 && claudeTemp.MatchString(part[0]) && part[2] == id && part[3] == "tasks"
}

// claudeDir is where Claude Code keeps what is of an account, or nothing if that works
// with another program.
func (a *App) claudeDir(account string) string {
	for _, x := range a.Config().Accounts {
		if x.ID != account || x.Kind == wire.OpenAI {
			continue
		}
		if x.Dir != "" {
			return x.Dir
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".claude")
		}
	}
	return ""
}

// claudeTemp is where Claude Code keeps temporary files, on Unix one for each user.
var claudeTemp = regexp.MustCompile(`^claude(-\d+)?$`)

// below gives the names on the way from a folder to where a path really is, or
// nothing if that is not in the folder. As links are followed first, a link on
// the way gives other names. On Windows some links do not show in the real path,
// but they are no plain folder either.
func below(dir, path string) []string {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	if _, out := elsewhere(path); out {
		if _, all := elsewhere(dir); !all {
			return nil
		}
	}
	real, err := realPath(path)
	if err != nil || real == dir || !within(dir, real) {
		return nil
	}
	for at := real; at != dir && within(dir, at); at = filepath.Dir(at) {
		if st, err := os.Lstat(at); err != nil || linked(st.Mode()) {
			return nil
		}
	}
	rel, _ := filepath.Rel(dir, real)
	return strings.Split(filepath.ToSlash(rel), "/")
}

// baseOf is the real path of a folder that a person chose, such as that of the settings. On
// Windows some links do not show in a real path, and one further up gives an error. Then it is
// the path as it was given: a person may put their folder behind a link.
func baseOf(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		return real, nil
	}
	if st, err2 := os.Stat(dir); err2 == nil && st.IsDir() {
		return filepath.Clean(dir), nil
	}
	return "", err
}

// openWay opens a folder below base, and no link in its place or on the way there. With made it
// makes the folders that are not there. What is done in it stays in that very folder, also if
// something else gets its name meanwhile. base itself can be a link, or lie behind one.
func openWay(base, dir string, made bool) (*os.Root, error) {
	rel, err := filepath.Rel(base, dir)
	if err != nil {
		return nil, err
	} else if !filepath.IsLocal(rel) || rel == "." {
		return nil, errAway
	}
	at, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		in, err := openReal(at, name, made)
		at.Close()
		if err != nil {
			return nil, err
		}
		at = in
	}
	return at, nil
}

// likeIn gives what is in a folder and has such a name.
func likeIn(in *os.Root, name string) (list []string) {
	all, _ := fs.ReadDir(in.FS(), ".")
	for _, x := range all {
		if is, _ := filepath.Match(name, x.Name()); is {
			list = append(list, x.Name())
		}
	}
	return list
}

// dropTree removes what has this name in a folder, with all that is in it, also if a folder
// there is read-only. It follows no links.
func dropTree(in *os.Root, name string) error {
	unlock(in, name)
	return in.RemoveAll(name)
}

// unlock lets this user remove what is in a folder, and in those in it.
func unlock(in *os.Root, name string) {
	if st, err := in.Lstat(name); err != nil || !st.IsDir() {
		return
	}
	in.Chmod(name, 0o700) // before what is in it is read
	sub, err := openReal(in, name, false)
	if err != nil {
		return
	}
	defer sub.Close()
	for _, x := range likeIn(sub, "*") {
		unlock(sub, x)
	}
}

func linked(m os.FileMode) bool { return m&(os.ModeSymlink|os.ModeIrregular) != 0 }
