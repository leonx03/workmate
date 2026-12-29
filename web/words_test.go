package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// allowed is where "private" may stand in what the server, the app and the page say, and why.
// None of them calls a session private.
var allowed = []struct{ file, text, why string }{
	{"internal/wire/wire.go", "Private file", "the code of a question, which older apps, older servers and kept conversations use"},
	{"internal/wire/wire.go", "private-", "the made-up name of a file, which older apps and servers compare"},
	{"internal/wire/wire.go", "a file from a private session, ", "the old words, only to know them again in kept conversations and from older apps"},
	{"internal/wire/wire.go", "This file comes from a private session with an own model.", "the same"},
	{"internal/wire/wire.go", "This file comes from a private session", "the same"},
	{"internal/wire/wire.go", "This session is private, and ", "the same"},
	{"internal/wire/wire.go", "This comes from a private session.", "the same"},
	{"internal/wire/wire.go", " (private), in ", "the same"},
	{"internal/app/publish.go", " exists already, and is private. Nothing was sent.", "a repository at GitHub"},
	{"internal/app/publish.go", "private", "a repository at GitHub"},
	{"internal/app/tries.go", "private", "a folder with that name"},
	{"internal/github/create.go", "private", "a repository at GitHub"},
	{"internal/github/create.go", " is private, so nothing is sent", "a repository at GitHub"},
	{"internal/app/privatemodels.go", "a person did not switch this model on for private work, or it changed since then", "the setting which local models may work privately, which is about no session of now"},
	{"internal/app/privatemodels.go", "GET /app/accounts/{id}/private", "the same"},
	{"internal/app/privatemodels.go", "POST /app/accounts/{id}/private", "the same"},
	{"internal/sift/sift.go", "private key", "a key"},
	{"internal/sift/sift.go", "PRIVATE", "a key"},
	{"internal/box/box.go", "-private-", "the name of the sandbox and volumes of a private thread, which is no session"},
	{"internal/box/vpn.go", "privatekey", "a key in the file of a VPN"},
	{"web/index.html", "w.get.public ? 'public' : 'private'", "a repository at GitHub"},
	{"web/index.html", "r.private ? 'private' : 'public'", "a repository at GitHub"},
	{"web/index.html", "[[false, 'Private'], [true, 'Public']]", "a repository at GitHub"},
	{"web/index.html", "So this is shielded and not private.", "the sign-in of a vault"},
	{"web/index.html", "e.tool === 'Private file'", "the code of that question"},
	{"web/index.html", "/^(Private file|", "the same"},
	{"web/index.html", "Local models that may work privately", "the setting which local models may work privately, which is about no session of now"},
	{"web/index.html", "this version has no private threads", "the same"},
	{"web/index.html", "All that a private thread says would go there.", "the same"},
	{"web/index.html", "It may not work privately now: ", "the same"},
	{"web/index.html", "' may work privately'", "the same"},
	{"web/index.html", "work privately?`", "the same"},
	{"web/index.html", "/private`", "the address of that setting in the app"},
}

var (
	promise = regexp.MustCompile(`(?i)private`)
	ownOne  = regexp.MustCompile(`(?i)\b(an|your|with|for|the|of|each) own models?\b|\bmodels? of your own\b|^own models?\b`)
	// The names of fields and of one constant in the page.
	named = regexp.MustCompile(`\.private\b|\bprivate:|\bPRIVATE\b`)
)

// A session on a local model is an ordinary session, of which an outside model hears less.
// Calling it private promises more than that.
func TestNoSessionIsCalledPrivate(t *testing.T) {
	used := make([]bool, len(allowed))
	look := func(file, where, text string, all bool) {
		for i, x := range allowed {
			if x.file == file && (all && text == x.text || !all && strings.Contains(text, x.text)) {
				used[i], text = true, strings.ReplaceAll(text, x.text, "")
			}
		}
		if ownOne.MatchString(text) {
			t.Errorf("%s says own model, and not local model: %q", where, text)
		}
		if !all {
			text = named.ReplaceAllString(text, "")
		}
		if promise.MatchString(text) {
			t.Errorf("%s says private: %q", where, strings.TrimSpace(text))
		}
	}
	files := 0
	for _, dir := range []string{"../internal", "../cmd"} {
		if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files++
			set := token.NewFileSet()
			code, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(code, func(n ast.Node) bool {
				if f, is := n.(*ast.Field); is {
					f.Tag = nil // the name of a field, and nobody reads that
				}
				if x, is := n.(*ast.BasicLit); is && x.Kind == token.STRING {
					if text, err := strconv.Unquote(x.Value); err == nil {
						look(strings.TrimPrefix(filepath.ToSlash(path), "../"), set.Position(x.Pos()).String(), text, true)
					}
				}
				return true
			})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Fatalf("only %d files were looked at", files)
	}
	for _, name := range []string{"index.html", "worker.js"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			line, _, _ = strings.Cut(line, " // ")
			look("web/"+name, name+":"+strconv.Itoa(i+1), line, false)
		}
	}
	for i, x := range allowed {
		if !used[i] {
			t.Errorf("%s does not say %q any more, so take it off the list", x.file, x.text)
		}
	}
}
