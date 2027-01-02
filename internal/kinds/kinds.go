// Package kinds says in what kinds of thing a command falls, so that a person
// can approve a kind once. It reads commands in the narrowest way: what it does
// not understand has no kind, and is asked each time.
//
// This is not a wall. A program can do more than its name says. Only the
// sandbox holds a program.
package kinds

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// The kinds, each followed by what it is about.
const (
	Run   = "run "   // commands that begin with these words
	Site  = "site "  // reading from this site
	Reach = "reach " // commands in the sandbox that use this site, also to send
	Tool  = "tool "  // a tool of a connected service

	// At GitHub, in one repository.
	Issues   = "issues "   // open and change them
	Pulls    = "pulls "    // open and change pull requests
	Comments = "comments " // write them
	Labels   = "labels "   // put them on and take them off
	People   = "people "   // assign them and ask them for a review

	// Merging, and pushing to the main branch, in one repository. It counts for
	// all accounts.
	Land = "land "

	// Working in a linked folder with a rule that asks, from another one. Only
	// for a session, never for good.
	Folder = "folder "

	Search = "search" // searching the web
	Write  = "write"  // changing the files of the session
	Back   = "back"   // putting changed files from the sandbox in a folder without git
	Any    = "*"      // every command directly on the computer
	Auto   = "auto"   // commands directly on the computer, and all of these; see rights.GoesOn
)

// Where says where a command runs.
type Where struct {
	Power  bool                   // in PowerShell instead of a Unix shell
	Dir    string                 // it starts in
	Now    string                 // where it surely starts, if that is another folder; all has to hold for both
	Home   string                 // of the user
	Temp   string                 // the folder for temporary files of the agent, if that is not the ordinary one. So far it only says that what names that folder is not known
	Inside func(path string) bool // whether it may touch a full path; nothing if there is a wall around it
	Look   func(path string) bool // whether there may be a look at what is there; without it always
}

// Of returns the kinds of all parts of a command, or nothing if one of them
// has none.
func Of(command string, w Where) (out []string) {
	// The parser knows more of the shell than what follows it can work out, and
	// that can end in a panic. Then it is not understood, so it asks.
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	r := &reader{Where: w, dirs: []string{w.Dir}, vars: map[string]string{}}
	if w.Now != "" && w.Now != w.Dir {
		r.dirs = append(r.dirs, w.Now)
	}
	if w.Inside != nil && slices.ContainsFunc(r.dirs, func(d string) bool { return !w.Inside(d) }) || !r.read(command, w.Power) {
		return nil
	}
	if len(r.out) == 0 { // only an echo, or the like
		r.out = r.plain
	}
	slices.Sort(r.out)
	if r.out = slices.Compact(r.out); len(r.out) > 12 {
		return nil
	}
	return r.out
}

type reader struct {
	Where
	dirs       []string          // it can be in
	vars       map[string]string // that have a known value
	unknown    bool              // a word used something else
	calls      int
	spent      int // on filling in words; see size
	deep       int
	out, plain []string

	*gone // only what it deletes matters; see Spares
}

