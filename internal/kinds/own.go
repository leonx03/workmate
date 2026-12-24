package kinds

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// What may stand in a command that names a file of the session's own. Only
// programs that read what is named, and give it to nobody but the next reader.
var (
	starts = strings.Fields(`bash sh node python python3`)
	reads  = strings.Fields(`cat head tail ls wc grep jq diff`)

	// In PowerShell some of these are commands of its own, that take files from a
	// pipe as well. So those stand only at the beginning of one.
	readsPower = strings.Fields(`head tail wc grep jq`)
	findsPower = strings.Fields(`select-string sls`)
	opensPower = strings.Fields(`get-content gc cat type get-childitem gci dir ls`)
	// All they may be told. Others can keep what they read in a variable.
	toldPower = strings.Fields(`-path -literalpath -raw -tail -totalcount -head -first -last -encoding -recurse -force -name -file -directory
		-depth -filter -include -exclude -pattern -simplematch -casesensitive -context -list -quiet -allmatches -notmatch`)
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

	// Options that make a reader take names of files, or a program, from a pipe.
	takes = map[string]*regexp.Regexp{
		"wc": regexp.MustCompile(`^--f`),
		"jq": regexp.MustCompile(`^-[A-Za-z]*[fL]|^--(from|lib)`),
	}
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
// nothing that a shell fills in. In any other command another part could use the
// name again without writing it, so of that everything is left.
func Without(command string, w Where, own func(path string, run bool) bool) string {
	if len(command) > 16<<10 || removes.MatchString(command) || Loses(command) {
		return command
	}
	list, ok := split(command, w.Power)
	if !ok {
		return command
	}
	cut := []said{}
	for _, part := range list {
		mine, ok := part.own(w, own)
		if !ok {
			return command
		}
		cut = append(cut, mine...)
	}
	for _, x := range slices.Backward(cut) {
		command = command[:x.from] + "x" + command[x.to:]
	}
	return command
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
	// In PowerShell, whether it is told nothing else than it may be.
	told := !w.Power || !slices.ContainsFunc(rest, func(x said) bool {
		return strings.HasPrefix(x.value, "-") && !slices.Contains(toldPower, strings.ToLower(x.value))
	})
	reading := slices.Contains(reads, cmd)
	if w.Power {
		reading = slices.Contains(readsPower, cmd) || told && (slices.Contains(findsPower, cmd) || !p.piped && slices.Contains(opensPower, cmd))
	}
	switch {
	case reading:
		for _, x := range rest {
			if no := takes[cmd]; no != nil && no.MatchString(x.value) {
				return nil, false
			}
			if mine(x, false) {
				out = append(out, x)
			}
		}
		return out, true
	case cmd == "cd":
		return nil, !p.piped && len(rest) == 1
	case cmd == "echo":
		return nil, !p.piped && told
	case p.piped: // a program could do what it reads
		return nil, false
	case slices.Contains(starts, cmd):
		return rest[:min(1, len(rest))], len(rest) > 0 && mine(rest[0], true)
	}
	return p.words[:1], mine(first, true)
}
