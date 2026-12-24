package kinds

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

// Some rules look for words that belong together, such as gh and merge. In the
// text of several commands those can be of two that have nothing to do with each
// other. So such a rule only counts if one of the commands has them by itself.
//
// Where the text does not tell what the commands are, the whole of it counts, as
// if it were one. This makes a rule narrower, and never wider.

// inOne reports whether a rule holds for a command, and also for a single one
// in it.
func inOne(command string, power bool, wide, one func(string) bool) bool {
	if !wide(command) {
		return false
	}
	list, ok := steps(command, power)
	return !ok || slices.ContainsFunc(list, one)
}

// steps gives the single commands in a command, each as it is written and with
// the values of its variables. It is not ok if that is not all there is to it:
// a function, an alias, or words that come from somewhere else.
func steps(command string, power bool) (out []string, ok bool) {
	if len(command) > 16<<10 {
		return nil, false
	}
	var values map[string]string
	if power {
		command = folded.ReplaceAllString(command, " ")
		out, values, ok = stepsPower(command)
	} else {
		out, values, ok = stepsShell(command)
	}
	if !ok {
		return nil, false
	}
	all := 0
	for _, s := range slices.Clone(out) {
		s = strings.ReplaceAll(s, "\\\n", " ")
		for range 4 { // a value can have another one in it
			was := s
			s = filledIn.ReplaceAllStringFunc(s, func(m string) string {
				name := strings.TrimLeft(m, "${@")
				if power {
					name = strings.ToLower(name)
				}
				if v, ok := values[name]; ok {
					return v
				}
				return m
			})
			if all += len(s); all > 1<<20 {
				return nil, false
			}
			if s == was {
				break
			}
		}
		out = append(out, s)
	}
	return out, true
}

var (
	filledIn = regexp.MustCompile(`[$@]\{?[A-Za-z_][A-Za-z0-9_]*`)
	// others are programs that make commands of words from elsewhere.
	others = regexp.MustCompile(`(?i)^(?:\S*[/\\])?(?:alias|xargs|parallel|read|mapfile|readarray|eval|getopts)(?:\.exe)?$`)
	// runners do what they read.
	runners = regexp.MustCompile(`(?i)^(?:\S*[/\\])?(?:sudo|env|exec|command|(?:ba|z|da|k)?sh|pwsh|powershell|cmd|python[\d.]*|node|perl|ruby|php|xargs|parallel|ssh|wsl)(?:\.exe)?$`)
	odd     = regexp.MustCompile("(?i)\\b(?:function|filter|set-alias|new-alias|sal|nal|set-variable|new-variable|sv|nv|set-item|iex|invoke-expression|foreach|foreach-object|xargs|outvariable|ov)\\b|\\$(?:_|args|input|psitem)\\b|%\\s*\\{|@[\"']|\\$\\{|[\u2018-\u201f]")
	setting = regexp.MustCompile(`(?is)^\s*(?:\[[\w.\[\]]+\]\s*)?\$(\w+)\s*\+?=\s*(.*)$`)
	intoOne = regexp.MustCompile(`(?i)\|\s*&?\s*["']?(?:\S*[/\\])?(?:(?:ba|z|da)?sh|pwsh|powershell|cmd|python[\d.]*|node|perl|ruby|php|wsl)\b`)
)

