package notes

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// Main is the file with the text of a skill.
const Main = "SKILL.md"

// Path is where a note is, from the folder in which Workmate keeps its things.
// For a skill that is a folder.
func Path(n wire.Note) string {
	switch n.Kind {
	case wire.Skill:
		return "skills/" + n.Name
	case wire.MemoryNote:
		return "memory/" + n.Name + ".md"
	case wire.Subagent:
		return "agents/" + n.Name + ".md"
	}
	return "instructions.md"
}

// Page writes a note as one file, in the form that agents share for skills.
func Page(n wire.Note) string {
	if n.Kind == wire.Instructions {
		return n.Text + "\n"
	}
	models := ""
	if len(n.Models) > 0 {
		models = "models: [" + strings.Join(n.Models, ", ") + "]\n"
	}
	if n.Effort != "" {
		models += "effort: " + n.Effort + "\n"
	}
	about := n.About
	if strings.HasPrefix(about, `"`) || strings.HasPrefix(about, "'") {
		about = `"` + about + `"`
	}
	return "---\nname: " + n.Name + "\ndescription: " + about + "\n" + models + "---\n\n" + n.Text + "\n"
}

// read reads what Page writes, and the same with other keys in it.
func read(kind, name, text string) wire.Note {
	n := wire.Note{Kind: kind, Name: name, Text: strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")}
	if kind == wire.Instructions {
		return n
	}
	rest, ok := strings.CutPrefix(n.Text, "---\n")
	if !ok {
		return n
	}
	head, body, ok := strings.Cut("\n"+rest, "\n---\n")
	if !ok {
		return n
	}
	n.Text = body
	for _, l := range strings.Split(head, "\n") {
		key, v, _ := strings.Cut(l, ":")
		v = strings.TrimSpace(v)
		if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		switch key {
		case "description":
			n.About = v
		case "models":
			n.Models = strings.Split(strings.Trim(v, "[]"), ",")
		case "effort":
			if kind == wire.Subagent {
				n.Effort = v
			}
		}
	}
	return n
}

// foreign finds what Claude Code knows in the file of a subagent and Workmate
// does not. Leaving that out unseen could take away a limit that somebody
// thinks is there.
func foreign(text string) error {
	rest, _ := strings.CutPrefix(strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff"), "---\n")
	head, _, ok := strings.Cut("\n"+rest, "\n---\n")
	if !ok {
		return nil
	}
	for _, l := range strings.Split(head, "\n") {
		key, v, _ := strings.Cut(l, ":")
		switch key = strings.TrimSpace(key); {
		case key == "" || key[0] == '#' || slices.Contains([]string{"name", "description", "effort"}, key):
		case key == "model" && strings.Trim(strings.TrimSpace(v), `"'`) == "inherit":
		default:
			return fmt.Errorf("a subagent has a name, a description and an effort, and always the model and the rights of its session; take out %q", key)
		}
	}
	return nil
}

// ErrBroken says that a file is there, but cannot be used as it is.
type ErrBroken struct {
	Path string
	Why  error
}

func (e ErrBroken) Error() string { return e.Path + ": " + e.Why.Error() }

// Load reads the notes of one folder from its files. What cannot be read comes
// back as broken, by its path. The root does not lead out of the folder.
func Load(root *os.Root, folder string) (list []wire.Note, broken []ErrBroken, err error) {
	dir := root.FS()
	take := func(n wire.Note, err error) {
		at := Path(n)
		if err == nil {
			n.Folder = folder
			n, err = Tidy(n)
		}
		if err != nil {
			broken = append(broken, ErrBroken{at, err})
			return
		}
		list = append(list, n)
	}
	one := func(kind, name, at string) {
		text, err := readFile(dir, at, maxSkill*2)
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		n := read(kind, name, text)
		if err == nil && kind == wire.Subagent {
			err = foreign(text)
		}
		if err == nil && kind == wire.Skill {
			n.Files, err = beside(dir, path.Dir(at))
		}
		take(n, err)
	}
	if text, err := readFile(dir, "instructions.md", maxText*2); err == nil {
		if strings.TrimSpace(text) != "" {
			take(read(wire.Instructions, "", text), nil)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		take(wire.Note{Kind: wire.Instructions}, err)
	}
	for _, k := range []struct{ kind, dir string }{{wire.Skill, "skills"}, {wire.MemoryNote, "memory"}, {wire.Subagent, "agents"}} {
		all, err := fs.ReadDir(dir, k.dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		if len(all) > 4*maxEach {
			return nil, nil, fmt.Errorf("there is too much in %s", k.dir)
		}
		for _, e := range all {
			switch name, md := strings.CutSuffix(e.Name(), ".md"); {
			case strings.HasPrefix(e.Name(), "."):
			case k.kind == wire.Skill && e.IsDir():
				one(k.kind, e.Name(), k.dir+"/"+e.Name()+"/"+Main)
			case k.kind != wire.Skill && md && !e.IsDir():
				one(k.kind, name, k.dir+"/"+e.Name())
			}
		}
	}
	return list, broken, nil
}

func readFile(dir fs.FS, at string, limit int) (string, error) {
	f, err := dir.Open(at)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return "", err
	} else if !st.Mode().IsRegular() {
		return "", errors.New("this is not an ordinary file")
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(b) > limit {
		return "", errors.New("this file is too long")
	}
	return string(b), nil
}

func beside(dir fs.FS, at string) (out []wire.NoteFile, err error) {
	err = fs.WalkDir(dir, at, func(p string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(strings.TrimPrefix(p, at), "/")
		if err != nil || rel == "" || rel == Main {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "__pycache__" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if len(out) == maxFiles {
			return fmt.Errorf("a skill has at most %d files", maxFiles)
		}
		text, err := readFile(dir, p, maxAllFiles)
		out = append(out, wire.NoteFile{Path: rel, Text: text})
		return err
	})
	return out, err
}

// Save writes one note to its files, or removes them.
func Save(root *os.Root, n wire.Note) error {
	at := Path(n)
	if n.Gone {
		err := root.RemoveAll(at)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return err
	}
	files := []wire.NoteFile{{Path: at, Text: Page(n)}}
	if n.Kind == wire.Skill {
		files = []wire.NoteFile{{Path: at + "/" + Main, Text: Page(n)}}
		old, _ := beside(root.FS(), at)
		for _, f := range old {
			if !slices.ContainsFunc(n.Files, func(x wire.NoteFile) bool { return x.Path == f.Path }) {
				if err := root.Remove(at + "/" + f.Path); err != nil {
					return err
				}
			}
		}
		for _, f := range n.Files {
			files = append(files, wire.NoteFile{Path: at + "/" + f.Path, Text: f.Text})
		}
	}
	for _, f := range files {
		if err := root.MkdirAll(path.Dir(f.Path), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(f.Text, "#!") {
			mode = 0o755
		}
		// The new text is there in one step; nobody sees half a file.
		tmp := path.Dir(f.Path) + "/." + path.Base(f.Path) + ".new"
		if err := root.WriteFile(tmp, []byte(f.Text), mode); err != nil {
			return err
		}
		if err := root.Rename(tmp, f.Path); err != nil {
			return err
		}
	}
	return nil
}
