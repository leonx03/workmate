package kinds

import (
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// What a command deletes, moves and throws away in auto mode. The command is
// read step by step, with the folders that each step can be in. What a step says
// or writes is only text, unless something can run it. A step that is not known
// may do anything, but if its text looks as if it deletes or moves folders, it
// cannot be told what that would be.

// The text of a step that is not known. These look at one line, because the next
// one is another command.
var (
	deletes = regexp.MustCompile(`(?i)` + begins + `(?:rm|ri|remove-item|del|erase|rd|rmdir)\b[^;&|\n]*[ \t]-[a-z]*r|` + begins + `rm\b[^;&|\n]*[ \t]--r|\brm\b[^;&|\n]*[ \t]--recursive|` +
		begins + `(?:rmdir|rd|del|erase)\b[^;&|\n]*/s\b|\bfind\b.*(?:-delete|-(?:exec|ok)\w*\s+(?:\S*/)?rm)\b|\bxargs\b.*\brm\b|\brsync\b.*--del|\brobocopy\b.*/(?:mir|purge)|` +
		// the same in a program
		`\brmtree\b|\bremove_tree\b|\brm_rf?\b|\brimraf\b|\b(?:rmSync|rmdirSync|removeSync|RemoveAll|remove_dir_all)\(|\bfs(?:\.promises)?\.rm\(|directory\]::delete|\.delete\(\s*\$true|` +
		`\bworktree\s+remove\b|--remove-files\b|` +
		// the program itself in a variable
		`(?:^|[;&|({\n])\s*\$\{?\w+\}?\s+-[rf]+\b`)
	moving = regexp.MustCompile(`(?i)` + begins + `(?:mv|move-item)(?:\.exe)?\s|\bshutil\.move\b|\bos\.renames?\b|\brename(?:Sync)?\(|\bdirectory\]::move|\.moveto\(|\brobocopy\b.*/mov|--remove-source-files\b`)
	// Only PowerShell has these.
	movingPower = regexp.MustCompile(`(?i)(?:^|[;&|({\n])\s*(?:mi|move)\s`)

	// shares is throwing away what all copies of a repository share: a stash, or
	// a branch that is not merged.
	shares = regexp.MustCompile(`(?i)\bstash\s+(?:drop|clear)\b|\bupdate-ref\b[^;&|\n]*\s(?:-d|--delete|--stdin)\b|\breflog\s+(?:delete|expire)\b|` +
		`\bbranch\b[^;&|\n]*\s(?-i:-[a-zA-Z]*D)|\bbranch\b[^;&|\n]*\s(?-i:-[a-z]*(?:d[a-z]*f|f[a-z]*d))|` +
		`\bbranch\b[^;&|\n]*\s(?-i:-[a-z]*d|--del)[^;&|\n]*\s(?-i:-[a-z]*f|--fo)|\bbranch\b[^;&|\n]*\s(?-i:-[a-z]*f|--fo)[^;&|\n]*\s(?-i:-[a-z]*d|--del)`)
	// twice is what makes that git deletes whole repositories too.
	twice = regexp.MustCompile(`\bclean\b[^;&|\n]*\s(?:-\w*f\w*f|(?:-\w*f\w*|--force)\s[^;&|\n]*(?:-\w*f|--force))`)

	links = regexp.MustCompile(`(?i)` + begins + `(?:ln|link|mount|subst)(?:\.exe)?\s|mklink|symlink|symboliclink|hardlink|junction|\bcp\b[^;&|\n]*\s(?:-[a-z]*[sl]|--symbolic|--link)`)

	glued = regexp.MustCompile("[\\\\`]\r?\n|['\"\\\\`]")
	texts = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// looks reports whether a command fits, as it is written, with its quotes taken
// out, or with a word for each text between quotes.
func looks(r *regexp.Regexp, command string) bool {
	return r.MatchString(command) || r.MatchString(glued.ReplaceAllString(command, "")) || r.MatchString(texts.ReplaceAllString(command, "q"))
}

// Deletes reports whether a text looks as if it deletes whole folders.
func Deletes(command string) bool { return looks(deletes, command) }

// Shares reports whether a text looks as if it throws away a stash or a branch
// that is not merged.
func Shares(command string) bool { return looks(shares, command) }

func (p *plan) bad(text string) bool {
	return Deletes(text) || looks(moving, text) || p.power && looks(movingPower, text) || Loses(text) || Shares(text)
}

// What a step does.
const (
	Delete = iota // whole folders, or what is in them
	Move          // something to another place
	Throw         // work that is not committed
)

// An Act is one thing that a command does to files that are there.
type Act struct {
	What  int
	Dirs  []string // it can be in; "" if that is not known
	Files []Word
	To    Word // of a move

	Below   []string // for find: only what has one of these names, below the files
	Hidden  bool     // a pattern can also stand for a name with a dot in front
	Repos   bool     // for a throw: also whole repositories
	Maybe   bool     // only if it is a folder
	Changed bool     // a program before it can have changed what is there
}

// A Word is a word of a command, if it is known what it is.
type Word struct {
	Text  string
	Known bool
	Glob  bool // it is a pattern

	Quoted bool // the signs of a pattern in it are only signs
}

type plan struct {
	power bool
	src   string
	acts  []Act

	not     bool                  // something in it cannot be told
	changed bool                  // a program ran that can change files
	linked  bool                  // a step made a link
	kept    bool                  // a text that looks like a command is in a file or a variable
	options bool                  // options of rm can be in a variable
	hidden  bool                  // patterns are wider than usual
	cdpath  bool                  // cd can go elsewhere than it says
	gitenv  bool                  // git can be told to work elsewhere
	known   map[*syntax.Stmt]bool // the steps that are read
	steps   int
	deep    int
}

// Plan gives what a command deletes, moves and throws away, in that order. It
// is not ok if the command does or may do more of that than can be told. now is
// where it runs, or nothing if that is not known.
func Plan(command, now string, power bool) (acts []Act, ok bool) {
	p := &plan{power: power, src: command, known: map[*syntax.Stmt]bool{}}
	defer func() {
		if recover() != nil { // as in Of
			acts, ok = nil, !p.bad(command)
		}
	}()
	if len(command) > 16<<10 || strings.ContainsRune(command, 0) || !p.read(command, []string{now}) {
		return nil, !p.bad(command)
	}
	return p.acts, !p.not
}

func (p *plan) read(command string, in []string) bool {
	if p.deep++; p.deep > 4 {
		return false
	}
	was := p.src
	p.src = command
	defer func() { p.src, p.deep = was, p.deep-1 }()
	if p.power {
		p.readPower(command, in)
		return true
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	p.list(f.Stmts, in)
	// A step in a place that nothing above looks at.
	syntax.Walk(f, func(n syntax.Node) bool {
		if s, ok := n.(*syntax.Stmt); ok && !p.known[s] {
			p.not = p.not || p.bad(p.text(s))
		}
		return true
	})
	return true
}

func both(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(out) > 20 {
		return []string{""}
	}
	return out
}

func (p *plan) list(list []*syntax.Stmt, in []string) []string {
	for _, s := range list {
		in = both(p.stmt(s, in))
	}
	return in
}

// stmt reads one step, and gives the folders after it if it went well and if it
// did not.
func (p *plan) stmt(s *syntax.Stmt, in []string) (well, not []string) {
	if p.steps++; p.steps > 3000 {
		p.not = true
	}
	p.known[s] = true
	if p.not {
		return in, in
	}
	for _, x := range s.Redirs {
		p.inner(x, in)
	}
	well, not = in, in
	switch c := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		well, not = p.call(s, c, in)
	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.AndStmt:
			a, b := p.stmt(c.X, in)
			well, not = p.stmt(c.Y, a)
			not = both(not, b)
		case syntax.OrStmt:
			a, b := p.stmt(c.X, in)
			well, not = p.stmt(c.Y, b)
			well = both(well, a)
		default: // a pipe
			p.stmt(c.X, in)
			said := p.text(c.X)
			if took, file := p.takesText(c.Y); p.bad(said) {
				p.not = p.not || !took
				p.kept = p.kept || file
			}
			a, b := p.stmt(c.Y, in)
			well, not = both(in, a), both(in, b) // zsh runs the last one itself
		}
	default:
		if writes(s) && p.bad(p.text(s)) {
			p.kept = true
		}
		out := p.compound(s.Cmd, in)
		well, not = out, out
	}
	if s.Negated {
		well, not = not, well
	}
	if s.Background || s.Coprocess {
		return in, in
	}
	return well, not
}

func (p *plan) compound(c syntax.Command, in []string) []string {
	switch c := c.(type) {
	case *syntax.Block:
		return p.list(c.Stmts, in)
	case *syntax.Subshell:
		p.list(c.Stmts, in)
		return in
	case *syntax.IfClause:
		out := []string{}
		for ; c != nil; c = c.Else {
			if len(c.Cond) > 0 {
				in = p.list(c.Cond, in)
			}
			out = both(out, p.list(c.Then, in))
		}
		return both(out, in)
	case *syntax.WhileClause:
		return p.loop(append(slices.Clone(c.Cond), c.Do...), in)
	case *syntax.ForClause:
		p.inner(c.Loop, in)
		if text := p.text(c.Loop); p.bad(text) || optional.MatchString(text) {
			p.kept, p.options = p.kept || p.bad(text), true
		}
		return p.loop(c.Do, in)
	case *syntax.CaseClause:
		p.inner(c.Word, in)
		out := in
		for _, x := range c.Items {
			for _, w := range x.Patterns {
				p.inner(w, in)
			}
			out = both(out, p.list(x.Stmts, in))
		}
		return out
	case *syntax.TimeClause:
		if c.Stmt != nil {
			return both(p.stmt(c.Stmt, in))
		}
		return in
	case *syntax.DeclClause:
		for _, a := range c.Args {
			p.assign(a, in)
		}
		return in
	case *syntax.TestClause, *syntax.ArithmCmd, *syntax.LetClause:
		p.inner(c, in)
		return in
	case *syntax.CoprocClause:
		if c.Name != nil {
			p.inner(c.Name, in)
		}
		p.stmt(c.Stmt, in)
		return in
	}
	// A function can give any name another meaning.
	p.not = p.not || p.bad(p.src)
	p.changed = true
	return []string{""}
}

// loop reads twice what can run more often, for what one time does to the next.
func (p *plan) loop(list []*syntax.Stmt, in []string) []string {
	once := both(in, p.list(list, in))
	again := both(once, p.list(list, once))
	if len(again) > len(once) {
		p.list(list, []string{""})
		return []string{""}
	}
	return again
}

// inner reads the commands inside words.
func (p *plan) inner(n syntax.Node, in []string) {
	syntax.Walk(n, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst:
			p.list(x.Stmts, in)
			return false
		case *syntax.ProcSubst:
			p.list(x.Stmts, in)
			return false
		}
		return true
	})
}

