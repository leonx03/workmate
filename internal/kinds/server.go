package kinds

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/leonx03/workmate/internal/inorder"
)

// looks are the commands of cmd/workmate-server that only read, and show nothing
// that gives access. A new one there is not in here, so it asks:
//
//   - approve and remove change which devices are linked, and update prepare, stop,
//     quit and cancel change an update.
//   - update wait can say in the name of a person that it may wait on.
//   - Without words the server starts, and it shows a link to sign in.
var looks = [][]string{{"devices"}, {"update", "status"}}

var (
	ofServer = regexp.MustCompile(`^(?:/usr/(?:local/)?bin/)?workmate-server$|^workmate-server\.exe$`)
	mentions = regexp.MustCompile(`(?i)workmate-server`)
	// container is also the name of a service, a project and a distribution.
	container = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	number    = regexp.MustCompile(`^[0-9]{1,4}$`)
	// localFile is one on this computer: Compose can also get it from elsewhere.
	localFile = regexp.MustCompile(`^(?:(?:\.{0,2}/|[A-Za-z]:[\\/])[A-Za-z0-9_./\\-]*)?[A-Za-z0-9_][A-Za-z0-9_.-]*\.ya?ml$`)
	screen    = regexp.MustCompile(`^(?:-[it]|-it|-ti|--interactive|--tty)$`)
	noScreen  = regexp.MustCompile(`^(?:-T|--no-tty|--no-TTY)$`)

	unixShell = regexp.MustCompile(`^(?:(?:/usr)?/bin/)?(?:ba)?sh$|^bash\.exe$`)
	// obeys are programs that do what they read, that start another one that can,
	// or that change what the next words mean. Those of scripted only do what they
	// read without a script or a text of their own.
	obeys = regexp.MustCompile(`^(?:fish|pwsh|powershell|cmd|eval|source|\.|xargs|parallel|ssh|wsl|busybox|at|script|watch|` +
		`sudo|doas|su|env|exec|command|builtin|timeout|nohup|nice|ionice|setsid|stdbuf|winpty|` +
		`alias|trap|hash|enable|read|mapfile|readarray|getopts|import-module|ipmo)$`)
	scripted = regexp.MustCompile(`^(?:python[\d.]*|py|node|perl|ruby|php)$`)
	noFile   = regexp.MustCompile(`^(?:-$|/dev/|/proc/|` + filled + `)`)
)

// OnlyLooks reports whether a command does nothing with the program of the server
// but read. Each place that names it has to be understood in full. The rest of
// the command may be anything that cannot change what those words mean and does
// not do what they say, and has to be judged by the other rules.
func OnlyLooks(command string, power bool) (ok bool) {
	defer func() { // as in Of
		if recover() != nil {
			ok = false
		}
	}()
	found, ok := onlyLooks(command, power, 0)
	return found && ok && !startsUpdater(command) && !namesReleaser(command)
}

// onlyLooks also tells whether there is such a reading in it.
func onlyLooks(command string, power bool, deep int) (found, ok bool) {
	if len(command) > 16<<10 || deep > 3 || strings.ContainsFunc(command, func(c rune) bool { return c < ' ' && !strings.ContainsRune("\t\r\n", c) || c == 0x7f }) {
		return false, false
	}
	type span struct{ from, to int }
	cut := []span{}
	if power {
		list, ok := split(command, true)
		if !ok || odd.MatchString(command) {
			return false, false
		}
		for _, p := range list {
			words := []string{}
			for _, x := range p.words {
				if drive.MatchString(x.value) && !web(x.value) || strings.Contains(x.value, "::") {
					return false, false // it can give a command another meaning
				}
				words = append(words, x.value)
			}
			found, ok := onlyLook(words, deep)
			if !ok || p.words[0].quoted {
				return false, false
			} else if found {
				cut = append(cut, span{p.words[0].from, p.words[len(p.words)-1].to})
			}
		}
	} else {
		f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
		if err != nil {
			return false, false
		}
		ok := true
		syntax.Walk(f, func(n syntax.Node) bool {
			switch x := n.(type) {
			case *syntax.FuncDecl:
				ok = false
			case *syntax.Assign:
				ok = ok && x.Name != nil && free(x.Name.Value)
			case *syntax.WordIter:
				ok = ok && x.Name != nil && free(x.Name.Value)
			case *syntax.CallExpr:
				if len(x.Args) == 0 {
					break
				}
				words := []string{}
				for _, w := range x.Args {
					words = append(words, asWritten(w))
				}
				found, fine := onlyLook(words, deep)
				if ok = ok && fine; found {
					cut = append(cut, span{int(x.Args[0].Pos().Offset()), int(x.End().Offset())})
				}
			}
			return ok
		})
		if !ok {
			return false, false
		}
	}
	// The parser gives a text between marks before what stands behind its mark, and
	// a command before what goes to it.
	inorder.Sort(cut, func(a, b span) int { return a.from - b.from })
	var rest strings.Builder
	at := 0
	for _, x := range cut {
		if x.from < at || x.to < x.from || x.to > len(command) {
			return false, false
		}
		rest.WriteString(command[at:x.from] + "x")
		at = x.to
	}
	rest.WriteString(command[at:])
	return len(cut) > 0, !mentions.MatchString(quotes.ReplaceAllString(rest.String(), ""))
}

