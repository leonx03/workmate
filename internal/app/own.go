package app

import (
	"os"
	"path/filepath"
	"regexp"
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
	return inPlace(a.skillsAt(session, wire.Direct), path) || !run && a.ownOutput(w, act.Conversation, path)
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
	real, err := realPath(path)
	if err != nil {
		return false
	}
	for _, x := range a.Config().Accounts {
		if x.ID != w.Account || x.Kind == wire.OpenAI {
			continue
		}
		dir := x.Dir
		if home, err := os.UserHomeDir(); dir == "" && err == nil {
			dir = filepath.Join(home, ".claude")
		}
		if part := below(filepath.Join(dir, "projects"), real); len(part) == 4 && part[1] == id && part[2] == "tool-results" {
			return inPlace(dir, path)
		}
	}
	temp := os.TempDir()
	part := below(temp, real)
	return len(part) == 5 && claudeTemp.MatchString(part[0]) && part[2] == id && part[3] == "tasks" && inPlace(temp, path)
}

// claudeTemp is where Claude Code keeps temporary files, on Unix one for each user.
var claudeTemp = regexp.MustCompile(`^claude(-\d+)?$`)

// below gives the names on the way from a folder to a real path.
func below(dir, real string) []string {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil || !within(dir, real) {
		return nil
	}
	rel, _ := filepath.Rel(dir, real)
	return strings.Split(filepath.ToSlash(rel), "/")
}

// inPlace reports whether something is really in a folder, and there without a
// link on the way.
func inPlace(dir, path string) bool {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	real, err := realPath(path)
	return err == nil && real != dir && within(dir, real) && noLinks(dir, real)
}

// noLinks looks at each step from a folder to a real path. On Windows some
// links do not show in the real path, but they are no plain folder either.
func noLinks(dir, real string) bool {
	for real != dir && within(dir, real) {
		if st, err := os.Lstat(real); err != nil || st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
		real = filepath.Dir(real)
	}
	return true
}