// text gives how something is written, with the texts below it that belong to it.
func (p *plan) text(n syntax.Node) string {
	cut := func(n syntax.Node) string {
		from, to := int(n.Pos().Offset()), int(n.End().Offset())
		if from > to || to > len(p.src) {
			return p.src
		}
		return p.src[from:to]
	}
	out := cut(n)
	syntax.Walk(n, func(n syntax.Node) bool {
		if r, ok := n.(*syntax.Redirect); ok && r.Hdoc != nil {
			out += "\n" + cut(r.Hdoc)
		}
		return true
	})
	return out
}

var (
	// risky are variables that a program runs, or that change what a shell does.
	risky    = regexp.MustCompile(`(?i)editor|pager|command|prompt|env$|askpass|ssh|^git_|^bash|^ifs$|^globignore$`)
	optional = regexp.MustCompile(`(?:^|[=\s"'(])-[a-zA-Z]*[rR]`)
)

func (p *plan) assign(a *syntax.Assign, in []string) {
	p.inner(a, in)
	name := ""
	if a.Name != nil {
		name = a.Name.Value
	}
	text := p.text(a)
	if p.bad(text) {
		p.kept = true
		p.not = p.not || risky.MatchString(name)
	}
	p.options = p.options || optional.MatchString(text)
	p.cdpath = p.cdpath || name == "CDPATH"
	p.gitenv = p.gitenv || strings.HasPrefix(name, "GIT_")
}

