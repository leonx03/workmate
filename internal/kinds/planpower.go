package kinds

import (
	"regexp"
	"slices"
	"strings"
)

// Of PowerShell only words and quotes are read, and what stands between
// commands. From the first thing that is anything else, the text counts.

// A word can also be a pattern here, or a row with commas.
var barePowerPlan = regexp.MustCompile(`^[A-Za-z0-9_./\\:+=*?-][A-Za-z0-9_./\\:+=*?,~-]*`)

func (p *plan) readPower(command string, in []string) {
	well, not := in, []string{}
	sign := ";"
	for rest := strings.TrimSpace(command); rest != "" && !p.not; {
		p.steps++
		list, next, more, ok := firstPower(rest)
		if !ok || p.steps > 500 {
			p.not = p.not || p.kept || p.bad(rest)
			return
		}
		start := both(well, not)
		switch sign {
		case "&&":
			start = well
		case "||":
			start = not
		}
		a, b := p.pipePower(list, start)
		switch sign {
		case "&&":
			well, not = a, both(not, b)
		case "||":
			well, not = both(well, a), b
		default:
			well, not = a, b
		}
		sign, rest = next, strings.TrimSpace(more)
	}
}

// firstPower gives the programs up to the first thing that ends a command, that
// sign, and what comes after it.
func firstPower(command string) (list []part, sign, rest string, ok bool) {
	for i := 0; i <= len(command) && i < 4<<10; i++ {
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
		list, ok = cut(command[:i], true, silentPwr, barePowerPlan, quotedPwr)
		if ok && len(list) > 0 && !strings.HasSuffix(strings.TrimSpace(command[:i]), "|") { // else it goes on
			return list, sign, command[i+len(sign):], true
		}
		if ok {
			break
		}
	}
	return nil, "", "", false
}

func (p *plan) pipePower(list []part, in []string) (well, not []string) {
	said := ""
	for i, x := range list {
		words, text := []Word{}, []string{}
		for j, w := range x.words {
			text = append(text, w.value)
			if j == 0 || w.quoted {
				words = append(words, Word{Text: w.value, Known: !(j == 0 && w.quoted), Glob: globbed(w.value)})
				continue
			}
			for _, v := range strings.Split(strings.TrimSuffix(w.value, ","), ",") {
				words = append(words, Word{Text: v, Known: v != "", Glob: globbed(v)})
			}
		}
		if x.words[0].quoted { // only a text
			words = append([]Word{{Text: "echo", Known: true}}, words...)
		}
		words[0].Text = strings.ToLower(words[0].Text)
		if i > 0 && p.bad(said) && !speaksPower(words) {
			p.not = true
		}
		here := strings.Join(text, " ")
		said += here + "\n"
		if i > 0 && slices.Contains(removesPower, words[0].Text) && !slices.ContainsFunc(words[1:], func(w Word) bool { return !strings.HasPrefix(w.Text, "-") }) {
			p.not = true // what comes through the pipe
		}
		well, not = p.step(words, here+" ", in, false, nil)
	}
	if len(list) > 1 {
		return both(well, in), in
	}
	return well, not
}

func speaksPower(words []Word) bool {
	name := words[0].Text
	return readsPower[name] != nil || opensPower[name] != nil || slices.Contains(strings.Fields("write-output write-host out-null out-host select-object measure-object"), name) || speaks(words)
}

var (
	removesPower = strings.Fields(`rm ri remove-item rd rmdir del erase`)
	movesPower   = strings.Fields(`mv mi move move-item`)
	cdPower      = strings.Fields(`cd sl chdir set-location`)
	lostPower    = strings.Fields(`pushd popd push-location pop-location invoke-expression iex sal set-alias nal new-alias import-module ipmo`)
)

// stepPower reads the programs that PowerShell has itself.
func (p *plan) stepPower(name string, args []Word, in []string) ([]string, bool) {
	switch {
	case speaksPower(append([]Word{{Text: name, Known: true}}, args...)):
		return in, true
	case slices.Contains(lostPower, name):
		p.not = p.not || p.kept || p.bad(p.src)
		p.changed = true
		return []string{""}, true
	case slices.Contains(cdPower, name):
		files, _, _, ok := p.told(args)
		if !ok {
			return []string{""}, true
		}
		return p.cd(files, in), true
	case slices.Contains(removesPower, name):
		files, _, deep, ok := p.told(args)
		if !ok {
			p.not = true
		} else if force := slices.ContainsFunc(args, func(w Word) bool { return strings.EqualFold(w.Text, "-force") }); deep || force || slices.ContainsFunc(files, func(w Word) bool { return w.Glob }) {
			p.act(Act{What: Delete, Dirs: in, Files: files, Maybe: !deep})
		}
		return in, true
	case slices.Contains(movesPower, name):
		files, to, _, ok := p.told(args)
		if ok && to == nil && len(files) == 2 {
			to, files = &files[1], files[:1]
		}
		if !ok || to == nil {
			p.not = true
			return in, true
		}
		p.act(Act{What: Move, Dirs: in, Files: files, To: *to})
		p.changed = true
		return in, true
	}
	return nil, false
}

// told reads the options of the programs above, by their full names. It is not
// ok if there is another one.
func (p *plan) told(args []Word) (files []Word, to *Word, deep, ok bool) {
	for i := 0; i < len(args); i++ {
		w := args[i]
		switch o := strings.ToLower(w.Text); {
		case o == "-recurse", o == "-r":
			deep = true
		case o == "-force", o == "-verbose", o == "-path":
		case o == "-literalpath" && i+1 < len(args):
			if i++; args[i].Glob {
				return nil, nil, false, false
			}
			files = append(files, args[i])
		case o == "-destination" && i+1 < len(args):
			i++
			to = &args[i]
		case (o == "-erroraction" || o == "-ea") && i+1 < len(args):
			i++
		case strings.HasPrefix(o, "-") || o == "/s" || o == "/q" || drive.MatchString(o) || !w.Known:
			return nil, nil, false, false
		default:
			files = append(files, w)
		}
	}
	return files, to, deep, len(files) > 0
}