func (r *reader) read(command string, power bool) bool {
	if len(command) > 16<<10 || strings.ContainsRune(command, 0) || r.deep > 2 {
		return false
	}
	r.deep++
	defer func() { r.deep-- }()
	if r.gone != nil {
		was := r.src
		r.src = command
		defer func() { r.src = was }()
	}
	if power && r.gone != nil {
		return r.pieces(command)
	} else if power {
		return r.power(command)
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	return err == nil && r.stmts(f.Stmts, true)
}

// stmts reads commands in a row. Only at the top, where each one surely runs
// before the next, can a variable get a value.
func (r *reader) stmts(list []*syntax.Stmt, top bool) bool {
	for _, s := range list {
		if !r.stmt(s, top) {
			return false
		}
	}
	return true
}

func (r *reader) stmt(s *syntax.Stmt, top bool) bool {
	if r.gone != nil {
		return r.look(s, top && !s.Background)
	}
	if s.Coprocess {
		return false
	}
	for _, x := range s.Redirs {
		if !r.redirect(x) {
			return false
		}
	}
	top = top && !s.Background
	switch c := s.Cmd.(type) {
	case *syntax.CallExpr:
		return r.call(c, top && !s.Negated && len(s.Redirs) == 0)
	case *syntax.BinaryCmd:
		return r.stmt(c.X, false) && r.stmt(c.Y, false)
	case *syntax.Block:
		return r.stmts(c.Stmts, false)
	case *syntax.Subshell:
		return r.stmts(c.Stmts, false)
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
		return r.loop(c)
	}
	return false
}

// items gives what a loop goes over.
func (r *reader) items(c *syntax.ForClause) (name string, list []string, ok bool) {
	it, ok := c.Loop.(*syntax.WordIter)
	if !ok || c.Select || it.Name == nil || !it.InPos.IsValid() || !free(it.Name.Value) {
		return "", nil, false
	}
	if _, twice := r.vars[it.Name.Value]; twice {
		return "", nil, false
	}
	list, ok = r.words(it.Items)
	return it.Name.Value, list, ok && !slices.ContainsFunc(list, globbed)
}

func (r *reader) loop(c *syntax.ForClause) bool {
	name, items, ok := r.items(c)
	if !ok {
		return false
	}
	defer delete(r.vars, name)
	for _, x := range items {
		if r.calls++; r.calls > 500 { // also if there is nothing in it but loops
			return false
		}
		r.vars[name] = x
		if !r.stmts(c.Do, false) {
			return false
		}
	}
	return true
}

// free reports whether a variable is only one of the command itself. Others
// can change what a shell or a program does.
func free(name string) bool {
	return name == strings.ToLower(name) && !strings.Contains(name, "path") && !strings.Contains(name, "proxy") && name != "_" && name != "prompt" && name != "argv" && name != "status"
}

// redirect allows what writes no file.
func (r *reader) redirect(x *syntax.Redirect) bool {
	if x.Word == nil || x.Hdoc != nil {
		return false
	}
	to, ok := r.words([]*syntax.Word{x.Word})
	if !ok || len(to) != 1 {
		return false
	}
	switch x.Op.String() {
	case ">", ">>", "&>", "&>>":
		return to[0] == "/dev/null"
	case ">&":
		return to[0] == "1" || to[0] == "2"
	case "<":
		return to[0] == "/dev/null" || !globbed(to[0]) && r.near(to[0])
	}
	return false
}

// words gives words as the shell would. All that is not known beforehand, such
// as the output of another command, makes that impossible.
func (r *reader) words(list []*syntax.Word) ([]string, bool) {
	r.unknown = false
	for _, w := range list {
		words := fan(w)
		if words == 0 {
			return nil, false
		}
		if r.spent += words * r.size(w); r.spent > most {
			return nil, false
		}
		syntax.Walk(w, func(n syntax.Node) bool {
			if x, ok := n.(*syntax.ParamExp); ok && (x.Param == nil || x.Param.Value == "PWD" || replaces(x)) {
				r.unknown = true
			}
			return !r.unknown
		})
	}
	if r.unknown {
		return nil, false
	}
	how := &expand.Config{Env: env{r}, ProcSubst: func(*syntax.ProcSubst) (string, error) { return "", errors.New("not known") }}
	if r.gone != nil && r.at != "" {
		how.ReadDir2, how.GlobStar, how.NoCaseGlob = r.list, true, true
	}
	out, err := expand.Fields(how, list...)
	return out, err == nil && !r.unknown && r.calls < 500
}

// most is what filling in all words of one command may cost, in bytes. Memory
// that is not there cannot be told in time by a panic, so it is counted before.
const most = 256 << 10

// size gives at least what it costs to fill in a part of a command, or more than
// most. What stands inside a variable, such as a replacement or a pattern, can
// count once for each letter of its value.
func (r *reader) size(n syntax.Node) int {
	all := 0
	syntax.Walk(n, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Lit:
			all += len(x.Value)
		case *syntax.SglQuoted:
			all += len(x.Value)
		case *syntax.ParamExp:
			value, inside := longest, 1
			if x.Param != nil && !x.Excl {
				value = max(len(r.vars[x.Param.Value]), len(r.temporary(x.Param.Value)))
				if x.Param.Value == "HOME" {
					value = len(r.Home)
				}
			}
			for _, part := range within(x) {
				inside += r.size(part)
			}
			all += (value + 1) * inside
			return false
		}
		all = min(all, most+1)
		return all <= most
	})
	return min(all, most+1)
}

// longest is how long the value of a variable may be.
const longest = 4 << 10

// within gives the parts of a variable that are filled in too.
func within(x *syntax.ParamExp) (out []syntax.Node) {
	if x.Index != nil {
		out = append(out, x.Index)
	}
	if x.Slice != nil {
		for _, a := range []syntax.ArithmExpr{x.Slice.Offset, x.Slice.Length} {
			if a != nil {
				out = append(out, a)
			}
		}
	}
	words := []*syntax.Word{}
	if x.Repl != nil {
		words = append(words, x.Repl.Orig, x.Repl.With)
	}
	if x.Exp != nil {
		words = append(words, x.Exp.Word)
	}
	for _, w := range words {
		if w != nil {
			out = append(out, w)
		}
	}
	return out
}

// replaces reports whether a variable has a replacement inside a replacement.
func replaces(x *syntax.ParamExp) (yes bool) {
	if x.Repl == nil {
		return false
	}
	for _, part := range within(x) {
		syntax.Walk(part, func(n syntax.Node) bool {
			y, ok := n.(*syntax.ParamExp)
			yes = yes || ok && y.Repl != nil
			return !yes
		})
	}
	return yes
}