// writes reports whether what a step says goes to a file.
func writes(s *syntax.Stmt) bool {
	return slices.ContainsFunc(s.Redirs, func(x *syntax.Redirect) bool {
		switch x.Op {
		case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.DplIn:
			return false
		}
		to := x.Word.Lit()
		return to != "/dev/null" && to != "1" && to != "2"
	})
}

// literal gives what a shell makes of a word, if nothing has to be filled in.
func literal(w *syntax.Word) Word {
	var b strings.Builder
	quoted, open := false, false // signs of a pattern
	for i, x := range w.Parts {
		switch x := x.(type) {
		case *syntax.Lit:
			v := x.Value
			if i == 0 && strings.IndexByte("~=", v[0]) >= 0 { // the second in zsh
				return Word{}
			}
			for j := 0; j < len(v); j++ {
				if v[j] == '\\' && j+1 < len(v) {
					if j++; v[j] == '\n' {
						continue
					}
					quoted = quoted || strings.IndexByte("*?[", v[j]) >= 0
				} else {
					open = open || strings.IndexByte("*?[", v[j]) >= 0
				}
				b.WriteByte(v[j])
			}
		case *syntax.SglQuoted:
			if x.Dollar {
				return Word{}
			}
			quoted = quoted || globbed(x.Value)
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, y := range x.Parts {
				l, ok := y.(*syntax.Lit)
				if !ok || x.Dollar {
					return Word{}
				}
				v := l.Value
				for j := 0; j < len(v); j++ {
					if v[j] == '\\' && j+1 < len(v) && strings.IndexByte("$`\"\\\n", v[j+1]) >= 0 {
						if j++; v[j] == '\n' {
							continue
						}
					}
					quoted = quoted || strings.IndexByte("*?[", v[j]) >= 0
					b.WriteByte(v[j])
				}
			}
		default:
			return Word{}
		}
	}
	return Word{Text: b.String(), Known: !quoted || !open, Glob: open, Quoted: quoted}
}

