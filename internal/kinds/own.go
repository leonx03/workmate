package kinds

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// starts are programs that run the file that comes right after them.
var starts = strings.Fields(`bash sh node python python3`)

// reads are programs that only read what is named, and give it to nobody but
// the next reader, each with all the options that it may have. With any other
// option the command asks. A program that needs a long list is not here, and
// neither is one that takes a program of its own or names of files from
// elsewhere. For grep it is only what means the same in others by that name.
var reads = map[string]*regexp.Regexp{
	"cat":  regexp.MustCompile(`^-[nbsA]+$`),
	"head": regexp.MustCompile(`^-([nc]?[0-9]+|[nc])$`),
	"tail": regexp.MustCompile(`^-([nc]?[0-9]+|[nc])$`),
	"wc":   regexp.MustCompile(`^-[lwcm]+$`),
	"ls":   regexp.MustCompile(`^-[laAh1tSrRd]+$`),
	"grep": regexp.MustCompile(`^-([nivclowhEFr]+|[ABCm][0-9]*|e)$`),
	"diff": regexp.MustCompile(`^-[uqbwi]+$`),
}

// The same for PowerShell. Its own commands to open a file take names from a
// pipe as well, so those stand only at the beginning of one.
var (
	readsPower = map[string]*regexp.Regexp{
		"head": reads["head"], "tail": reads["tail"], "wc": reads["wc"], "grep": reads["grep"],
		"select-string": finds, "sls": finds,
	}
	opensPower = map[string]*regexp.Regexp{
		"get-content": gets, "gc": gets, "cat": gets, "type": gets,
		"get-childitem": lists, "gci": lists, "dir": lists, "ls": lists,
	}
	finds = regexp.MustCompile(`(?i)^-(path|literalpath|pattern|simplematch|casesensitive|context)$`)
	gets  = regexp.MustCompile(`(?i)^-(path|literalpath|raw|tail|totalcount|encoding)$`)
	lists = regexp.MustCompile(`(?i)^-(path|literalpath|recurse|force|name|file|directory)$`)
)

// The pieces of a plain command. There is nothing in it that a shell fills in or
// changes, and no quote in the middle of a word.
var (
	between   = regexp.MustCompile(`^(?:&&|\|\||[;|\n])`)
	silent    = regexp.MustCompile(`^(?:2>&1|&?>[ ]?/dev/null|[12]>[ ]?/dev/null)`)
	bare      = regexp.MustCompile(`^[A-Za-z0-9_./:+@%,-][A-Za-z0-9_./:+@%,=~-]*`)
	quoted    = regexp.MustCompile("^(?:'[^']*'|\"(?:[^\"$`\\\\]|\\\\[^\"$`\\\\\\n])*\")")
	silentPwr = regexp.MustCompile(`^(?:2>&1|[12]?>[ ]?\$null)`)
	barePower = regexp.MustCompile(`^[A-Za-z0-9_./\\:+=-][A-Za-z0-9_./\\:+=~-]*`)
	quotedPwr = regexp.MustCompile("^(?:'[^']*'|\"[^\"$`]*\")")

	// removes is wide on purpose: it only makes that a command asks as before.
	removes = regexp.MustCompile(`(?i)\b(rm|ri|rd|rmdir|del|erase|remove-item|unlink|shred|truncate|rmtree|rmsync|clear-content)\b|-delete|--del|/mir|/purge`)
)

// A word of a command, and where it stands.
type said struct {
	value    string
	from, to int
	quoted   bool
}

