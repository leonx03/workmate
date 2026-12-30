package kinds

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"

	"github.com/leonx03/workmate/internal/inorder"
)

// A text that a command only writes to a file is not a command. This is for a
// command of which each part is known, and does nothing but write such a text,
// make or choose a folder, or show something. It knows few forms on purpose:
// anything else in it could run what was written, or change what a word means.

var (
	// mark is what a text in a Unix shell stands between.
	mark = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	// format is a text for printf that only fills in words as they are. With a
	// number a shell can work out what is in the word, and %n sets a variable.
	format = regexp.MustCompile(`^(?:[^%\\]|%%|%[-0-9.]*[sb]|\\[abefnrtv"'$\\])+$`)

	// plainName is a path without what a shell or a system takes for more than a name.
	plainName = regexp.MustCompile(`^[A-Za-z0-9_./\\@(\[][A-Za-z0-9_./\\@,=+#()\[\] -]*$`)
	disk      = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	device    = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com[0-9]|lpt[0-9])(?:[ .].*)?$`)
	devices   = regexp.MustCompile(`(?i)^[/\\](?:dev|proc|sys)(?:[/\\]|$)`)

	// textPwr is where a text of PowerShell begins. It ends where a line begins with
	// a quote and @, and PowerShell takes more signs for a quote or the end of a line.
	textPwr = regexp.MustCompile(`^@'\r?\n`)
	endPwr  = regexp.MustCompile("[\r\n\u0085\u2028\u2029]['\u2018-\u201b]@")
	joinPwr = regexp.MustCompile(`^(?:&&|[;|\n]|\r\n)`)
	coding  = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

// Written returns a command without the texts that it writes to files, and the
// full paths of all places where those can go. Each place is also still in the
// command. It is not ok if it is not sure that this is all that the command does.
// Then it has to be judged with all its text.
//
// Where the command begins has to be sure too. If that is not known, Dir is empty.
func Written(command string, w Where) (rest string, files []string, ok bool) {
	return withoutTexts(&writing{r: reader{Where: w}, src: command, dirs: []string{w.Dir}})
}

// OnlyWrites reports whether it is sure that a command does nothing but write
// texts to files, so that nothing of it can still run after its end. For that it
// does not matter where the files are, so it does not look at what is there.
func OnlyWrites(command string, power bool) bool {
	dir := os.TempDir() // any full path will do
	_, _, ok := withoutTexts(&writing{r: reader{Where: Where{Power: power, Dir: dir}}, src: command, dirs: []string{dir}, blind: true})
	return ok
}

func withoutTexts(x *writing) (rest string, files []string, ok bool) {
	defer func() { // as in Of
		if recover() != nil {
			rest, files, ok = "", nil, false
		}
	}()
	command, w := x.src, x.r.Where
	if len(command) > 16<<10 || !utf8.ValidString(command) || strings.ContainsFunc(command, func(c rune) bool {
		return c < ' ' && c != '\n' && c != '\t' && !(c == '\r' && w.Power) || c == 0x7f
	}) {
		return "", nil, false
	}
	if w.Power {
		ok = x.power()
	} else {
		ok = x.shell()
	}
	if !ok || len(x.files) == 0 || slices.ContainsFunc(x.files, x.starts) {
		return "", nil, false
	}
	at := 0
	var b strings.Builder
	inorder.Sort(x.cut, func(a, b said) int { return a.from - b.from })
	for _, c := range x.cut {
		if c.from < at || c.to < c.from || c.to > len(command) {
			return "", nil, false
		}
		b.WriteString(command[at:c.from] + c.value)
		at = c.to
	}
	return b.String() + command[at:], x.files, true
}

type writing struct {
	r     reader
	src   string
	dirs  []string // where a row of commands can begin
	now   []string // where the next command of this row is, if it runs
	files []string
	names []string // of the programs in it
	cut   []said   // what goes from the command, and what comes there
	blind bool     // it does not look at what is at a place

	line, end int // where the text of the last mark begins, if it is the first of its line, and where it ends
}

// row begins commands that run whatever became of the ones before.
func (x *writing) row() { x.now = slices.Clone(x.dirs) }

// goes is a cd with && behind it.
func (x *writing) goes(p string) bool {
	for i, d := range x.now {
		to, ok := x.full(d, folderName(p))
		if !ok {
			return false
		}
		if x.now[i] = to; !slices.Contains(x.dirs, to) {
			x.dirs = append(x.dirs, to)
		}
	}
	return len(x.dirs) <= 8
}