func (p *plan) words(list []*syntax.Word) (out []Word) {
	for _, w := range list {
		if fan(w) == 1 {
			out = append(out, literal(w))
			continue
		}
		if n := fan(w); n == 0 || n > 200 {
			out = append(out, Word{})
			continue
		}
		split := &syntax.Word{Parts: slices.Clone(w.Parts)}
		syntax.SplitBraces(split)
		for _, x := range expand.Braces(split) {
			out = append(out, literal(x))
		}
	}
	return out
}

func known(words []Word) bool {
	return !slices.ContainsFunc(words, func(w Word) bool { return !w.Known })
}

var (
	usual   = regexp.MustCompile(`^(?:/usr/bin/|/bin/)?([\w.@+-]+|\[|:)$`)
	shells  = strings.Fields(`sh bash zsh dash ksh`)
	runsIt  = regexp.MustCompile(`^-[a-z]*c$`)
	says    = strings.Fields(`echo printf cat head tail wc ls grep diff jq cut tr uniq tee`)
	saysGit = strings.Fields(`add commit diff grep log show status tag blame`)
	saysHub = strings.Fields(`create edit comment view list status checks diff review`)
	still   = strings.Fields(`mkdir touch chmod true false test [ : pwd sleep`)
	lost    = strings.Fields(`pushd popd eval source . exec command builtin`)
	names   = strings.Fields(`alias unalias hash enable trap`)
)