func stepsShell(command string) (out []string, values map[string]string, ok bool) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, nil, false
	}
	text := func(from, to syntax.Pos) string {
		a, b := int(from.Offset()), int(to.Offset())
		if a > b || b > len(command) {
			ok = false
			return ""
		}
		return command[a:b]
	}
	ok = true
	all := map[string]*strings.Builder{}
	set := func(name, value string) {
		if all[name] == nil {
			all[name] = &strings.Builder{}
		}
		if value = strings.TrimRightFunc(strings.Trim(value, `"'()`), unicode.IsSpace); value == "" {
			return
		} else if all[name].Len() == 0 {
			value = strings.TrimSpace(value)
		} else {
			all[name].WriteByte(' ')
		}
		all[name].WriteString(value)
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			ok = false
		case *syntax.ParamExp:
			// What comes from no name that is set here, or from a name in a name.
			ok = ok && x.Param != nil && !x.Excl && ownName.MatchString(x.Param.Value)
		case *syntax.Assign:
			switch {
			case x.Name == nil:
			case x.Value != nil:
				set(x.Name.Value, text(x.Value.Pos(), x.Value.End()))
			case x.Array != nil:
				set(x.Name.Value, text(x.Array.Pos(), x.Array.End()))
			}
		case *syntax.WordIter:
			for _, w := range x.Items {
				set(x.Name.Value, text(w.Pos(), w.End()))
			}
		case *syntax.CallExpr:
			if len(x.Args) > 0 {
				ok = ok && !isOne(others, text(x.Args[0].Pos(), x.Args[0].End()))
				for _, w := range x.Args[1:] { // printf can set a variable
					ok = ok && !(x.Args[0].Lit() == "printf" && strings.HasPrefix(w.Lit(), "-v"))
				}
			}
		case *syntax.BinaryCmd:
			if x.Op == syntax.Pipe || x.Op == syntax.PipeAll {
				c, _ := x.Y.Cmd.(*syntax.CallExpr)
				ok = ok && c != nil && len(c.Args) > 0 && !isOne(runners, text(c.Args[0].Pos(), c.Args[0].End()))
			}
		case *syntax.Stmt:
			if x.Cmd == nil {
				break
			}
			to := x.Cmd.End()
			for _, r := range x.Redirs { // the text of one can stand after the next command
				if r.End().After(to) {
					to = r.End()
				}
				out = append(out, text(r.Pos(), r.End()))
			}
			switch x.Cmd.(type) {
			case *syntax.BinaryCmd, *syntax.Block, *syntax.Subshell, *syntax.IfClause, *syntax.WhileClause, *syntax.ForClause, *syntax.CaseClause:
				// The commands in it come by themselves.
			default:
				out = append(out, text(x.Position, to))
			}
		}
		return ok
	})
	values = map[string]string{}
	for name, b := range all {
		values[name] = b.String()
	}
	return out, values, ok
}

// isOne reports whether a word is one of these programs, with or without a path.
// It looks at the end first: a word can be long, with many others in it.
func isOne(programs *regexp.Regexp, word string) bool {
	name := word[strings.LastIndexAny(word, `/\`)+1:]
	return len(name) < 100 && programs.MatchString(name) && programs.MatchString(word)
}

// ownName is a name that a command sets itself, and not a number or a sign.
var ownName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// stepsPower does the same for PowerShell, by the quotes and what stands
// between commands.
func stepsPower(command string) (out []string, values map[string]string, ok bool) {
	if odd.MatchString(command) || intoOne.MatchString(command) {
		return nil, nil, false
	}
	from := 0
	for at := 0; at < len(command); at++ {
		switch c := command[at]; c {
		case '`':
			at++
		case '#':
			if at == 0 || strings.IndexByte(" \t\n;", command[at-1]) >= 0 {
				return nil, nil, false
			}
		case '\'', '"':
			to := strings.IndexByte(command[at+1:], c)
			if to < 0 {
				return nil, nil, false
			}
			if in := command[at+1 : at+1+to]; c == '"' && (strings.Contains(in, "$(") || strings.Contains(in, "`")) {
				return nil, nil, false
			}
			at += to + 1
		case ';', '|', '&', '\n':
			out, from = append(out, command[from:at]), at+1
		}
	}
	out = append(out, command[from:])
	values = map[string]string{}
	for _, s := range out {
		if m := setting.FindStringSubmatch(s); m != nil {
			name := strings.ToLower(m[1])
			values[name] = strings.TrimSpace(values[name] + " " + strings.Trim(strings.TrimSpace(m[2]), `"'()`))
		}
	}
	return out, values, true
}

// ---- Merging ----

var (
	ghWord  = regexp.MustCompile(`(?i)\bgh(?:\.exe)?["')}\],]*[\s"',]`)
	gaps    = regexp.MustCompile(`[\s"',()\[\]{}]+`)
	merged  = regexp.MustCompile(`(?i)\bmerge`)
	mutates = regexp.MustCompile(`mergePullRequest|enablePullRequestAutoMerge|mergeBranch|enqueuePullRequest`)
	address = regexp.MustCompile(`(?i)/merge(?:s|-upstream)?\b`)
	ofPull  = regexp.MustCompile(`(?i)\bpulls/[^\s"']*/merge\b`)
	looksUp = regexp.MustCompile(`(?i)\b(?:gh|curl|grep|rg)\b`)
	// chats is asking another program at GitHub to merge.
	chats = regexp.MustCompile(`(?i)(?:^|[\s"'=])(?:/merge|@[\w\[\]-]+\s+(?:squash\s+and\s+)?merge)\b|label[\s="']+[^\s]*\bmerge`)

	method  = regexp.MustCompile(`\s["']?(?:-[a-zA-Z]*X|--request|(?i:--?method))[\s=:"']*([^\s"']*)`)
	getting = regexp.MustCompile(`(?i)^(?:get|head)$`)
	fields  = regexp.MustCompile(`\s["']?(?:-[a-zA-Z]*[fFdT](?:\b|\S)|--(?:raw-)?field|--input|--data|--json\b.*https?:|--form|--upload-file|(?i:-body|-infile))`)
	methods = regexp.MustCompile(`(?i)\b(?:put|post|patch)\b`)
)

