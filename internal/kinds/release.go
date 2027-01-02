package kinds

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
	case "workmate-release", "workmate-release-key": // they need no words to begin
		return true
	case "go":
		return is(0, "run") && slices.ContainsFunc(does[1:], func(s string) bool {
			name := path.Base(strings.ReplaceAll(s, `\`, "/"))
			return name == "workmate-release" || name == "workmate-release-key"
		})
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
	To     []string // the branches or tags that it pushes to, for Names; Now is the one that it is on
	On     []Switch // what it went to before that, in the same command
	Named  bool     // the command says so itself; else it goes where git sends it
	All    bool     // every branch
	Vague  bool     // it cannot be told where it goes

	Plain []string // the names without a colon, so that the settings of git count for them; with Now that of the branch that it is on
	Moves []Move   // what gets a short name there
	Sent  []string // what it sends, of all of them
	Fresh bool     // the command can have made a branch, and it is not told what that follows
	Tag   string   // that the command made, with a text in it, so that it can go along
	Light string   // that it made without one
	Stay  bool     // no tag goes along
	tags  bool
}

// A Move is what stands before and after a colon.
type Move struct{ From, To string }

// Now stands for the branch that a folder is on.
const Now = "HEAD"

// byName stands behind Now in a word if the command asked git for the name of that
// branch. For a name the settings of git count, and for HEAD they do not.
const byName = "\ue338"

// elsewhere stands before a > with which PowerShell sends what a program says to
// another place. Without it that is a part of a word.
const elsewhere = "\ue339"

var unmarked = strings.NewReplacer(byName, "", elsewhere, "")

func plainly(s string) string { return unmarked.Replace(s) }

// signed reports whether a text has one of those in it by itself, or a part of a sign
// that can become one. Then nothing in it can be told.
func signed(s string) bool { return strings.ContainsAny(s, byName+elsewhere) || !utf8.ValidString(s) }

// Signs that are written by their number. They are not worked out: untold is put before
// each of them, and all of it is read on as it stands. It is a whole name, so that it
// means nothing else with the sign behind it.
const untold = "$_"

var (
	coded      = regexp.MustCompile(`\\(?:x[0-9a-fA-F]{1,2}|u[0-9a-fA-F]{1,4}|U[0-9a-fA-F]{1,8}|[0-7]{1,3})`)
	codedPower = regexp.MustCompile("`(?:u\\{[0-9a-fA-F]{1,6}\\}|0)")
)

func unworked(signs *regexp.Regexp, s string) string {
	return signs.ReplaceAllStringFunc(s, func(m string) string { return untold + m })
}

// A Switch is a step to another branch. If it is not made there, the name can
// also be a file.
type Switch struct {
	Name  string
	Made  bool
	New   bool   // it makes the branch, from Start if that is not empty
	Track bool   // it follows where it starts; if it is not new, Name is that place
	Start string // nothing also if it may not follow that
}

// Names gives the branches and the tags that a name in a push can be. In full it is
// one of them. Git also takes a part of the full name, and then what is there
// decides, so each way to read it counts. The first of each is the name as it is
// written.
func Names(ref string) (branches, tags []string) {
	if name, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		return nil, []string{name}
	}
	if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		if partly(name) {
			tags = []string{name}
		}
		return []string{name}, tags
	}
	branches, tags = []string{ref}, []string{ref}
	if name, ok := strings.CutPrefix(ref, "heads/"); ok {
		branches = append(branches, name)
	} else if name, ok := strings.CutPrefix(ref, "tags/"); ok {
		tags = append(tags, name)
	}
	return branches, tags
}

// partly reports whether a name can also be a part of a longer one.
func partly(name string) bool {
	return strings.HasPrefix(name, "heads/") || strings.HasPrefix(name, "tags/") || strings.HasPrefix(name, "refs/")
}

// many is how many tags of a command are looked at. With more, each name that is
// pushed can be one.
const many = 1000

// Landings gives the merges and pushes in a command.
func Landings(command string, w Where) (list []Landing) {
	x, seen, judged, more, begins := out(command, w), map[string]bool{}, map[string]bool{}, []Landing{}, []string{}
	for _, p := range x.all {
		g, ok := p.push()
		if !ok {
			g, ok = p.merge(x.vague)
		}
		if !ok {
			continue
		}
		judged[g.Dir] = true
		// With -C it is about another folder than where it runs.
		_, args, _ := p.git()
		if begin := strings.Join(p.words[:max(0, len(p.words)-len(args))], " "); x.anywhere(p) && len(begins) < folders && !slices.Contains(begins, begin) {
			begins = append(begins, begin)
			for _, p.dir = range x.been {
				at := g
				_, _, at.Dir = p.git()
				more = append(more, at)
			}
		}
		if len(g.On)+len(g.To) < 20 { // what is read more than once counts once
			is := fmt.Sprintf("%#v", g)
			if seen[is] {
				continue
			}
			seen[is] = true
		}
		list = append(list, g)
	}
	for _, g := range more {
		if !judged[g.Dir] {
			judged[g.Dir] = true
			list = append(list, g)
		}
	}
	return list
}

// A Change is something that a command changes at GitHub with gh.
type Change struct {
	Dir   string   // where it runs, or with a $ if that cannot be known
	Repos []string // that the command names, as owner/name; without one it is that of the folder
	Vague bool     // it cannot be told which one it is about
}

// ghChanges is what of gh changes something in a repository at GitHub. The rest reads, or is
// about this computer. What merges is in Landings.
var ghChanges = map[string][]string{
	"pr":       strings.Fields("create new edit close reopen comment review ready lock unlock update-branch revert"),
	"issue":    strings.Fields("create new edit close reopen comment delete transfer pin unpin lock unlock develop"),
	"label":    strings.Fields("create edit delete clone"),
	"release":  strings.Fields("create new edit delete delete-asset upload"),
	"repo":     strings.Fields("create new edit delete rename archive unarchive fork"),
	"run":      strings.Fields("rerun cancel delete"),
	"workflow": strings.Fields("run enable disable"),
	"secret":   strings.Fields("set delete remove"),
	"variable": strings.Fields("set delete remove"),
	"cache":    strings.Fields("delete"),
}

var (
	inPath    = regexp.MustCompile(`(?i)^(?:(?:https?://)?api\.github\.com/|/)?repos/([\w.-]+/[\w.-]+)(?:[/?]|$)`)
	inLink    = regexp.MustCompile(`(?i)^https?://github\.com/([\w.-]+/[\w.-]+)/(?:pull|issues)/\d`)
	byMethod  = regexp.MustCompile(`^(?:-i*X|--method(?:=|$))=?(.*)$`)
	asides    = regexp.MustCompile(`(?s)""".*?"""|"(?:\\.|[^"\\])*"|#[^\n]*`)
	mutation  = regexp.MustCompile(`(?:^|[=};])[\s,]*mutation\b`)
	withField = regexp.MustCompile(`^(?:-i*[fF]|--(?:raw-)?field(?:=|$)|--input(?:=|$))`)
)

// changesAtGitHub reports whether these words of gh do that. Of a question in GraphQL only the
// text tells it.
func changesAtGitHub(args []string) bool {
	does := loose("gh", args)
	if len(does) < 2 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return false
	}
	if does[0] != "api" {
		return slices.Contains(ghChanges[does[0]], does[1]) && !(does[0] == "pr" && dry(args)) && !(does[1] == "develop" && (slices.Contains(args, "--list") || slices.Contains(args, "-l")))
	}
	if does[1] == "graphql" {
		return slices.ContainsFunc(args, mutatesIn)
	}
	sends := false
	for i := 0; i < len(args); i++ {
		if m := byMethod.FindStringSubmatch(args[i]); m != nil {
			how := m[1]
			if how == "" && i+1 < len(args) {
				how = args[i+1]
			}
			return !getting.MatchString(how)
		}
		sends = sends || withField.MatchString(args[i])
		if slices.Contains(takes["gh"], args[i]) {
			i++ // its value is no option
		}
	}
	return sends
}