// fan gives how many words the braces in a word can make of it at most, or
// nothing if that is too many. Only braces that the shell expands count, so not
// those in quotes, in a variable, or around one thing such as in HEAD@{1}.
func fan(w *syntax.Word) int {
	open, bare := 0, &syntax.Word{}
	for _, p := range w.Parts {
		l, ok := p.(*syntax.Lit)
		if !ok {
			l = &syntax.Lit{Value: "x"} // it can stand between braces
		}
		open += strings.Count(l.Value, "{")
		bare.Parts = append(bare.Parts, l)
	}
	if open > 50 { // looking at them costs too much
		return 0
	}
	syntax.SplitBraces(bare)
	if n := times(bare); n <= 5000 {
		return n
	}
	return 0
}

// times counts the words that a word with split braces makes. Above 5000 it is
// only more than that.
func times(w *syntax.Word) int {
	all := 1
	for _, p := range w.Parts {
		b, ok := p.(*syntax.BraceExp)
		if !ok {
			continue
		}
		n := 0
		if b.Sequence {
			n = 100 // letters
			from, err := strconv.Atoi(b.Elems[0].Lit())
			to, err2 := strconv.Atoi(b.Elems[1].Lit())
			if err == nil && err2 == nil {
				n = max(from-to, to-from) + 1
			}
			if slices.ContainsFunc(b.Elems, func(e *syntax.Word) bool { return long.MatchString(e.Lit()) }) {
				return 5001
			}
		} else {
			for _, e := range b.Elems {
				n = min(n+times(e), 5001)
			}
		}
		all = min(all*n, 5001)
	}
	return all
}

// long is a number in a row such as {1..5000}.
var long = regexp.MustCompile(`\d{4}`)

type env struct{ r *reader }

func (e env) Get(name string) expand.Variable {
	v, ok := e.r.vars[name]
	if name == "HOME" && e.r.Home != "" {
		v, ok = e.r.Home, true
	}
	if t := e.r.temporary(name); t != "" {
		v, ok = t, true
	}
	if name == "PWD" && e.r.gone != nil && e.r.at != "" { // where patterns are looked up
		v, ok = e.r.at, true
	}
	if name == "IFS" { // cannot be set here, so it is the usual one
		v, ok = " \t\n", true
	}
	if !ok {
		e.r.unknown = e.r.unknown || name != "PWD" // that one is always looked up
		return expand.Variable{}
	}
	return expand.Variable{Set: true, Kind: expand.String, Str: v}
}

func (e env) Each(func(string, expand.Variable) bool) {}

func (r *reader) call(c *syntax.CallExpr, top bool) bool {
	if len(c.Assigns) > 0 {
		if !top || len(c.Args) > 0 {
			return false
		}
		for _, a := range c.Assigns {
			if a.Append || a.Naked || a.Name == nil || a.Array != nil || a.Index != nil {
				return false
			}
			if _, twice := r.vars[a.Name.Value]; twice || !free(a.Name.Value) {
				return false
			}
			v := ""
			if a.Value != nil {
				list, ok := r.words([]*syntax.Word{a.Value})
				if !ok || len(list) > 1 || len(list) == 1 && globbed(list[0]) {
					return false
				}
				v = strings.Join(list, "")
			}
			if len(v) > longest { // each next one could be many times as long
				return false
			}
			r.vars[a.Name.Value] = v
		}
		return true
	}
	words, ok := r.words(c.Args)
	return ok && len(words) > 0 && r.command(words, false)
}

