package kinds

import (
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// What a command puts out for others: a release to production, a merge, and a
// push. This looks at each program with its own words, so a message or a text to
// look for that has such a word in it does not count. It reads only the text:
// a program can hide what it does.

// ---- What is a release ----

var (
	// scripts are the names of what a project runs to go to production.
	scripts = regexp.MustCompile(`(?i)^(?:deploy|release|publish)(?::.*)?$`)
	// trial is a part of such a name that says that it does not go there.
	trial = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:preview|staging|dev|test)(?:[^a-z]|$)`)
	files = regexp.MustCompile(`(?i)\.(?:sh|bash|zsh|ps1|cmd|bat|py|js|mjs|cjs|ts|rb)$`)

	// version is how the name of a tag mostly looks.
	version = regexp.MustCompile(`^(?:v\d[\w.+-]*|\d+\.\d+[\w.+-]*)$`)
	// writesTo is what of a repository at GitHub starts a release.
	writesTo = regexp.MustCompile(`(?i)(?:^|/)(?:releases|dispatches|deployments)(?:[/?]|$)`)

	packages = strings.Fields("npm pnpm yarn bun cargo poetry uv hatch flit")
	runsOf   = strings.Fields("npm pnpm yarn bun deno uv poetry")
	targets  = strings.Fields("make gmake just")
	infra    = strings.Fields("terraform tofu terragrunt pulumi cdk")
	hosts    = strings.Fields("vercel netlify wrangler fly flyctl firebase serverless sls gcloud az aws heroku")
	cluster  = map[string][]string{
		"kubectl": strings.Fields("apply create delete edit patch replace scale autoscale set label annotate expose run drain cordon uncordon taint"),
		"helm":    strings.Fields("install upgrade uninstall delete rollback push"),
	}
	rollouts = strings.Fields("restart undo pause resume")

	// takes are the options that have their value in the next word.
	takes = map[string][]string{
		"npm": strings.Fields("--prefix -w --workspace --registry --tag --access --otp"), "pnpm": strings.Fields("-C --dir -F --filter --registry --tag --access --otp"),
		"yarn": strings.Fields("--cwd --registry --tag --access"), "bun": strings.Fields("--cwd --filter --registry --tag --access"), "deno": strings.Fields("-c --config --cwd"),
		"cargo": strings.Fields("--manifest-path -p --package --config -C"), "poetry": strings.Fields("-C --directory -P --project"), "uv": strings.Fields("--directory --project --with --python -p"),
		"make": strings.Fields("-C -f --directory --file"), "gmake": strings.Fields("-C -f --directory --file"), "just": strings.Fields("-f --justfile -d --working-directory"),
		"docker": strings.Fields("--context -c -H --host --config -f --file"), "podman": strings.Fields("--connection -c --url -f --file"),
		"kubectl": strings.Fields("-n --namespace --context --kubeconfig --cluster --user -s --server"), "helm": strings.Fields("-n --namespace --kube-context --kubeconfig"),
		"gh": strings.Fields("-R --repo --hostname -X --method -f --raw-field -F --field -H --header -q --jq -t --template --input -p --preview --cache"),
	}
)

// Release says which program in a command looks as if it releases something to
// production, or nothing.
func Release(command string, w Where) string {
	x := out(command, w)
	for _, p := range x.all {
		if !dry(p.words) && releases(p.words) {
			return p.short()
		}
		if g, ok := p.push(); ok && g.tags {
			return p.short()
		}
	}
	return ""
}

func (p program) short() string {
	s := []rune(strings.Join(strings.Fields(strings.Join(p.words, " ")), " "))
	if len(s) > 60 {
		s = append(s[:60], '…')
	}
	return string(s)
}

// dry reports whether a program only says what it would do.
func dry(words []string) bool {
	return slices.ContainsFunc(words, func(s string) bool {
		how, ok := strings.CutPrefix(s, "--dry-run")
		return ok && (how == "" || how[0] == '=' && how != "=false" && how != "=none")
	})
}

func isScript(name string) bool { return scripts.MatchString(name) && !trial.MatchString(name) }

func isScriptFile(name string) bool {
	return isScript(files.ReplaceAllString(path.Base(strings.ReplaceAll(name, `\`, "/")), ""))
}

// loose gives the words of a program that are no option, nor the value of one.
func loose(name string, args []string) (out []string) {
	for i := 0; i < len(args); i++ {
		if a := args[i]; !strings.HasPrefix(a, "-") {
			out = append(out, a)
		} else if slices.Contains(takes[name], a) {
			i++
		}
	}
	return out
}

func releases(words []string) bool {
	cmd, args := words[0], words[1:]
	if files.MatchString(cmd) || strings.ContainsAny(cmd, `/\`) {
		if isScriptFile(cmd) {
			return true
		}
	}
	cmd = program{words: words}.name()
	does := loose(cmd, args)
	is := func(i int, list ...string) bool { return i < len(does) && slices.Contains(list, does[i]) }
	any := func(list ...string) bool {
		return slices.ContainsFunc(does, func(s string) bool { return slices.Contains(list, s) })
	}
	if cmd == "yarn" || cmd == "pnpm" {
		if is(0, "workspace") && len(does) > 2 {
			does = does[2:]
		} else if is(0, "workspaces") && is(1, "foreach") {
			does = does[2:]
		}
		if is(0, "npm") {
			does = does[1:]
		}
	}
	if slices.Contains(packages, cmd) && is(0, "publish") {
		return true
	}
	if slices.Contains(runsOf, cmd) {
		if is(0, "run", "run-script", "task") {
			return len(does) > 1 && isScript(does[1])
		}
		return len(does) > 0 && (cmd == "yarn" || cmd == "pnpm" || cmd == "bun") && isScript(does[0])
	}
	switch {
	case slices.Contains(targets, cmd):
		return slices.ContainsFunc(does, isScript)
	case slices.Contains(infra, cmd):
		return any("apply", "up", "deploy", "destroy")
	case slices.Contains(hosts, cmd):
		return any("deploy") || slices.ContainsFunc(args, func(s string) bool { return s == "--prod" || s == "--prod=true" })
	case cluster[cmd] != nil:
		return is(0, cluster[cmd]...) || is(0, "rollout") && is(1, rollouts...)
	}
	switch cmd {
	case "twine":
		return is(0, "upload")
	case "gem", "nuget":
		return is(0, "push")
	case "dotnet":
		return is(0, "nuget") && is(1, "push")
	case "mvn", "mvnw":
		return any("deploy")
	case "gradle", "gradlew":
		return slices.ContainsFunc(does, func(s string) bool { return s == "publish" || strings.HasSuffix(s, ":publish") })
	case "docker", "podman":
		return is(0, "push") || is(0, "image", "compose", "manifest") && is(1, "push") || any("build", "bake") && slices.ContainsFunc(args, func(s string) bool { return s == "--push" || s == "--push=true" })
	case "ansible-playbook":
		return true
	case "gh":
		return is(0, "release") && is(1, "create", "edit", "upload", "delete") || is(0, "workflow") && is(1, "run") ||
			is(0, "api") && slices.ContainsFunc(does[1:], writesTo.MatchString) && changes(" "+strings.Join(args, " "))
	}
	return false
}

// ---- What merges or pushes ----

// A Landing is a merge of a pull request, or a push. What the text does not tell
// is for who can look in the repository.
type Landing struct {
	Merge  bool
	Dir    string   // where it runs, or a $ if that cannot be known
	Repo   string   // that the command names, as owner/name
	Remote string   // that it pushes to; nothing if the command does not say
	To     []string // the branches or tags that it pushes to; Now is the one that it is on
	On     []Switch // what it went to before that, in the same command
	Named  bool     // the command says so itself; else it goes where git sends it
	All    bool     // every branch
	Vague  bool     // it cannot be told where it goes

	tags bool
}

// Now stands for the branch that a folder is on.
const Now = "HEAD"

// A Switch is a step to another branch. If it is not made there, the name can
// also be a file.
type Switch struct {
	Name string
	Made bool
}

// many is how many tags of a command are looked at. With more, each name that is
// pushed can be one.
const many = 1000

// Landings gives the merges and pushes in a command.
func Landings(command string, w Where) (list []Landing) {
	x := out(command, w)
	for _, p := range x.all {
		if g, ok := p.push(); ok {
			list = append(list, g)
		} else if g, ok := p.merge(x.vague); ok {
			list = append(list, g)
		}
	}
	return list
}

// AtGitHub gives the folders in which a command uses gh.
func AtGitHub(command string, w Where) (dirs []string) {
	for _, p := range out(command, w).all {
		if len(p.words) > 1 && p.name() == "gh" && !slices.Contains(dirs, p.dir) {
			dirs = append(dirs, p.dir)
		}
	}
	return dirs
}

// git gives the command of git, its words, and the folder it is about.
func (p program) git() (does string, args []string, dir string) {
	dir = p.dir
	if p.name() != "git" {
		return "", nil, dir
	}
	for args = p.words[1:]; len(args) > 0 && strings.HasPrefix(args[0], "-"); args = args[1:] {
		if slices.Contains([]string{"-C", "-c", "--git-dir", "--work-tree", "--namespace"}, args[0]) && len(args) > 1 {
			if args[0] == "-C" {
				dir = p.full(dir, args[1])
			}
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return "", nil, dir
	}
	return args[0], args[1:], dir
}

var letters = regexp.MustCompile(`^-[a-zA-Z]+$`)

func (p program) push() (g Landing, ok bool) {
	does, args, dir := p.git()
	if does != "push" && does != "send-pack" || dry(args) {
		return g, false
	}
	g = Landing{Dir: dir, On: p.on}
	words, gone, given := []string{}, false, false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--all" || a == "--branches":
			g.All = true
		case a == "--mirror":
			g.All, g.tags = true, true
		case a == "--tags" || a == "--follow-tags":
			g.tags = true
		case a == "--delete":
			gone = true
		case a == "--repo" && i+1 < len(args):
			i++
			g.Remote = args[i]
		case strings.HasPrefix(a, "--repo="):
			g.Remote = a[len("--repo="):]
		case a == "-o" || a == "--push-option" || a == "--receive-pack" || a == "--exec":
			i++
		case letters.MatchString(a):
			if strings.Contains(a, "n") {
				return g, false // the short way to write a dry run
			}
			gone = gone || strings.Contains(a, "d")
		case !strings.HasPrefix(a, "-"):
			words = append(words, a)
		}
	}
	if len(words) > 0 {
		g.Remote, words = words[0], words[1:]
	}
	for i := 0; i < len(words); i++ {
		if words[i] == "tag" && i+1 < len(words) {
			i++
			g.tags, given = g.tags || !gone, true
			continue
		}
		for _, ref := range strings.Fields(words[i]) {
			given = true
			from, to, two := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
			if !two {
				to = from
			} else if to == "" { // only what is on both sides
				g.All = true
				continue
			}
			lost := gone || two && from == ""
			to, tag := strings.CutPrefix(to, "refs/tags/")
			to = strings.TrimPrefix(to, "refs/heads/")
			switch {
			case strings.Contains(to, "$"):
				g.Vague = true
			case tag || version.MatchString(to) || slices.Contains(p.tags, to) || len(p.tags) > many:
				g.tags = g.tags || !lost
			case strings.Contains(to, "*"):
				g.All = true
			case to == Now || to == "@":
				g.To = append(g.To, Now)
			default:
				g.To = append(g.To, to)
			}
		}
	}
	g.Vague = g.Vague || strings.Contains(g.Remote, "$")
	if g.Named = given; !given && !g.All {
		g.To = []string{Now}
	}
	return g, true
}

var (
	inAPI     = regexp.MustCompile(`(?i)(?:^|/)repos/([\w.-]+/[\w.-]+)/`)
	inAddress = regexp.MustCompile(`(?i)github\.com/([\w.-]+/[\w.-]+)/pull/`)
	named     = regexp.MustCompile(`(?:^|/)([\w.-]+/[\w.-]+)$`)
	// tellers only say or look for a text; what they say goes nowhere.
	tellers = append(strings.Fields("git sed awk tee jq head tail less rm mv cp mkdir touch ls"), says...)
	// talkers can ask a server for something. Only for those is an address to
	// merge at more than the name of a file.
	talkers = regexp.MustCompile(`(?i)(?:^|[\s"'/\\])(?:curl|wget|https?|xh|invoke-restmethod|irm|invoke-webrequest|iwr|python[\d.]*|py|node|bun|deno|tsx|ts-node|ruby|perl|php)(?:\.exe)?(?:["'\s]|$)`)
	mergeAt = regexp.MustCompile(`(?i)(?:https?://|\brepos/|\bpulls/|\$)[^\s"'` + "`" + `]*/merge(?:s|-upstream)?(?:[^\w./-]|$)`)
)

// asksToMerge reports whether the words of a program ask GitHub itself to merge.
func asksToMerge(s string) bool {
	return mutates.MatchString(s) || mergeAt.MatchString(s) && (changes(s) || ofPull.MatchString(s) && !looksUp.MatchString(s))
}

// merge reports whether a program merges at GitHub, and where.
func (p program) merge(vague bool) (g Landing, ok bool) {
	g, args := Landing{Merge: true, Dir: p.dir}, p.words[1:]
	text := " " + strings.Join(args, " ")
	does := []string{}
	switch cmd := p.name(); {
	case cmd == "gh":
		if does = loose("gh", args); len(does) > 0 && does[0] == "api" {
			ok = asksToMerge(" gh" + text)
		} else {
			ok = mergesGh(text) || chats.MatchString(text)
		}
	case !slices.Contains(tellers, cmd):
		all := strings.Join(p.words, " ")
		ok = callsGh(all) || talkers.MatchString(all) && asksToMerge(all)
	}
	if !ok {
		return g, false
	}
	for i, a := range args {
		if v, is := strings.CutPrefix(a, "--repo="); is {
			g.Repo = v
		} else if (a == "-R" || a == "--repo") && i+1 < len(args) {
			g.Repo = args[i+1]
		} else if m := inAddress.FindStringSubmatch(a); m != nil {
			g.Repo = m[1]
		} else if m := inAPI.FindStringSubmatch(a); m != nil {
			g.Repo = m[1]
		}
	}
	if m := named.FindStringSubmatch(g.Repo); m != nil {
		g.Repo = m[1]
	}
	// Only gh pr goes by the folder where it runs.
	here := len(does) > 0 && does[0] == "pr" || strings.Contains(text, "{owner}")
	g.Vague = vague || strings.Contains(g.Repo, "$") || g.Repo == "" && !here
	return g, true
}

// ---- The programs in a command ----

// A program is one that a command starts, with its words as a shell gives them.
// A $ stands for what cannot be known.
type program struct {
	words []string
	dir   string
	on    []Switch
	tags  []string // that the command made before
	at    *reader  // to work out a path
}

// full is where a path leads from a folder.
func (p program) full(dir, to string) string {
	if dir = p.at.full(dir, to); len(dir) > longest {
		return "$"
	}
	return dir
}

func (p program) name() string {
	s := strings.ToLower(path.Base(strings.ReplaceAll(p.words[0], `\`, "/")))
	for _, end := range []string{".exe", ".cmd", ".bat"} {
		s = strings.TrimSuffix(s, end)
	}
	if i := strings.IndexByte(s, '@'); i > 0 { // npx vercel@latest
		s = s[:i]
	}
	return s
}

type outs struct {
	all   []program
	now   program // what counts for the next one
	also  map[string][]string
	vague bool // the repository of gh is set in another way
	deep  int
	spent int // on filling in what variables and aliases stand for
}

// spend reports whether so much more can be filled in. Without an end to that, a
// short command could stand for more than there is memory.
func (x *outs) spend(n int) bool {
	if x.spent+n > most {
		return false
	}
	x.spent += n
	return true
}

// A built is a word that is put together of parts. What a variable stands for
// is a $ in it from where that gets too much, as if it cannot be known.
type built struct {
	strings.Builder
	x      *outs
	filled int
}

func (b *built) fill(value string) {
	if b.filled += len(value); b.filled > longest || !b.x.spend(len(value)) {
		value = "$"
	}
	b.WriteString(value)
}

// askNow is how a command asks git on which branch it is, with the folder if
// it names one.
const askNow = `git(?:\s+-C\s+("[^"$` + "`" + `]*"|'[^']*'|[^\s"'$` + "`" + `();|&]+))?\s+(?:branch\s+--show-current|rev-parse\s+--abbrev-ref\s+HEAD|symbolic-ref\s+(?:(?:-q|--quiet)\s+)?--short\s+HEAD)\s*(?:2>\s*(?:/dev/|\$)null\s*)?`

var (
	// The end can be cut off, as in the value of a variable.
	branchNow = regexp.MustCompile("^(?:\\$\\(|`)\\s*" + askNow + "[)`]?$")
	inText    = regexp.MustCompile(`\$\(\s*` + askNow + `\)`)
	inPlace   = regexp.MustCompile(`^\$\(\s*` + askNow + `\)`)
	setNow    = regexp.MustCompile(`^` + askNow + `$`)
)

// here gives what such a question stands for as a part of a command: the branch
// of now, if it is about the folder where that command goes, or else a $.
func here(m []string, words []string) string {
	of := ""
	if len(words) > 2 && words[1] == "-C" {
		of = words[2]
	}
	if m == nil || strings.Trim(m[1], `"'`) != of {
		return "$"
	}
	return Now
}

// at says where a command got to, for as far as that says which branch it is on.
func (x *outs) at() string { return x.now.dir + "\n" + strconv.Itoa(len(x.now.on)) }

func out(command string, w Where) (x *outs) {
	w.Inside = nil
	x = &outs{now: program{dir: w.Dir, at: &reader{Where: w}}, also: map[string][]string{}}
	defer func() { recover() }() // as in Of; what was found counts
	x.vague = strings.Contains(command, "GH_REPO")
	x.read(command, w.Power)
	return x
}

func (x *outs) read(command string, power bool) {
	if x.deep++; x.deep <= 4 {
		var f *syntax.File
		err := errDeep
		if !power && len(opened.FindAllStringIndex(command, nested)) < nested {
			f, err = syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
		}
		if err != nil {
			x.pieces(command)
		} else {
			x.shell(f, command)
		}
	}
	x.deep--
}

// The parser goes one deeper for each of these, and a program that goes too deep
// stops as a whole.
var (
	opened  = regexp.MustCompile("[({`]|\\b(?:if|while|until|for|select|case|then|do|else|elif|function|time|coproc)\\b")
	errDeep = errors.New("not read")
)

const nested = 10_000

// shell goes through all that a command could start, whether it does or not.
func (x *outs) shell(f *syntax.File, command string) {
	_, values, _ := stepsShell(command)
	filled := map[string]string{}
	fill := func(name string) (string, bool) {
		if name == "HOME" && values[name] == "" && x.now.at.Home != "" {
			return filepath.ToSlash(x.now.at.Home), true
		}
		v, ok := filled[name]
		if !ok {
			v = values[name]
			for range 4 { // a value can have another one in it
				size := len(v)
				v = filledIn.ReplaceAllStringFunc(v, func(m string) string {
					in := values[strings.TrimLeft(m, "${")]
					if size += len(in); size > longest {
						return "$"
					}
					return in
				})
				v = strings.ReplaceAll(v, "}", "")
			}
			filled[name] = v
		}
		_, ok = values[name]
		return v, ok && len(v) <= longest && !strings.ContainsAny(v, "$`(")
	}
	asked := map[string]string{} // where a variable got the branch of then

	var part func(to *built, p syntax.WordPart, quoted bool, before []string) (open bool) // open: the shell splits it at spaces
	part = func(to *built, p syntax.WordPart, quoted bool, before []string) bool {
		switch p := p.(type) {
		case *syntax.Lit:
			to.WriteString(escaped.ReplaceAllString(strings.ReplaceAll(p.Value, "\\\n", ""), "$1"))
			return false
		case *syntax.SglQuoted:
			to.WriteString(p.Value)
			return false
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				part(to, q, true, before)
			}
			return false
		case *syntax.ParamExp:
			if p.Param != nil && p.Exp == nil && p.Repl == nil && p.Slice == nil && p.Index == nil && !p.Excl && !p.Length {
				name := p.Param.Value
				if asked[name] != "" && asked[name] == x.at() {
					to.WriteString(here(branchNow.FindStringSubmatch(values[name]), before))
					return false
				} else if v, ok := fill(name); ok {
					to.fill(v)
					return !quoted
				}
			}
		case *syntax.CmdSubst:
			if from, end := int(p.Pos().Offset()), int(p.End().Offset()); from < end && end <= len(command) && end-from <= longest {
				to.WriteString(here(branchNow.FindStringSubmatch(command[from:end]), before))
				return false
			}
		}
		to.WriteByte('$')
		return false
	}
	words := func(list []*syntax.Word) (out []string) {
		for _, w := range list {
			all, open := built{x: x}, false
			for _, p := range w.Parts {
				open = part(&all, p, false, out) || open
			}
			if open { // the shell makes more words of it
				out = append(out, strings.Fields(all.String())...)
			} else {
				out = append(out, all.String())
			}
		}
		return out
	}
	text := func(w *syntax.Word) string {
		all := built{x: x}
		if w != nil {
			for _, p := range w.Parts {
				part(&all, p, true, nil)
			}
		}
		return all.String()
	}
	call := func(s *syntax.Stmt) []string {
		if s != nil {
			if c, ok := s.Cmd.(*syntax.CallExpr); ok {
				return words(c.Args)
			}
		}
		return nil
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Stmt:
			if isShell(call(n)) {
				for _, r := range n.Redirs {
					switch r.Op {
					case syntax.Hdoc, syntax.DashHdoc:
						x.read(text(r.Hdoc), false)
					case syntax.WordHdoc:
						x.read(text(r.Word), false)
					}
				}
			}
		case *syntax.BinaryCmd:
			if said := call(n.X); n.Op == syntax.Pipe && isShell(call(n.Y)) && len(said) > 1 && (said[0] == "echo" || said[0] == "printf") {
				x.read(strings.Join(said[1:], " "), false)
			}
		case *syntax.Assign:
			if n.Name != nil && len(values[n.Name.Value]) <= longest && branchNow.MatchString(values[n.Name.Value]) {
				asked[n.Name.Value] = x.at()
			}
		case *syntax.CallExpr:
			x.add(words(n.Args))
		}
		return true
	})
}

var escaped = regexp.MustCompile(`(?s)\\(.)`)

// isShell reports whether these are the words of a shell that reads what it has
// to do from elsewhere.
func isShell(words []string) bool {
	return len(words) > 0 && shells.MatchString(program{words: words}.name()) && !slices.ContainsFunc(words[1:], func(s string) bool { return !strings.HasPrefix(s, "-") })
}

// pieces does the same for PowerShell, and for what cannot be read: by quotes,
// spaces and what stands between commands.
func (x *outs) pieces(command string) {
	command = folded.ReplaceAllString(strings.ReplaceAll(command, "\r\n", "\n"), " ")
	values, asked, words, now, open := map[string]string{}, map[string]string{}, []string{}, built{x: x}, false
	word := func() {
		if open {
			words = append(words, now.String())
		}
		now, open = built{x: x}, false
	}
	end := func() {
		word()
		if len(words) > 2 && strings.HasPrefix(words[0], "$") && words[1] == "=" {
			name, value := strings.ToLower(words[0][1:]), strings.Join(words[2:], " ")
			delete(asked, name)
			if value == Now || len(value) <= longest && setNow.MatchString(value) {
				asked[name], value = x.at(), here(append(setNow.FindStringSubmatch(value), "", "")[:2], nil)
			} else if len(value) > longest {
				value = "$"
			}
			values[name] = value
			words = words[2:]
		}
		if len(words) > 0 && (len(words) > 1 || !strings.HasPrefix(words[0], "$")) {
			x.add(words)
		}
		words = nil
	}
	// fill puts a text with variables in it in the word.
	fill := func(s string) {
		from := 0
		for _, at := range uses.FindAllStringIndex(s, -1) {
			name := strings.ToLower(s[at[0]+1 : at[1]])
			if v, ok := values[name]; ok {
				if asked[name] != "" && asked[name] != x.at() {
					v = "$" // it is on another branch by now
				}
				now.WriteString(s[from:at[0]])
				now.fill(v)
				from = at[1]
			}
		}
		now.WriteString(s[from:])
	}
	for i := 0; i < len(command); i++ {
		switch c := command[i]; {
		case c == '@' && i+2 < len(command) && (command[i+1] == '\'' || command[i+1] == '"') && command[i+2] == '\n':
			to := strings.Index(command[i+2:], "\n"+command[i+1:i+2]+"@")
			if to < 0 {
				to = len(command) - i - 2
			}
			now.WriteString(command[i+2 : i+2+to])
			open = true
			i += to + 4
		case c == '\'' || c == '"':
			to := strings.IndexByte(command[i+1:], c)
			if to < 0 {
				to = len(command) - i - 1
			}
			if s := command[i+1 : i+1+to]; c == '"' {
				fill(inText.ReplaceAllStringFunc(s, func(m string) string { return here(inText.FindStringSubmatch(m), words) }))
			} else {
				now.WriteString(s)
			}
			open = true
			i += to + 1
		case c == ' ' || c == '\t':
			word()
		case strings.IndexByte(";|&\n(){}", c) >= 0:
			end()
		case c == '#' && !open:
			for i+1 < len(command) && command[i+1] != '\n' {
				i++
			}
		case c == '$' && !(len(words) == 0 && isSet.MatchString(command[i:])):
			open = true
			if name := isUsed.FindString(command[i:]); name != "" {
				fill(name)
				i += len(name) - 1
			} else if m := inPlace.FindStringSubmatch(command[i:]); m != nil {
				now.WriteString(here(m, words))
				i += len(m[0]) - 1
			} else {
				now.WriteByte(c)
			}
		default:
			now.WriteByte(c)
			open = true
		}
	}
	end()
}

var (
	isSet  = regexp.MustCompile(`^\$\w+\s*=`)
	isUsed = regexp.MustCompile(`^\$\w+`)
)

var (
	shells = regexp.MustCompile(`^(?:ba|z|da|k)?sh$`)
	ofItem = regexp.MustCompile(`^\w+=`)

	// before are programs that start the one in their words, with the options
	// that have a value.
	before = map[string][]string{
		"sudo": strings.Fields("-u -g -h -p -C -D -R -T"), "doas": strings.Fields("-u -C"), "env": strings.Fields("-u -C -S"), "time": {"-f", "-o"}, "nice": {"-n"}, "ionice": {"-c", "-n"},
		"timeout": strings.Fields("-k -s"), "xargs": strings.Fields("-n -P -I -L -d -a -E -s"), "stdbuf": strings.Fields("-i -o -e"), "wsl": strings.Fields("-d -u --distribution --user --cd"),
		"nohup": nil, "setsid": nil, "command": nil, "exec": nil, "builtin": nil, "winpty": nil, "npx": {"-p", "--package"}, "bunx": nil, "uvx": {"--from", "--with"}, "cross-env": nil, "dotenv": {"-e"},
	}
	// starters do that with a word of their own.
	starters = map[string][]string{
		"npm": {"exec", "x"}, "pnpm": {"exec", "dlx"}, "yarn": {"exec", "dlx"}, "bun": {"x"}, "bundle": {"exec"}, "uv": {"run"}, "poetry": {"run"}, "pipx": {"run"},
	}
	// opens run the file in their words.
	opens = strings.Fields("node bun deno tsx ts-node ruby perl php source .")
)

// add takes the words of one command, and finds the program in it.
func (x *outs) add(words []string) {
	for range 20 {
		for len(words) > 0 && ofItem.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 || words[0] == "" {
			return
		}
		if to, ok := x.also[words[0]]; ok {
			size := len(to)
			for _, s := range to {
				size += len(s)
			}
			if !x.spend(size) {
				to = []string{"$"}
			}
			words = append(slices.Clone(to), words[1:]...)
		}
		p := x.now
		p.words = words
		cmd, args := p.name(), words[1:]
		skip := func(valued []string) {
			for len(args) > 0 && (strings.HasPrefix(args[0], "-") || ofItem.MatchString(args[0])) {
				if slices.Contains(valued, args[0]) && len(args) > 1 {
					args = args[1:]
				}
				args = args[1:]
			}
		}
		if valued, ok := before[cmd]; ok {
			if skip(valued); cmd == "timeout" && len(args) > 0 {
				args = args[1:]
			}
			words = args
			continue
		}
		if list := starters[cmd]; len(args) > 0 && slices.Contains(list, args[0]) && !releases(words) {
			args = args[1:]
			skip(nil)
			words = args
			continue
		}
		switch {
		case strings.HasPrefix(cmd, "python") || cmd == "py":
			if len(args) > 1 && args[0] == "-m" {
				words = args[1:]
				continue
			}
			x.file(p, args)
		case shells.MatchString(cmd):
			for i, a := range args {
				if letters.MatchString(a) && strings.HasSuffix(a, "c") && i+1 < len(args) {
					x.read(args[i+1], false)
					return
				}
			}
			x.file(p, args)
		case cmd == "eval":
			x.read(strings.Join(args, " "), false)
		case cmd == "powershell" || cmd == "pwsh":
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				option := strings.ToLower(args[0])
				args = args[1:]
				if strings.HasPrefix(option, "-c") {
					break
				} else if strings.HasPrefix(option, "-f") {
					x.file(p, args)
					return
				} else if (strings.HasPrefix(option, "-e") || strings.HasPrefix(option, "-w")) && len(args) > 0 {
					args = args[1:]
				}
			}
			x.read(strings.Join(args, " "), true)
		case cmd == "cmd":
			for i, a := range args {
				if strings.EqualFold(a, "/c") || strings.EqualFold(a, "//c") {
					x.read(strings.Join(args[i+1:], " "), true)
					return
				}
			}
		case slices.Contains(opens, cmd) && !releases(words):
			x.file(p, args)
		case cmd == "alias":
			for _, a := range args {
				if name, to, ok := strings.Cut(a, "="); ok {
					if len(to) > longest {
						to = "$"
					}
					x.also[name] = strings.Fields(to)
				}
			}
		case (cmd == "set-alias" || cmd == "new-alias" || cmd == "sal") && len(args) == 2:
			x.also[args[0]] = args[1:]
		case (cmd == "cd" || cmd == "pushd" || cmd == "set-location" || cmd == "sl" || cmd == "chdir" || cmd == "push-location") && len(args) > 0:
			if to := args[len(args)-1]; to == "$" || to == "-" {
				x.now.dir = "$"
			} else if rest, home := strings.CutPrefix(to, "~"); home && p.at.Home != "" {
				x.now.dir = p.full(p.at.Home, "./"+rest)
			} else {
				x.now.dir = p.full(p.dir, to)
			}
		default:
			x.all = append(x.all, p)
			x.follow(p)
		}
		return
	}
}

// file keeps the program that is in the first word that is no option.
func (x *outs) file(p program, args []string) {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			if isScriptFile(a) {
				p.words = append([]string{"./" + path.Base(strings.ReplaceAll(a, `\`, "/"))}, "")
			}
			break
		}
	}
	x.all = append(x.all, p)
}

// follow keeps to which branch git goes, and which tags it makes.
func (x *outs) follow(p program) {
	does, args, _ := p.git()
	names, made := []string{}, false
	for _, a := range args {
		switch {
		case a == "--":
			return // files
		case a == "-":
			names = append(names, "$")
		case !strings.HasPrefix(a, "-"):
			names = append(names, a)
		case strings.EqualFold(a, "-b") || strings.EqualFold(a, "-c") || a == "--create" || a == "--orphan":
			made = true
		}
	}
	switch {
	case does == "tag":
		if len(x.now.tags) <= many { // what an earlier program has of it stays
			x.now.tags = append(x.now.tags, names[:min(len(names), many+1)]...)
		}
	case (does == "checkout" || does == "switch") && len(names) > 0 && (made || len(names) == 1):
		x.now.on = append(x.now.on, Switch{Name: names[0], Made: made || does == "switch"})
	}
}
