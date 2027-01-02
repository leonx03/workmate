package kinds

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// What a command deletes in auto mode. It is read by the reader of the kinds,
// step by step. A step that has nothing to do with deleting does not have to be
// understood. One that does, and is not understood, is judged by its text.

// A Loss is something that a command takes away.
type Loss struct {
	Path  string // in full, if that is known
	Whole bool   // with all that is in it; else it is a file, or goes to another place
	Below string // not the path, but what has such a name somewhere in it
	After bool   // a step before it moved something there or made a link of it
	From  bool   // it only goes elsewhere: is it in a place of the session?
	All   bool   // not the path, but all that is in it
	Kept  bool   // git keeps it
}

type gone struct {
	may     func(Loss) bool
	src     string
	at      string    // where patterns are looked up
	until   time.Time // looking on the disk may take
	got     []string  // the words of a step in PowerShell
	vague   bool      // variables can have another value than it seems
	said    bool      // a step only said something about deleting
	moved   []string  // where something came from another place, or a link
	foreign []string  // the same, but from outside the places of the session

	listed []string // what a pipe of PowerShell lists, and only what has this name
	named  string
}

const putters = `(?:rm|ri|rd|rmdir|del|erase|remove-item|mv|mi|move|move-item|ren|rni|rename-item)`

var (
	// shares is throwing away what all copies of a repository share: a stash, or
	// a branch by force.
	shares = regexp.MustCompile(`(?i)\bgit(?:\.exe)?["']?(?:\s+-\S+(?:\s+[^\s-]\S*)?)*?\s+(?:stash\s+(?:drop|clear)\b|update-ref\b[^;&|\n]*\s(?:-d|--delete|--stdin)\b|` +
		`branch\b[^;&|\n]*\s(?-i:-[a-zA-Z]*D|-[a-z]*(?:d[a-z]*f|f[a-z]*d)|(?:-[a-z]*d|--del[a-z]*)\s(?:[^;&|\n]*\s)?(?:-[a-z]*f|--force)|(?:-[a-z]*f|--force)\s(?:[^;&|\n]*\s)?(?:-[a-z]*d|--del[a-z]*))(?:[\s;&|"']|$))`)
	// gits is taking away what can be the .git of a copy, or a whole copy.
	gits = regexp.MustCompile(`(?is)` + begins + putters + `(?:\.exe)?\s.*\.(?:git(?:[\s/\\"',;&|)]|$)|\S*[*?\[])|\bworktree\s+remove\b`)

	putter  = regexp.MustCompile(`^` + putters + `$`)
	mover   = regexp.MustCompile(`^(?:mv|mi|move|move-item|ren|rni|rename-item|ln|link|mount|subst|mklink)$`)
	leaves  = strings.Fields("eval source . pushd popd push-location pop-location builtin command alias trap exec")
	sets    = strings.Fields("read set unset mapfile readarray getopts shopt")
	says    = strings.Fields("echo printf cat grep egrep fgrep rg ag gh write-output write-host select-string sls findstr")
	gitSays = strings.Fields("commit log grep tag show notes diff")
	lister  = regexp.MustCompile(`(?i)^(?:get-childitem|gci|ls|dir)$`)
	valued  = regexp.MustCompile(`^-(?:erroraction|ea|warningaction|include|exclude|filter)$`)
	links   = regexp.MustCompile(`(?i)symboliclink|junction|` + begins + `(?:mv|ln|mklink|move-item)\s`)
	// follows is what makes find begin elsewhere than its words say.
	follows = regexp.MustCompile(`^-(?:[LHPD]|O\d|follow|files0-from.*)$`)
	quotes  = regexp.MustCompile(`\\\n|["'\\]`) // in a word or around it
	// broad is the last name of a pattern for all that is in a folder.
	broad   = regexp.MustCompile(`^(?:[.*?]|\[[^\]]*\])*[*?\]][.*?]*$`)
	envTemp = regexp.MustCompile(`(?i)env:te?mp\b`)
	inTemp  = regexp.MustCompile(`(?i)\$env:te?mp[\\/]`)
	folded  = regexp.MustCompile("`\r?\n")
)