// mutatesIn reports whether a query in GraphQL has a mutation in it, and not only that word in a
// text or as a name.
func mutatesIn(s string) bool {
	depth, outer := 0, strings.Builder{}
	for _, c := range asides.ReplaceAllString(s, "") {
		switch c {
		case '{', '(':
			depth++
		case '}', ')':
			depth--
		}
		if depth <= 0 {
			outer.WriteRune(c)
		}
	}
	return mutation.MatchString(outer.String())
}

// Changes gives what a command changes at GitHub with gh, apart from merging. Like the rest here it reads the text
// only, so a command can hide it.
func Changes(command string, w Where) (list []Change) {
	x := out(command, w)
	for _, p := range x.all {
		if len(p.words) < 2 || p.name() != "gh" || !changesAtGitHub(p.words[1:]) {
			continue
		}
		if _, merges := p.merge(x.vague); merges {
			continue
		}
		g, args := Change{Dir: p.dir, Vague: x.vague || p.lost || x.much || strings.Contains(p.dir, "$")}, p.words[1:]
		name := func(m []string) {
			if m != nil {
				g.Repos = append(g.Repos, m[1])
			}
		}
		for i, s := range args {
			for _, option := range []string{"-R", "--repo"} {
				value, is := strings.CutPrefix(s, option)
				if is && value == "" && i+1 < len(args) {
					value = args[i+1]
				} else if is = is && (option == "-R" || strings.HasPrefix(value, "=")); !is {
					continue
				}
				m := ofRepo.FindStringSubmatch(strings.TrimPrefix(value, "="))
				name(m)
				g.Vague = g.Vague || m == nil
			}
		}
		for i, s := range loose("gh", args) {
			if i == 1 && args[0] == "api" {
				name(inPath.FindStringSubmatch(s))
			} else if i == 2 {
				name(inLink.FindStringSubmatch(s))
			}
		}
		list = append(list, g)
		if x.anywhere(p) {
			for _, dir := range x.been {
				at := g
				at.Dir = dir
				list = append(list, at)
			}
		}
	}
	return list
}

// AtGitHub gives the folders in which a command uses gh.
func AtGitHub(command string, w Where) (dirs []string) {
	x, free := out(command, w), false
	for _, p := range x.all {
		if len(p.words) > 1 && p.name() == "gh" {
			free = free || x.anywhere(p)
			if !slices.Contains(dirs, p.dir) {
				dirs = append(dirs, p.dir)
			}
		}
	}
	if free {
		dirs = append(dirs, slices.DeleteFunc(x.been, func(d string) bool { return slices.Contains(dirs, d) })...)
	}
	return dirs
}

// git gives the command of git, its words, and the folder it is about.
func (p program) git() (does string, args []string, dir string) {
	does, args, dir, _ = p.repo()
	return does, args, dir
}

