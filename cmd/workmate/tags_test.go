package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"tailscale.com/feature/featuretags"
)

// The file tags is the only list of what the app is built with and without. The script
// that builds what people get, for the checks and the releases, the build by hand in the
// README and all tests at GitHub have to use it, but for one: the server has no tags, so its part of the network is
// tested without them too. A test that runs there also looks at what it was really built
// with, see madeup.SameTags.
func TestOneListOfTags(t *testing.T) {
	const use, server = `$(cat cmd/workmate/tags)"`, `WORKMATE_TEST_TAGS= go test -count=1 ./internal/mesh`
	app := regexp.MustCompile("(?m)(CGO_ENABLED=0;? )?go build ([^`\n]*) \\./cmd/workmate(?:$|[\\s`])")
	// Where it goes, the name of a release, the packed page, what only makes the program
	// smaller and, on Windows, Wails without its lookup of methods. An ordinary build does not
	// have these.
	const packs, drops = ` -overlay "$page/overlay.json"`, ` -modfile "$page/go.mod"`
	const small, closer = ` $no_copies`, ` $closer`
	out := regexp.MustCompile(` -o \S+|\$name|` + regexp.QuoteMeta(packs) + `|` + regexp.QuoteMeta(drops) +
		`|` + regexp.QuoteMeta(small) + `|` + regexp.QuoteMeta(closer))
	const script = "check/build.sh"
	builds, without := map[string][]string{}, 0
	for _, name := range []string{".github/workflows/build.yml", ".github/workflows/release.yml", script, "README.md"} {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range app.FindAllStringSubmatch(string(b), -1) {
			if !strings.Contains(m[2], `-tags "`+use) {
				t.Errorf("%s builds the app with a list of its own: %s", name, m[0])
			}
			if name == script && !strings.Contains(" "+m[2], packs) {
				t.Errorf("%s builds an app without the packed page: %s", name, m[0])
			}
			if name == script && !(strings.Contains(m[2], small) && strings.Contains(m[2], closer)) {
				t.Errorf("%s builds an app that is larger than it has to be: %s", name, m[0])
			}
			if name == script && strings.Contains(m[2], "windowsgui") != strings.Contains(" "+m[2], drops) {
				t.Errorf("%s has to leave out the lookup of methods on Windows, and only there: %s", name, m[0])
			}
			builds[name] = append(builds[name], fmt.Sprintf("without C: %v, %s", m[1] != "", out.ReplaceAllString(" "+m[2], "")))
		}
		slices.Sort(builds[name])
		if strings.HasSuffix(name, ".yml") {
			if len(builds[name]) > 0 {
				t.Errorf("%s builds the app without %s: %s", name, script, builds[name])
			}
			for _, system := range []string{"windows", "linux", "image"} {
				if !strings.Contains(string(b), "sh "+script+" "+system+"\n") {
					t.Errorf("%s does not use %s for %s", name, script, system)
				}
			}
		}
		for line := range strings.Lines(string(b)) {
			line = strings.TrimSpace(line)
			switch {
			case name == "README.md" || !strings.Contains(line, "go test ") || strings.Contains(line, use):
			case line == "- run: "+server:
				without++
			default:
				t.Errorf("%s tests something else than the app that people get: %s", name, line)
			}
		}
	}
	checks, hand := builds[script], builds["README.md"]
	if len(checks) != 2 || !slices.Equal(checks, hand) {
		t.Errorf("the checks build for Windows and Linux with\n%s\nand the README says\n%s", strings.Join(checks, "\n"), strings.Join(hand, "\n"))
	}
	if without != 1 {
		t.Errorf("the network of the server is tested %d times as people get it, not once: %s", without, server)
	}
}

// wrong says what is not right in a list. Go itself says nothing of a tag that does not
// exist, and then a part that should be left out is in the app after all.
func wrong(list string) error {
	tags := strings.Split(strings.TrimSpace(list), ",")
	var errs []error
	if !slices.Contains(tags, "production") {
		errs = append(errs, errors.New("production is not in it, so the app is one for who works on it"))
	}
	for _, tag := range tags {
		if tag == "production" {
			continue
		}
		name, omits := strings.CutPrefix(tag, "ts_omit_")
		part := featuretags.FeatureTag(name)
		if _, known := featuretags.Features[part]; !omits || !known || !part.IsOmittable() {
			errs = append(errs, fmt.Errorf("the network library knows no tag %q", tag))
		}
	}
	return errors.Join(errs...)
}

func TestTheTagsExist(t *testing.T) {
	b, err := os.ReadFile("tags")
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong(string(b)); err != nil {
		t.Error(err)
	}
	for _, list := range []string{"", "\n", "ts_omit_serve", "production,ts_omit_serv", "production,omit_serve", "production,ts_omit_",
		"production,ts_omit_cli", "production, ts_omit_serve", "production,ts_omit_serve,", "production ts_omit_serve", "Production,ts_omit_serve"} {
		if wrong(list) == nil {
			t.Errorf("nothing is said of the list %q", list)
		}
	}
}