// speaks reports whether a program only reads, says or keeps what it is told,
// and runs nothing of that.
func speaks(words []Word) bool {
	if len(words) == 0 || !words[0].Known {
		return false
	}
	m := usual.FindStringSubmatch(words[0].Text)
	if m == nil || slices.ContainsFunc(words[1:], func(w Word) bool { return runs.MatchString(w.Text) && !strings.Contains(w.Text, " ") }) {
		return false
	}
	at := func(i int) string {
		if i < len(words) && words[i].Known {
			return words[i].Text
		}
		return ""
	}
	switch name := strings.TrimSuffix(m[1], ".exe"); name {
	case "git":
		return slices.Contains(saysGit, at(1)) && !slices.ContainsFunc(words[2:], func(w Word) bool { return strings.HasPrefix(w.Text, "-O") || strings.HasPrefix(w.Text, "--op") })
	case "gh":
		return slices.Contains([]string{"pr", "issue"}, at(1)) && slices.Contains(saysHub, at(2))
	default:
		return slices.Contains(says, name)
	}
}

// takesText reports whether a step only reads or keeps what comes through a
// pipe, and whether it keeps that in a file.
func (p *plan) takesText(s *syntax.Stmt) (ok, file bool) {
	c, is := s.Cmd.(*syntax.CallExpr)
	if !is || len(c.Assigns) > 0 || p.starts(s) {
		return false, false
	}
	words := p.words(c.Args)
	return speaks(words), writes(s) || len(words) > 0 && strings.HasSuffix(words[0].Text, "tee")
}

// starts reports whether a step gives what it says to a command inside it.
func (p *plan) starts(s *syntax.Stmt) (yes bool) {
	syntax.Walk(s, func(n syntax.Node) bool {
		if _, ok := n.(*syntax.ProcSubst); ok {
			yes = true
		}
		return !yes
	})
	return yes
}

// other is a program that is not known.
func (p *plan) other(text string) {
	p.not = p.not || p.kept || p.bad(text)
	p.linked = p.linked || looks(links, text)
	p.changed = true
}

func (p *plan) call(s *syntax.Stmt, c *syntax.CallExpr, in []string) (well, not []string) {
	for _, a := range c.Assigns {
		if len(c.Args) == 0 {
			p.assign(a, in)
			continue
		}
		p.inner(a, in)
	}
	for _, w := range c.Args {
		p.inner(w, in)
	}
	if len(c.Args) == 0 {
		return in, in
	}
	return p.step(p.words(c.Args), p.text(s), in, len(c.Assigns) > 0, s)
}

// step reads one program with its words. s is nothing in PowerShell.
func (p *plan) step(words []Word, text string, in []string, env bool, s *syntax.Stmt) (well, not []string) {
	m := []string(nil)
	if len(words) > 0 && words[0].Known {
		m = usual.FindStringSubmatch(words[0].Text)
	}
	if m == nil {
		p.other(text)
		return in, in
	}
	name, args := m[1], words[1:]
	if p.power || runtime.GOOS == "windows" {
		name = strings.ToLower(name)
	}
	name = strings.TrimSuffix(name, ".exe")
	if env && (p.bad(text) || name == "cd") {
		// What stands before it can change what it does.
		p.not = p.not || p.bad(text)
		return []string{""}, []string{""}
	}
	if !env && speaks(append([]Word{{Text: name, Known: true}}, args...)) && (s == nil || !p.starts(s)) {
		if p.bad(text) && (s != nil && writes(s) || name == "tee") {
			p.kept = true
		}
		return in, in
	}
	if p.power {
		if out, ok := p.stepPower(name, args, in); ok {
			return out, in
		}
	}
	switch {
	case name == "cd":
		return p.cd(args, in), in
	case slices.Contains(lost, name):
		p.other(text)
		return []string{""}, []string{""}
	case slices.Contains(names, name):
		p.not = p.not || p.bad(p.src)
	case name == "shopt" || name == "setopt":
		p.hidden = true
	case name == "set" && strings.Contains(strings.ToLower(text), "p"): // of pipefail, or physical
		p.not = p.not || p.bad(text)
		if !strings.Contains(text, "pipefail") || strings.Contains(text, "P") || strings.Contains(text, "physical") {
			return []string{""}, []string{""}
		}
	case name == "rm" && !p.power:
		p.rm(args, text, in)
	case name == "mv" && !p.power:
		p.mv(args, in)
	case name == "find" && !p.power:
		p.find(args, text, in)
	case name == "git":
		p.git(args, text, in)
	case slices.Contains(shells, name) && !p.power:
		p.shell(args, text, in, s)
	case slices.Contains(still, name) && !p.bad(text):
	default:
		if list, ok := rimraf(name, args); ok {
			p.rimraf(list, in)
			break
		}
		p.other(text)
	}
	return in, in
}

