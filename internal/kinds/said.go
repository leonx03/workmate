package kinds

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/leonx03/workmate/internal/inorder"
)

// What a command only says is no use of it: the text that grep looks for, the
// message of a commit, the text of a pull request, and notes that go to a file.

var (
	// tells are the options of git commit and of gh that a text comes after.
	tells = map[string]*regexp.Regexp{
		"git": regexp.MustCompile(`^(?:-[aqs]*m|--message)$`),
		"gh":  regexp.MustCompile(`^(?:--title|-t|--body|-b)$`),
	}
	takesText = map[string]*regexp.Regexp{
		"git": regexp.MustCompile(`^git commit(?: -[aqsn]+| --amend| --no-verify| --quiet)* (?:-F|--file)[ =]-$`),
		"gh":  regexp.MustCompile(`^gh (?:pr|issue) (?:create|comment|edit|review)\b[^;&|\n]* (?:-F|--body-file)[ =]-$`),
	}
	isNote = regexp.MustCompile(`^[A-Za-z0-9_./:-]+\.(?:md|txt)$`)
	writes = regexp.MustCompile(`^(?:pr|issue)$`)
)

// Unsaid returns a command without what it only says. What is left can be
// searched for places that are closed.
//
// Another part of the command could do what was said. So this is only for a
// command of which all parts are known to not do that: git, gh, programs that
// read, cd and echo, with nothing that a shell fills in. Of any other the whole
// is left.
func Unsaid(command string, w Where) string {
	was := command
	if len(command) > 16<<10 {
		return was
	}
	if !w.Power {
		var ok bool
		if command, ok = noTexts(command); !ok {
			return was
		}
	}
	list, ok := split(command, w.Power)
	if !ok {
		return was
	}
	cut := []said{}
	for _, p := range list {
		mine, ok := p.says(w.Power)
		if !ok {
			return was
		}
		cut = append(cut, mine...)
	}
	for _, x := range slices.Backward(cut) {
		command = command[:x.from] + "x" + command[x.to:]
	}
	return command
}

// says gives the words of a part that are only a text. It is not ok if this
// part could do what another one says.
func (p part) says(power bool) (out []said, ok bool) {
	first, rest := p.words[0], p.words[1:]
	if first.quoted {
		return nil, false
	}
	cmd := strings.TrimSuffix(first.value, ".exe")
	if options := reads[cmd]; options != nil && !power {
		for i, x := range rest {
			switch {
			case len(x.value) > 1 && x.value[0] == '-':
				if !options.MatchString(x.value) {
					return nil, false
				}
			case cmd == "grep" && len(out) == 0 && !slices.ContainsFunc(rest[:i], func(o said) bool { return strings.HasPrefix(o.value, "-") && strings.ContainsAny(o.value, "ABCme") }):
				out = append(out, x)
			}
		}
		return out, true
	}
	if p.piped {
		return nil, false
	}
	if cmd == "cd" || cmd == "echo" {
		return nil, true
	}
	option := tells[cmd]
	if option == nil || len(rest) == 0 {
		return nil, false
	}
	if cmd == "git" && rest[0].value != "commit" || cmd == "gh" && !writes.MatchString(rest[0].value) {
		return nil, !strings.HasPrefix(rest[0].value, "-") // so it is not set to run something
	}
	for i := 1; i < len(rest); i++ {
		if option.MatchString(rest[i-1].value) && !rest[i-1].quoted {
			out = append(out, rest[i])
			i++
		}
	}
	return out, true
}

// noTexts leaves out the texts between two marks, where those only go to a file
// with notes, to a commit or to GitHub. With quotes around the mark a shell
// fills in nothing there.
func noTexts(command string) (string, bool) {
	if !strings.Contains(command, "<<") {
		return command, true
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return "", false
	}
	type piece struct {
		from, to int
		text     string
	}
	pieces, ok := []piece{}, true
	text := func(n syntax.Node) string { return command[n.Pos().Offset():n.End().Offset()] }
	// marked finds the one text of a command, and says what else goes elsewhere.
	marked := func(s *syntax.Stmt) (here *syntax.Redirect, to string, ok bool) {
		for _, r := range s.Redirs {
			switch {
			case (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && here == nil && r.N == nil && len(r.Word.Parts) == 1:
				if _, quoted := r.Word.Parts[0].(*syntax.SglQuoted); !quoted {
					return nil, "", false
				}
				here = r
			case r.Op == syntax.RdrOut && to == "" && r.N == nil:
				to = text(r.Word)
			default:
				return nil, "", false
			}
		}
		return here, to, here != nil
	}
	body := func(r *syntax.Redirect) {
		if r.Hdoc != nil {
			// The mark at its end stands on the next line.
			from, to := int(r.Hdoc.Pos().Offset()), int(r.Hdoc.End().Offset())
			if i := strings.IndexByte(command[to:], '\n'); i >= 0 {
				to += i
			} else {
				to = len(command)
			}
			pieces = append(pieces, piece{from, to, ""})
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		s, is := n.(*syntax.Stmt)
		if !is || !ok {
			return ok
		}
		for _, r := range s.Redirs {
			if r.Hdoc == nil && r.Op != syntax.Hdoc && r.Op != syntax.DashHdoc {
				continue
			}
			c, plain := s.Cmd.(*syntax.CallExpr)
			here, to, fine := marked(s)
			if !plain || !fine || len(c.Args) == 0 || len(c.Assigns) > 0 {
				ok = false
				return false
			}
			words := text(c)
			rule := takesText[c.Args[0].Lit()]
			switch {
			case words == "cat" && isNote.MatchString(to):
				pieces = append(pieces, piece{int(c.Pos().Offset()), int(c.End().Offset()), "echo"})
				for _, o := range s.Redirs {
					if o.Op == syntax.RdrOut {
						pieces = append(pieces, piece{int(o.Pos().Offset()), int(o.End().Offset()), to})
					}
				}
			case to == "" && rule != nil && rule.MatchString(words):
			default:
				ok = false
				return false
			}
			pieces = append(pieces, piece{int(here.OpPos.Offset()), int(here.Word.End().Offset()), ""})
			body(here)
			return false
		}
		return true
	})
	if !ok {
		return "", false
	}
	inorder.Sort(pieces, func(a, b piece) int { return a.from - b.from })
	at := 0
	var out strings.Builder
	for _, p := range pieces {
		if p.from < at {
			return "", false
		}
		out.WriteString(command[at:p.from])
		out.WriteString(p.text)
		at = p.to
	}
	return out.String() + command[at:], true
}
