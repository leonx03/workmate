package main

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// name makes the full name of a made-up commit or tree.
func name(c string) string { return strings.Repeat(c, 40) }

func TestOnlyTheSameFilesWereGreen(t *testing.T) {
	const runs, left = "actions/workflows/build.yml/runs", "actions/runs/7/artifacts"
	// On main is a, the merge of the head b into c. The pull request tested d, the merge of
	// the same head into an older main, e. Both have the files f.
	good := map[string]string{
		"git/commits/" + name("a"): `{"sha": "` + name("a") + `", "tree": {"sha": "` + name("f") + `"}, "parents": [{"sha": "` + name("c") + `"}, {"sha": "` + name("b") + `"}]}`,
		"git/commits/" + name("d"): `{"sha": "` + name("d") + `", "tree": {"sha": "` + name("f") + `"}, "parents": [{"sha": "` + name("e") + `"}, {"sha": "` + name("b") + `"}]}`,
		runs: `{"workflow_runs": [{"id": 7, "event": "pull_request", "status": "completed", "conclusion": "success", "path": ".github/workflows/build.yml",
			"head_sha": "` + name("b") + `", "head_repository": {"full_name": "example/workmate"}}]}`,
		left: `{"artifacts": [{"name": "look"}, {"name": "tested-` + name("d") + `"}]}`,
	}
	for _, x := range []struct{ what, path, old, new string }{
		{"the same files", "", "", ""},
		{"other files on main", "git/commits/" + name("a"), name("f"), name("1")},
		{"other files were tested", "git/commits/" + name("d"), name("f"), name("1")},
		{"no files", "git/commits/" + name("a"), name("f"), ""},
		{"a push without a pull request", "git/commits/" + name("a"), `, {"sha": "` + name("b") + `"}`, ""},
		{"a merge of three", "git/commits/" + name("a"), `"}]`, `"}, {"sha": "` + name("2") + `"}]`},
		{"the merge of another head", "git/commits/" + name("d"), name("b"), name("2")},
		{"another commit than asked", "git/commits/" + name("d"), `{"sha": "` + name("d"), `{"sha": "` + name("2")},
		{"no run", runs, `"id": 7`, `"id": 8`},
		{"a run that failed", runs, `"conclusion": "success"`, `"conclusion": "failure"`},
		{"a run at work", runs, `"completed"`, `"in_progress"`},
		{"not for a pull request", runs, `"pull_request"`, `"push"`},
		{"another workflow", runs, "build.yml", "other.yml"},
		{"another repository", runs, "example/workmate", "stranger/workmate"},
		{"a run of another head", runs, name("b"), name("2")},
		{"it left nothing", left, "tested-", "other-"},
		{"it left no commit", left, "tested-" + name("d"), "tested-../" + name("d")},
		{"no answer about main", "git/commits/" + name("a"), "", "-"},
		{"no answer about the runs", runs, "", "-"},
		{"no answer about what it left", left, "", "-"},
		{"no answer about what it tested", "git/commits/" + name("d"), "", "-"},
	} {
		run, err := green("example/workmate", name("a"), func(path string, answer any) error {
			path, _, _ = strings.Cut(path, "?")
			text, ok := good[path]
			if path == x.path {
				if x.new == "-" {
					ok = false
				} else if !strings.Contains(text, x.old) {
					t.Fatalf("%s: there is no %q", x.what, x.old)
				}
				text = strings.ReplaceAll(text, x.old, x.new)
			}
			if !ok {
				return errors.New("no answer")
			}
			return json.Unmarshal([]byte(text), answer)
		})
		if same := x.path == ""; same != (run == 7) || same != (err == nil) || !same && run != 0 {
			t.Errorf("%s: got %d, %v", x.what, run, err)
		}
	}
}

// Linux and windows are what people and Workmate look at. Each job is a part of one of them,
// and only on main, for files that were green already, may a part be left out.
func TestGreenOnlyIfAllPartsAre(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	head, text, _ := strings.Cut(strings.ReplaceAll(string(b), "\r", ""), "\njobs:\n")
	if want := "\nconcurrency:\n  group: build-${{ github.event.pull_request.number || github.run_id }}\n  cancel-in-progress: ${{ github.event.action == 'synchronize' }}\n"; !strings.Contains(head, want) {
		t.Errorf("a run on main could be stopped by another one, without\n%s", want)
	}
	jobs, last := map[string]string{}, ""
	for line := range strings.Lines(text) {
		if m := regexp.MustCompile(`^  ([a-z-]+):\n$`).FindStringSubmatch(line); m != nil {
			last = m[1]
		}
		jobs[last] += line
	}
	const all = "needs.green.outputs.run == ''"
	seen := []string{"green"}
	for _, system := range []string{"linux", "windows"} {
		seen = append(seen, system)
		job := jobs[system]
		needs := regexp.MustCompile(`\n    needs: \[green, (.*)\]\n    if: always\(\)\n`).FindStringSubmatch(job)
		if needs == nil {
			t.Fatalf("%s does not always run after its parts:\n%s", system, job)
		}
		parts := strings.Split(needs[1], ", ")
		var results, whole, known []string
		for _, part := range parts {
			seen, results, whole = append(seen, part), append(results, "${{ needs."+part+".result }}"), append(whole, "success")
			if part == system+"-build" {
				known = append(known, "success")
				if strings.Contains(jobs[part], "\n    if: ${{ !cancelled() }}\n") == false {
					t.Errorf("%s does not always run, and people take the programs from main", part)
				}
				continue
			}
			known = append(known, "skipped")
			if part != "linux-release" && !strings.Contains(jobs[part], "\n    needs: green\n    if: ${{ !cancelled() && "+all+" }}\n") {
				t.Errorf("%s is left out by another rule than the others", part)
			}
		}
		want := `      - run: test "` + strings.Join(results, " ") + `" = "${{ ` + all + ` && '` + strings.Join(whole, " ") + `' || '` + strings.Join(known, " ") + `' }}"` + "\n"
		if !strings.Contains(job, want) {
			t.Errorf("%s has to look at each part, with\n%s", system, want)
		}
	}
	for name := range jobs {
		if !slices.Contains(seen, name) {
			t.Errorf("%s is no part of linux or windows, so nobody sees it fail", name)
		}
	}
	if !strings.Contains(jobs["green"], "\n    if: github.event_name == 'push'\n") {
		t.Error("something else than a push to main can leave out checks")
	}
}