var (
	name  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]*$`)
	word  = regexp.MustCompile(`^[a-z][a-z0-9:-]*$`)
	host  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	piece = regexp.MustCompile(`[A-Za-z]:[\\/][^=:,;]*|[^=:,;]+`)
	short = regexp.MustCompile(`^-+[A-Za-z]?`)
	runs  = regexp.MustCompile(`(?i)^--?[a-z-]*(exec|command|program|pager|hook|-pack|-cmd|ext-diff|config|eval)`)
	drive = regexp.MustCompile(`^[A-Za-z]{2,}:`)
	shell = regexp.MustCompile(`(?i)^(/bin/|/usr/bin/|/usr/local/bin/|C:[\\/]Program Files[\\/][^/]*[\\/]|C:[\\/]Windows[\\/][^/]*[\\/])?(sh|bash|zsh|pwsh|powershell)(\.exe)?$`)
)

// plain are commands that change nothing. Next to others they do not count.
var plain = []string{"echo", "printf", "true", "false", "test", "[", "pwd", "sleep", ":", "write-output", "write-host", "get-location"}

// never are those that a person cannot approve as a kind: they run what is in
// their words, change the shell, or hand out sign-ins.
var never = strings.Fields(`sh bash zsh dash ksh fish pwsh powershell cmd wsl eval exec source . sudo su doas runas env printenv xargs parallel
	nohup time timeout nice setsid watch script expect ssh scp sftp wget command builtin alias unalias export declare typeset set unset trap enable hash read
	export pushd popd osascript crontab at schtasks reg regedit sc systemctl launchctl op pass security secret-tool gpg claude codex
	iex iwr irm curl.exe icm saps start sal nal ipmo si add-type set-alias new-alias import-module set-item set-variable foreach foreach-object
	set-executionpolicy get-credential get-secret register-scheduledtask register-objectevent new-service`)

// tools do many things, so for those the next word counts too.
var tools = strings.Fields(`git gh npm pnpm yarn bun deno go cargo docker podman dotnet pip pip3 uv poetry composer gradle mvn kubectl helm terraform
	az gcloud aws brew apt apt-get dnf winget choco scoop`)

// gh commands that only read. Others can merge, or say something as the user.
var ghReads = strings.Fields("pr:view pr:list pr:diff pr:checks pr:status issue:view issue:list issue:status run:view run:list run:watch repo:view repo:list release:view release:list search:code search:prs search:issues search:repos search:commits")

func (r *reader) command(words []string, power bool) bool {
	if r.gone != nil {
		r.got = words
		return true
	}
	if r.calls++; r.calls > 500 {
		return false
	}
	if m := shell.FindStringSubmatch(words[0]); m != nil {
		return r.inner(strings.ToLower(m[2]), words[1:])
	}
	if !name.MatchString(words[0]) && words[0] != "[" && words[0] != ":" {
		return false
	}
	cmd, args := words[0], words[1:]
	if power || runtime.GOOS == "windows" {
		cmd = strings.ToLower(cmd)
	}
	for _, end := range []string{".exe", ".cmd"} {
		if !power || cmd != "curl.exe" {
			cmd = strings.TrimSuffix(cmd, end)
		}
	}
	if slices.Contains(never, cmd) || power && (cmd == "curl" || strings.HasPrefix(cmd, "invoke-") || strings.HasPrefix(cmd, "start-") && cmd != "start-sleep") {
		return false
	}
	if cmd == "cd" || power && (cmd == "set-location" || cmd == "sl" || cmd == "chdir") {
		return r.cd(args)
	}
	if slices.Contains(plain, cmd) {
		if cmd == "printf" && len(args) > 0 && strings.HasPrefix(args[0], "-") {
			return false // it can set a variable
		}
		r.plain = append(r.plain, Run+cmd)
		return true
	}
	if cmd == "curl" {
		return r.curl(args)
	}
	if slices.ContainsFunc(args, func(a string) bool {
		return runs.MatchString(a) || strings.Contains(a, "ext::") || power && drive.MatchString(a) && !web(a) || !r.near(a)
	}) {
		return false
	}
	switch cmd {
	case "git":
		return r.git(args)
	case "gh":
		if len(args) < 2 || !slices.Contains(ghReads, args[0]+":"+args[1]) {
			return false
		}
		r.out = append(r.out, Run+"gh "+args[0]+" "+args[1])
		return true
	case "find":
		if slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-ok") || strings.HasPrefix(a, "-delete") || strings.HasPrefix(a, "-fprint") || strings.HasPrefix(a, "-fls")
		}) {
			return false
		}
	}
	if slices.Contains(tools, cmd) {
		if len(args) == 0 {
			return false
		}
		sub := args[0]
		if !word.MatchString(sub) && sub != "--version" && sub != "--help" {
			return false
		}
		cmd += " " + sub
		if sub == "run" || sub == "exec" || sub == "compose" { // of npm and the like
			if len(args) < 2 || !word.MatchString(args[1]) {
				return false
			}
			cmd += " " + args[1]
		}
	}
	r.out = append(r.out, Run+cmd)
	return true
}

// inner reads a command for another shell, as Codex writes them.
func (r *reader) inner(sh string, args []string) bool {
	power := sh == "pwsh" || sh == "powershell"
	for power && len(args) > 0 && slices.Contains([]string{"-noprofile", "-nologo", "-noninteractive"}, strings.ToLower(args[0])) {
		args = args[1:]
	}
	if len(args) != 2 || power && !strings.EqualFold(args[0], "-command") && args[0] != "-c" || !power && args[0] != "-c" && args[0] != "-lc" {
		return false
	}
	was := r.vars
	r.vars = map[string]string{}
	defer func() { r.vars = was }()
	return r.read(args[1], power)
}

func (r *reader) git(args []string) bool {
	for len(args) > 1 && args[0] == "-C" {
		args = args[2:]
	}
	if len(args) > 0 && args[0] == "--no-pager" {
		args = args[1:]
	}
	if len(args) == 0 || !word.MatchString(args[0]) || slices.Contains([]string{"push", "send-pack", "config", "filter-branch", "bisect", "submodule", "credential", "daemon", "difftool", "mergetool", "shell", "hook"}, args[0]) ||
		slices.ContainsFunc(args[1:], func(a string) bool {
			return strings.HasPrefix(a, "-c") || strings.HasPrefix(a, "-O") || strings.HasPrefix(a, "--open-files") || strings.HasPrefix(a, "--output") || a == "-x" && args[0] == "rebase" || strings.HasPrefix(a, "-u") && args[0] == "clone"
		}) {
		return false
	}
	r.out = append(r.out, Run+"git "+args[0])
	return true
}

func (r *reader) cd(args []string) bool {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || globbed(args[0]) || !r.near(args[0]) {
		return false
	}
	for _, d := range slices.Clone(r.dirs) {
		if to := r.full(d, args[0]); !slices.Contains(r.dirs, to) {
			r.dirs = append(r.dirs, to)
		}
	}
	r.plain = append(r.plain, Run+"cd")
	return len(r.dirs) < 20
}

// curl only has a kind if it reads from sites and writes no file.
func (r *reader) curl(args []string) bool {
	sites := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains([]string{"--fail", "--silent", "--show-error", "--location", "--head", "--include", "--compressed", "--verbose"}, a):
		case slices.Contains([]string{"--max-time", "--retry", "--connect-timeout", "-m"}, a):
			i++
		case a == "-o" || a == "--output":
			if i++; i >= len(args) || args[i] != "/dev/null" {
				return false
			}
		case strings.HasPrefix(a, "-"):
			if len(a) < 2 || strings.Trim(a[1:], "fsSLIiv") != "" {
				return false
			}
		default:
			s := SiteOf(a)
			if s == "" {
				return false
			}
			sites = append(sites, s)
		}
	}
	r.out = append(r.out, sites...)
	return len(sites) > 0
}

// SiteOf returns the kind of reading an address.
func SiteOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || !web(address) || u.User != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if !host.MatchString(h) || strings.ContainsAny(address[:strings.Index(address, "://")+3+len(u.Host)], `\{}[]`) {
		return ""
	}
	if p := u.Port(); p != "" {
		h += ":" + p
	}
	return Site + h
}

// onShare knows a path that starts with the name of a computer, or of a device.
var onShare = regexp.MustCompile(`^[/\\]{2}[^/\\]+[/\\]+[^/\\]`)

// site is what stands before the slashes of an address on the web, or for git. What
// such an address leads to is no path. Behind any other word a path can stand. An
// option of one letter can be written against it.
var site = regexp.MustCompile(`(?i)(?:^|[^\w+.-])(?:-+[a-z]?)?(?:https?|wss?|ftps?|sftp|ssh|rsync|(?:git|svn|hg)(?:\+(?:https?|ssh))?|ssh\+git):$`)

// ofSite reports whether what stands at a place in a text is the rest of an address.
func ofSite(text string, at int) bool {
	if !strings.HasPrefix(text[at:], "//") || strings.HasPrefix(text[at:], "///") {
		return false
	}
	return site.MatchString(text[max(0, at-40):at])
}

func web(a string) bool {
	return strings.HasPrefix(a, "https://") || strings.HasPrefix(a, "http://")
}

func globbed(s string) bool { return strings.ContainsAny(s, "*?[") }

// near reports whether all that looks like a path in a word is where the
// command may be.
func (r *reader) near(arg string) bool {
	if r.Inside == nil || web(arg) || arg == "/dev/null" {
		return true
	}
	good := func(p string) bool {
		return r.nearPath(p) && (!strings.HasPrefix(p, "-") || r.nearPath(short.ReplaceAllString(p, "")))
	}
	pieces := piece.FindAllStringIndex(arg, -1)
	for _, at := range pieces {
		if ofSite(arg, at[0]) || !good(arg[at[0]:at[1]]) {
			return false
		}
	}
	return !strings.Contains(arg, ",") || r.nearCommas(arg, pieces, good)
}

// manyRuns is how many paths with a comma in them one word may hold.
const manyRuns = 500

// nearCommas is near for the paths in a word that have a comma themselves. A comma
// can stand between two paths or in the name of one, and a word does not say which. So
// each row of pieces with nothing but commas between them has to be good as one path
// too, also with the commas that stand before and behind it.
func (r *reader) nearCommas(arg string, pieces [][]int, good func(string) bool) bool {
	runs := 0
	for i := range pieces {
		from := pieces[i][0]
		first := len(strings.TrimRight(arg[:from], ","))
		if first > 0 && first < from {
			first++ // one of them only stands between two paths
		}
		for j := i; j < len(pieces); j++ {
			if j > i {
				if gap := arg[pieces[j-1][1]:pieces[j][0]]; strings.Trim(gap, ",") != "" || runtime.GOOS == "windows" && disk.MatchString(arg[pieces[j][0]:]) {
					break // the next path begins there
				}
			}
			to := pieces[j][1]
			last := len(arg) - len(strings.TrimLeft(arg[to:], ","))
			if last < len(arg) && last > to {
				last--
			}
			for n, x := range [][2]int{{from, to}, {first, to}, {from, last}, {first, last}} {
				p := arg[x[0]:x[1]]
				if !strings.Contains(p, ",") || n&1 > 0 && first == from || n > 1 && last == to {
					continue
				}
				if runs++; runs > manyRuns || !good(p) {
					return false
				}
			}
		}
	}
	return true
}

func (r *reader) nearPath(p string) bool {
	if p == "" {
		return true
	}
	if strings.HasPrefix(p, "~") {
		return false
	}
	if runtime.GOOS != "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if i := strings.IndexAny(p, "*?["); i >= 0 {
		if strings.Contains(p[i:], "..") {
			return false
		}
		if p = p[:strings.LastIndexAny(p[:i], `/\`)+1]; p == "" {
			p = "."
		}
	}
	for _, d := range r.dirs {
		if at := r.full(d, p); at == "" || !r.Inside(at) {
			return false
		}
	}
	return true
}

var msys = regexp.MustCompile(`^/([A-Za-z])(/|$)`)

// full returns the full path of what a shell means in a folder, or nothing if that is not known.
func (r *reader) full(dir, p string) string {
	if runtime.GOOS == "windows" {
		if rest, ok := strings.CutPrefix(p, "/tmp"); ok && !r.Power && (rest == "" || rest[0] == '/') {
			if r.Temp != "" {
				return ""
			}
			return filepath.Join(os.TempDir(), rest)
		}
		if !r.Power && msys.MatchString(p) { // as Git Bash writes it
			p = msys.ReplaceAllString(p, "$1:/")
		} else if onShare.MatchString(p) {
			return filepath.Clean(p)
		} else if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
			return filepath.Clean(filepath.VolumeName(dir) + `\` + p)
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// power reads the simplest commands of PowerShell: words, quotes, and what
// goes between commands.
func (r *reader) power(command string) bool {
	var words []string
	var b strings.Builder
	open := false // a word
	word := func() {
		if open {
			words, open = append(words, b.String()), false
			b.Reset()
		}
	}
	end := func() bool {
		word()
		list := words
		words = nil
		return len(list) == 0 || !slices.Contains(list, "--%") && r.command(list, true)
	}
	for s := strings.ReplaceAll(command, "\r\n", "\n"); s != ""; {
		c := s[0]
		if c >= 0x80 { // PowerShell takes some of these for quotes and dashes
			return false
		}
		s = s[1:]
		switch {
		case c == '\'':
			i := strings.IndexByte(s, '\'')
			if i < 0 || strings.HasPrefix(s[i+1:], "'") {
				return false
			}
			b.WriteString(s[:i])
			s, open = s[i+1:], true
		case c == '"':
			i := strings.IndexByte(s, '"')
			if i < 0 || strings.ContainsAny(s[:i], "$`") || strings.HasPrefix(s[i+1:], `"`) {
				return false
			}
			b.WriteString(s[:i])
			s, open = s[i+1:], true
		case c == ' ' || c == '\t':
			word()
			for _, x := range []string{"2>&1", "2>$null", ">$null", "> $null", "2> $null"} {
				if rest, ok := strings.CutPrefix(s, x); ok && (rest == "" || strings.ContainsRune(" \n;|", rune(rest[0]))) {
					s = rest
				}
			}
		case c == ';' || c == '\n' || c == '|':
			if !end() {
				return false
			}
			s = strings.TrimPrefix(s, "|")
		case c == '&' && strings.HasPrefix(s, "&"):
			if !end() {
				return false
			}
			s = s[1:]
		case strings.IndexByte("$`(){}[]<>@#%&!^", c) >= 0:
			return false
		default:
			b.WriteByte(c)
			open = true
		}
	}
	return end()
}