func risky(text string) bool {
	return Deletes(quotes.ReplaceAllString(text, "")) || shares.MatchString(text) || gits.MatchString(text)
}

// Spares reports whether a command takes away nothing but what may go. It is
// not so if that cannot be told.
func Spares(command string, w Where, may func(Loss) bool) (ok bool) {
	if !risky(command) {
		return true
	}
	defer func() {
		if recover() != nil { // as in Of
			ok = false
		}
	}()
	if w.Now == "" {
		w.Now = w.Dir
	}
	r := &reader{Where: w, dirs: []string{w.Now}, vars: map[string]string{}, gone: &gone{may: may, until: time.Now().Add(5 * time.Second)}}
	return r.read(command, w.Power)
}

func (r *reader) list(dir string) ([]fs.DirEntry, error) {
	if time.Now().After(r.until) {
		panic("this takes too long")
	}
	if !r.looks(dir) {
		return nil, fs.ErrPermission
	}
	return os.ReadDir(dir)
}

func (r *reader) looks(path string) bool { return r.Look == nil || r.Look(path) }

func (r *reader) forget() { r.vars, r.vague = map[string]string{}, true }

// temporary gives the value of a variable for the folder for temporary files.
// Agents have those of the app, unless the command changes them, or the agent has a folder of its own.
func (r *reader) temporary(name string) string {
	if r.gone == nil || r.vague || r.Temp != "" || !slices.Contains([]string{"TMPDIR", "TEMP", "TMP"}, name) {
		return ""
	}
	return filepath.ToSlash(os.Getenv(name))
}

// asBefore reads a step as for its kind.
func (r *reader) asBefore(read func() bool) bool {
	was := r.gone
	r.gone = nil
	defer func() { r.gone = was }()
	return read()
}

// apart reads what cannot change the folder of what comes after it.
func (r *reader) apart(read func() bool) bool {
	was := slices.Clone(r.dirs)
	defer func() { r.dirs = was }()
	return read()
}

// nested reads the commands inside words.
func (r *reader) nested(n syntax.Node) bool {
	ok := true
	syntax.Walk(n, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst:
			ok = ok && r.apart(func() bool { return r.stmts(x.Stmts, false) })
			return false
		case *syntax.ProcSubst:
			ok = ok && r.apart(func() bool { return r.stmts(x.Stmts, false) })
			return false
		case *syntax.ParamExp:
			if x.Exp != nil && (x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull) {
				r.forget()
			}
		}
		return ok
	})
	return ok
}

func (r *reader) text(n syntax.Node) string {
	return r.src[n.Pos().Offset():n.End().Offset()]
}

func (r *reader) look(s *syntax.Stmt, top bool) bool {
	text := r.text(s)
	for _, x := range s.Redirs {
		if !r.nested(x) {
			return false
		}
		if x.Hdoc != nil {
			text += "\n" + r.text(x.Hdoc)
		}
	}
	switch c := s.Cmd.(type) {
	case nil:
		return true
	case *syntax.CallExpr:
		return r.nested(c) && r.simple(s, c, text, top && !s.Negated)
	case *syntax.TimeClause:
		return c.Stmt == nil || r.stmt(c.Stmt, false)
	case *syntax.BinaryCmd:
		if c.Op == syntax.AndStmt || c.Op == syntax.OrStmt {
			return r.stmt(c.X, top && c.Op == syntax.AndStmt) && r.stmt(c.Y, false)
		}
		was := r.said
		r.said = false
		ok := r.stmt(c.X, false)
		if r.said { // the next program can run what it hears
			ok = ok && r.asBefore(func() bool { return r.stmt(c.Y, false) })
		}
		r.said = r.said || was
		return ok && r.stmt(c.Y, false)
	case *syntax.Block:
		return r.stmts(c.Stmts, false)
	case *syntax.Subshell:
		return r.apart(func() bool { return r.stmts(c.Stmts, false) })
	case *syntax.IfClause:
		for ; c != nil; c = c.Else {
			if !r.stmts(c.Cond, false) || !r.stmts(c.Then, false) {
				return false
			}
		}
		return true
	case *syntax.WhileClause:
		return r.stmts(c.Cond, false) && r.stmts(c.Do, false)
	case *syntax.ForClause:
		if _, _, ok := r.items(c); ok && r.nested(c.Loop) {
			return r.loop(c)
		}
		r.forget()
		return r.nested(c.Loop) && r.stmts(c.Do, false)
	}
	r.forget()
	r.dirs = append(r.dirs, "")
	return !risky(text)
}