func (p *plan) cd(args []Word, in []string) (out []string) {
	if len(args) != 1 || !args[0].Known || args[0].Glob || args[0].Text == "" || strings.HasPrefix(args[0].Text, "-") {
		return []string{""}
	}
	plain := strings.HasPrefix(args[0].Text, "/") || strings.HasPrefix(args[0].Text, ".")
	for _, d := range in {
		to, ok := Raw(d, args[0].Text, p.power)
		if !ok || p.cdpath && !plain {
			to = ""
		} else {
			to = clean(to)
		}
		out = both(out, []string{to})
	}
	return out
}

func (p *plan) act(a Act) {
	if p.linked || !known(a.Files) || a.What == Move && !a.To.Known || len(a.Files) == 0 { // it can be behind that link by now
		p.not = true
		return
	}
	if len(a.Dirs) == 0 {
		a.Dirs = []string{""}
	}
	a.Changed = p.changed
	a.Hidden = a.Hidden || p.hidden || p.power
	p.acts = append(p.acts, a)
}

func (p *plan) rm(args []Word, text string, in []string) {
	files, deep, all := []Word{}, false, false
	for _, w := range args {
		switch {
		case all || !w.Known || !strings.HasPrefix(w.Text, "-") || w.Text == "-":
			files = append(files, w)
		case w.Text == "--":
			all = true
		case strings.HasPrefix(w.Text, "--"):
			deep = deep || strings.HasPrefix("--recursive", w.Text)
		default:
			deep = deep || strings.ContainsAny(w.Text, "rR")
		}
	}
	if !known(files) && (p.options || Deletes(text)) {
		deep = true
	}
	// Without this, git works in the folder around it.
	deep = deep || slices.ContainsFunc(files, func(w Word) bool {
		name := strings.ToLower(path.Base(w.Text))
		fits, _ := path.Match(name, ".git")
		return w.Known && (name == ".git" || w.Glob && fits && (name[0] == '.' || p.hidden))
	})
	if deep && len(files) > 0 {
		p.act(Act{What: Delete, Dirs: in, Files: files})
	}
}

var flagsMv = strings.Fields(`--force --no-clobber --verbose --update --interactive --no-target-directory`)

func (p *plan) mv(args []Word, in []string) {
	a := Act{What: Move, Dirs: in}
	into, all := false, false
	for i := 0; i < len(args); i++ {
		w := args[i]
		switch to, is := strings.CutPrefix(w.Text, "--target-directory="); {
		case !w.Known:
			p.not = true
			return
		case all || !strings.HasPrefix(w.Text, "-"):
			a.Files = append(a.Files, w)
		case w.Text == "--":
			all = true
		case is:
			a.To, into = Word{Text: to, Known: true}, true
		case (w.Text == "-t" || w.Text == "--target-directory") && i+1 < len(args):
			i++
			a.To, into = args[i], true
		case slices.Contains(flagsMv, w.Text), len(w.Text) > 1 && strings.Trim(w.Text[1:], "fnvuibT") == "":
		default:
			p.not = true
			return
		}
	}
	if !into && len(a.Files) > 0 {
		a.To, a.Files = a.Files[len(a.Files)-1], a.Files[:len(a.Files)-1]
	}
	// One word can also stand for all of them.
	p.not = p.not || len(a.Files) == 0 && len(args) > 0 && (!a.To.Known || a.To.Glob)
	if len(a.Files) > 0 {
		p.act(a)
		p.changed = true
	}
}