var (
	pushes = regexp.MustCompile(`(?is)\bgit(\.exe)?\b.*\b(push|send-pack)\b`)
	merges = regexp.MustCompile(`(?is)\bgh(\.exe)?\b.*\bmerge|/merge\b|mergePullRequest|enablePullRequestAutoMerge`)
)

// ByAuto reports whether auto mode covers a kind. A tool of an outside service is none of them, and
// has no kind at all: it can speak to others, so there the choice that a person made for that action
// decides, whatever the mode.
func ByAuto(k string) bool {
	return k == Write || k == Back || k == Search || slices.ContainsFunc([]string{Site, Reach, Issues, Pulls, Comments, Labels, People}, func(p string) bool { return strings.HasPrefix(k, p) })
}

// begins is where a program can stand in a command.
const begins = `(?:^|[\s;&|("'` + "`" + `/\\])`

var (
	deletes = regexp.MustCompile(`(?is)` + begins + `(?:rm|ri|remove-item|del|erase|rd|rmdir)\b[^;&|]*\s-[a-z]*r|\brm\b[^;&|]*\s--recursive|` + begins + `(?:rmdir|rd|del|erase)\b[^;&|]*\s/s|\bfind\b.*(?:-delete|-exec\w*\s+rm)\b|\bxargs\b.*\brm\b|\brsync\b.*--del|\brobocopy\b.*/(?:mir|purge)|\brmtree\b`)
	loses   = regexp.MustCompile(`(?is)\bgit\b[^;&|]*\s(?:reset\b[^;&|]*--(?:hard|merge)|clean\b|restore\b|checkout\b[^;&|]*\s(?:--|\.|-f|--force)(?:\s|$)|stash\s+(?:drop|clear)|branch\b[^;&|]*\s(?-i:-D)\b)`)
	hard    = regexp.MustCompile(`(?is)` + strings.Join([]string{
		// what is on a server is replaced or gone
		`\bgit\b[^;&|]*\s(?:push|send-pack)\b[^;&|]*\s(?:-[a-z]*[fd]\b|--force|--mirror|--delete|--prune|\+\S|:\S)`,
		// the rights of an administrator
		begins + `(?:sudo|doas|pkexec|runas|gsudo)(?:\.exe)?\s`, `(?:^|[;&|]\s*)su(?:\s|$)`, `-verb\s+['"]?runas`,
		// the system itself
		begins + `(?:shutdown|reboot|poweroff|halt|restart-computer|stop-computer|diskpart|fdisk|parted|mkfs[.\w]*|format-volume|clear-disk|initialize-disk|remove-partition|schtasks|crontab|systemctl|launchctl|bcdedit|netsh|icacls|takeown|vssadmin|setx|iptables|nft|ufw|visudo|useradd|usermod|passwd|new-service|set-service|stop-service|remove-service|set-executionpolicy|register-scheduledtask|set-mppreference|add-mppreference|new-netfirewallrule|set-netfirewallrule|disable-netfirewallrule|new-localuser|add-localgroupmember)(?:\.exe)?(?:\s|$)`,
		begins + `format(?:\.com)?\s+[a-z]:`, begins + `dd\s[^;&|]*\bof=`, begins + `reg(?:\.exe)?\s+(?:add|delete|import|restore|load)\b`, `\bhk(?:lm|cu|cr|u):`,
		begins + `sc(?:\.exe)?\s+(?:create|delete|config|stop|start)\b`, begins + `net1?(?:\.exe)?\s+(?:user|localgroup|stop|start|share)\b`,
		`\bwsl(?:\.exe)?\b.*--(?:unregister|shutdown)`, `\b(?:docker|podman)\b[^;&|]*\bprune\b`,
		// from the internet straight into a program; see piped too
		begins + `(?:iex|invoke-expression)\b`, `\b(?:ba|z|da)?sh\b[^;&|]*[<$]\(\s*(?:curl|wget)\b`, "`\\s*(?:curl|wget)\\b", `\b(?:eval|source)\b.*\b(?:curl|wget)\b`,
		// for others to see or use
		`\b(?:npm|pnpm|yarn|bun|cargo|poetry|uv|flit|hatch)\b[^;&|]*\spublish(?:\s|$)`, `\btwine\s+upload\b`, `\b(?:docker|podman|gem|nuget)\b[^;&|]*\spush\b`,
		`\b(?:terraform|tofu|pulumi|cdk|terragrunt)\b[^;&|]*\s(?:apply|destroy|up|deploy)\b`, `\b(?:kubectl|helm)\b[^;&|]*\s(?:apply|delete|install|upgrade|uninstall|replace|scale)\b`,
		`\b(?:vercel|netlify|wrangler|flyctl|fly|firebase|serverless|sls|gcloud|az|aws|heroku)\b[^;&|]*\s(?:deploy|delete|destroy|remove|rm|--prod)\b`,
		`\bgh\b[^;&|]*\s(?:release|repo|secret|variable|workflow|run|ruleset|ssh-key|gpg-key|auth|extension|environment)\s+(?:create|delete|edit|upload|set|run|rerun|cancel|enable|disable|login|logout|token|refresh|setup-git|add|remove|archive|rename|install|upgrade)\b`,
		`\bgh\b[^;&|]*\s(?:-X|--method)[\s=]*['"]?(?:delete|put)\b`, `\bgh\b[^;&|]*\sgraphql\b`,
		// another computer
		begins + `(?:ssh|scp|sftp|telnet|psexec|mstsc|winrs)(?:\.exe)?\s`, `\b(?:enter|new)-pssession\b`, `-computername\b`,
	}, "|"))
	// piped is about what goes from one command into the next.
	piped = regexp.MustCompile(`(?is)\b(?:curl|wget|iwr|irm|invoke-webrequest|invoke-restmethod|downloadstring|downloadfile)\b.*\|\s*(?:\S*/)?(?:sudo\s+)?(?:ba|z|da|k)?sh\b|` +
		`\b(?:curl|wget|iwr|irm)\b.*\|\s*(?:\S*/)?(?:python[\d.]*|node|perl|ruby|php|pwsh|powershell|cmd)\b`)
)