func (r *reader) simple(s *syntax.Stmt, c *syntax.CallExpr, text string, top bool) bool {
	if len(c.Args) == 0 {
		if r.vague || !r.call(c, top) {
			r.forget()
		}
		return !risky(text)
	}
	words, known := r.words(c.Args)
	if known = known && len(words) > 0; !known {
		words = nil
		for _, w := range c.Args {
			words = append(words, w.Lit())
		}
	}
	if slices.ContainsFunc(c.Assigns, func(a *syntax.Assign) bool { return a.Name != nil && r.temporary(a.Name.Value) != "" }) {
		r.forget() // the program can have another folder for temporary files
	}
	return r.step(step{words: words, known: known, text: text, top: top,
		fill: func(dir string) ([]string, bool) {
			r.at = dir
			defer func() { r.at = "" }()
			return r.words(c.Args)
		},
		before: func() bool { return r.stmt(s, false) },
		// A text in a file that is named again can be run.
		kept: slices.ContainsFunc(s.Redirs, func(x *syntax.Redirect) bool {
			to := ""
			if x.Word != nil && x.Hdoc == nil {
				to = filepath.Base(strings.Trim(r.text(x.Word), `"'`))
			}
			return strings.HasPrefix(x.Op.String(), ">") && to != "" && to != "null" && strings.Count(r.src, to) > 1 && len(to) > 1
		})})
}

// A step is one program with its words.
type step struct {
	words  []string
	known  bool // else they are only what is written, without what a shell fills in
	text   string
	top    bool // it surely runs
	power  bool
	kept   bool
	fill   func(dir string) ([]string, bool) // the words in a folder, with its patterns
	before func() bool
}

func (r *reader) step(s step) bool {
	cmd := strings.TrimPrefix(strings.TrimPrefix(s.words[0], "/usr"), "/bin/")
	if s.power || runtime.GOOS == "windows" {
		cmd = strings.TrimSuffix(strings.ToLower(cmd), ".exe")
	}
	sub := ""
	if cmd == "git" {
		for i := 1; i < len(s.words) && sub == ""; i++ {
			switch a := s.words[i]; {
			case a == "-C" || a == "-c":
				i++
			case !strings.HasPrefix(a, "-"):
				sub = a
			}
		}
	}
	switch m := shell.FindStringSubmatch(s.words[0]); {
	case m != nil:
		was, sh := r.Power, strings.ToLower(m[2])
		r.Power = sh == "pwsh" || sh == "powershell" // which reads some paths in another way
		defer func() { r.Power = was }()
		return s.known && r.apart(func() bool { return r.inner(sh, s.words[1:]) }) || !risky(s.text)
	case cmd == "cd" || s.power && slices.Contains([]string{"set-location", "sl", "chdir"}, cmd):
		r.goes(s)
		return true
	case slices.Contains(leaves, cmd):
		r.forget()
		r.dirs = append(r.dirs, "")
		return !risky(s.text)
	case slices.Contains(sets, cmd):
		r.forget()
		return !risky(s.text)
	case putter.MatchString(cmd) && (s.power || cmd == "rm" || cmd == "mv" || cmd == "rmdir"), mover.MatchString(cmd),
		cmd == "find", cmd == "rsync" && Deletes(s.text), sub == "rm", sub == "worktree" && strings.Contains(s.text, "remove"):
		return r.takes(s, cmd, sub)
	case slices.Contains(says, cmd) || slices.Contains(gitSays, sub):
		if cmd == "printf" && strings.Contains(s.text, "-v") {
			r.forget()
		}
		if risky(s.text) {
			r.said = true
			return !s.kept
		}
		return true
	}
	if links.MatchString(s.text) { // through another program
		r.moved, r.foreign = []string{""}, []string{""}
	}
	return !risky(s.text) || !shares.MatchString(s.text) && !gits.MatchString(s.text) && r.asBefore(s.before)
}