// repo does that too, and says with lost that it can be about another repository
// than the one there.
func (p program) repo() (does string, args []string, dir string, lost bool) {
	dir, lost = p.dir, p.lost || p.x.much
	if p.name() != "git" {
		return "", nil, dir, lost
	}
	set := func(s string) {
		key, _, _ := strings.Cut(strings.ToLower(s), "=")
		lost = lost || steers.MatchString(key)
	}
	for args = p.words[1:]; len(args) > 0 && strings.HasPrefix(args[0], "-"); args = args[1:] {
		lost = lost || strings.HasPrefix(args[0], "--git-dir") || strings.HasPrefix(args[0], "--work-tree")
		if s, ok := strings.CutPrefix(args[0], "--config-env="); ok {
			set(s)
		}
		if slices.Contains([]string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env"}, args[0]) && len(args) > 1 {
			switch args[0] {
			case "-C":
				lost = lost || dim(dir, args[1])
				dir = p.to(dir, args[1])
			case "-c", "--config-env":
				set(args[1])
			}
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return "", nil, dir, lost
	}
	return args[0], args[1:], dir, lost
}

// ofGit are commands of git. Another meaning that a setting gives them does not count.
var ofGit = strings.Fields(`push send-pack switch checkout tag branch commit merge worktree add am apply archive bisect blame bundle cat-file cherry cherry-pick clean clone config describe diff
	fetch for-each-ref format-patch gc grep init log ls-files ls-remote ls-tree merge-base mv notes pull range-diff rebase reflog remote reset restore rev-list rev-parse revert rm
	shortlog show show-ref sparse-checkout stash status submodule symbolic-ref update-index update-ref version`)

// itsOwn reports whether a word is a command that the program gives git itself.
func (p program) itsOwn(does string, args []string) bool {
	return does != "" && !slices.Contains(ofGit, does) && slices.ContainsFunc(p.words[:max(0, len(p.words)-len(args)-1)], func(s string) bool {
		key, _, _ := strings.Cut(strings.ToLower(strings.TrimPrefix(s, "--config-env=")), "=")
		return strings.TrimSuffix(key, ".command") == "alias."+strings.ToLower(does)
	})
}

// bare gives the words without where PowerShell sends what the program says.
func (p program) bare() []string {
	if !slices.ContainsFunc(p.said, func(s string) bool { return strings.Contains(s, elsewhere) }) {
		return p.said
	}
	out := p.said[:1:1]
	for i := 1; i < len(p.said); i++ {
		word, _, found := strings.Cut(p.said[i], elsewhere)
		if !found || len(word) > 1 || word != "" && !strings.Contains("*0123456789", word) {
			out = append(out, word)
		}
		if found && strings.HasSuffix(p.said[i], ">") { // the place is the next word
			i++
		}
	}
	return out
}

// steers is a setting of git that can change where a push goes, or that cannot be
// read.
var steers = regexp.MustCompile(`^(?:push|remote|branch|checkout|url|include|includeif|alias)\.|^$|[$` + "`" + `\x{e338}]`)

var letters = regexp.MustCompile(`^-[a-zA-Z]+$`)

func (p program) push() (g Landing, ok bool) {
	p.words = p.bare()
	does, args, dir, lost := p.repo()
	if p.itsOwn(does, args) {
		does, args = "push", nil
	}
	if does != "push" && does != "send-pack" || dry(args) {
		return g, false
	}
	g = Landing{Dir: dir}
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
		case a == "--no-follow-tags":
			g.Stay = true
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
	g.Remote = plainly(g.Remote)
	for i := 0; i < len(words); i++ {
		if words[i] == "tag" && i+1 < len(words) {
			i++
			g.tags, given = g.tags || !gone, true
			continue
		}
		for _, ref := range strings.Fields(words[i]) {
			given = true
			from, to, two := strings.Cut(strings.TrimPrefix(ref, "+"), ":")
			name := from // Now also if it is asked for
			if strings.Contains(from, byName) {
				if name = strings.TrimPrefix(strings.TrimPrefix(from, "refs/"), "heads/"); name != Now+byName {
					name = "$" // only a part of it
				}
				name = plainly(name)
			}
			head := from == Now || from == "@"
			from, to = plainly(from), plainly(to)
			if !two {
				to = from
			} else if to == "" { // only what is on both sides
				g.All = true
				continue
			}
			none := gone || two && from == ""
			if !none {
				g.Sent = append(g.Sent, name)
				if !two && !head && ref[0] != '+' {
					g.Plain = append(g.Plain, name)
				} else if two && !head && name != Now && !strings.HasPrefix(to, "refs/") && !strings.ContainsAny(to, "$*") {
					_, tags := Names(from)
					g.tags = g.tags || strings.HasPrefix(from, "refs/tags/") || slices.ContainsFunc(tags, func(t string) bool { return version.MatchString(t) || p.tagged(dir, t, lost) })
					g.Moves = append(g.Moves, Move{name, to})
				}
			}
			to, tag := strings.CutPrefix(to, "refs/tags/")
			if name, full := strings.CutPrefix(to, "refs/heads/"); full && !partly(name) {
				to = name
			}
			branches, tags := Names(to)
			switch {
			case strings.Contains(to, "$"):
				g.Vague = true
			case tag:
				g.tags = g.tags || !none
			case len(p.tags) > many || slices.ContainsFunc(tags, func(t string) bool { return version.MatchString(t) || p.tagged(dir, t, lost) }):
				if g.tags = g.tags || !none; none { // a branch can have that name too
					for _, b := range branches {
						g.To = append(g.To, "refs/heads/"+b)
					}
				}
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
		g.To, g.Sent = []string{Now}, []string{Now}
	}
	for _, t := range p.tags {
		if _, repo := p.x.same(spotted{dir, p.id}, t.spotted); t.is == noTag || repo == differs && !lost {
			continue
		} else if t.is == light {
			g.Light = t.name
		} else {
			g.Tag = t.name
		}
	}
	on, sure, fresh := p.went(dir)
	for _, s := range on {
		if s.New && strings.Contains(s.Name, "$") {
			fresh = append(fresh, s.Name)
		}
	}
	g.Fresh = slices.ContainsFunc(fresh, func(made string) bool {
		return slices.ContainsFunc(g.Plain, func(ref string) bool {
			branches, _ := Names(ref)
			return strings.Contains(made, "$") || slices.Contains(branches, made)
		})
	})
	if g.On = on; !sure && slices.Contains(g.To, Now) {
		g.Vague = true
	}
	if lost { // then its project cannot be told either
		g.Vague, g.Remote = true, "$"
	}
	return g, true
}

// went gives to which branches the command went before, in the copy of a
// repository that a folder is in. It is not sure if one of them can be of another,
// or may not have run. Of such ones, fresh are the branches that they make.
func (p program) went(dir string) (on []Switch, sure bool, fresh []string) {
	ran := map[*way]bool{}
	for w := p.way; w != nil; w = w.from {
		ran[w] = true
	}
	sure = true
	for _, s := range p.on {
		if s.id == p.id && s.base != p.dir { // this one began in another of the folders that it can be in
			continue
		}
		copy, _ := p.x.same(spotted{dir, p.id}, s.spotted)
		switch {
		case copy == differs:
		case copy == isSame && ran[s.way] && (s.sure || s.id == p.id):
			on = append(on, s.Switch)
			sure = sure || s.Made // what was before that does not count any more
		default:
			if sure = false; s.New {
				fresh = append(fresh, s.Name)
			}
		}
	}
	return on, sure, fresh
}

// tagged reports whether the command can have made a tag in the repository that a
// folder is in. With lost that can be any.
func (p program) tagged(dir, name string, lost bool) bool {
	return slices.ContainsFunc(p.tags, func(t made) bool {
		if t.name != name || lost {
			return t.name == name
		}
		_, repo := p.x.same(spotted{dir, p.id}, t.spotted)
		return repo != differs
	})
}

var (
	inAPI     = regexp.MustCompile(`(?i)(?:^|[^\w.-])repos/([\w.-]+/[\w.-]+)/`)
	inAddress = regexp.MustCompile(`(?i)github\.com/([\w.-]+/[\w.-]+)/pull/`)
	// These are the whole of a word. Another host is another project.
	ofAPI     = regexp.MustCompile(`(?i)^((?:https?://)?api\.github\.com/|/)?repos/([\w.-]+/[\w.-]+|\{owner\}/\{repo\})/[^\s%\\]*$`)
	ofRequest = regexp.MustCompile(`(?i)^https?://github\.com/([\w.-]+/[\w.-]+)/pull/\d+(?:[/?#]\S*)?$`)
	ofRepo    = regexp.MustCompile(`(?i)^(?:(?:https?://)?github\.com/)?([\w.-]+/[\w.-]+)$`)
	numbered  = regexp.MustCompile(`^#?\d+$`)
	ofBranch  = regexp.MustCompile(`^\w[\w./:#+-]*$`)
	atMerge   = regexp.MustCompile("(?i)[^\\s\"'`(),]*/merge[^\\s\"'`(),]*")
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
	known := false
	switch cmd := p.name(); {
	case cmd == "gh":
		g.Repo, known = ofGh(does, args)
	case requests[cmd].valued != "":
		g.Repo, known = ofRequests(cmd, args)
	default:
		g.Repo, known = ofText(strings.Join(p.words, " "))
	}
	g.Vague = vague || p.lost || p.x.much || !known
	return g, true
}

// A manual names the options of a program: those that have a value, and those
// that have none.
type manual struct{ valued, plain string }

const bodyOf = "-R --repo -b --body -F --body-file --attach "

var (
	// ghKnows is for what of gh can name a project. A word that stands here for an
	// option says nothing about the project, and with an option that is not here
	// it cannot be told.
	ghKnows = map[string]manual{
		"pr merge":   {bodyOf + "-A --author-email --match-head-commit -t --subject", "--admin --auto -d --delete-branch --disable-auto -m --merge -r --rebase -s --squash"},
		"pr comment": {bodyOf, "--create-if-none --delete-last --edit-last -e --editor -w --web --yes"},
		"pr review":  {bodyOf, "-a --approve -c --comment -r --request-changes"},
		"pr edit":    {bodyOf + "--add-assignee --add-label --add-project --add-reviewer -B --base -m --milestone --remove-assignee --remove-label --remove-project --remove-reviewer -t --title", "--remove-milestone"},
		"pr create":  {bodyOf + "-a --assignee -B --base -H --head -l --label -m --milestone -p --project --recover -r --reviewer -T --template -t --title", "-d --draft --dry-run -e --editor -f --fill --fill-first --fill-verbose --no-maintainer-edit -w --web"},
		"pr list":    {"-R --repo --app -a --assignee -A --author -B --base -H --head -q --jq --json -l --label -L --limit -S --search -s --state -t --template", "-d --draft -w --web"},
		"pr close":   {"-R --repo -c --comment", "-d --delete-branch"},
		"api":        {"--cache -F --field -H --header --hostname --input -q --jq -X --method -p --preview -f --raw-field -t --template", "-i --include --paginate --silent --slurp --verbose"},
	}
	ofPower = manual{"--uri --method --headers --body --contenttype --token --authentication --outfile --useragent --timeoutsec", "--usebasicparsing"}
	// requests are the programs of which each word that is no option is an address.
	requests = map[string]manual{
		"curl": {"--url -X --request -H --header -d --data --data-raw --data-binary --data-ascii --data-urlencode --json -u --user --oauth2-bearer -o --output -w --write-out -A --user-agent -m --max-time --connect-timeout --retry --retry-delay -F --form --form-string",
			"-s --silent -S --show-error -f --fail --fail-with-body -L --location -i --include -v --verbose -k --insecure -g --globoff --compressed --http1.1 --http2"},
		"invoke-restmethod": ofPower, "irm": ofPower, "invoke-webrequest": ofPower, "iwr": ofPower,
	}
)

// read takes the words of a program apart: those that are no option, and the
// values that each option got. It is not ok with an option that is not known.
func (m manual) read(args []string) (words []string, set map[string][]string, ok bool) {
	valued, plain := strings.Fields(m.valued), strings.Fields(m.plain)
	set = map[string][]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(words, args[i+1:]...), set, true
		} else if !strings.HasPrefix(a, "-") {
			words = append(words, a)
			continue
		}
		name, value, given := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "--") { // letters, of which the last can have a value
			for name, value, given = "", a[1:], false; value != "" && !given; {
				if name, value = "-"+value[:1], value[1:]; slices.Contains(valued, name) {
					given = value != ""
					value = strings.TrimPrefix(value, "=")
					break
				} else if !slices.Contains(plain, name) {
					return nil, nil, false
				}
				given = strings.HasPrefix(value, "=")
			}
		}
		switch {
		case slices.Contains(plain, name):
		case !slices.Contains(valued, name):
			return nil, nil, false
		default:
			if !given {
				if i++; i == len(args) {
					return nil, nil, false
				}
				value = args[i]
			}
			set[name] = append(set[name], value)
		}
	}
	return words, set, true
}

// A choice keeps the one project that all words name. No name stands for the one
// of the folder.
type choice struct {
	repo       string
	some, many bool
}

func (c *choice) add(repo string) {
	c.many = c.many || c.some && !strings.EqualFold(c.repo, repo)
	if !c.some {
		c.repo, c.some = repo, true
	}
}

func (c *choice) one() (repo string, known bool) {
	if !c.some || c.many {
		return "", false
	}
	return c.repo, true
}