// find reads a find. It follows no links by itself.
func (p *plan) find(args []Word, text string, in []string) {
	a := Act{What: Delete, Dirs: in, Hidden: true}
	i := 0
	for ; i < len(args) && (!args[i].Known || !strings.HasPrefix(args[i].Text, "-") && !slices.Contains([]string{"(", "!"}, args[i].Text)); i++ {
		a.Files = append(a.Files, args[i])
	}
	if len(a.Files) == 0 {
		a.Files = []Word{{Text: ".", Known: true}}
	}
	gone, either := false, false
	// Without a place it is here, but after some options that still comes.
	follows := i == 0 && len(args) > 0 && !slices.Contains(strings.Fields("-name -iname -type -maxdepth -mindepth -delete"), args[0].Text)
	for ; i < len(args); i++ {
		switch w := args[i].Text; w {
		case "-L", "-H", "-follow", "-files0-from":
			follows = true
		case "-o", "-or", "!", "-not", "(", ")", ",":
			either = true
		case "-name", "-iname":
			if i++; i < len(args) && args[i].Known && !gone {
				a.Below = append(a.Below, args[i].Text)
			}
		case "-delete":
			gone = true
		case "-exec", "-execdir", "-ok", "-okdir":
			run := []Word{}
			for i++; i < len(args) && args[i].Text != ";" && !(args[i].Text == "+" && args[i-1].Text == "{}"); i++ {
				run = append(run, args[i])
			}
			if len(run) > 0 && run[0].Text == "rm" {
				gone = true
				for _, x := range run[1:] {
					if !x.Known || x.Text != "{}" && !strings.HasPrefix(x.Text, "-") {
						p.not = true
					}
				}
			} else if !speaks(run) {
				said := []string{}
				for _, x := range run {
					said = append(said, x.Text)
				}
				p.other(strings.Join(said, " ") + " ")
				p.not = p.not || !known(run) && p.bad(text)
			}
		}
	}
	if !gone {
		p.not = p.not || !known(args) && Deletes(text)
		return
	}
	if either {
		a.Below = nil
	}
	p.not = p.not || follows
	p.act(a)
}

var flagsRimraf = strings.Fields(`-v --verbose -g --glob --no-glob -G`)

// rimraf gives the words of rimraf, a deletion that projects use on all systems.
func rimraf(name string, args []Word) ([]Word, bool) {
	is := func(s string) bool { return s == "rimraf" || strings.HasPrefix(s, "rimraf@") }
	if name == "rimraf" {
		return args, true
	}
	if !slices.Contains([]string{"npx", "bunx", "pnpm", "yarn"}, name) {
		return nil, false
	}
	for i, w := range args {
		if is(w.Text) {
			return args[i+1:], true
		} else if !slices.Contains([]string{"-y", "--yes", "exec", "dlx"}, w.Text) {
			break
		}
	}
	return nil, false
}

func (p *plan) rimraf(args []Word, in []string) {
	a := Act{What: Delete, Dirs: in, Hidden: true}
	for _, w := range args {
		if strings.HasPrefix(w.Text, "-") && slices.Contains(flagsRimraf, w.Text) {
			continue
		}
		if !w.Known || strings.HasPrefix(w.Text, "-") || strings.ContainsAny(w.Text, "{}()!+@") {
			p.not = true
			return
		}
		w.Glob, w.Quoted = globbed(w.Text), false // it can read a pattern itself
		a.Files = append(a.Files, w)
	}
	if len(a.Files) > 0 {
		p.act(a)
	}
	p.changed = true
}

