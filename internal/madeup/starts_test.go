package madeup

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// tools are programs of the system, or that a person installed for this work. Only these
// start by their name alone. What this repository has or makes starts by its full path:
// else the system looks for that name in other folders too, and can find a program of
// somebody else there.
var tools = strings.Fields(`bash cmd docker gh git git-crypt go icacls jq net netsh netstat node notepad pgrep ping
	pkill powershell ps pwsh sh ss taskkill wsl claude`)

// inCmd are the words of cmd.exe itself that are used here.
var inCmd = []string{"mklink", "start", "echo"}

// byName are the places that start one of ours by its name on purpose.
var byName = map[string]string{
	// Whether the name that the install gives to Windows works. It runs only on a computer
	// that is thrown away, where nothing else has that name.
	"cmd/workmate/install_real_windows_test.go": "workmate",
}

var (
	scriptFile = regexp.MustCompile(`(?i)^[^\s/@=-][^\s@=]*\.(sh|cmd|bat|ps1|py|[cm]?js|exe|com)$`)
	full       = regexp.MustCompile(`^(/|[A-Za-z]:[\\/]|\\\\)`)
)

func isTool(name string) bool {
	return slices.Contains(tools, strings.TrimSuffix(strings.ToLower(name), ".exe"))
}

// bareStarts names what a file in Go starts without a full path, as far as the source says it.
func bareStarts(name string, src any) (found []string, err error) {
	files := token.NewFileSet()
	f, err := parser.ParseFile(files, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	as := ""
	for _, i := range f.Imports {
		if i.Path.Value == `"os/exec"` {
			if as = "exec"; i.Name != nil {
				as = i.Name.Name
			}
		}
	}
	if as == "" {
		return nil, nil
	}
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		from := 0
		switch calls(c.Fun) {
		case as + ".CommandContext":
			from = 1
		case as + ".Command", as + ".LookPath":
		default:
			return true
		}
		if len(c.Args) <= from {
			return true
		}
		wrong := func(what string) {
			found = append(found, fmt.Sprintf("%v: %s", files.Position(c.Pos()), what))
		}
		words := written(c.Args[from:])
		program, known := "", false
		if len(words) > 0 && words[0].first {
			program, known = words[0].text, true
			if !full.MatchString(program) && !isTool(program) {
				wrong(program)
			}
			words = words[1:]
		} else if x, ok := c.Args[from].(*ast.IndexExpr); ok && calls(x.X) == "os.Args" {
			wrong("os.Args[0]")
		}
		shell := known && strings.TrimSuffix(strings.ToLower(path.Base(program)), ".exe") == "cmd"
		next := false // the next word is what cmd.exe starts
		for _, w := range words {
			switch {
			case shell && next && w.text != "" && !strings.HasPrefix(w.text, "/"):
				one, _, _ := strings.Cut(w.text, " ")
				if next = one == "start"; !slices.Contains(inCmd, one) && !full.MatchString(one) && !isTool(one) {
					wrong(one)
				}
				continue
			case shell && strings.EqualFold(w.text, "/c"):
				next = true
				continue
			}
			for _, one := range strings.FieldsFunc(w.text, func(r rune) bool { return strings.ContainsRune(" \t\r\n\"'`;|&()<>", r) }) {
				if scriptFile.MatchString(one) && !full.MatchString(one) && !isTool(one) {
					wrong(one)
				}
			}
		}
		return true
	})
	return found, nil
}

// calls gives the name of what is called, such as exec.Command.
func calls(x ast.Expr) string {
	if s, ok := x.(*ast.SelectorExpr); ok {
		if p, ok := s.X.(*ast.Ident); ok {
			return p.Name + "." + s.Sel.Name
		}
	}
	return ""
}

type word struct {
	text  string
	first bool // it is the first argument
}

// written gives the words that stand in the source as they are, also in a list, in
// append(list, more...) and in a path of such words alone.
func written(args []ast.Expr) (out []word) {
	for i, x := range args {
		switch x := x.(type) {
		case *ast.BasicLit:
			if s, err := strconv.Unquote(x.Value); err == nil && x.Kind == token.STRING {
				out = append(out, word{s, i == 0})
			}
		case *ast.BinaryExpr:
			if s := written([]ast.Expr{x.X}); len(s) > 0 && strings.ContainsAny(s[0].text, " \t") { // a command, and more behind it
				out = append(out, word{s[0].text, i == 0})
			}
		case *ast.CompositeLit:
			for _, w := range written(x.Elts) {
				out = append(out, word{w.text, false})
			}
		case *ast.CallExpr:
			all := written(x.Args)
			switch name, _ := x.Fun.(*ast.Ident); {
			case name != nil && name.Name == "append":
				for _, w := range all {
					out = append(out, word{w.text, false})
				}
			case (calls(x.Fun) == "filepath.Join" || calls(x.Fun) == "path.Join") && len(all) == len(x.Args):
				var parts []string
				for _, w := range all {
					parts = append(parts, w.text)
				}
				out = append(out, word{path.Join(parts...), i == 0})
			}
		}
	}
	return out
}