// Deletes, Loses and Hard tell whether a command looks as if it deletes whole
// folders, as if it throws away work that is not committed, and as if it does
// something else that a person should see first, also in auto mode. They read
// the text only, so a command can hide it.
func Deletes(command string) bool { return deletes.MatchString(command) }
func Loses(command string) bool   { return loses.MatchString(command) }

// Hard gives the piece of text that it is about, or nothing.
func Hard(command string, power bool) (piece string) {
	about := func(rule *regexp.Regexp) func(string) bool {
		return func(s string) bool {
			m := rule.FindString(s)
			if m != "" {
				piece = m
			}
			return m != ""
		}
	}
	if about(piped)(command) || inOne(command, power, about(hard), about(hard)) {
		words := []rune(strings.Join(strings.Fields(strings.Trim(piece, " \t\n;|&(\"'`/\\")), " "))
		if len(words) > 60 {
			words = append(words[:60], '…')
		}
		return string(words)
	}
	if inOne(command, power, encodes, encodes) {
		return "PowerShell with a command that cannot be read"
	}
	return ""
}

// Pushes and Merges report whether a command looks as if it does that. An
// agent that wants to can hide it.
func Pushes(command string, power bool) bool {
	return inOne(command, power, pushes.MatchString, pushes.MatchString)
}
func Merges(command string, power bool) bool {
	return inOne(command, power, merges.MatchString, mergesOne)
}

