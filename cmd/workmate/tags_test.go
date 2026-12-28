package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The file tags is the only list of what the app is built with and without. The build
// that the checks give to people, the build by hand in the README and all tests at GitHub
// have to use it. A test that runs there also looks at what it was really built with, see
// madeup.SameTags.
func TestOneListOfTags(t *testing.T) {
	const use = `$(cat cmd/workmate/tags)"`
	app := regexp.MustCompile("(?m)(CGO_ENABLED=0;? )?go build ([^`\n]*) \\./cmd/workmate(?:$|[\\s`])")
	out := regexp.MustCompile(` -o \S+`)
	builds := map[string][]string{}
	for _, name := range []string{".github/workflows/build.yml", "README.md"} {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range app.FindAllStringSubmatch(string(b), -1) {
			if !strings.Contains(m[2], `-tags "`+use) {
				t.Errorf("%s builds the app with a list of its own: %s", name, m[0])
			}
			builds[name] = append(builds[name], fmt.Sprintf("without C: %v, %s", m[1] != "", out.ReplaceAllString(" "+m[2], "")))
		}
		slices.Sort(builds[name])
		for line := range strings.Lines(string(b)) {
			if name != "README.md" && strings.Contains(line, "go test ") && !strings.Contains(line, use) {
				t.Errorf("%s tests something else than the app that people get: %s", name, strings.TrimSpace(line))
			}
		}
	}
	checks, hand := builds[".github/workflows/build.yml"], builds["README.md"]
	if len(checks) != 2 || !slices.Equal(checks, hand) {
		t.Errorf("the checks build for Windows and Linux with\n%s\nand the README says\n%s", strings.Join(checks, "\n"), strings.Join(hand, "\n"))
	}
}