// filled stands for a word that a shell fills in or changes.
const filled = "\x00"

// asWritten gives a word that means just what it says, without its quotes.
func asWritten(w *syntax.Word) string {
	var b strings.Builder
	lit := func(p syntax.WordPart, signs string) bool {
		l, ok := p.(*syntax.Lit)
		if ok {
			b.WriteString(l.Value)
		}
		return ok && !strings.ContainsAny(l.Value, signs)
	}
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			if !lit(x, `\{}*?[]~`) && x.Value != "[" && x.Value != "]" {
				return filled
			}
		case *syntax.SglQuoted:
			if x.Dollar {
				return filled
			}
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			if x.Dollar || slices.ContainsFunc(x.Parts, func(p syntax.WordPart) bool { return !lit(p, `\`) }) {
				return filled
			}
		default:
			return filled
		}
	}
	return b.String()
}

// onlyLook does this for the words of one command. It is not ok if this one may
// not stand next to a reading.
func onlyLook(words []string, deep int) (found, ok bool) {
	if len(words) == 0 || words[0] == filled {
		return false, false
	}
	cmd, args := words[0], words[1:]
	if ofServer.MatchString(cmd) {
		found = slices.ContainsFunc(looks, func(l []string) bool { return slices.Equal(l, args) })
		return found, found
	}
	name := strings.TrimSuffix(strings.ToLower(cmd[strings.LastIndexAny(cmd, `/\`)+1:]), ".exe")
	fed := len(args) == 0 || noFile.MatchString(args[0]) // what it has to do comes from elsewhere
	switch {
	case (name == "docker" || name == "podman") && slices.ContainsFunc(args, func(a string) bool { return a == "exec" || a == "run" || a == filled }):
		if cmd != "docker" && cmd != "docker.exe" {
			return false, false
		}
		return onlyLookIn(inContainer(args), deep)
	case cmd == "wsl" || cmd == "wsl.exe":
		if len(args) > 2 && (args[0] == "-d" || args[0] == "--distribution") && container.MatchString(args[1]) {
			args = args[2:]
		}
		if len(args) < 2 || args[0] != "-e" && args[0] != "--exec" {
			return false, false
		}
		return onlyLookIn(args[1:], deep)
	case unixShell.MatchString(cmd) && len(args) == 2 && (args[0] == "-c" || args[0] == "-lc") && args[1] != filled:
		return onlyLooks(args[1], false, deep+1)
	case shells.MatchString(name):
		return false, !fed && !strings.HasPrefix(args[0], "-") // a script of its own is like any other program
	case obeys.MatchString(name), scripted.MatchString(name) && fed, name == "printf" && len(args) > 0 && strings.HasPrefix(args[0], "-v"):
		return false, false
	}
	return false, true
}

// onlyLookIn is for what another program starts.
func onlyLookIn(words []string, deep int) (found, ok bool) {
	if deep > 3 {
		return false, false
	}
	return onlyLook(words, deep+1)
}

// inContainer gives what docker exec and docker compose exec start, or nothing if
// they have an option that is not known to change nothing.
func inContainer(args []string) []string {
	compose := args[0] == "compose"
	if compose {
		for args = args[1:]; len(args) > 1; args = args[2:] {
			file, project := args[0] == "-f" || args[0] == "--file", args[0] == "-p" || args[0] == "--project-name"
			if !file && !project {
				break
			} else if file && !localFile.MatchString(args[1]) || project && !container.MatchString(args[1]) {
				return nil
			}
		}
	}
	if len(args) == 0 || args[0] != "exec" {
		return nil
	}
	for args = args[1:]; len(args) > 0 && strings.HasPrefix(args[0], "-"); args = args[1:] {
		switch {
		case screen.MatchString(args[0]), compose && noScreen.MatchString(args[0]):
		case compose && args[0] == "--index" && len(args) > 1 && number.MatchString(args[1]):
			args = args[1:]
		default:
			return nil
		}
	}
	if len(args) < 2 || !container.MatchString(args[0]) {
		return nil
	}
	return args[1:]
}