// serves is about the program and the word right after it, or after the
// -ArgumentList of Start-Process.
var serves = regexp.MustCompile(`(?i)(?:^|[^\w.-])workmate-server(?:\.exe)?["'\\]*` + space + `(?:-a[a-z]*` + space + `)?["'\\@(]*(?:approve|remove|update)(?:$|[^\w./:-])`)

// space is what stands between two words. A line can go on in the next one.
const space = `(?:[ \t,]|[\\^` + "`" + `]\r?\n)+`

// Serves reports whether a command looks as if it links or removes a device at
// the server of Workmate, or updates that. Only a person does so. An agent that
// wants to can hide it. OnlyLooks tells which of these just read. The program that
// replaces a version of Workmate counts in the same way, and so does the one with
// which the owner releases.
func Serves(command string, power bool) bool {
	found := func(s string) bool { return serves.MatchString(s) || startsUpdater(s) || namesReleaser(s) }
	return found(command) && found(Unsaid(command, Where{Power: power}))
}

// replacer is that program with an option, or with something that a shell fills
// in. Without one it only says what it can do.
var replacer = regexp.MustCompile(`(?i)(?:^|[^\w.-])(workmate-update)(\.exe)?["'\\]*` + space + `(?:["'\\@(]*-|["']*[$@%])`)

