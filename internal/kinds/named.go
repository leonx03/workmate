package kinds

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// The paths that stand in a command: in full, from the home folder, or from
// where the command is at that point. This is for a folder with a rule of its
// own. A command can hide a path, and a program can open files that nobody
// named, so it is no wall.

var (
	// quotedPath and plainPath are what can be a path with a slash in it.
	quotedPath = regexp.MustCompile(`"[^"\n]*[/\\][^"\n]*"|'[^'\n]*[/\\][^'\n]*'`)
	plainPath  = regexp.MustCompile(`(?:\b[A-Za-z]:[/\\])?[^\s"'=:;,|&<>(){}` + "`" + `]*[/\\][^\s"':;,|&<>(){}` + "`" + `]*`)
	home       = regexp.MustCompile(`(?i)\$\{?HOME\b\}?|\$env:USERPROFILE\b|%USERPROFILE%`)
	joined     = regexp.MustCompile(`^--?[\w-]+=(.+)$`)

	// unknown is something that the shell fills in. Any other $ is part of a name.
	unknown = regexp.MustCompile(`\$[\w{(?@*#!$-]`)

	// texts are the options of git and gh that a text comes after.
	texts = regexp.MustCompile(`^(?:-[a-zA-Z]*m|--message|--title|-t|--body|-b|--notes|-n|--subject)$`)
	// words of these are names of their own, if there is no slash in them.
	namers = slices.Concat(runsOf, targets, strings.Fields("gh docker podman"))
)

// manyNamed is how many paths of a command are looked at.
const manyNamed = 2000

// Named gives the paths that a command names. What it only says, such as the
// message of a commit or a text to look for, is none.
func Named(command string, w Where) (paths []string) {
	w.Inside = nil
	at, seen := &reader{Where: w}, map[string]bool{}
	add := func(dir, p string) {
		if rest, ok := strings.CutPrefix(p, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') && w.Home != "" {
			dir, p = w.Home, "."+rest
		}
		if p == "" || len(p) > 4096 || len(paths) >= manyNamed || web(p) || unknown.MatchString(p) || strings.ContainsAny(p, "\n\x00") {
			return
		}
		if full := at.full(dir, p); !seen[full] && filepath.IsAbs(full) && !unknown.MatchString(full) {
			seen[full] = true
			paths = append(paths, full)
		}
	}
	left := home.ReplaceAllLiteralString(Unsaid(command, w), w.Home)
	for _, p := range out(command, w).all {
		words, said := p.unsaid()
		for _, s := range said {
			if len(s) > 1 {
				left = strings.ReplaceAll(left, s, " ")
			}
		}
		_, _, dir := p.git()
		add(p.dir, ".")
		add(dir, ".")
		for i, a := range words {
			if m := joined.FindStringSubmatch(a); m != nil {
				a = m[1]
			} else if len(a) > 2 && a[0] == '-' && a[1] != '-' && strings.ContainsAny(a, `/\`) { // as in -C../x
				a = a[2:]
			}
			if !strings.ContainsAny(a, `/\`) && (i == 0 || p.name() == "git" && i == 1 || strings.HasPrefix(a, "-") || slices.Contains(namers, p.name())) {
				continue
			}
			add(dir, a)
		}
	}
	for _, p := range quotedPath.FindAllString(left, manyNamed) {
		add(w.Dir, p[1:len(p)-1])
	}
	for _, i := range plainPath.FindAllStringIndex(left, manyNamed) {
		if ofSite(left, i[0]) {
			continue
		}
		p := left[i[0]:i[1]]
		if runtime.GOOS != "windows" && len(p) > 2 && p[1] == ':' { // no name of a disk
			p = p[2:]
		}
		add(w.Dir, p)
	}
	return paths
}

// unsaid gives the words of a program without the texts that it only says, and
// those texts.
func (p program) unsaid() (words, said []string) {
	name := p.name()
	switch name {
	case "echo", "printf", "write-host", "write-output":
		return p.words[:1], p.words[1:]
	case "grep", "rg", "egrep", "fgrep", "select-string", "sls":
		for i, a := range p.words {
			if i > 0 && (p.words[i-1] == "-e" || !strings.HasPrefix(a, "-") && !slices.Contains(p.words, "-e") && !slices.Contains(p.words, "-f")) {
				return slices.Concat(p.words[:i], p.words[i+1:]), []string{a}
			}
		}
	case "git", "gh":
		for i, a := range p.words {
			if i > 1 && texts.MatchString(p.words[i-1]) {
				said = append(said, a)
			} else {
				words = append(words, a)
			}
		}
		return words, said
	}
	return p.words, nil
}
