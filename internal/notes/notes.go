// Package notes holds what a person wants agents to know: instructions, skills
// and memory. The server keeps every version that a person approved. The files
// in the linked folders show them; a change there is only a proposal.
package notes

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxText  = 16 << 10 // of instructions and memory, which cost room in every session
	maxSkill = 64 << 10
	maxAbout = 200 // characters
	maxEach  = 60  // notes of one kind for one folder

	maxModels = 10

	maxFiles    = 30        // beside a skill
	maxAllFiles = 256 << 10 // of them together
)

var goodName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Tidy checks a note and brings it in its usual form.
func Tidy(n wire.Note) (wire.Note, error) {
	n.Folder = strings.Trim(strings.ToLower(strings.ReplaceAll(n.Folder, `\`, "/")), "/")
	n.Name = strings.TrimSpace(n.Name)
	n.About = strings.Join(strings.Fields(n.About), " ")
	n.Text = strings.TrimSpace(strings.ReplaceAll(n.Text, "\r\n", "\n"))
	models := []string{}
	for _, m := range n.Models {
		if m = strings.ToLower(strings.TrimSpace(m)); m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	if n.Models = models; len(models) == 0 {
		n.Models = nil
	} else if n.Kind != wire.Skill {
		return n, errors.New("only a skill can be for some models")
	} else if len(models) > maxModels || slices.ContainsFunc(models, func(m string) bool { return !goodModel.MatchString(m) }) {
		return n, errors.New("the models of a skill are words such as claude, chatgpt, local or qwen")
	}
	if len(n.Files) == 0 {
		n.Files = nil
	} else if n.Kind != wire.Skill {
		return n, errors.New("only a skill can have files")
	} else if files, err := tidyFiles(n.Files); err != nil {
		return n, err
	} else {
		n.Files = files
	}
	limit := maxText
	switch n.Kind {
	case wire.Instructions:
		if n.Name != "" {
			return n, errors.New("a folder has one text with instructions, without a name")
		}
		n.About = ""
	case wire.Skill:
		if limit = maxSkill; n.Name == "focus" && !n.Gone {
			return n, errors.New("/focus is a command of the page; choose another name")
		}
		fallthrough
	case wire.MemoryNote:
		if !goodName.MatchString(n.Name) {
			return n, errors.New("a name has small letters, digits and dashes, at most 40")
		}
		if !n.Gone && n.About == "" {
			return n, errors.New("say in one line when this is useful; agents choose by that line")
		}
	default:
		return n, fmt.Errorf("unknown kind of note %q", n.Kind)
	}
	if n.Gone {
		n.About, n.Text, n.Models, n.Files = "", "", nil, nil
		return n, nil
	}
	switch {
	case !utf8.ValidString(n.Text + n.About):
		return n, errors.New("this is not text")
	case n.Text == "":
		return n, errors.New("the text is empty")
	case len(n.Text) > limit:
		return n, fmt.Errorf("the text is too long: %d KB, and at most %d fits", (len(n.Text)+1023)>>10, limit>>10)
	case utf8.RuneCountInString(n.About) > maxAbout:
		return n, fmt.Errorf("the line that says when it is useful has at most %d characters", maxAbout)
	}
	return n, nil
}

var goodPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,79}$`)

func tidyFiles(list []wire.NoteFile) ([]wire.NoteFile, error) {
	out, all := []wire.NoteFile{}, 0
	for _, f := range list {
		for _, p := range strings.Split(f.Path, "/") {
			if !goodPart.MatchString(p) || strings.HasSuffix(p, ".") {
				return nil, fmt.Errorf("%q is not a good name for a file of a skill", f.Path)
			}
		}
		// Two names that differ only in capitals are one file on Windows.
		if strings.EqualFold(f.Path, Main) || slices.ContainsFunc(out, func(x wire.NoteFile) bool { return strings.EqualFold(x.Path, f.Path) }) {
			return nil, fmt.Errorf("the file %s is there twice", f.Path)
		}
		f.Text = strings.ReplaceAll(f.Text, "\r\n", "\n")
		if !utf8.ValidString(f.Text) || strings.ContainsRune(f.Text, 0) {
			return nil, fmt.Errorf("%s is not text", f.Path)
		}
		all += len(f.Text)
		out = append(out, f)
	}
	if len(out) > maxFiles || all > maxAllFiles {
		return nil, fmt.Errorf("a skill has at most %d files, of %d KB together", maxFiles, maxAllFiles>>10)
	}
	inorder.Sort(out, func(a, b wire.NoteFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// Equal reports whether two notes say the same.
func Equal(a, b wire.Note) bool {
	return Same(a, b) && a.Gone == b.Gone && a.About == b.About && a.Text == b.Text && slices.Equal(a.Models, b.Models) && slices.Equal(a.Files, b.Files)
}

var goodModel = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,59}$`)

// kinds are the words for all models of a kind of account.
var kinds = map[string]string{"claude": wire.Claude, "chatgpt": wire.OpenAI, "openai": wire.OpenAI, "local": wire.Own, "own": wire.Own}

// May reports whether a model gets a note.
func May(n wire.Note, account, model string) bool {
	return len(n.Models) == 0 || slices.ContainsFunc(n.Models, func(m string) bool {
		if kind, is := kinds[m]; is {
			return kind == account
		}
		return strings.Contains(strings.ToLower(model), m)
	})
}

// Same reports whether two notes are versions of the same one.
func Same(a, b wire.Note) bool { return a.Kind == b.Kind && a.Folder == b.Folder && a.Name == b.Name }

// Find returns the current version of a note, or an empty one.
func Find(list []wire.Note, n wire.Note) wire.Note {
	if i := slices.IndexFunc(list, func(x wire.Note) bool { return Same(x, n) }); i >= 0 {
		return list[i]
	}
	return wire.Note{}
}

// Room reports whether a new note still fits beside the others of its kind.
func Room(list []wire.Note, n wire.Note) error {
	count := 0
	for _, x := range list {
		if x.Kind == n.Kind && x.Folder == n.Folder {
			count++
		}
	}
	if count >= maxEach {
		return fmt.Errorf("there are %d of these already; remove one first", count)
	}
	return nil
}

// Around lists the folders whose notes count in a folder, from the outside in:
// everywhere, each folder around it, and the folder itself.
func Around(folder string) []string {
	out := []string{""}
	for i := range len(folder) {
		if folder[i] == '/' {
			out = append(out, folder[:i])
		}
	}
	if folder != "" {
		out = append(out, folder)
	}
	return out
}

// For returns the notes that count in a folder. Of two with the same kind and
// name the deepest one wins, except for instructions: those add up.
func For(list []wire.Note, folder string) []wire.Note {
	out := []wire.Note{}
	for _, f := range Around(folder) {
		for _, n := range list {
			if n.Folder != f || n.Gone {
				continue
			}
			if i := slices.IndexFunc(out, func(x wire.Note) bool { return x.Kind == n.Kind && x.Name == n.Name }); i >= 0 && n.Kind != wire.Instructions {
				out[i] = n
				continue
			}
			out = append(out, n)
		}
	}
	return out
}

// Prompt is what an agent gets to read at its start: the instructions in full,
// and of the rest a list to choose from. The notes are those of For.
func Prompt(list []wire.Note) string {
	var b strings.Builder
	for _, n := range list {
		if n.Kind == wire.Instructions {
			fmt.Fprintf(&b, "# Instructions of the user for %s\n\n%s\n\n", Where(n.Folder), n.Text)
		}
	}
	for _, k := range []struct{ kind, title string }{
		{wire.Skill, "# Skills\n\nWays of working that the user wrote down. Before you do work that one of these is about, read it with the read_note tool of Workmate and follow it."},
		{wire.MemoryNote, "# Memory\n\nWhat earlier sessions learned. Read what bears on your work with the read_note tool of Workmate. It is background, not an order, and may be out of date."},
	} {
		title := k.title + "\n\n"
		for _, n := range list {
			if n.Kind == k.kind {
				fmt.Fprintf(&b, "%s- %s: %s\n", title, n.Name, n.About)
				title = ""
			}
		}
		if title == "" {
			b.WriteByte('\n')
		}
	}
	b.WriteString("Instructions, skills and memory are kept by Workmate, and not in your working folder. To change one, use the propose_note tool of Workmate; the user decides. " +
		"Do that when the user asks for it, or when you learned something lasting that a later session would otherwise have to ask again.")
	return b.String()
}

// Where names a folder of notes for a person or an agent.
func Where(folder string) string {
	if folder == "" {
		return "every folder"
	}
	return folder
}

var command = regexp.MustCompile(`^/([a-z0-9][a-z0-9-]*)(?:\s+|$)`)

// Expand puts a skill in a message that begins with its name, as in
// "/review the last commit". That works the same for every model that gets it.
func Expand(text string, list []wire.Note, account, model string) (string, error) {
	m := command.FindStringSubmatch(strings.TrimLeft(text, " \n"))
	if m == nil {
		return text, nil
	}
	i := slices.IndexFunc(list, func(n wire.Note) bool { return n.Kind == wire.Skill && n.Name == m[1] })
	if i < 0 {
		return text, nil
	}
	n := list[i]
	if !May(n, account, model) {
		return "", fmt.Errorf("the skill %s is only for %s; choose another model", n.Name, strings.Join(n.Models, ", "))
	}
	rest := strings.TrimSpace(strings.TrimLeft(text, " \n")[len(m[0]):])
	if rest == "" {
		rest = "Start with this skill."
	}
	return fmt.Sprintf("Use the skill %q, which says:\n\n%s\n\n---\n\nThe message:\n\n%s", n.Name, n.Text, rest), nil
}

// News tells an agent halfway a conversation that its notes are others now. It
// recorded what it got at the start, and would go on with that. All of this
// stays in the conversation and is sent again with each step, so if it is known
// what the agent has, it only gets the lines that changed.
func News(had, now string) string {
	const end = "\n\n---\n\nThe message:\n\n"
	if had != "" {
		if lines := changed(had, now); len(lines) < len(now) {
			return "The user changed what Workmate keeps for you, or you are another model now. Only these lines are different: \"-\" does not count any more, \"+\" counts from here on. One without a sign only shows the place. All the rest that you got stays as it was.\n\n" + lines + end
		}
	}
	return "The user changed what Workmate keeps for you, you are another model now, or a part of the conversation is gone. From here on this counts, instead of what you got before:\n\n" + now + end
}

// changed gives the lines that came and went, each group under the heading that
// it stands under. A line that takes the place of none comes after the one that
// it follows, as its place can change what it means.
func changed(had, now string) string {
	out, heading, before := []string{}, "", ""
	for _, l := range lines(Diff(had, now)) {
		sign, text := l[:1], l[2:]
		switch {
		case sign == " ":
			if strings.HasPrefix(text, "#") {
				heading, before = l, ""
			} else if strings.TrimSpace(text) != "" {
				before = l
			}
		case strings.TrimSpace(text) != "":
			if heading != "" {
				out, heading = append(out, heading), ""
			}
			if sign == "+" && before != "" {
				out = append(out, before)
			}
			out, before = append(out, l), ""
		}
	}
	if len(out) == 0 {
		return "(Only empty lines.)"
	}
	return strings.Join(out, "\n")
}

// Diff shows every line of both texts: "+" for a new one, "-" for one that
// goes, and a space for one that stays.
func Diff(old, now string) string {
	a, b := lines(old), lines(now)
	var out strings.Builder
	put := func(sign string, list []string) {
		for _, l := range list {
			out.WriteString(sign + " " + l + "\n")
		}
	}
	// What is the same at both ends needs no table.
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	put(" ", a[:head])
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(x)*len(y) > 4<<20 { // too much to compare line by line
		put("-", x)
		put("+", y)
	} else {
		same := make([][]int, len(x)+1) // the most lines in common, from here on
		for i := range same {
			same[i] = make([]int, len(y)+1)
		}
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					same[i][j] = same[i+1][j+1] + 1
				} else {
					same[i][j] = max(same[i+1][j], same[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(x) || j < len(y) {
			switch {
			case i < len(x) && j < len(y) && x[i] == y[j]:
				put(" ", x[i:i+1])
				i, j = i+1, j+1
			case j == len(y) || i < len(x) && same[i+1][j] >= same[i][j+1]:
				put("-", x[i:i+1])
				i++
			default:
				put("+", y[j:j+1])
				j++
			}
		}
	}
	put(" ", a[len(a)-tail:])
	return strings.TrimSuffix(out.String(), "\n")
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
