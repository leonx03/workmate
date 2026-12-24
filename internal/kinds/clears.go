package kinds

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// What may be deleted without a question in auto mode. A command that looks as
// if it deletes folders asks, unless it begins with one deletion in the plainest
// form. Then all that it deletes is known before it runs, and can be looked at.

var (
	deletes = regexp.MustCompile(`(?is)` + begins + `(?:rm|ri|remove-item|del|erase|rd|rmdir)\b[^;&|]*\s-[a-z]*r|` + begins + `rm\b[^;&|]*\s--r|\brm\b[^;&|]*\s--recursive|` +
		begins + `(?:rmdir|rd|del|erase)\b[^;&|]*/s\b|\bfind\b.*(?:-delete|-(?:exec|ok)\w*\s+(?:\S*/)?rm)\b|\bxargs\b.*\brm\b|\brsync\b.*--del|\brobocopy\b.*/(?:mir|purge)|` +
		// the same in a program
		`\brmtree\b|\bremove_tree\b|\brm_rf?\b|\brimraf\b|\b(?:rmSync|rmdirSync|removeSync|RemoveAll|remove_dir_all)\(|\bfs(?:\.promises)?\.rm\(|directory\]::delete|\.delete\(\s*\$true|` +
		`\bworktree\s+remove\b|--remove-files\b|` +
		// options, or the program itself, in a variable
		`=-[a-z]*r[a-z]*\b.*\brm\b|(?:^|[;&|({\n])\s*\$\{?\w+\}?\s+-[rf]+\b`)
	moving = regexp.MustCompile(`(?is)` + begins + `(?:mv|move-item)(?:\.exe)?\s|(?:^|[;&|({\n])\s*(?:mi|move)\s|\bshutil\.move\b|\bos\.renames?\b|\brename(?:Sync)?\(|\bdirectory\]::move|\.moveto\(|\brobocopy\b.*/mov|--remove-source-files\b`)

	away  = regexp.MustCompile(`(?i)` + begins + `(?:cd|chdir|sl|pushd|set-location|push-location)\s|\s-C|--git-dir|--work-tree|\bGIT_(?:DIR|WORK_TREE)\b`)
	twice = regexp.MustCompile(`\bclean\b[^;&|]*\s(?:-\w*f\w*f|(?:-\w*f\w*|--force)\s[^;&|]*(?:-\w*f|--force))`)

	glued = regexp.MustCompile("\\\\\r?\n|['\"\\\\`]")
	texts = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// looks reports whether a command fits, as it is written, with its quotes taken
// out, or with a word for each text between quotes.
func looks(r *regexp.Regexp, command string) bool {
	return r.MatchString(command) || r.MatchString(glued.ReplaceAllString(command, "")) || r.MatchString(texts.ReplaceAllString(command, "q"))
}

// Deletes and Takes report whether a command looks as if it deletes whole
// folders, and as if it moves something to another place. They read the text
// only, so a command can hide it.
func Deletes(command string) bool { return looks(deletes, command) }
func Takes(command string) bool   { return looks(moving, command) }

// Elsewhere reports whether a command that throws away work can do so in another
// folder than where it begins, and LosesRepos whether git would delete whole
// repositories with it.
func Elsewhere(command string) bool  { return looks(away, command) }
func LosesRepos(command string) bool { return looks(twice, command) }

// first gives the programs up to the first thing that ends a command, with the
// pipes between them, that sign, and what comes after it. It is not ok if there
// is anything in it that a shell fills in or changes.
func first(command string, power bool) (list []part, sign, rest string, ok bool) {
	for i := 0; i <= len(command); i++ {
		sign = ""
		switch {
		case i == len(command):
		case strings.HasPrefix(command[i:], "&&"), strings.HasPrefix(command[i:], "||"):
			sign = command[i : i+2]
		case command[i] == ';', command[i] == '\n':
			sign = command[i : i+1]
		default:
			continue
		}
		// Inside quotes this is not ok, so then the sign is part of a word.
		list, ok = split(command[:i], power)
		if ok && len(list) > 0 && !strings.HasSuffix(strings.TrimSpace(command[:i]), "|") { // else it goes on
			return list, sign, command[i+len(sign):], true
		}
		if ok || i > 4<<10 {
			break
		}
	}
	return nil, "", "", false
}

// A Clear is a plain deletion at the beginning of a command.
type Clear struct {
	Text  string   // the deletion, with a cd before it
	Paths []string // all that it deletes, in full
	Deep  bool     // whole folders
	Rest  string   // what comes after it
	Now   string   // where that begins, if it is known
}

var (
	flagsRm    = regexp.MustCompile(`^(?:-[rRfvI]+|--recursive|--force|--verbose)$`)
	flagsGit   = regexp.MustCompile(`^(?:-r|-q|-rq|-qr|--quiet|--cached)$`)
	flagsPower = strings.Fields(`-recurse -force -path -literalpath -verbose`)
)

// Clears reads a deletion in the plainest form: rm, git rm or Remove-Item, with
// a few options and paths that are written out. Only a cd to a full path can
// stand before it, in a Unix shell. now is where the command runs, or nothing
// if that is not known; then only a full path will do.
func Clears(command, now string, power bool) (c Clear, ok bool) {
	command = strings.TrimSpace(command)
	list, sign, rest, ok := first(command, power)
	if !ok || len(list) != 1 {
		return c, false
	}
	words, gone := list[0].words, false
	if to, ok := plainCd(words, power); ok && sign == "&&" {
		if now, gone = to, true; now == "" {
			return c, false
		}
		if list, sign, rest, ok = first(rest, power); !ok || len(list) != 1 {
			return c, false
		}
		words = list[0].words
	}
	cmd := words[0].value
	if words[0].quoted {
		return c, false
	}
	words = words[1:]
	flag := flagsRm.MatchString
	switch {
	case power && slices.Contains([]string{"rm", "ri", "remove-item"}, strings.ToLower(cmd)):
		flag = func(s string) bool { return slices.Contains(flagsPower, strings.ToLower(s)) }
	case !power && cmd == "rm":
	case !power && cmd == "git" && len(words) > 0 && words[0].value == "rm":
		words, flag = words[1:], flagsGit.MatchString // it leaves what is not committed
	default:
		return c, false
	}
	c.Deep = !power
	for i := 0; i < len(words); i++ {
		x := words[i]
		if strings.HasPrefix(x.value, "-") {
			if power && strings.EqualFold(x.value, "-erroraction") && i+1 < len(words) && slices.Contains([]string{"silentlycontinue", "ignore", "stop"}, strings.ToLower(words[i+1].value)) {
				i++
				continue
			}
			if x.quoted || !flag(x.value) {
				return c, false
			}
			c.Deep = c.Deep || strings.EqualFold(x.value, "-recurse")
			continue
		}
		p, ok := full(x.value, now, power)
		if !ok {
			return c, false
		}
		c.Paths = append(c.Paths, p)
	}
	c.Rest, c.Text, c.Now = rest, command[:len(command)-len(rest)-len(sign)], now
	if gone && sign != "&&" { // without the cd, the next one runs where it was
		c.Now = ""
	}
	return c, len(c.Paths) > 0
}

// plainCd reads a cd to a full path. Another one can go elsewhere than it says.
func plainCd(words []said, power bool) (string, bool) {
	if power || len(words) != 2 || words[0].quoted || words[0].value != "cd" {
		return "", false
	}
	to, _ := full(words[1].value, "", power)
	return to, true
}

// full gives the full path of a word that is one path, exactly as it is written.
func full(p, now string, power bool) (string, bool) {
	windows := runtime.GOOS == "windows"
	if p == "" || strings.ContainsAny(p[:1], "~-") || strings.ContainsAny(p, "*?[]{}") || !windows && strings.Contains(p, `\`) || power && drive.MatchString(p) ||
		slices.Contains(strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }), "..") {
		return "", false
	}
	if windows {
		if volume := filepath.VolumeName(p); len(volume) > 2 || strings.ContainsAny(p[len(volume):], `:<>|"`) || volume != "" && !filepath.IsAbs(p) {
			return "", false
		}
		// In PowerShell this is on the disk where it happens to be.
		if rooted := p[0] == '/' || p[0] == '\\'; rooted && (power || p[0] == '\\') {
			return "", false
		} else if rooted {
			return (&reader{}).full(`C:\`, p), true // as Git Bash writes it
		}
	}
	if !filepath.IsAbs(p) && now == "" {
		return "", false
	}
	return (&reader{Where: Where{Power: power}}).full(now, p), true
}

// A Take is something that a command moves.
type Take struct{ From, To string }

// Moves gives all that a command moves, if that is plain and it can be told from
// where. Nothing before it can have made a link or changed what is moved: there
// stand only programs that move, make a folder, delete, read or say something.
func Moves(command, now string, power bool) (out []Take, ok bool) {
	gone := false // elsewhere with cd, if that and all before it went well
	for command = strings.TrimSpace(command); Takes(command); {
		list, sign, rest, ok := first(command, power)
		if !ok || len(command) > 16<<10 {
			return nil, false
		}
		command = strings.TrimSpace(rest)
		if speak(list) {
			if gone && sign != "&&" {
				now = ""
			}
			continue
		}
		if len(list) != 1 || list[0].words[0].quoted {
			return nil, false
		}
		p := list[0]
		if to, cd := plainCd(p.words, power); cd {
			if now, gone = to, true; sign != "&&" {
				now = ""
			}
			continue
		}
		here := now
		if gone && sign != "&&" {
			now = ""
		}
		cmd := p.words[0].value
		if power {
			cmd = strings.ToLower(cmd)
		}
		switch {
		case cmd == "mv", power && slices.Contains([]string{"mi", "move", "move-item"}, cmd):
			list, ok := p.moves(here, power)
			if !ok {
				return nil, false
			}
			out = append(out, list...)
		case cmd == "git" && len(p.words) > 1 && p.words[1].value == "mv": // only in its repository
		case cmd != "mkdir" && cmd != "rm" && cmd != "remove-item":
			return nil, false
		}
	}
	return out, true
}

var flagsMv = regexp.MustCompile(`^(?:-[fnv]+|--force|--no-clobber|--verbose)$`)

func (p part) moves(now string, power bool) (out []Take, ok bool) {
	paths := []string{}
	for _, x := range p.words[1:] {
		if strings.HasPrefix(x.value, "-") {
			if x.quoted || !power && !flagsMv.MatchString(x.value) || power && !strings.EqualFold(x.value, "-force") {
				return nil, false
			}
			continue
		}
		p, ok := full(x.value, now, power)
		if !ok {
			return nil, false
		}
		paths = append(paths, p)
	}
	if len(paths) < 2 {
		return nil, false
	}
	to := paths[len(paths)-1]
	for _, p := range paths[:len(paths)-1] {
		out = append(out, Take{p, to})
	}
	return out, true
}

// speaks reports whether a program only reads or says its words, and starts
// nothing that is in them.
func (p part) speaks() bool {
	cmd := p.words[0].value
	return slices.Contains(reads, cmd) || cmd == "echo" || cmd == "git" && len(p.words) > 1 && slices.Contains(strings.Fields("add commit diff grep log show status"), p.words[1].value)
}

func speak(list []part) bool {
	return !slices.ContainsFunc(list, func(p part) bool { return !p.speaks() })
}

// Speaks reports whether all of a command is that, so that a word for deleting
// in it is only a text.
func Speaks(command string) bool {
	list, ok := split(command, false)
	return ok && speak(list)
}

var wrapped = regexp.MustCompile(`^(?:/usr/bin/|/bin/)?(?:ba|z)?sh -l?c '([^']*)'$`)

// Bare returns what is in the shell that Codex puts around each command.
func Bare(command string) string {
	if m := wrapped.FindStringSubmatch(command); m != nil {
		return m[1]
	}
	return command
}