func (p *plan) git(args []Word, text string, in []string) {
	elsewhere := p.gitenv
	for len(args) > 1 && args[0].Known && (args[0].Text == "-C" || args[0].Text == "--no-pager") {
		if args[0].Text == "-C" {
			in = p.cd(args[1:2], in)
			args = args[1:]
		}
		args = args[1:]
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0].Text
	}
	if !speaks(append([]Word{{Text: "git", Known: true}}, args...)) && Shares(text) {
		p.not = true
	}
	switch {
	case sub == "" || strings.HasPrefix(sub, "-"):
		p.other(text)
	case slices.Contains(saysGit, sub) && speaks(append([]Word{{Text: "git", Known: true}}, args...)):
	case sub == "rm":
		a := Act{What: Delete, Dirs: in}
		odd := elsewhere
		for _, w := range args[1:] {
			odd = odd || strings.HasPrefix(w.Text, "--pathspec") || strings.HasPrefix(w.Text, ":") || w.Glob || w.Quoted
			if !w.Known || !strings.HasPrefix(w.Text, "-") {
				a.Files = append(a.Files, w)
			}
		}
		if Deletes(text) { // else only files
			p.not = p.not || odd
			p.act(a)
		}
	case sub == "mv": // only in its repository
		p.changed = true
	case Loses(text) && slices.Contains([]string{"reset", "clean", "restore", "checkout"}, sub):
		if elsewhere {
			p.not = true
			return
		}
		p.act(Act{What: Throw, Dirs: in, Files: []Word{{Text: ".", Known: true}}, Repos: looks(twice, text)})
		p.changed = true
	default:
		p.other(text)
	}
}

// shell reads the command that another shell gets, as Codex writes them all.
func (p *plan) shell(args []Word, text string, in []string, s *syntax.Stmt) {
	if len(args) == 2 && args[0].Known && runsIt.MatchString(args[0].Text) && args[1].Known {
		if !p.read(args[1].Text, in) {
			p.other(text)
		}
		return
	}
	if s != nil && len(s.Redirs) == 1 && (len(args) == 0 || len(args) == 1 && args[0].Text == "-s") {
		if doc := s.Redirs[0].Hdoc; doc != nil && doc.Lit() != "" && !strings.Contains(doc.Lit(), `\`) {
			if p.read(doc.Lit(), in) {
				return
			}
		}
	}
	p.other(text)
}

// Raw gives the full path of a word in a folder, with all that is in it still in
// it. It is not ok if it cannot be told on which disk or in which folder.
func Raw(dir, p string, power bool) (string, bool) {
	if p == "" {
		return "", false
	}
	if runtime.GOOS != "windows" {
		if p[0] != '/' {
			return dir + "/" + p, dir != ""
		}
		return p, true
	}
	p = strings.ReplaceAll(p, "/", `\`)
	drive := len(p) > 1 && p[1] == ':'
	rest := p
	if drive {
		rest = p[2:]
	}
	switch {
	case strings.ContainsAny(rest, `:<>|"`), strings.HasPrefix(p, `\\`), drive && !strings.HasPrefix(rest, `\`), p[0] == '\\' && power:
		return "", false
	case drive:
		return p, true
	case p[0] != '\\':
		return dir + `\` + p, dir != ""
	}
	// As Git Bash writes it. All else there is in its own folder.
	first, more, _ := strings.Cut(p[1:], `\`)
	if len(first) == 1 {
		return strings.ToUpper(first) + `:\` + more, true
	}
	if first == "tmp" {
		return (&reader{}).full(`C:\`, "/tmp") + `\` + more, true
	}
	return "", false
}

// clean takes . and .. out of a full path, as cd does.
func clean(p string) string {
	if runtime.GOOS != "windows" {
		return path.Clean(p)
	}
	return p[:2] + strings.ReplaceAll(path.Clean(strings.ReplaceAll(p[2:], `\`, "/")), "/", `\`)
}