// ofGh says at which project gh does something, or nothing if that is the one of
// the folder where it runs. It is not known if the words do not tell.
func ofGh(does, args []string) (repo string, known bool) {
	if len(does) == 0 {
		return "", false
	}
	what := does[:1]
	if does[0] != "api" {
		what = does[:min(2, len(does))]
	}
	knows, ok := ghKnows[strings.Join(what, " ")]
	if !ok {
		return "", false
	}
	words, set, ok := knows.read(args)
	if !ok || len(words) < len(what) || !slices.Equal(words[:len(what)], what) {
		return "", false
	}
	words = words[len(what):]
	var to choice
	if does[0] == "api" {
		for _, host := range set["--hostname"] {
			if !strings.EqualFold(host, "github.com") {
				return "", false
			}
		}
		if len(words) != 1 {
			return "", false
		}
		m := ofAPI.FindStringSubmatch(words[0])
		if m == nil || strings.Contains(words[0], "..") {
			return "", false
		} else if m[2][0] == '{' {
			m[2] = ""
		}
		return m[2], true
	}
	for _, v := range append(set["-R"], set["--repo"]...) {
		if strings.Contains(v, "$") {
			return "$", false
		}
		m := ofRepo.FindStringSubmatch(v)
		if m == nil {
			return "", false
		}
		to.add(m[1])
	}
	if len(words) > 0 && (what[1] == "create" || what[1] == "list") {
		return "", false
	}
	all := strings.Fields(strings.Join(words, " "))                        // a value can have more of them
	all = slices.DeleteFunc(all, func(w string) bool { return w == "2>" }) // of 2>&1 in PowerShell
	for _, w := range all {
		if m := ofRequest.FindStringSubmatch(w); m != nil {
			to.add(m[1])
		} else if !numbered.MatchString(w) && (len(all) > 1 || !ofBranch.MatchString(w) || strings.Contains(w, "://") || strings.Contains(strings.ToLower(w), "/pull/")) {
			return "", false
		} else if len(set["-R"])+len(set["--repo"]) == 0 {
			to.add("")
		}
	}
	if !to.some {
		to.add("")
	}
	return to.one()
}

// ofRequests does that for a program that asks a server something.
func ofRequests(cmd string, args []string) (repo string, known bool) {
	if cmd != "curl" { // the options of PowerShell
		args = slices.Clone(args)
		for i, a := range args {
			if strings.HasPrefix(a, "-") {
				name, value, given := strings.Cut(a, ":")
				if args[i] = "-" + strings.ToLower(name); given {
					args[i] += "=" + value
				}
			}
		}
	}
	words, set, ok := requests[cmd].read(args)
	if !ok {
		return "", false
	}
	var to choice
	for _, w := range slices.Concat(words, set["--url"], set["--uri"]) {
		if !to.address(w) {
			return "", false
		}
	}
	return to.one()
}

// address adds the project of a whole address of the API.
func (c *choice) address(s string) bool {
	m := ofAPI.FindStringSubmatch(s)
	if m == nil || len(m[1]) < 2 || m[2][0] == '{' || strings.Contains(s, "..") {
		return false
	}
	c.add(m[2])
	return true
}

// ofText does that for a program of which the words are not known. All of it has
// to be about one project.
func ofText(s string) (repo string, known bool) {
	if strings.Contains(s, "$") || mutates.MatchString(s) || callsGh(s) {
		return "", false
	}
	var to choice
	for _, at := range atMerge.FindAllString(s, -1) {
		if !to.address(at) {
			return "", false
		}
	}
	for _, m := range append(inAPI.FindAllStringSubmatch(s, -1), inAddress.FindAllStringSubmatch(s, -1)...) {
		to.add(m[1])
	}
	return to.one()
}

// ---- The programs in a command ----

// A program is one that a command starts, with its words as a shell gives them.
// A $ stands for what cannot be known.
type program struct {
	words []string
	said  []string // the same, with byName and elsewhere in them
	dir   string
	id    int  // of the spot where it runs
	sure  bool // it can only be in that folder
	lost  bool // it can be about something else than its words and its folder say
	wide  bool // it can run in each folder where the command goes
	way   *way
	on    []went
	tags  []made  // that the command made before
	at    *reader // to work out a path
	x     *outs
}

// A spotted folder is a folder as it was known at a spot. One that cannot be known is only
// the same as itself at the same spot.
type spotted struct {
	dir string
	id  int
}

type went struct {
	Switch
	spotted
	base string // the folder where the program ran
	sure bool
	way  *way
}

type made struct {
	name string
	is   tagging
	spotted
}

// A tagging is what a command does with a tag.
type tagging int

const (
	noTag tagging = iota // it lists or deletes them
	light
	withText
)

var noTags = regexp.MustCompile(`^(?:-[a-zA-Z]*[dlv][a-zA-Z]*|-n\d*|--(?:delete|list|verify|contains|no-contains|merged|no-merged|points-at|sort|format|column|ignore-case)(?:=.*)?)$`)

func taggingOf(args []string) tagging {
	is := light
	for _, a := range args {
		if noTags.MatchString(a) {
			return noTag
		} else if strings.HasPrefix(a, "-") && a != "-f" && a != "--force" && a != "--create-reflog" && a != "--no-sign" {
			is = withText
		}
	}
	return is
}