// goes is a cd. If the folder is there, and nothing can keep the cd from
// running, what comes after it is only there.
func (r *reader) goes(s step) {
	args := slices.DeleteFunc(slices.Clone(s.words[1:]), func(a string) bool {
		return s.power && slices.Contains([]string{"-path", "-literalpath"}, strings.ToLower(a))
	})
	at := []string{}
	for _, d := range r.dirs {
		to := ""
		if s.known && len(args) == 1 && args[0] != "" && !strings.ContainsAny(args[0][:1], "-~") && !globbed(args[0]) {
			to = r.place(d, args[0])
		}
		at = append(at, to)
		if !s.top || !r.looks(to) {
			at = append(at, d)
		} else if st, err := os.Stat(to); err != nil || !st.IsDir() {
			at = append(at, d)
		}
	}
	slices.Sort(at)
	if r.dirs = slices.Compact(at); len(at) > 20 {
		r.dirs = []string{""}
	}
}

// place gives the full path of a word, or nothing if that cannot be told: up
// from a link is somewhere else than it says.
func (r *reader) place(dir, p string) string {
	flat := filepath.ToSlash(p)
	for i := range flat {
		if strings.HasPrefix(flat[i:], "..") && (i == 0 || flat[i-1] == '/') {
			if up := r.full(dir, p[:i]); !r.looks(up) {
				return ""
			} else if st, err := os.Lstat(up); err == nil && st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				return ""
			}
		}
	}
	if to := r.full(dir, p); p != "" && p[0] != '~' && filepath.IsAbs(to) {
		return to
	}
	return ""
}