// What gh does besides merging. All that is not in here could be another name
// for that.
var (
	ghKnown = strings.Fields("pr issue run repo release search label status auth api browse cache gist project ruleset org version help")
	prKnown = strings.Fields("view list diff checks status create edit comment close reopen ready review checkout lock unlock update-branch")
)

// changes reports whether a request to a server changes something there.
func changes(s string) bool {
	if list := method.FindAllStringSubmatch(s, -1); len(list) > 0 {
		return slices.ContainsFunc(list, func(m []string) bool { return !getting.MatchString(m[1]) })
	}
	return fields.MatchString(s) || methods.MatchString(s)
}

// mergesOne reports whether a single command looks as if it merges at GitHub.
func mergesOne(s string) bool {
	if mutates.MatchString(s) || address.MatchString(s) && (changes(s) || ofPull.MatchString(s) && !looksUp.MatchString(s)) {
		return true
	}
	return callsGh(s)
}

// callsGh does that for the program of GitHub, anywhere in it.
func callsGh(s string) bool {
	last, looks := -1, 0 // where merging is named last, and how many words were looked at
	if all := merged.FindAllStringIndex(s, -1); len(all) > 0 {
		last = all[len(all)-1][0]
	}
	for i, at := range ghWord.FindAllStringIndex(s, -1) {
		from := at[1] - 1
		// What asks another program is found from the first one, if at all.
		if mergesAfter(s[from:], last >= from, &looks) || i == 0 && chats.MatchString(s[from:]) || looks > 8_000_000 {
			return true
		}
	}
	return false
}

// mergesGh does that for what stands after gh.
func mergesGh(rest string) bool { return mergesAfter(rest, merged.MatchString(rest), new(int)) }

func mergesAfter(rest string, merges bool, looks *int) bool {
	list := []string{} // the words that are no option
	skip := false
	for left, more := rest, true; more && len(list) < 2; *looks++ {
		w := left
		if at := gaps.FindStringIndex(left); at != nil {
			w, left = left[:at[0]], left[at[1]:]
		} else {
			more = false
		}
		switch {
		case skip:
			skip = false
		case w == "":
		case w == "-R", w == "--repo", w == "--hostname":
			skip = true
		case w[0] != '-':
			list = append(list, strings.ToLower(w))
		}
	}
	unknown := func(i int, known []string) bool {
		if i >= len(list) || slices.Contains(known, list[i]) {
			return false
		}
		return strings.ContainsAny(list[i], "$@`<") || merges
	}
	if unknown(0, ghKnown) || len(list) > 0 && list[0] == "pr" && unknown(1, prKnown) {
		return true
	}
	// A question from a file is not here to look at.
	return len(list) > 1 && list[0] == "api" && list[1] == "graphql" && merges && (strings.Contains(rest, "=@") || strings.Contains(rest, "--input"))
}

// ---- PowerShell with a command that cannot be read ----

var (
	shellPower = regexp.MustCompile(`(?i)\b(?:powershell|pwsh)(?:\.exe)?\b`)
	encoded    = regexp.MustCompile(`(?i)\s-e(?:c|nc\w*)?\s`)
	// itsOwn is where the options of PowerShell end and the command begins.
	itsOwn = regexp.MustCompile(`(?i)\s-(?:c(?:om(?:m(?:a(?:nd?)?)?)?)?|f(?:i(?:le?)?)?)\s`)
)

func encodes(s string) bool {
	return slices.ContainsFunc(shellPower.FindAllStringIndex(s, -1), func(at []int) bool {
		rest := s[at[1]:]
		if i := itsOwn.FindStringIndex(rest); i != nil {
			rest = rest[:i[0]+1]
		}
		return encoded.MatchString(rest)
	})
}