// Without returns a command without the words that name a file of the session's
// own. What is left can be searched for places that are closed.
//
// That is only for a plain command: programs that read, starting an own file,
// cd and echo, with nothing between them but pipes to a reader and the like, and
// nothing that a shell fills in but a variable that the command itself gave a
// plain text. In any other command another part could use the
// name again without writing it, so of that everything is left.
func Without(command string, w Where, own func(path string, run bool) bool) string {
	if len(command) > 16<<10 || removes.MatchString(command) || Loses(command) {
		return command
	}
	was := command
	command, ok := known(command, w)
	if !ok {
		return was
	}
	list, ok := split(command, w.Power)
	if !ok {
		return was
	}
	cut := []said{}
	for _, part := range list {
		mine, ok := part.own(w, own)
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

var (
	// simple is a value that is one word, also without quotes.
	simple = regexp.MustCompile(`^[A-Za-z0-9_./:+@%,-][A-Za-z0-9_./:+@%,-]*$`)
	// inQuotes is a value that means the same in double quotes, and as a text.
	inQuotes = regexp.MustCompile("^(?:[^\"$`\\\\\\n]|\\\\[^\"$`\\\\\\n])+$")
	// gives is a line of PowerShell that gives a variable a plain text. The names
	// that PowerShell uses itself are not among those.
	gives = regexp.MustCompile(`^[ \t]*\$([A-Za-z][A-Za-z0-9]*)[ \t]*=[ \t]*(?:'([^'\n]*)'|"([^"$` + "`" + `\n]*)")[ \t]*(?:[;\n]|$)`)
	// usual are names in capitals that mean nothing to a shell or a program.
	usual = regexp.MustCompile(`^(?:[A-Z]|SK|SD|THIS|DIR|BASE|ROOT|SKILLS?|SKILLS?_?DIR)$`)
	uses  = regexp.MustCompile(`\$\w+`)
	taken = regexp.MustCompile(`(?i)^(?:args|input|home|host|pid|pwd|profile|error|event|matches|this|true|false|null|ofs|shellid|stacktrace|sender|foreach|switch|is\w+|ps\w*|\w+preference|\w*encoding|nested\w*|execution\w*|last\w*|myinvocation|maximum\w*|log\w*)$`)
)

// known writes the variables in a command as the texts that the command itself
// gave them, one time and before their use, and leaves out where it did. All
// that is not surely so it leaves as it is. Then the command is not plain. It is
// not ok if the command cannot be read.
func known(command string, w Where) (string, bool) {
	if !strings.Contains(command, "$") {
		return command, true
	}
	if w.Power {
		return knownPower(command), true
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return "", false
	}
	times := map[string]int{}
	syntax.Walk(f, func(n syntax.Node) bool {
		if a, ok := n.(*syntax.Assign); ok && a.Name != nil {
			times[a.Name.Value]++
		}
		return true
	})
	values := map[string]string{}
	if w.Home != "" && times["HOME"] == 0 {
		values["HOME"] = filepath.ToSlash(w.Home)
	}
	var out strings.Builder
	at := 0
	ordered := true
	put := func(from, to syntax.Pos, text string) {
		if ordered = ordered && int(from.Offset()) >= at; !ordered {
			return
		}
		out.WriteString(command[at:from.Offset()])
		out.WriteString(text)
		at = int(to.Offset())
	}
	// value gives a variable that is written in the simplest way.
	value := func(x *syntax.ParamExp, fits *regexp.Regexp) (string, bool) {
		if x.Param == nil || x.Excl || x.Length || x.Width || x.Index != nil || x.Slice != nil || x.Repl != nil || x.Names != 0 || x.Exp != nil {
			return "", false
		}
		v, ok := values[x.Param.Value]
		return v, ok && fits.MatchString(v)
	}
	fill := func(n syntax.Node) {
		quoted := map[syntax.Node]bool{}
		syntax.Walk(n, func(n syntax.Node) bool {
			switch x := n.(type) {
			case *syntax.DblQuoted:
				for _, p := range x.Parts {
					quoted[p] = true
				}
			case *syntax.ParamExp:
				fits := simple
				if quoted[x] {
					fits = inQuotes
				}
				if v, ok := value(x, fits); ok {
					put(x.Pos(), x.End(), v)
				}
				return false
			}
			return true
		})
	}
	// text gives a value of which each letter is known.
	text := func(word *syntax.Word) (v string, ok bool) {
		parts, bare := word.Parts, true
		if len(parts) == 1 {
			switch x := parts[0].(type) {
			case *syntax.SglQuoted:
				return x.Value, !x.Dollar
			case *syntax.DblQuoted:
				if x.Dollar {
					return "", false
				}
				parts, bare = x.Parts, false
			}
		}
		for i, p := range parts {
			switch x := p.(type) {
			case *syntax.Lit:
				s := x.Value
				if bare {
					if rest, up := strings.CutPrefix(s, "~/"); up && i == 0 && w.Home != "" {
						v, s = filepath.ToSlash(w.Home)+"/", rest
					}
					if s != "" && !simple.MatchString(s) {
						return "", false
					}
				} else if !inQuotes.MatchString(s) {
					return "", false
				}
				v += s
			case *syntax.ParamExp:
				s, ok := value(x, inQuotes)
				if !ok {
					return "", false
				}
				v += s
			default:
				return "", false
			}
		}
		return v, true
	}
	var step func(s *syntax.Stmt)
	step = func(s *syntax.Stmt) {
		if b, ok := s.Cmd.(*syntax.BinaryCmd); ok && b.Op == syntax.AndStmt && len(s.Redirs) == 0 && !s.Negated && !s.Background {
			step(b.X)
			step(b.Y)
			return
		}
		c, ok := s.Cmd.(*syntax.CallExpr)
		if ok && len(c.Args) == 0 && len(c.Assigns) == 1 && len(s.Redirs) == 0 && !s.Negated && !s.Background && !s.Coprocess {
			a := c.Assigns[0]
			if a.Name != nil && a.Value != nil && !a.Append && !a.Naked && a.Array == nil && a.Index == nil && (free(a.Name.Value) || usual.MatchString(a.Name.Value)) && times[a.Name.Value] == 1 {
				if v, ok := text(a.Value); ok {
					values[a.Name.Value] = v
					put(c.Pos(), c.End(), "echo")
					return
				}
			}
		}
		fill(s)
	}
	for _, s := range f.Stmts {
		step(s)
	}
	return out.String() + command[at:], ordered
}

// knownPower does this for PowerShell, where such lines come first.
func knownPower(command string) string {
	was, values := command, map[string]string{}
	for {
		m := gives.FindStringSubmatch(command)
		if m == nil {
			break
		}
		name := strings.ToLower(m[1])
		if _, twice := values[name]; twice || taken.MatchString(name) || m[2]+m[3] == "" {
			return was
		}
		values[name], command = m[2]+m[3], command[len(m[0]):]
	}
	if len(values) == 0 {
		return was
	}
	var out strings.Builder
	quote := byte(0) // that is open
	for at := 0; at < len(command); at++ {
		c := command[at]
		switch {
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case c == quote:
			quote = 0
		case c == '$' && quote != '\'':
			name := uses.FindString(command[at:])
			v, ok := values[strings.ToLower(strings.TrimPrefix(name, "$"))]
			next := command[at+len(name):]
			// In front of other signs it can be a part of the variable, and
			// at the beginning of a command it can be about to change.
			before := strings.TrimRight(command[:at], " \t")
			fine := before != "" && strings.IndexByte(";|&\n", before[len(before)-1]) < 0 && (next == "" || strings.IndexByte("/\\ \t\n;|", next[0]) >= 0)
			if quote == '"' {
				fine = next != "" && strings.IndexByte("/\\ \"", next[0]) >= 0 && !strings.ContainsAny(v, "'\"")
			} else {
				fine = fine && barePower.FindString(v) == v
			}
			if !ok || !fine {
				return was
			}
			out.WriteString(v)
			at += len(name) - 1
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// A part is one program with its words.
type part struct {
	words []said
	piped bool // it reads what the one before it says
}

// split cuts a plain command in parts. It is not ok if there is anything else
// in it.
func split(command string, power bool) (out []part, ok bool) {
	// A shell drops or changes some signs that cannot be seen, and PowerShell
	// takes some others for quotes and dashes.
	if strings.ContainsFunc(command, func(c rune) bool {
		return c < ' ' && c != '\n' && c != '\t' || c == 0x7f || power && c >= 0x80
	}) {
		return nil, false
	}
	still, plain, quote := silent, bare, quoted
	if power {
		still, plain, quote = silentPwr, barePower, quotedPwr
	}
	now := part{}
	// loose is whether a new word can begin here.
	for at, loose := 0, true; at < len(command); {
		rest := command[at:]
		if rest[0] == ' ' || rest[0] == '\t' {
			at, loose = at+1, true
			continue
		}
		if m := between.FindString(rest); m != "" {
			at, loose = at+len(m), true
			if len(now.words) == 0 {
				if m != "\n" {
					return nil, false
				}
				continue // the row goes on, also after a pipe
			}
			out, now = append(out, now), part{piped: m == "|"}
			continue
		}
		if !loose {
			return nil, false
		}
		loose = false
		if m := still.FindString(rest); m != "" {
			at += len(m)
			continue
		}
		x := said{from: at}
		if m := plain.FindString(rest); m != "" {
			// Elsewhere a tilde is only a sign, as in short names of Windows.
			if strings.Contains(m, ":~") || strings.Contains(m, "=~") {
				return nil, false
			}
			x.value, x.to = m, at+len(m)
		} else if m := quote.FindString(rest); m != "" {
			x.value, x.to, x.quoted = m[1:len(m)-1], at+len(m), true
		} else {
			return nil, false
		}
		at = x.to
		now.words = append(now.words, x)
	}
	if len(now.words) > 0 {
		out = append(out, now)
	}
	return out, true
}

// own gives the words that name a file of the session's own. It is not ok if
// this part may not stand next to such a file.
func (p part) own(w Where, own func(path string, run bool) bool) (out []said, ok bool) {
	for _, x := range p.words {
		// Up from a file, or a drive of PowerShell that is no disk.
		if strings.Contains(x.value, "..") || w.Power && (drive.MatchString(x.value) || strings.Contains(x.value, "::")) {
			return nil, false
		}
	}
	r := &reader{Where: w}
	mine := func(x said, run bool) bool {
		v := x.value
		// Only a full path: cd can change what another one means.
		full := filepath.IsAbs(v) || runtime.GOOS == "windows" && !w.Power && strings.HasPrefix(v, "/")
		return full && !globbed(v) && own(r.full(w.Dir, v), run)
	}
	first, rest := p.words[0], p.words[1:]
	cmd := first.value
	if w.Power && first.quoted { // that is a text, and no command
		return nil, false
	}
	if w.Power || runtime.GOOS == "windows" {
		cmd = strings.ToLower(cmd)
	}
	cmd = strings.TrimSuffix(cmd, ".exe")
	options := reads[cmd]
	if w.Power {
		if options = readsPower[cmd]; options == nil && !p.piped {
			options = opensPower[cmd]
		}
	}
	told := slices.ContainsFunc(rest, func(x said) bool { return strings.HasPrefix(x.value, "-") })
	switch {
	case options != nil:
		for _, x := range rest {
			if len(x.value) > 1 && x.value[0] == '-' && !options.MatchString(x.value) {
				return nil, false
			}
			if mine(x, false) {
				out = append(out, x)
			}
		}
		return out, true
	case cmd == "cd":
		return nil, !p.piped && len(rest) == 1 && !told
	case cmd == "echo": // in PowerShell it can keep what it says
		return nil, !p.piped && !(w.Power && told)
	case p.piped: // a program could do what it reads
		return nil, false
	case slices.Contains(starts, cmd):
		return rest[:min(1, len(rest))], len(rest) > 0 && mine(rest[0], true)
	}
	return p.words[:1], mine(first, true)
}