// to is where a path leads from a folder.
func (p program) to(dir, to string) string {
	if to == "$" || to == "-" {
		return "$"
	}
	if rest, home := strings.CutPrefix(to, "~"); home && p.at.Home != "" && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		dir, to = p.at.Home, "./"+rest
	}
	full := p.at.full(dir, to)
	if len(full) > longest || dir == "$" && !filepath.IsAbs(full) && !strings.HasPrefix(full, `\`) {
		return "$"
	}
	return full
}

// dim reports whether a path goes up from a part that is not known. Then it can
// lead anywhere, also if the text says that it comes back.
func dim(dir, to string) bool {
	return strings.Contains(to, "..") && (strings.Contains(dir, "$") || strings.ContainsAny(to, "$%*?[{~"))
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
	spot  spot    // where that one runs
	spots int
	been  []string // each folder where the command goes, for as far as they are known
	names []string // of those, as the command has them
	also  map[string][]string
	power bool
	cmd   bool // the shell of Windows, which is read as PowerShell
	vague bool // the repository of gh is set in another way
	lost  bool // the next command is not read as a whole
	much  bool // there are more ways to go than are looked at, so no folder is sure
	later int  // in what is only done when something calls it
	aside int  // beside something else that runs at the same time
	moves int  // steps to another folder
	deep  int
	spent int // on filling in what variables and aliases stand for

	copies map[string]copied
}

// ---- Where a command is ----

// A spot is where a command got to. If it depends on how things go, it can be in
// more than one folder, and then what follows is judged in each of them.
type spot struct {
	dirs []string
	id   int
	dead bool // the shell has ended
	wide bool // it can be in each folder of before too
	way  *way
}

// A way is a part of a command that may not run, such as what stands after && or
// between braces. What ran on the way to a program surely ran before it.
type way struct{ from *way }

// part begins one.
func (x *outs) part() { x.spot.way = &way{x.spot.way} }

// after is where a command is after such a part: in one of the folders of before
// or of now.
func (x *outs) after(from spot) {
	x.spot = x.either(from, x.spot)
	x.spot.way = from.way
}

// steps counts what goes to another folder or branch.
func (x *outs) steps() int { return x.moves + len(x.now.on) }

const (
	folders = 8  // so many of them are kept apart
	leads   = 30 // from so many folders it is looked at where so many names lead
)

// in goes to one of these folders.
func (x *outs) in(s spot, dirs ...string) spot {
	list := []string{}
	for _, d := range dirs {
		if !slices.Contains(list, d) {
			list = append(list, d)
		}
	}
	x.keep(list...)
	if s.wide = s.wide && slices.Contains(list, "$"); len(list) > folders {
		list, s.wide = append(list[:folders], "$"), true
	}
	x.spots++
	s.dirs, s.id = list, x.spots
	return s
}

// keep notes the folders where the command goes.
func (x *outs) keep(dirs ...string) {
	for _, d := range dirs {
		if len(x.been) < many && !strings.Contains(d, "$") && !slices.Contains(x.been, d) {
			x.been = append(x.been, d)
		}
	}
}

// either is where a command is that came by one of two ways.
func (x *outs) either(a, b spot) spot {
	if a.dead != b.dead {
		if a.dead {
			return b
		}
		return a
	}
	if a.id == b.id || !beyond(b.dirs, a.dirs) && len(a.dirs) == len(b.dirs) && !unclear(a.dirs) {
		return a
	}
	a.wide = a.wide || b.wide
	return x.in(a, slices.Concat(a.dirs, b.dirs)...)
}

// anywhere reports whether a program can run in each folder where the command
// goes. Then the rules of all of those count.
func (x *outs) anywhere(p program) bool { return x.much || p.wide }

func unclear(dirs []string) bool {
	return len(dirs) > 1 || slices.ContainsFunc(dirs, func(d string) bool { return strings.Contains(d, "$") })
}

// child reads what another shell does: that one can go elsewhere, but this one
// stays where it is.
func (x *outs) child(command string, power bool) {
	from := x.spot
	x.part()
	x.read(command, power)
	x.spot = from
}

var goes = strings.Fields("cd chdir pushd set-location sl push-location popd pop-location")

// up is a path that only goes up, so it names no folder.
var up = regexp.MustCompile(`^[./\\]*$`)

// cd goes to another folder. Where popd goes depends on what ran before, so that
// is not known: it can be each folder where the command was, or another one. So
// it is for the others that go back.
func (x *outs) cd(p program, cmd string, args []string) {
	words, lost, all := []string{}, p.lost, len(args)
	for ; len(args) > 0; args = args[1:] {
		a := strings.ToLower(args[0])
		switch {
		case a == "--" && !x.power:
			words, args = append(words, args[1:]...), args[:1]
		case x.power && a == "/d", x.power && (a == "-path" || a == "-literalpath" || a == "-passthru"), !x.power && (a == "-p" || a == "-l" || a == "-e"):
		case x.power && (a == "-erroraction" || a == "-ea" || a == "-stackname") && len(args) > 1:
			args = args[1:]
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			lost = true
		default:
			words = append(words, args[0])
		}
	}
	from := x.spot
	dirs := []string{}
	x.moves++
	switch {
	case strings.HasPrefix(cmd, "pop"):
		dirs, lost, from.wide = from.dirs, true, true
	case len(words) > 0:
		if to := words[len(words)-1]; to == "-" || x.power && to == "+" {
			lost, from.wide = true, true
		} else if len(x.names) < leads && !up.MatchString(to) && !slices.Contains(x.names, to) {
			x.names = append(x.names, to)
		}
		for _, d := range from.dirs {
			dirs = append(dirs, p.to(d, words[len(words)-1]))
			lost = lost || dim(d, words[len(words)-1])
		}
		lost = lost || len(words) > 1
	case all > 0 || p.lost || strings.HasPrefix(cmd, "push"):
		dirs, lost, from.wide = from.dirs, true, true
	case x.power: // that depends on which shell it is
		dirs = append(dirs, from.dirs...)
		fallthrough
	default:
		dirs = append(dirs, p.to("$", "~"))
	}
	if lost {
		dirs = append(slices.Clone(dirs), "$")
	}
	x.spot = x.in(from, dirs...)
}

// ---- Which repository a folder is in ----

type copied struct {
	git  os.FileInfo // the .git of it, or nothing if that is not known
	last bool        // nothing else shares its tags
}

type likeness int

const (
	differs likeness = iota
	canBe
	isSame
)

// same reports whether two folders are in the same copy of a repository, and
// whether they are in the same repository.
func (x *outs) same(a, b spotted) (copy, repo likeness) {
	if a.dir == b.dir && a.id >= 0 && (a.id == b.id || !strings.Contains(a.dir, "$")) {
		return isSame, isSame
	}
	if a.id < 0 || b.id < 0 {
		return canBe, canBe
	}
	one, two := x.copyOf(a.dir), x.copyOf(b.dir)
	switch {
	case one.git == nil || two.git == nil:
		return canBe, canBe
	case os.SameFile(one.git, two.git):
		return isSame, isSame
	case one.last && two.last:
		return differs, differs
	}
	return differs, canBe
}

// copyOf looks on the disk in which copy a folder is, if there may be a look.
func (x *outs) copyOf(dir string) (c copied) {
	c, ok := x.copies[dir]
	if ok || len(x.copies) >= 50 || x.now.at.Look == nil || strings.Contains(dir, "$") || !filepath.IsAbs(dir) || !x.now.at.Look(dir) {
		return c
	}
	defer func() { x.copies[dir] = c }()
	at, err := filepath.EvalSymlinks(dir)
	if err != nil || !x.now.at.Look(at) {
		return c
	}
	there := func(parts ...string) bool {
		_, err := os.Lstat(filepath.Join(append([]string{at}, parts...)...))
		return !os.IsNotExist(err)
	}
	for range 100 {
		st, err := os.Lstat(filepath.Join(at, ".git"))
		switch {
		case err == nil && st.Mode().IsRegular():
			return copied{git: st}
		case err == nil && st.IsDir() && there(".git", "HEAD") && there(".git", "objects") && there(".git", "refs"):
			return copied{git: st, last: true}
		case !os.IsNotExist(err), there("HEAD") && there("objects"): // git can see that in another way
			return c
		}
		up := filepath.Dir(at)
		if up == at {
			break
		}
		at = up
	}
	return c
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
	// As PowerShell has it, on one line and as a word of its own.
	inGroup = regexp.MustCompile(strings.NewReplacer(`\s+`, `[ \t]+`, `\s*`, `[ \t]*`).Replace(`^\(\s*`+askNow+`\)`) + `([\s;|&)}]|$)`)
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
	return Now + byName
}

// at says where a command got to, for as far as that says which branch it is on.
func (x *outs) at() string {
	at := strings.Join(x.spot.dirs, "\n") + "\n" + strconv.Itoa(len(x.now.on))
	if unclear(x.spot.dirs) {
		at += " " + strconv.Itoa(x.spot.id)
	}
	return at
}

// setsGit is a command that says in another way which repository git is about.
var setsGit = regexp.MustCompile(`(?i)\bGIT_(?:DIR|WORK_TREE|COMMON_DIR)["'}]?\s*\+?=`)

var (
	setsMore = regexp.MustCompile(`(?i)(?:\benv:|\b)GIT_CONFIG(\w*)["'}]?\s*(?:\+?=|,)|\benv:GIT_CONFIG(\w*)`)
	aSetting = regexp.MustCompile(`(?i)\bGIT_CONFIG_KEY_\d+["'}]?\s*(?:=|,)\s*["']?([^\s"',;)]*)`)
)

// setsWay reports whether a command gives git settings of its own in variables, and
// those can change where a push goes, or they cannot be read.
func setsWay(command string) bool {
	keys, counted := 0, false
	for _, m := range setsMore.FindAllStringSubmatch(command, -1) {
		switch what := strings.ToLower(m[1] + m[2]); {
		case strings.HasPrefix(what, "_key_"):
			keys--
		case what == "_count" || strings.HasPrefix(what, "_value_"):
			counted = true
		default:
			return true
		}
	}
	all := aSetting.FindAllStringSubmatch(command, -1)
	keys += len(all)
	return keys < 0 || counted && len(all) == 0 || slices.ContainsFunc(all, func(m []string) bool { return steers.MatchString(strings.ToLower(m[1])) })
}

func out(command string, w Where) (x *outs) {
	w.Inside = nil
	x = &outs{spot: spot{dirs: []string{w.Dir}, way: &way{}}, also: map[string][]string{}, copies: map[string]copied{}}
	x.now, x.been = program{at: &reader{Where: w}, x: x}, []string{w.Dir}
	defer func() { recover() }() // as in Of; what was found counts
	x.much = signed(command) || signed(w.Home)
	x.vague = strings.Contains(command, "GH_REPO") || strings.Contains(command, "GH_HOST")
	x.now.lost = setsGit.MatchString(command) || setsWay(command)
	x.read(command, w.Power)
	// A step can also be made from another folder than where it stands.
	for _, dir := range x.been[:min(len(x.been), leads)] {
		for _, name := range x.names {
			x.keep(x.now.to(dir, name))
		}
	}
	return x
}

func (x *outs) read(command string, power bool) {
	was := x.power
	x.power = power
	defer func() { x.power = was }()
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
	each, now := valuesOf(f, command), map[string]string{} // now is the one of those to fill in
	fill := func(name string) (string, bool) {
		if v, ok := now[name]; ok {
			return v, !strings.ContainsAny(v, "$`(")
		}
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
			s := p.Value
			if quoted { // there the sign stays escaped, for what reads this text
				s = unworked(coded, s)
			}
			to.WriteString(escaped.ReplaceAllString(strings.ReplaceAll(s, "\\\n", ""), "$1"))
			return false
		case *syntax.SglQuoted:
			if p.Dollar {
				to.WriteString(unworked(coded, p.Value))
			} else {
				to.WriteString(p.Value)
			}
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
	// add does what a call says, once for each value of a variable that says where
	// it goes.
	add := func(c *syntax.CallExpr) {
		first := words(c.Args)
		names := []string{}
		if aims(first) {
			for _, w := range c.Args {
				syntax.Walk(w, func(n syntax.Node) bool {
					if p, ok := n.(*syntax.ParamExp); ok && p.Param != nil && !slices.Contains(names, p.Param.Value) && len(each[p.Param.Value]) > 1 {
						names = append(names, p.Param.Value)
					}
					_, inner := n.(*syntax.CmdSubst)
					return !inner
				})
			}
		}
		if len(names) == 0 {
			x.add(first)
			return
		}
		ways := 1
		for _, name := range names {
			ways = min(ways*len(each[name]), folders*folders+1)
		}
		from := x.spot
		var end *spot
		for way := range min(ways, folders*folders) {
			for _, name := range names {
				now[name] = each[name][way%len(each[name])]
				way /= len(each[name])
			}
			x.spot, x.lost = from, ways > folders*folders
			x.add(words(c.Args))
			if to := x.spot; end == nil {
				end = &to
			} else {
				to = x.either(*end, to)
				end = &to
			}
		}
		clear(now)
		x.spot, x.lost = *end, false
	}

	// good is where a command is if the last one went well. A cd counts as one that
	// does, except where the command says what to do if not.
	var good spot
	var visit func(n syntax.Node) bool
	do := func(list []*syntax.Stmt) {
		good = x.spot
		for _, s := range list {
			syntax.Walk(s, visit)
		}
	}
	// again does what can run more than once. The next time it begins on the branch
	// where it ended. If it ends in another folder, none is sure, and the rules of
	// each folder on the way count.
	var around []string // the folders where the loop around it began
	again := func(what func()) {
		from, on, outer := x.spot, len(x.now.on), around
		around = from.dirs
		x.part()
		if what(); len(x.now.on) > on {
			x.much = x.much || beyond(x.spot.dirs, from.dirs)
			if x.spot.way = from.way; x.spend(len(command)) {
				x.part()
				what()
			} else {
				x.much = true
			}
		}
		around = outer
		x.much = x.much || beyond(x.spot.dirs, from.dirs)
		x.after(from)
	}
	visit = func(n syntax.Node) bool {
		from := x.spot
		switch n := n.(type) {
		case *syntax.Stmt:
			if isShell(call(n)) {
				for _, r := range n.Redirs {
					switch r.Op {
					case syntax.Hdoc, syntax.DashHdoc:
						x.child(text(r.Hdoc), false)
					case syntax.WordHdoc:
						x.child(text(r.Word), false)
					}
				}
			}
			list := false
			if n.Background || n.Coprocess {
				x.part()
			}
			if n.Cmd != nil {
				b, ok := n.Cmd.(*syntax.BinaryCmd)
				list = ok && b.Op != syntax.Pipe && b.Op != syntax.PipeAll && !n.Negated
				syntax.Walk(n.Cmd, visit)
			}
			went := good
			for _, r := range n.Redirs {
				syntax.Walk(r, visit)
			}
			if n.Background || n.Coprocess {
				x.spot = from
				x.aside++ // from here to the end
			}
			if good = x.spot; list && !n.Background && !n.Coprocess {
				good = went
			}
			return false
		case *syntax.BinaryCmd:
			if said := call(n.X); n.Op == syntax.Pipe && isShell(call(n.Y)) && len(said) > 1 && (said[0] == "echo" || said[0] == "printf") {
				x.child(unworked(coded, strings.Join(said[1:], " ")), false)
			}
			if n.Op == syntax.OrStmt { // it says that this can go wrong
				x.part()
			}
			syntax.Walk(n.X, visit)
			end, well := x.spot, good
			switch n.Op {
			case syntax.AndStmt:
				x.spot = well
				x.part()
				syntax.Walk(n.Y, visit)
				well = good
				x.after(end)
				good = well
			case syntax.OrStmt:
				if said := call(n.X); len(said) > 0 && slices.Contains(goes, said[0]) {
					x.spot = x.either(from, end)
				}
				x.spot.way = &way{from.way}
				syntax.Walk(n.Y, visit)
				if x.spot.dead {
					x.spot = well
				} else {
					x.spot = x.either(well, x.spot)
					x.spot.way = from.way
				}
				good = x.spot
			default: // both sides of a pipe can be in a shell of their own
				x.spot = from
				x.aside++
				syntax.Walk(n.Y, visit)
				x.aside--
				x.after(from)
			}
			return false
		case *syntax.Subshell:
			x.part()
			do(n.Stmts)
			x.spot = from
			return false
		case *syntax.CmdSubst:
			x.part()
			do(n.Stmts)
			x.spot = from
			return false
		case *syntax.ProcSubst:
			x.part()
			do(n.Stmts)
			x.spot = from
			return false
		case *syntax.CoprocClause:
			x.part()
			syntax.Walk(n.Stmt, visit)
			x.spot = from
			x.aside++
			return false
		case *syntax.IfClause:
			x.part()
			do(n.Cond)
			if len(n.Cond) == 0 { // the last else
				do(n.Then)
				return false
			}
			not := x.spot
			x.spot = good
			x.part()
			do(n.Then)
			end := x.spot
			if x.spot = not; n.Else != nil {
				x.spot.way = from.way
				syntax.Walk(n.Else, visit)
			}
			x.spot = x.either(end, x.spot)
			x.spot.way = from.way
			return false
		case *syntax.WhileClause:
			again(func() { do(n.Cond); do(n.Do) })
			return false
		case *syntax.ForClause:
			syntax.Walk(n.Loop, visit)
			again(func() { do(n.Do) })
			return false
		case *syntax.CaseClause:
			syntax.Walk(n.Word, visit)
			from, end := x.spot, x.spot
			for _, item := range n.Items {
				for _, w := range item.Patterns {
					syntax.Walk(w, visit)
				}
				x.part()
				do(item.Stmts)
				end = x.either(end, x.spot)
				end.way = from.way
				if x.spot = from; item.Op != syntax.Break { // the next one can follow on it
					x.spot = end
				}
			}
			x.spot = end
			return false
		case *syntax.FuncDecl:
			// What calls it, and from where, is not looked at.
			steps := x.steps()
			x.part()
			x.later++
			syntax.Walk(n.Body, visit)
			x.later--
			x.much = x.much || x.steps() > steps
			x.after(from)
			return false
		case *syntax.Assign:
			if n.Name != nil && len(values[n.Name.Value]) <= longest && branchNow.MatchString(values[n.Name.Value]) {
				asked[n.Name.Value] = x.at()
			}
		case *syntax.CallExpr:
			add(n)
			if len(n.Args) > 0 && (n.Args[0].Lit() == "continue" || n.Args[0].Lit() == "break") {
				x.much = x.much || beyond(x.spot.dirs, around)
			}
		}
		return true
	}
	syntax.Walk(f, visit)
}

// beyond reports whether there is a folder in the first that is not in the second.
func beyond(dirs, of []string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { return !slices.Contains(of, d) })
}

// aims reports whether these words can say in which folder or at which project a
// command does something.
func aims(words []string) bool {
	return slices.ContainsFunc(words, func(s string) bool {
		if len(s) > 200 {
			return false
		}
		name := program{words: []string{s}}.name()
		return slices.Contains(goes, name) || name == "gh" || requests[name].valued != "" || name == "git" && slices.ContainsFunc(words, func(s string) bool { return s == "-C" || strings.HasPrefix(s, "--git-dir") })
	})
}

// valuesOf gives the values of each variable that gets more than one, with what
// is known filled in.
func valuesOf(f *syntax.File, command string) map[string][]string {
	list := map[string][]string{}
	set := func(name string, from, to syntax.Pos) {
		a, b := int(from.Offset()), int(to.Offset())
		if a > b || b > len(command) || len(list[name]) > folders*folders {
			return
		}
		if v := strings.TrimSpace(strings.Trim(command[a:b], "\"'")); len(v) > longest {
			list[name] = append(list[name], "$")
		} else if !slices.Contains(list[name], v) {
			list[name] = append(list[name], v)
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Assign:
			if n.Name != nil && n.Value == nil && n.Array == nil && !n.Naked && !slices.Contains(list[n.Name.Value], "") {
				list[n.Name.Value] = append(list[n.Name.Value], "")
			} else if n.Name != nil && n.Value != nil {
				if set(n.Name.Value, n.Value.Pos(), n.Value.End()); n.Append {
					list[n.Name.Value] = append(list[n.Name.Value], "$")
				}
			}
		case *syntax.WordIter:
			for _, w := range n.Items {
				set(n.Name.Value, w.Pos(), w.End())
			}
		}
		return true
	})
	for _, values := range list {
		for i, v := range values {
			if len(values) > 1 {
				values[i] = filledIn.ReplaceAllStringFunc(v, func(m string) string {
					if in := list[strings.TrimLeft(m, "${")]; len(in) == 1 && !strings.Contains(m, "{") && !strings.ContainsAny(in[0], "$`(") && len(in[0]) < 200 {
						return in[0]
					}
					return m
				})
			}
		}
	}
	return list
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
	// What stands between braces does not always run, and can end halfway. After
	// that it can be in each folder where it was, and what is set there is not sure
	// any more. What does not run where it stands, such as a function, is of an
	// unknown repository.
	type block struct {
		from, failed       spot
		chain, loop, later bool
		head               string
		steps              int
		seen, set          []string
	}
	in, blocks, unsure, mixed, head := block{}, []block{}, map[string]bool{}, false, ""
	slashed := false // a program can read a \ before a quote as if the text goes on
	was := x.spot    // before the last command
	word := func() {
		if open {
			s := now.String()
			words = append(words, s)
			// A program can get more words than one of a text with such a sign in it.
			mixed = mixed || x.power && strings.ContainsAny(s, "\"\u2018\u2019\u201a\u201b\u201c\u201d\u201e")
			// PowerShell gives a text with a space in it between quotes.
			slashed = slashed || x.power && strings.HasSuffix(s, `\`) && strings.ContainsAny(s, " \t\n")
		}
		now, open = built{x: x}, false
	}
	end := func() {
		word()
		if len(words) > 2 && strings.HasPrefix(words[0], "$") && words[1] == "=" {
			name, value := strings.ToLower(words[0][1:]), strings.ReplaceAll(strings.Join(words[2:], " "), elsewhere, "")
			delete(asked, name)
			delete(unsure, name)
			if in.set = append(in.set, name); mixed || strings.Contains(value, "[") { // that can be worked out, as [char] is
				unsure[name] = true
			}
			if value == Now || value == Now+byName {
				asked[name] = x.at()
			} else if len(value) <= longest && setNow.MatchString(value) {
				asked[name], value = x.at(), here(setNow.FindStringSubmatch(value), nil)
			} else if len(value) > longest {
				value = "$"
			}
			values[name] = value
			words = words[2:]
		}
		if len(words) > 0 && (len(words) > 1 || !strings.HasPrefix(words[0], "$")) {
			was, x.lost = x.spot, mixed || slashed && !slices.Contains(goes, strings.ToLower(words[0]))
			x.add(words)
			x.lost = false
			if x.spot.id != was.id && len(in.seen) < many {
				in.seen = append(in.seen, x.spot.dirs...)
			}
		}
		words, mixed, slashed = nil, false, false
	}
	// over is the end of commands with && or || between them.
	over := func() {
		if in.chain {
			x.spot, in.chain = x.either(in.failed, x.spot), false
			x.spot.way = in.failed.way
		}
	}
	and := func(or bool) {
		if in.chain {
			from := in.failed.way
			in.failed = x.either(in.failed, x.spot)
			in.failed.way = from
		} else {
			in.failed, in.chain = x.spot, true
		}
		if or { // it says that what came before can go wrong
			x.spot = x.either(was, x.spot)
			x.spot.way = in.failed.way
			x.now.on = slices.Clone(x.now.on)
			for i := max(0, len(x.now.on)-folders); i < len(x.now.on); i++ {
				x.now.on[i].way = &way{}
			}
		}
		x.part()
	}
	deeper := 0 // in more of them than are kept apart
	begin := func(what block) {
		if len(blocks) == many {
			deeper++
			x.much = true
			return
		}
		blocks = append(blocks, in)
		what.from, what.steps = x.spot, x.steps()
		if in = what; in.later {
			x.later++
		}
		x.part()
	}
	leave := func() {
		if over(); deeper > 0 {
			deeper--
			return
		} else if len(blocks) == 0 {
			return
		}
		if in.later {
			x.later--
		}
		x.much = x.much || (in.later || in.loop) && x.steps() > in.steps
		if x.spot = in.from; len(in.seen) > 0 {
			x.spot = x.in(in.from, slices.Concat(in.from.dirs, in.seen)...)
		}
		set, seen := in.set, in.seen
		in, blocks = blocks[len(blocks)-1], blocks[:len(blocks)-1]
		in.seen = append(in.seen, seen[:min(len(seen), many)]...)
		for _, name := range set {
			unsure[name] = true
		}
		if in.set = append(in.set, set...); len(in.set) > many {
			slices.Sort(in.set)
			in.set = slices.Compact(in.set)
		}
	}
	// fill puts a text with variables in it in the word.
	fill := func(s string) {
		from := 0
		for _, at := range uses.FindAllStringIndex(s, -1) {
			name := strings.ToLower(s[at[0]+1 : at[1]])
			mixed = mixed || unsure[name]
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
	escape := byte('\\')
	if x.power {
		escape = '`'
	}
	// sign puts the sign behind an escape in the word.
	sign := func(i int) {
		if at := codedPower.FindStringIndex(command[i-1 : min(i+9, len(command))]); x.power && !x.cmd && at != nil && at[0] == 0 {
			now.WriteString(untold)
		}
		now.WriteByte(command[i])
	}
	for i := 0; i < len(command); i++ {
		switch c := command[i]; {
		case c == '@' && i+2 < len(command) && (command[i+1] == '\'' || command[i+1] == '"') && command[i+2] == '\n':
			to := strings.Index(command[i+2:], "\n"+command[i+1:i+2]+"@")
			if to < 0 {
				to = len(command) - i - 2
			}
			if s := command[i+2 : i+2+to]; x.power && command[i+1] == '"' {
				now.WriteString(unworked(codedPower, s))
			} else {
				now.WriteString(s)
			}
			open = true
			i += to + 4
		case c == '\'' || c == '"':
			open = true
			slashed = slashed || x.cmd && i > 0 && command[i-1] == '\\'
			mixed = mixed || x.power && c == '"' && i > 0 && command[i-1] == c // two are one in the text
			from := i + 1
			text := func() {
				if s := command[from:i]; c == '"' {
					s = inText.ReplaceAllStringFunc(s, func(m string) string { return here(inText.FindStringSubmatch(m), words) })
					mixed = mixed || strings.Contains(s, "$(") // a quote in that does not end the text
					fill(s)
				} else {
					now.WriteString(s)
				}
			}
			for i++; i < len(command) && command[i] != c; i++ {
				if c == '"' && command[i] == escape && i+1 < len(command) {
					text()
					i++
					sign(i)
					from = i + 1
				}
			}
			text()
			slashed = slashed || x.cmd && command[i-1] == '\\'
			mixed = mixed || c == '\'' && x.cmd // no quote there
		case c == escape && i+1 < len(command):
			i++
			sign(i)
			open = true
		case c == ' ' || c == '\t':
			word()
		case c == '(' && !open && x.power && !x.cmd && len(words) > 0 && words[0] == "git" && inGroup.MatchString(command[i:]):
			m := inGroup.FindStringSubmatch(command[i:])
			now.WriteString(here(m, words))
			open = true
			i += len(m[0]) - len(m[2]) - 1
		case strings.IndexByte(";|&\n(){}", c) >= 0:
			first := head
			if word(); len(words) > 0 {
				first = strings.ToLower(words[0])
			}
			head = ""
			if (c == '(' || c == '{') && len(words) > 0 { // that gives it more words
				if mixed = true; len(words) == 2 && words[1] == "=" {
					words = append(words, "$")
				}
			}
			alone := len(words) == 0
			switch end(); c {
			case '(':
				begin(block{head: first, loop: first == "do"})
			case '{':
				begin(block{loop: slices.Contains(loops, first), later: !slices.Contains(loops, first) && !slices.Contains(heads, first)})
			case ')':
				first = in.head
				leave()
				head = first
			case '}':
				leave()
			case ';':
				over()
			case '\n': // a brace can stand on the next line
				head = first
				over()
			case '&', '|':
				x.spot.dead = x.spot.dead && i+1 < len(command) && command[i+1] == c // else that was in a shell of its own
				if i+1 < len(command) && command[i+1] == c {
					i++
					and(c == '|')
				} else if c == '&' {
					if over(); alone {
						head = "&"
					}
				}
			}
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
			if c == '>' && x.power && !(x.cmd && i > 0 && command[i-1] == '^') && !strings.HasSuffix(now.String(), ">") {
				now.WriteString(elsewhere)
			}
			mixed = mixed || x.power && (c == ',' || c == '^' && i+1 < len(command) && command[i+1] == '"') // more words than one, or no quote
			now.WriteByte(c)
			open = true
		}
	}
	end()
	for over(); len(blocks)+deeper > 0; {
		leave()
	}
}

var (
	loops = strings.Fields("foreach foreach-object for while do %")
	// heads are the other words before braces of which the text runs where it stands.
	heads  = strings.Fields("if elseif else try catch finally switch where-object ? & .")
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
	lost := x.lost
	for i := range 20 {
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
			if words = append(slices.Clone(to), words[1:]...); len(words) == 0 {
				return
			}
		}
		p := x.now
		p.words, p.said, p.lost = spoken(words), words, p.lost || lost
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
			// xargs gives it more words, and the others can start it elsewhere.
			lost = lost || cmd == "xargs" || slices.ContainsFunc(words[1:len(words)-len(args)], func(s string) bool {
				return (cmd == "env" || cmd == "sudo") && (s == "-C" || s == "-D" || strings.HasPrefix(s, "--chdir")) || cmd == "wsl" && s == "--cd"
			})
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
					x.child(args[i+1], false)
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
			x.child(strings.Join(args, " "), true)
		case cmd == "cmd":
			for i, a := range args {
				if strings.EqualFold(a, "/c") || strings.EqualFold(a, "//c") {
					was := x.cmd
					x.cmd = true
					x.child(strings.Join(args[i+1:], " "), true)
					x.cmd = was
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
		case slices.Contains(goes, cmd):
			x.cd(p, cmd, spoken(args))
		default:
			x.run(p)
			x.spot.dead = x.spot.dead || cmd == "exit" && i == 0
		}
		return
	}
}

// spoken gives words without byName and elsewhere.
func spoken(words []string) []string {
	if !slices.ContainsFunc(words, func(s string) bool { return strings.ContainsAny(s, byName+elsewhere) }) {
		return words
	}
	words = slices.Clone(words)
	for i, s := range words {
		words[i] = plainly(s)
	}
	return words
}

// file keeps the program that is in the first word that is no option.
func (x *outs) file(p program, args []string) {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			if isScriptFile(a) {
				p.words = append([]string{"./" + path.Base(strings.ReplaceAll(plainly(a), `\`, "/"))}, "")
				p.said = p.words
			}
			break
		}
	}
	x.run(p)
}

// run keeps a program, in each folder that it can be in.
func (x *outs) run(p program) {
	p.way, p.lost, p.wide = x.spot.way, p.lost || x.later > 0, x.spot.wide || x.later > 0
	for _, dir := range x.spot.dirs {
		p.dir, p.id, p.sure = dir, x.spot.id, len(x.spot.dirs) == 1
		x.all = append(x.all, p)
	}
	for _, dir := range x.spot.dirs {
		p.dir = dir
		x.follow(p)
	}
}

// follow keeps to which branch git goes, and which tags it makes.
func (x *outs) follow(p program) {
	p.words = spoken(p.bare())
	does, args, dir, lost := p.repo()
	at := spotted{dir, p.id}
	if lost {
		at = spotted{"$", -1}
	}
	switch does {
	case "tag":
		if len(x.now.tags) <= many { // what an earlier program has of it stays
			names := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return strings.HasPrefix(a, "-") && a != "-" })
			for i, name := range names[:min(len(names), many+1)] {
				if name == "-" {
					name = "$"
				}
				is := taggingOf(args)
				if is != noTag && i > 0 { // the first one is its name, unless a text stands before it
					is = min(is, light)
				}
				x.now.tags = append(x.now.tags, made{name, is, at})
			}
		}
	case "checkout", "switch":
		if s, ok := stepTo(does, args); ok {
			x.much = x.much || x.aside > 0
			x.now.on = append(x.now.on, went{s, at, p.dir, p.sure, p.way})
		}
	}
}

// calm are the options of checkout and switch that change nothing about where they
// go, and restores those with which checkout only gives back files.
var (
	calm = strings.Fields(`--quiet --progress --no-progress --force --discard-changes --merge --no-merge --detach --guess --no-guess --ignore-other-worktrees
		--no-ignore-other-worktrees --recurse-submodules --no-recurse-submodules --overlay --no-overlay --overwrite-ignore --no-overwrite-ignore --end-of-options`)
	restores = strings.Fields("--patch --ours --theirs --pathspec-from-file --pathspec-file-nul")
)

// stepTo gives the branch that git goes to. An option that is not known here makes that
// it cannot be told.
func stepTo(does string, args []string) (s Switch, ok bool) {
	names, files, lost, loose := []string{}, false, false, false
	inherits := func(how string) { s.Track, lost = true, lost || how != "" && how != "direct" }
	for i := 0; i < len(args); i++ {
		a := args[i]
		makes := func(name string, given bool) {
			if s.New = true; !given && i+1 < len(args) {
				i++
				name = args[i]
			}
			s.Name = name
		}
		option, value, with := strings.Cut(a, "=")
		switch {
		case a == "--" && does == "checkout" && i+1 < len(args):
			i, files = len(args), true
		case a == "--":
		case a == "-" || !strings.HasPrefix(a, "-"):
			names = append(names, a)
		case option == "--create" || option == "--force-create" || option == "--orphan":
			makes(value, with)
		case option == "--track":
			inherits(value)
		case a == "--no-track":
			loose = true
		case option == "--conflict":
			if !with {
				i++
			}
		case slices.Contains(restores, option) && does == "checkout":
			files = true
		case strings.HasPrefix(a, "--"):
			lost = lost || !slices.Contains(calm, option)
		default:
			for j := 1; j < len(a); j++ {
				switch rest := a[j+1:]; a[j] {
				case 'b', 'B', 'c', 'C':
					makes(rest, rest != "")
					j = len(a)
				case 't':
					inherits(rest)
					j = len(a)
				case 'p', '2', '3':
					files = true
				case 'q', 'f', 'm', 'd', 'l':
				default:
					lost = true
				}
			}
		}
	}
	switch {
	case files && !s.New:
		return s, false
	case lost:
		return Switch{Name: "$", Made: true, New: true}, true
	case s.New:
		if s.Name == "" {
			return s, false
		} else if s.Name == Now {
			s.Name = "$"
		}
		if len(names) > 0 && !loose {
			s.Start = names[0]
		}
	case len(names) != 1, !s.Track && names[0] == Now: // it stays where it is
		return s, false
	default:
		s.Name = names[0]
	}
	if strings.HasPrefix(s.Name, "-") || s.Name == "@" || strings.Contains(s.Name, "@{") { // a brace can end the word

		s.Name = "$"
	}
	s.Made = s.New || s.Track || does == "switch"
	return s, true
}
