package kinds

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// reads are programs that only read the files they get, and starts those that
// run the file that comes right after them.
var (
	reads  = strings.Fields(`cat head tail ls wc grep jq diff get-content gc type select-string sls get-childitem gci dir`)
	starts = strings.Fields(`bash sh node python python3`)
)

// removes is wide on purpose: it only makes that a command asks as before.
var removes = regexp.MustCompile(`(?i)\b(rm|ri|rd|rmdir|del|erase|remove-item|unlink|shred|truncate|rmtree|rmsync|clear-content)\b|-delete|--del|/mir|/purge`)

// A word of a command: its text as it is written, and its value if that is
// known beforehand.
type said struct {
	text, value string
	known       bool
}

// literal gives the value of a word without anything that a shell fills in.
func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(x.Value, `\*?[{~`) {
				return "", false
			}
			b.WriteString(x.Value)
		case *syntax.SglQuoted:
			if x.Dollar {
				return "", false
			}
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok || x.Dollar {
					return "", false
				}
				// Between these quotes a backslash goes only before a few.
				b.WriteString(strings.NewReplacer("\\\n", "", `\\`, `\`, `\"`, `"`, `\$`, `$`, "\\`", "`").Replace(l.Value))
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// Without returns a command without the words that name a file of the session's
// own, where a program surely only reads or runs that file. What is left can be
// searched for places that are closed. If the command cannot be read, or if it
// gives names another meaning or deletes something, all of it is left.
func Without(command string, w Where, own func(path string, run bool) bool) (left string) {
	defer func() {
		if recover() != nil {
			left = command
		}
	}()
	if removes.MatchString(command) || Loses(command) {
		return command
	}
	r := &reader{Where: w}
	mine := func(v string, run bool) bool {
		if strings.Contains(v, "..") || globbed(v) || !strings.ContainsAny(v, `/\`) {
			return false
		}
		return own(r.full(w.Dir, v), run)
	}
	// which gives the numbers of those words.
	which := func(words []said) (out []int) {
		if !words[0].known {
			return nil
		}
		cmd := strings.TrimSuffix(strings.ToLower(words[0].value), ".exe")
		switch {
		case slices.Contains(reads, cmd):
			for i, x := range words[1:] {
				if x.known && mine(x.value, false) {
					out = append(out, i+1)
				}
			}
		case slices.Contains(starts, cmd):
			if len(words) > 1 && words[1].known && mine(words[1].value, true) {
				out = append(out, 1)
			}
		case mine(words[0].value, true):
			out = append(out, 0)
		}
		return out
	}
	if len(command) > 64<<10 || strings.ContainsRune(command, 0) {
		return command
	}
	if w.Power {
		rest := []string{}
		r.each = func(list []string) bool {
			words := []said{}
			for _, x := range list {
				words = append(words, said{x, x, true})
			}
			skip := which(words)
			for i, x := range list {
				if !slices.Contains(skip, i) {
					rest = append(rest, x)
				}
			}
			cmd := strings.ToLower(list[0])
			return !slices.Contains([]string{"set-alias", "new-alias", "sal", "nal", "set-item", "si", "new-item", "ni", "import-module", "ipmo"}, cmd)
		}
		if !r.power(command) {
			return command
		}
		return strings.Join(rest, " ")
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return command
	}
	type span struct{ from, to int }
	cut := []span{}
	take := func(n syntax.Node) { cut = append(cut, span{int(n.Pos().Offset()), int(n.End().Offset())}) }
	ok := true
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			ok = false
		case *syntax.Redirect:
			if x.Op.String() == "<" {
				if v, known := literal(x.Word); known && mine(v, false) {
					take(x.Word)
				}
			}
		case *syntax.CallExpr:
			if len(x.Args) == 0 || len(x.Assigns) > 0 {
				break
			}
			words := []said{}
			for _, a := range x.Args {
				v, known := literal(a)
				words = append(words, said{"", v, known})
			}
			if slices.Contains([]string{"alias", "eval", "source", ".", "enable", "hash"}, words[0].value) {
				ok = false
			}
			for _, i := range which(words) {
				take(x.Args[i])
			}
		}
		return ok
	})
	if !ok {
		return command
	}
	slices.SortFunc(cut, func(a, b span) int { return b.from - a.from })
	for _, c := range cut {
		if c.from > c.to || c.to > len(command) {
			return command
		}
		command = command[:c.from] + "x" + command[c.to:]
	}
	return command
}