// takes judges a step that deletes or moves.
func (r *reader) takes(s step, cmd, sub string) bool {
	moves := mover.MatchString(cmd)
	for _, dir := range r.dirs {
		words, ok := s.fill(dir)
		if !ok {
			if moves {
				r.moved, r.foreign = []string{""}, []string{""}
			}
			return !risky(s.text)
		}
		list, whole, below, keeps := []string{}, false, "", false
		switch args := words[1:]; {
		case cmd == "find":
			if !Deletes(s.text) {
				return true
			}
			if list, below, ok = found(args); !ok {
				return false
			}
			whole = true
		case cmd == "rsync":
			if list, whole = args[max(0, len(args)-1):], true; len(list) == 0 || strings.Contains(list[0], ":") {
				return false
			}
		case cmd == "git":
			for args[0] != sub {
				if args[0] == "-C" && len(args) > 1 {
					dir, args = r.place(dir, args[1]), args[1:]
				}
				args = args[1:]
			}
			if slices.Contains(args, "--cached") {
				return true
			}
			if list, whole = options(args[1:]); sub == "worktree" {
				list, whole = list[min(1, len(list)):], true
			} else if !slices.ContainsFunc(args, func(a string) bool {
				return strings.HasPrefix(a, "--f") || !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.Contains(a, "f")
			}) {
				whole, keeps = false, true
			}
		case s.power:
			if list, _, whole, ok = optionsPower(args); !ok {
				return !risky(s.text)
			}
			if len(list) == 0 {
				list, below = r.listed, r.named
			}
		default:
			list, whole = options(args)
		}
		if whole = whole && !moves; whole && len(list) == 0 {
			return false
		}
		if !s.power {
			for _, w := range s.words[1:] { // ** also stands for no folder at all
				if strings.Contains(w, "**/") {
					list = append(list, r.pattern(r.place(dir, strings.ReplaceAll(w, "**/", "")))...)
				}
			}
		}
		written := s.words[1:]
		if s.power {
			written = list
		}
		for _, w := range written {
			// Each name could go, but not all of them at once.
			full := r.place(dir, w)
			for whole && full != "" && globbed(full) && broad.MatchString(filepath.Base(full)) {
				if full = filepath.Dir(full); !globbed(full) && !r.may(Loss{Path: full, Whole: true, All: true}) {
					return false
				}
			}
		}
		far, came := false, []string{}
		for _, p := range list {
			all := []string{r.place(dir, p)}
			if s.power {
				all = r.pattern(all[0])
			}
			for _, full := range all {
				if whole && touches(r.foreign, full) || !r.may(Loss{Path: full, Whole: whole, Below: below, After: touches(r.moved, full), Kept: keeps}) {
					return false
				}
				far, came = far || moves && !r.may(Loss{Path: full, From: true}), append(came, full)
			}
		}
		if moves {
			if r.moved = append(r.moved, came...); far {
				r.foreign = append(r.foreign, came...)
			}
		}
	}
	return true
}

// touches reports whether a path is, holds or is in one of a list, or if that is
// not known.
func touches(list []string, path string) bool {
	in := func(a, b string) bool {
		rel, err := filepath.Rel(a, b)
		return a == "" || b == "" || err == nil && filepath.IsLocal(rel)
	}
	return slices.ContainsFunc(list, func(p string) bool { return in(p, path) || in(path, p) })
}

func options(args []string) (list []string, whole bool) {
	for i, a := range args {
		if a == "--" {
			return append(list, args[i+1:]...), whole
		}
		if len(a) < 2 || a[0] != '-' {
			list = append(list, a)
		} else if a[1] != '-' && strings.ContainsAny(a, "rR") || strings.HasPrefix(a, "--r") {
			whole = true
		}
	}
	return list, whole
}

func optionsPower(args []string) (list []string, filter string, whole, ok bool) {
	for i := 0; i < len(args); i++ {
		a := strings.ToLower(args[i])
		switch {
		case !strings.HasPrefix(a, "-"):
			list = append(list, slices.DeleteFunc(strings.Split(args[i], ","), func(s string) bool { return s == "" })...)
		case strings.Contains(a, ":"):
			return nil, "", false, false
		case strings.HasPrefix(a, "-r"):
			whole = true
		case valued.MatchString(a):
			if i++; a == "-filter" && i < len(args) {
				filter = args[i]
			}
		}
	}
	return list, filter, whole, true
}