var (
	itsSource = regexp.MustCompile(`(?i)\bcmd[/\\]$`)
	goesRun   = regexp.MustCompile(`(?i)\bgo(?:\.exe)?["']?\s+run\b[^;&|\n]*$`)
)

// startsUpdater reports whether a command starts it. Its folder with the source has the
// same name, and what Go does with that is no start, but for go run.
func startsUpdater(command string) bool {
	return slices.ContainsFunc(replacer.FindAllStringSubmatchIndex(command, -1), func(m []int) bool {
		before := command[:m[2]]
		return m[4] >= 0 || !itsSource.MatchString(before) || goesRun.MatchString(before)
	})
}

// releaser is the program that signs a release, and the one that makes the key for the
// workflow that does. They need no words to begin, so each place that names one counts, also
// the folder with the keys of the first. What stands behind the name is
// looked at apart, so that the next name is not missed.
var (
	releaser = regexp.MustCompile(`(?i)(?:^|[^\w.-])(workmate-release(?:-key)?)(\.exe)?`)
	goesOn   = regexp.MustCompile(`^(?:[\w-]|\.\w)`)
)

// namesReleaser reports whether a command names one. Its folder with the source has the
// same name, as with startsUpdater.
func namesReleaser(command string) bool {
	return slices.ContainsFunc(releaser.FindAllStringSubmatchIndex(command, -1), func(m []int) bool {
		before := command[:m[2]]
		return !goesOn.MatchString(command[m[1]:]) && (m[4] >= 0 || !itsSource.MatchString(before) || goesRun.MatchString(before))
	})
}

var github = regexp.MustCompile(`(?i)(^|[\s;&|(/\\"'])gh(\.exe)?["']?\s+[a-z-]`)

// GitHub reports whether a command could bring work to GitHub or do something
// there. This is for a folder where that never may, so it is wide on purpose.
func GitHub(command string) bool {
	return pushes.MatchString(command) || merges.MatchString(command) || github.MatchString(command)
}
