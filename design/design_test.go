// Package design holds the brandbook. This only keeps its values the same as
// those of the page.
package design

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

func TestBrandbook(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("no Node, so nothing was checked")
		}
		t.Skip("no Node here; the build checks it")
	}
	// Go keeps the result of a test until a file changes that the test itself
	// opened. What Node opens it does not see, so open those here too.
	tokens, err := os.ReadFile("tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"README.md", "brandbook.html", "check.mjs", "presets/card.html"}
	for _, m := range regexp.MustCompile(`/\* from (\S+)`).FindAllSubmatch(tokens, -1) {
		files = append(files, "../"+string(m[1]))
	}
	for _, f := range files {
		if _, err := os.ReadFile(f); err != nil {
			t.Error(err)
		}
	}
	check, err := filepath.Abs("check.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, check).CombinedOutput(); err != nil {
		t.Fatalf("the brandbook and the page are not the same any more:\n%s", out)
	}
}