// pattern gives what a pattern of PowerShell stands for, that also counts names
// with a dot in front.
func (r *reader) pattern(full string) []string {
	i := strings.IndexAny(full, "*?[")
	if i < 0 {
		return []string{full}
	}
	i = strings.LastIndexAny(full[:i], `/\`) + 1
	if !r.looks(full[:i]) {
		return []string{""}
	}
	at := &listing{FS: os.DirFS(full[:i]), top: full[:i], looks: r.looks}
	list, err := fs.Glob(at, filepath.ToSlash(full[i:]))
	if err != nil || at.held {
		return []string{""}
	}
	for j := range list {
		list[j] = filepath.Join(full[:i], list[j])
	}
	if ok, _ := path.Match(strings.ToLower(filepath.Base(full)), ".git"); ok { // also in capitals
		list = append(list, filepath.Join(filepath.Dir(full), ".git"))
	}
	return append(list, full)
}

// listing lists the folders for a pattern, but not by a link to where no look may be.
type listing struct {
	fs.FS
	top   string
	looks func(string) bool
	held  bool // there was such a link, so not all is known
}

func (l *listing) ReadDir(name string) ([]fs.DirEntry, error) {
	at := filepath.Join(l.top, filepath.FromSlash(name))
	if st, err := os.Lstat(at); err == nil && st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 && !l.looks(at) {
		l.held = true
		return nil, fs.ErrPermission
	}
	return fs.ReadDir(l.FS, name)
}

// found gives where find deletes, and the name of it if there is just one.
func found(args []string) (list []string, below string, ok bool) {
	i := slices.IndexFunc(args, func(a string) bool { return a != "" && strings.ContainsAny(a[:1], "-(!") })
	if i < 0 || slices.ContainsFunc(args, follows.MatchString) {
		return nil, "", false
	}
	list, one := args[:i], true
	if i == 0 {
		list = []string{"."}
	}
	for ; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-name" || a == "-iname":
			if i++; i < len(args) {
				one, below = one && below == "", args[i]
			}
		case slices.Contains([]string{"-o", "-or", "!", "-not", ","}, a):
			one = false
		case strings.HasPrefix(a, "-exec") || strings.HasPrefix(a, "-ok"):
			if i++; i >= len(args) || filepath.Base(args[i]) != "rm" {
				return nil, "", false
			}
			for i++; i < len(args) && args[i] != ";" && args[i] != "+"; i++ {
				if args[i] != "{}" && !strings.HasPrefix(args[i], "-") {
					return nil, "", false
				}
			}
		}
	}
	if !one {
		below = ""
	}
	return list, below, true
}

// pieces reads the steps of a command for PowerShell.
func (r *reader) pieces(command string) bool {
	command = folded.ReplaceAllString(command, " ")
	if len(envTemp.FindAllString(command, -1)) == len(inTemp.FindAllString(command, -1)) { // else it can get another value
		command = inTemp.ReplaceAllStringFunc(command, func(s string) string {
			if to := r.temporary(strings.ToUpper(s[5 : len(s)-1])); to != "" {
				return to + "/"
			}
			return s
		})
	}
	from, round, curly, last := 0, 0, 0, byte(';')
	for i := 0; i <= len(command); i++ {
		c := byte('\n')
		if i < len(command) {
			c = command[i]
		}
		switch c {
		case '\'', '"':
			n := strings.IndexByte(command[i+1:], c)
			if n < 0 {
				return false
			}
			i += n + 1
		case '`':
			i++
		case '(':
			round++
		case ')':
			round--
		case ';', '\n', '|', '&', '{', '}':
			if i < len(command) && (round > 0 || c == '&' && i > 0 && command[i-1] == '>') {
				continue
			}
			if p := strings.TrimSpace(command[from:min(i, len(command))]); p != "" {
				if !r.piece(p, curly == 0 && (last == ';' || last == '\n'), last == '|') {
					return false
				}
			}
			if from = i + 1; c == '{' {
				curly++
			} else if c == '}' {
				curly--
			}
			last = c
		}
	}
	return true
}

func (r *reader) piece(p string, top, piped bool) bool {
	before := func() bool { return r.power(p) }
	if r.said && piped && !r.asBefore(before) {
		return false
	}
	if !piped {
		r.listed, r.named = nil, ""
	}
	r.got = nil
	known := r.power(p) && len(r.got) > 0
	words := r.got
	if !known {
		if words = strings.Fields(p); words[0] == "" {
			return !risky(p)
		}
	}
	if known && !piped && lister.MatchString(words[0]) {
		if list, name, _, ok := optionsPower(words[1:]); ok {
			if r.listed, r.named = list, name; len(list) == 0 {
				r.listed = []string{"."}
			}
		}
	}
	return r.step(step{words: words, known: known, text: p, top: top, power: true, before: before,
		fill: func(string) ([]string, bool) { return words, known }})
}
