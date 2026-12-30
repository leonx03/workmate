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
	"unicode"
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
	{"internal/agent/state.go", "a private thread is not handed on", "a private thread, which is no session and that nobody can start yet"},
	{"internal/app/privateends.go", "private.json", "the file with the IDs of those"},
	{"internal/app/privateends.go", "-private-", "the name of its step in an update"},
	{"internal/app/privateends.go", "the server of Workmate is away, or is older and cannot have a private thread", "a private thread"},
	{"internal/app/privateends.go", "this computer cannot write down that there is a private thread; make room on the disk", "the same"},
	{"internal/app/privateends.go", "/api/app/private", "the address of the requests about those"},
	{"internal/app/privateends.go", "/api/app/private/", "the same"},
	{"internal/server/private.go", "private", "the folder of those"},
	{"internal/server/private.go", "private.json", "the file with their IDs"},
	{"internal/server/private.go", "Workmate on that computer is off or older, and cannot have a private thread", "a private thread"},
	{"internal/server/private.go", "a person did not switch this model on for private work", "the setting which local models may work privately"},
	{"internal/server/server.go", "private", "the field that says that this server knows private threads"},
	{"internal/server/server.go", "POST /api/app/private/steps", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/over", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/here", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/uses", "a request about those"},
	{"internal/store/private.go", "a private thread is only written out by PrivateJSON", "a private thread"},
	{"internal/store/privatebook.go", "the list of private threads is damaged", "the same"},
	{"internal/wire/wire.go", "look private", "the command after which an app asks which private threads are over"},
	{"internal/wire/wire.go", "-private", "the name of the step of an update that waits for one"},
	{"internal/wire/wire.go", "finish a private thread. The update waits until that rests, or a person stops it", "a private thread"},
	{"internal/app/privateorders.go", "ask_private", "the tool that asks for a private thread, which no agent gets yet"},
	{"internal/app/privateorders.go", "Asks for a private task: something with files of the user that you may not see, such as sorting letters. It goes to a thread of its own, on a local model and in a closed sandbox without internet. The user chooses the files and the model, and says whether it starts. You lay down the questions and their choices beforehand, and at the end you get for each file only which of those choices it took. You never get a file, its name or what that thread said. do ask: with task and questions. do stop: you do not need it any more. You get a message when it is at work and when it ended, so end your turn instead of waiting.", "the same"},
	{"internal/app/privateorders.go", "private threads on this computer: %d. Once agents may work directly here, those are only shielded: such an agent could read what is in them. Delete them first, or confirm that in the Workmate window on this computer", "private threads"},
	{"internal/app/privateorders.go", "private threads on this computer in which a local model chose a key, and that are not cleared up yet: %d. Once agents may work directly here, what is left of those is only shielded: such an agent could read it. Start Docker and wait until it is gone, or confirm that in the Workmate window on this computer", "private threads, in which a local model chose a key"},
	{"internal/app/privateorders.go", "GET /app/privates", "a request about those"},
	{"internal/app/privateorders.go", "POST /app/privates", "a request about those"},
	{"internal/app/privateorders.go", "GET /app/privates/shielded", "a request about those"},
	{"internal/app/privateorders.go", "POST /app/privates/shielded", "a request about those"},
	{"internal/app/privateorders.go", "POST /app/privates/file", "a request about those"},
	{"internal/app/privateorders.go", "POST /app/privates/clear", "a request about those"},
	{"internal/app/privateorders.go", "Choose a file for the private thread", "a private thread"},
	{"internal/app/privateorders.go", "POST /app/privates/place", "a request about those"},
	{"internal/app/privateout.go", "private-out", "the file that says where git has commits of one that are not in a project yet"},
	{"internal/app/privateout.go", "something is being taken out of a private thread just now; try it again in a moment", "a private thread"},
	{"internal/app/privateout.go", "Take a copy out of the private thread", "a private thread"},
	{"internal/app/window.go", "privates", "the field that says whether one can start"},
	{"internal/app/window.go", "privatesLeft", "the field with how many are left after a computer was removed"},
	{"internal/app/privateorders.go", "/api/privates", "a request about those"},
	{"internal/app/privateorders.go", "the window asks its own computer: /app/privates", "a request about those"},
	{"internal/app/privateorders.go", "/api/app/private/", "a request about those"},
	{"internal/app/keyhelp.go", "its private thread ended", "a private thread, in which a local model chooses a key"},
	{"internal/app/keyhelp.go", "its private thread did not start; look whether Docker runs on that computer", "the same"},
	{"internal/app/keyhelp.go", "the server of Workmate made no private thread for it", "the same"},
	{"internal/app/keyhelp.go", "it may not work privately any more, so Workmate stopped this", "the setting which local models may work privately"},
	{"internal/app/keyhelp.go", "whether that is private or shielded changed since you looked; look at it again", "what a private thread is called on that computer"},
	{"internal/app/keyhelp.go", "a local model chooses a key in a private thread on this computer now, or that thread is being cleared up. It would only be shielded once agents may work directly here. Wait until it is done, or choose the key yourself", "a private thread, in which a local model chooses a key"},
	{"internal/server/privateasks.go", "event: privates\ndata: 0\n\n", "the sign that there is news of those"},
	{"internal/server/privateasks.go", "The private task that you asked for: ", "what the thread that asked for one hears"},
	{"internal/server/server.go", "POST /api/app/private/state", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/answer", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/look", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/out", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/word", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/site", "a request about those"},
	{"internal/server/server.go", "POST /api/app/private/key", "a request about those"},
	{"internal/server/server.go", "GET /api/privates", "a request about those"},
	{"internal/server/server.go", "POST /api/privates", "a request about those"},
	{"internal/server/server.go", "privates", "the field that says whether one can start"},
	{"internal/wire/wire.go", "ask private", "the word with which a thread asks for one"},
	{"internal/wire/wire.go", "stop private", "the word with which it stops that"},
	{"internal/wire/wire.go", "private", "what a private thread is called if no agent works directly on its computer"},
	{"internal/wire/wire.go", "do private", "the command with what a person wants of one"},
	{"internal/box/vpn.go", "privatekey", "a key in the file of a VPN"},
	{"web/index.html", "w.get.public ? 'public' : 'private'", "a repository at GitHub"},
	{"web/index.html", "r.private ? 'private' : 'public'", "a repository at GitHub"},
	{"web/index.html", "[[false, 'Private'], [true, 'Public']]", "a repository at GitHub"},
	{"web/index.html", "So this is shielded and not private.", "the sign-in of a vault"},
	{"web/index.html", "e.tool === 'Private file'", "the code of that question"},
	{"web/index.html", "/^(Private file|", "the same"},
	{"web/index.html", "'private threads on this computer'", "how that text about those begins"},
	{"web/index.html", "'/app/privates/shielded'", "a request about those"},
	{"web/index.html", "Local models that may work privately", "the setting which local models may work privately, which is about no session of now"},
	{"web/index.html", "All that a private thread says would go there.", "the same"},
	{"web/index.html", "It may not work privately now: ", "the same"},
	{"web/index.html", "' may work privately'", "the same"},
	{"web/index.html", "work privately?`", "the same"},
	{"web/index.html", "/private`", "the address of that setting in the app"},
	{"web/index.html", "word === 'private'", "what a private thread is called on that computer, and why"},
	{"web/index.html", "'Private: ' : 'Shielded, not private: '", "the same"},
	{"web/index.html", "looks at the names and dates of the keys in a private thread.", "a private thread, in which a local model chooses a key"},
	{"web/index.html", "'private key'", "what the check on the way out finds"},
	{"web/index.html", "for private keys, tokens", "the same"},
	{"web/index.html", "knows private keys, tokens", "the same"},
	{"web/index.html", "No local model may work privately", "the setting which local models may work privately, which is about no session of now"},
	{"web/index.html", "'/app/privates'", "the address of private threads in the app and at the server"},
	{"web/index.html", "/app/privates/", "the same"},
	{"web/index.html", "'/api/privates'", "the same"},
	{"web/index.html", "'privates'", "the address of their list in the page"},
	{"web/index.html", "/^p(rivates$", "the same"},
	{"web/index.html", "privates() {", "the sign that there is news of those"},
	{"web/index.html", "app?.privates", "the field that says whether one can start, and how many are left"},
	{"web/index.html", "me.privates", "the same"},
	{"web/index.html", "app.privatesLeft", "the same"},
	{"web/index.html", "private thread", "a private thread, which is no session"},
	{"web/index.html", "Private thread", "the same"},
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

// Each character without width shows by its number, so that no two names look the same.
func TestWhatNobodySeesShows(t *testing.T) {
	b, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const ODD = /(\[[^\]]+\])\|`).FindSubmatch(b)
	if m == nil {
		t.Fatal("the page has no list of them")
	}
	odd := regexp.MustCompile(regexp.MustCompile(`\\u([0-9a-f]{4})`).ReplaceAllString(string(m[1]), `\x{$1}`))
	for r := rune(0x80); r < 0x10000; r++ {
		if unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) && !odd.MatchString(string(r)) {
			t.Errorf("%U does not show", r)
		}
	}
}