// bareLines names what a script, a workflow or a text for people starts by its name alone. A
// path from the top of the repository, such as check/build.sh, is fine there: with a folder in
// it, nobody looks for it elsewhere.
func bareLines(text string, programs []string) (found []string) {
	runs := regexp.MustCompile(`(?im)(?:^|[\s"'` + "`" + `=(;&|])(?:sh|bash|node|call|start|start-process|/c|-file|-filepath|\.|&)\s+["']?([\w.-]+\.(?:sh|cmd|bat|ps1|py|[cm]?js|exe|com))(?:["'\s` + "`" + `;)]|$)`)
	ours := regexp.MustCompile(`(?m)(?:^\s*(?:- )?(?:run: )?|[;&|(] *)(?:(?:exec|sudo|then|do) +)*((?:` + strings.Join(programs, "|") + `)(?:\.exe)?) +-`)
	for _, re := range []*regexp.Regexp{runs, ours} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if one := text[m[2]:m[3]]; !isTool(one) {
				found = append(found, fmt.Sprintf("line %d: %s", 1+strings.Count(text[:m[2]], "\n"), one))
			}
		}
	}
	return found
}

func TestWhatIsOursStartsByItsPath(t *testing.T) {
	const root = "../.."
	var programs []string
	all, err := os.ReadDir(root + "/cmd")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		programs = append(programs, regexp.QuoteMeta(d.Name()))
	}
	source, texts, known := 0, 0, map[string]bool{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && d.Name() != ".github" && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "wails") {
				return filepath.SkipDir
			}
			return nil
		}
		at, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		at = filepath.ToSlash(at)
		var found []string
		switch ext := filepath.Ext(p); {
		case ext == ".go":
			source++
			if found, err = bareStarts(p, nil); err != nil {
				return err
			}
		case slices.Contains([]string{".sh", ".yml", ".yaml", ".md", ".cmd", ".bat", ".ps1"}, ext) || strings.HasSuffix(p, "Dockerfile"):
			texts++
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			found = bareLines(string(b), programs)
		}
		for _, x := range found {
			if name := byName[at]; name != "" && strings.HasSuffix(x, ": "+name) {
				known[at] = true
				continue
			}
			t.Errorf("%s: %s starts by its name alone, so another program with that name can start. Give it its full path, and a program itself os.Executable()", at, x)
		}
		return nil
	})
	if err != nil || source < 50 || texts < 8 {
		t.Fatal(source, texts, err)
	}
	for at := range byName {
		if !known[at] {
			t.Errorf("%s starts nothing by its name any more, so take it out of byName", at)
		}
	}
}

func TestFindsWhatStartsByItsName(t *testing.T) {
	for _, x := range []struct {
		body  string
		found int
	}{
		{`exec.Command("back.cmd")`, 1},
		{`exec.Command("workmate-update", "-app", app)`, 1},
		{`exec.CommandContext(ctx, "renew.cmd")`, 1},
		{`exec.LookPath("workmate")`, 1},
		{`exec.Command("cmd", "/c", "back.cmd")`, 1},
		{`exec.Command("cmd", "/c", "back")`, 1},
		{`exec.Command("cmd", "/d", "/c", "start", "", "workmate")`, 1},
		{`exec.Command("sh", "go.sh", what)`, 1},
		{`exec.Command("sh", "check/build.sh")`, 1},
		{`exec.Command("sh", "-c", "exec sh back.sh")`, 1},
		{`exec.Command("sh", filepath.Join("check", "build.sh"))`, 1},
		{`exec.Command("node", append([]string{"alone.js"}, args...)...)`, 1},
		{`exec.Command("powershell", "-File", "start.ps1")`, 1},
		{`exec.Command(os.Args[0], "-test.run", "^TestX$")`, 1},

		{`exec.Command("git", "-c", "user.email=me@example.com", "status")`, 0},
		{`exec.Command("powershell.exe", "-Command", command)`, 0},
		{`exec.Command("cmd", "/c", "mklink", "/J", link, to)`, 0},
		{`exec.Command("cmd", "/c", "C:\\made\\back.cmd")`, 0},
		{`exec.Command("/bin/sh", "-c", command)`, 0},
		{`exec.Command("sh", script, "windows")`, 0},
		{`exec.Command("go", "build", "-o", to, "../../cmd/workmate-holder")`, 0},
		{`exec.Command(filepath.Join(dir, "back.cmd"))`, 0},
		{`exec.Command(program, "x")`, 0},
	} {
		src := "package x\nimport (\"os\"; \"os/exec\"; \"path/filepath\")\nfunc f() { " + x.body + " }"
		if found, err := bareStarts("x.go", src); err != nil || len(found) != x.found {
			t.Errorf("%s: %q %v", x.body, found, err)
		}
	}
	for text, want := range map[string]int{
		`-back "cmd /c back.cmd"`:                  1,
		`-back "sh back.sh"`:                       1,
		"        run: sh build.sh windows\n":       1,
		"      - run: node look.js --part 1\n":     1,
		"  Start-Process workmate.exe -PassThru\n": 1,
		"& back.cmd":                                              1,
		"workmate-update -app x\n":                                1,
		"  run: workmate -x\n":                                    1,
		`-back "cmd /c C:\New\back.cmd"`:                          0,
		"        run: sh check/build.sh windows\n":                0,
		"  Start-Process bin\\workmate.exe -PassThru\n":           0,
		"C:\\New\\workmate-update.exe -app x\n":                   0,
		"docker compose exec -T server workmate-server approve\n": 0,
		"a file `back.cmd` on Windows, or `back.sh` on Linux":     0,
	} {
		if found := bareLines(text, []string{"workmate", "workmate-update", "workmate-server"}); len(found) != want {
			t.Errorf("%s: %q", text, found)
		}
	}
}