// writes is a file that gets a text.
func (x *writing) writes(p string) bool {
	for _, d := range x.now {
		to, ok := x.full(d, p)
		if !ok {
			return false
		}
		if !x.blind {
			if !x.r.looks(to) { // so it is not known what is there
				return false
			}
			if st, err := os.Stat(to); err == nil && !st.Mode().IsRegular() {
				return false
			}
		}
		if !slices.Contains(x.files, to) {
			x.files = append(x.files, to)
		}
	}
	return len(x.files) <= 100
}

// starts reports whether a file could be what one of the next commands starts.
func (x *writing) starts(file string) bool {
	name, _, _ := strings.Cut(strings.ToLower(filepath.Base(file)), ".")
	return slices.Contains(x.names, name)
}

// full gives the full path of a plain file or folder. It is not ok if a shell or
// the system could take it for something else, or if it goes up: from a link that
// is somewhere else than it says.
func (x *writing) full(dir, p string) (string, bool) {
	windows, rest := runtime.GOOS == "windows", p
	if windows && disk.MatchString(p) {
		rest = p[3:]
	} else {
		if strings.Contains(p, `\`) && !(windows && x.r.Power) || devices.MatchString(p) {
			return "", false
		}
		if p != "" && (p[0] == '/' || p[0] == '\\') {
			// Git Bash has places of its own. Only of these it is known where they are.
			if windows && !x.r.Power && !msys.MatchString(p) && p != "/tmp" && !strings.HasPrefix(p, "/tmp/") {
				return "", false
			}
			rest = p[1:]
		}
	}
	if !plainName.MatchString(rest) || x.r.Power && strings.ContainsAny(rest, "[]") {
		return "", false
	}
	for i, name := range strings.FieldsFunc(rest, func(c rune) bool { return c == '/' || c == '\\' }) {
		if strings.HasSuffix(name, ".") && !(i == 0 && name == "." && rest == p) || strings.HasSuffix(name, " ") || device.MatchString(name) {
			return "", false
		}
	}
	if flat := strings.ReplaceAll(rest, `\`, "/"); strings.Contains(flat, "//") || strings.HasPrefix(flat, "/") || strings.HasSuffix(flat, "/") {
		return "", false
	}
	to := x.r.full(dir, p)
	return to, filepath.IsAbs(to) && !devices.MatchString(to[len(filepath.VolumeName(to)):])
}

// ---- A Unix shell ----

func (x *writing) shell() bool {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash), syntax.KeepComments(true)).Parse(strings.NewReader(x.src), "")
	if err != nil {
		return false
	}
	ok := true
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n.(type) {
		case nil, *syntax.File, *syntax.Stmt, *syntax.BinaryCmd, *syntax.CallExpr, *syntax.Redirect, *syntax.Word, *syntax.Lit, *syntax.SglQuoted, *syntax.DblQuoted:
		default:
			ok = false
		}
		return ok
	})
	for _, s := range f.Stmts {
		x.row()
		ok = ok && x.stmt(s, false)
	}
	return ok
}

// stmt reads one command, or a row with && between them. With more there is
// another one in the row behind it.
func (x *writing) stmt(s *syntax.Stmt, more bool) bool {
	if s.Negated || s.Background || s.Coprocess {
		return false
	}
	if two, ok := s.Cmd.(*syntax.BinaryCmd); ok {
		return two.Op == syntax.AndStmt && len(s.Redirs) == 0 && x.stmt(two.X, true) && x.stmt(two.Y, more)
	}
	c, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(c.Args) == 0 || len(c.Assigns) > 0 {
		return false
	}
	var here, to *syntax.Redirect
	for _, r := range s.Redirs {
		switch {
		case r.N != nil:
			return false
		case (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && here == nil:
			here = r
		case (r.Op == syntax.RdrOut || r.Op == syntax.AppOut) && to == nil:
			to = r
		default:
			return false
		}
	}
	cmd, args := c.Args[0].Lit(), []string{}
	x.names = append(x.names, cmd)
	if (cmd == "echo" || cmd == "printf") && to != nil {
		for i, w := range c.Args[1:] {
			text, ok := still(w)
			if !ok || cmd == "printf" && i == 0 && (text[:min(1, len(text))] == "-" || !format.MatchString(text)) {
				return false
			}
			x.cut = append(x.cut, said{from: int(w.Pos().Offset()), to: int(w.End().Offset())})
		}
		return here == nil && (cmd == "echo" || len(c.Args) > 1) && x.writes(place(to.Word))
	}
	for _, w := range c.Args[1:] {
		a := asWritten(w)
		if cmd != "echo" && strings.Contains(a, filled) {
			return false
		} else if _, ok := still(w); !ok {
			return false
		}
		args = append(args, a)
	}
	switch {
	case here != nil && cmd == "cat":
		return to != nil && len(args) == 0 && x.between(here) && x.writes(place(to.Word))
	case here != nil && cmd == "tee":
		if len(args) == 2 && args[0] == "-a" {
			args = args[1:]
		}
		return to == nil && len(args) == 1 && x.between(here) && x.writes(args[0])
	case here != nil || to != nil:
		return false
	}
	return x.beside(cmd, args, more, reads[cmd])
}

// patterns are the signs that a shell can read as a part of a pattern, or fill in,
// also if only some shells do that, or only when they are set to.
const patterns = `\{}*?[]~^#$`

// place gives a word that surely names one place, without its quotes. For any
// other it gives what is no path: a pattern in a path is not sure.
func place(w *syntax.Word) string {
	if _, ok := still(w); !ok {
		return filled
	}
	return asWritten(w)
}

// still gives a word in which a shell fills in nothing. A sign of a pattern that
// is not between quotes counts for the whole word, wherever the quotes stand.
// What stands behind a \ between quotes is left as it is.
func still(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for i, p := range w.Parts {
		if l, ok := p.(*syntax.Lit); ok && (strings.ContainsAny(l.Value, patterns) || i == 0 && strings.HasPrefix(l.Value, "=")) {
			return "", false
		}
		text := asWritten(&syntax.Word{Parts: []syntax.WordPart{p}})
		if q, ok := p.(*syntax.DblQuoted); ok && !q.Dollar {
			text = ""
			for _, p := range q.Parts {
				l, ok := p.(*syntax.Lit)
				if !ok {
					return "", false
				}
				text += l.Value
			}
		}
		if strings.Contains(text, filled) {
			return "", false
		}
		b.WriteString(text)
	}
	return b.String(), true
}

// between leaves out a text between two marks. It looks up itself where that
// ends, and that has to be what the parser says.
func (x *writing) between(r *syntax.Redirect) bool {
	if len(r.Word.Parts) != 1 || r.Hdoc == nil {
		return false
	}
	switch r.Word.Parts[0].(type) {
	case *syntax.SglQuoted, *syntax.DblQuoted:
	default:
		return false
	}
	name, behind := asWritten(r.Word), int(r.Word.End().Offset())
	i := strings.IndexByte(x.src[behind:], '\n')
	if !mark.MatchString(name) || i < 0 {
		return false
	}
	from := behind + i + 1
	if from == x.line { // it is the second mark on that line
		from = x.end + 1
	} else {
		x.line = from
	}
	for at := from; at < len(x.src); {
		line, _, _ := strings.Cut(x.src[at:], "\n")
		next := at + len(line)
		if r.Op == syntax.DashHdoc {
			line = strings.TrimLeft(line, "\t")
		}
		if line == name {
			x.end = next
			x.cut = append(x.cut, said{from: int(r.OpPos.Offset()), to: behind}, said{from: from, to: next})
			return int(r.Hdoc.Pos().Offset()) == from && r.Hdoc.Lit() == x.src[from:next-len(name)]
		}
		at = next + 1
	}
	return false
}

// beside is a command that may stand next to one that writes. Its words stay in
// what is judged.
func (x *writing) beside(cmd string, args []string, more bool, options *regexp.Regexp) bool {
	switch cmd {
	case "cd":
		return more && len(args) == 1 && x.goes(args[0])
	case "echo":
		return true
	case "mkdir":
		if len(args) > 1 && (args[0] == "-p" && !x.r.Power || strings.EqualFold(args[0], "-force") && x.r.Power) {
			args = args[1:]
		}
		return len(args) > 0 && !slices.ContainsFunc(args, func(a string) bool {
			return slices.ContainsFunc(x.now, func(d string) bool {
				_, ok := x.full(d, folderName(a))
				return !ok
			})
		})
	case "ls", "cat", "head", "tail", "wc":
		return options != nil && !slices.ContainsFunc(args, func(a string) bool {
			return len(a) > 1 && a[0] == '-' && !options.MatchString(a)
		})
	}
	return false
}

// folderName is the name of a folder without the sign that may stand behind it.
func folderName(p string) string {
	if len(p) > 1 {
		return strings.TrimSuffix(p, "/")
	}
	return p
}

// ---- PowerShell ----

// A word of PowerShell, or a text between @' and '@.
type wordPwr struct {
	said
	text bool
}

func (x *writing) power() bool {
	row, before := []wordPwr{}, ""
	var piped *wordPwr // the text that goes to the next command
	x.row()
	end := func(join string) bool {
		if join == "\r\n" {
			join = "\n"
		}
		if len(row) == 0 { // the row goes on after | and &&, and a line can be empty
			return join == "\n" || join == "" && before != "|" && before != "&&"
		}
		words := row
		row = nil
		if before != "&&" && before != "|" {
			x.row()
		}
		before = join
		if len(words) == 1 && words[0].text && piped == nil {
			piped = &words[0]
			return join == "|"
		}
		from := piped
		piped = nil
		return join != "|" && x.command(words, from, join == "&&")
	}
	for at, loose := 0, true; at < len(x.src); {
		rest := x.src[at:]
		if rest[0] == ' ' || rest[0] == '\t' {
			at, loose = at+1, true
			continue
		}
		if m := joinPwr.FindString(rest); m != "" {
			if !end(m) {
				return false
			}
			at, loose = at+len(m), true
			continue
		}
		if !loose {
			return false
		}
		loose = false
		w := wordPwr{said: said{from: at}}
		if m := textPwr.FindString(rest); m != "" {
			from := len(m) - 1 // the end of that line can be the one before the last
			i := endPwr.FindStringIndex(rest[from:])
			if i == nil || rest[from+i[0]:from+i[1]] != "\n'@" || strings.Contains(strings.ReplaceAll(rest[:from+i[0]]+"\n", "\r\n", "\n"), "\r") {
				return false
			}
			w.text, w.value, w.to = true, "'x'", at+from+i[1]
			x.cut = append(x.cut, w.said)
		} else if m := barePower.FindString(rest); m != "" {
			w.value, w.to = m, at+len(m)
		} else if m := quotedPwr.FindString(rest); m != "" {
			w.value, w.to, w.quoted = m[1:len(m)-1], at+len(m), true
		} else {
			return false
		}
		if !w.text && strings.ContainsFunc(w.value, func(c rune) bool { return c >= 0x80 || c == '\r' }) {
			return false // it takes some of those for quotes and dashes
		}
		at = w.to
		row = append(row, w)
	}
	return end("") && piped == nil
}

// command reads one command of PowerShell. With piped it gets a text from the
// one before it.
func (x *writing) command(words []wordPwr, piped *wordPwr, more bool) bool {
	first, rest := words[0], words[1:]
	if first.text || first.quoted || slices.ContainsFunc(x.files, loads) {
		return false
	}
	cmd := strings.ToLower(first.value)
	x.names = append(x.names, cmd)
	switch cmd {
	case "set-content", "add-content", "out-file":
		return x.puts(cmd == "out-file", rest, piped != nil)
	}
	args := []string{}
	for _, w := range rest {
		option := !w.quoted && strings.HasPrefix(w.value, "-")
		if w.text || piped != nil || drive.MatchString(w.value) || strings.Contains(w.value, "::") || cmd == "echo" && option || w.quoted && strings.HasPrefix(w.value, "-") {
			return false
		}
		args = append(args, w.value)
	}
	// Without options here, a name is not one of PowerShell itself. Then it is not
	// sure what it stands for.
	return piped == nil && x.beside(cmd, args, more, opensPower[cmd])
}

// loads reports whether PowerShell can load a file by itself. What stands behind
// the writing of such a file is not sure.
func loads(file string) bool {
	names := strings.Split(strings.ToLower(filepath.ToSlash(file)), "/")
	return slices.Contains(loaded, filepath.Ext(names[len(names)-1])) || slices.Contains(names[:len(names)-1], "modules")
}

var loaded = strings.Fields(".psm1 .psd1 .ps1 .ps1xml .cdxml .xaml .dll .exe")

// puts reads what stands behind Set-Content, Add-Content or Out-File.
func (x *writing) puts(out bool, words []wordPwr, text bool) bool {
	path, value := "-path", "-value"
	if out {
		path, value = "-filepath", "-inputobject"
	}
	to, given := "", false
	for i := 0; i < len(words); i++ {
		w := words[i]
		option := ""
		if !w.text && !w.quoted && strings.HasPrefix(w.value, "-") {
			option = strings.ToLower(w.value)
		}
		var next wordPwr // the word behind an option
		switch option {
		case path, value, "-literalpath", "-encoding":
			if i++; i == len(words) || !words[i].quoted && strings.HasPrefix(words[i].value, "-") {
				return false
			}
			next = words[i]
		}
		switch {
		case option == "-nonewline", option == "-append" && out:
		case option == "-encoding":
			if next.text || !coding.MatchString(next.value) {
				return false
			}
		case option == value || w.text && !out && given: // a text that comes first is a path
			if text || option == value && !next.text {
				return false
			}
			text = true
		case option == path || option == "-literalpath" || option == "" && !w.text:
			if option != "" {
				w = next
			}
			if given || w.text {
				return false
			}
			to, given = w.value, true
		default:
			return false
		}
	}
	return text && given && x.writes(to)
}
