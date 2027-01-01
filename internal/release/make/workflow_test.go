package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/release"
	"mvdan.cc/sh/v3/syntax"
)

// ---- What release.yml may not do, whoever changes it ----

const (
	root     = "../../../"
	workflow = root + ".github/workflows/release.yml"
)

var comment = regexp.MustCompile(`(?m)^ *#.*\n`)

func plain(b []byte) string {
	return comment.ReplaceAllString(strings.ReplaceAll(string(b), "\r", ""), "")
}

// step is one step of a job, with the words of each key as they stand there.
type step struct{ name, uses, with, run, text string }

var (
	jobLine = regexp.MustCompile(`^  ([a-z]+):\n$`)
	keyLine = regexp.MustCompile(`^(?:      - |        )([a-z-]+):(?: (.*))?\n$`)
)

// parts gives the jobs of a workflow by name, without comments, and what is before them.
func parts(text string) (head string, order []string, jobs map[string]string) {
	head, rest, _ := strings.Cut(text, "\njobs:\n")
	jobs = map[string]string{}
	for line := range strings.Lines(rest) {
		if m := jobLine.FindStringSubmatch(line); m != nil {
			order = append(order, m[1])
		} else if len(order) > 0 {
			jobs[order[len(order)-1]] += line
		}
	}
	return head, order, jobs
}

// steps gives those of a job. What does not have the form that this file always has is wrong,
// so that nothing is there that this does not see.
func steps(job string) (all []step, wrong []string) {
	_, text, _ := strings.Cut(job, "    steps:\n")
	in := "" // the key whose lines follow
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "      - ") {
			all = append(all, step{})
		}
		if len(all) == 0 {
			return nil, []string{"a step begins with " + line}
		}
		s := &all[len(all)-1]
		s.text += line
		if m := keyLine.FindStringSubmatch(line); m != nil {
			in = m[1]
			switch value := m[2]; in {
			case "name":
				s.name = value
			case "uses":
				s.uses = value
			case "with":
				s.with = value
			case "run":
				if value != "|" {
					s.run = value + "\n"
				}
			case "id", "if", "env", "shell":
			default:
				wrong = append(wrong, "a step has the key "+in)
			}
			continue
		}
		more, ok := strings.CutPrefix(line, "          ")
		if in == "run" && (ok || line == "\n") {
			s.run += more
		} else if in != "env" || !ok {
			wrong = append(wrong, "nobody knows what this line is: "+line)
		}
	}
	return all, wrong
}

// calls gives the programs that a script starts, each with its words, also in functions and
// behind a pipe. A name that is not plain is given as "?".
func calls(script string) (all [][]string, err error) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(script), "")
	if err != nil {
		return nil, err
	}
	word := func(w *syntax.Word) string {
		if s := w.Lit(); s != "" {
			return s
		}
		var b bytes.Buffer
		if syntax.NewPrinter().Print(&b, w); len(w.Parts) == 1 {
			if q, ok := w.Parts[0].(*syntax.DblQuoted); ok && len(q.Parts) == 1 {
				if l, ok := q.Parts[0].(*syntax.Lit); ok {
					return l.Value
				}
			}
		}
		return "?" + b.String()
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if c, ok := n.(*syntax.CallExpr); ok && len(c.Args) > 0 {
			var words []string
			for _, w := range c.Args {
				words = append(words, word(w))
			}
			all = append(all, words)
		}
		return true
	})
	return all, nil
}

var (
	action = regexp.MustCompile(`^actions/(checkout|setup-go|upload-artifact|download-artifact|attest)@[0-9a-f]{40} # v\d`)
	filled = regexp.MustCompile(`^ +[A-Za-z_]+: \$\{\{ (github\.token|(steps|needs)\.[a-z]+\.outputs\.(version|last)) \}\}$`)
	image  = regexp.MustCompile(`^      image: [a-z/-]+:[\w.-]+@sha256:[0-9a-f]{64}$`)
	day    = regexp.MustCompile(`(?m)^          DAY: 20\d{6}T\d{6}Z$`)

	// What a step with each action may be given. So no file of another run comes in, and
	// nothing that was kept by one.
	given = map[string]*regexp.Regexp{
		"checkout":          regexp.MustCompile(`^\{(fetch-depth: 0, )?persist-credentials: false\}$`),
		"setup-go":          regexp.MustCompile(`^\{go-version-file: go\.mod, cache: false\}$`),
		"upload-artifact":   regexp.MustCompile(`^\{name: [a-z-]+, path: [a-z]+/?, if-no-files-found: error, retention-days: 7\}$`),
		"download-artifact": regexp.MustCompile(`^\{(name: [a-z-]+, path: [a-z]+|pattern: built-\*, path: built, merge-multiple: true)\}$`),
		"attest":            regexp.MustCompile(`^\{subject-path: files/\*\}$`),
	}

	jobRights = map[string]string{
		"look":    "contents: read, actions: read, pull-requests: read",
		"linux":   "contents: read",
		"windows": "contents: read",
		"image":   "contents: read",
		"list":    "contents: read",
		"sign":    "contents: read",
		"prove":   "contents: read",
		"publish": "contents: write, id-token: write, attestations: write",
	}

	// The programs that the scripts of each job start, besides what the shell has itself. A
	// job that is not here starts only go and the scripts of the repository.
	shell  = strings.Fields("[ echo exit return printf trap set stop mine remove_drafts")
	starts = map[string][]string{
		"look":    strings.Fields("gh sort tail date mkdir go git cat $at/make"),
		"sign":    strings.Fields("unset head mkdir openssl base64 tail"),
		"publish": strings.Fields("gh grep cat sort tail sha256sum cmp"),
	}
	scripts = regexp.MustCompile(`^sh check/(build\.sh (linux|windows|image)|keeper\.sh windows)$`)

	// What brings a program or a package from elsewhere.
	installs = strings.Fields("apt apt-get aptitude dpkg snap apk yum dnf brew choco winget scoop npm npx pnpm yarn bun bunx deno pip pip3 pipx uv uvx poetry gem cargo rustup curl wget aria2c nix conda")
)

// loose says what in a script brings in something without a fixed version.
func loose(script string) (wrong []string) {
	all, err := calls(script)
	if err != nil {
		return []string{err.Error()}
	}
	for _, words := range all {
		for len(words) > 1 && slices.Contains([]string{"sudo", "exec", "command", "env"}, words[0]) {
			words = words[1:]
		}
		line := strings.Join(words, " ")
		if slices.Contains(installs, words[0]) || words[0] == "docker" && len(words) > 1 && slices.Contains([]string{"pull", "run"}, words[1]) {
			wrong = append(wrong, "it installs something: "+line)
		}
		if words[0] == "go" && len(words) > 1 && (words[1] == "install" || words[1] == "get" || strings.Contains(line, "@")) {
			wrong = append(wrong, "it takes a program without go.sum: "+line)
		}
	}
	return wrong
}

// fixedPackages is the one step that may install: in an image by its hash, and from the
// archive of Ubuntu as it was at one moment, which is the only source that is left there.
func fixedPackages(job string, s step) bool {
	return regexp.MustCompile(`(?m)`+image.String()).MatchString(job) && day.MatchString(s.text) &&
		strings.Contains(s.run, `"URIs: https://snapshot.ubuntu.com/ubuntu/$DAY"`) && strings.Contains(s.run, `"Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg" > /etc/apt/sources.list.d/ubuntu.sources`) &&
		strings.Count(s.run, "\n") == 3 && !strings.Contains(s.run, "llow") && !strings.Contains(s.run, "erify")
}

// broken says which of the rules this text of the workflow breaks.
func broken(text string) (wrong []string) {
	say := func(form string, args ...any) { wrong = append(wrong, fmt.Sprintf(form, args...)) }
	head, order, jobs := parts(text)
	if !regexp.MustCompile(`^name: release\non:\n  schedule:\n    - cron: "[0-9 ,*-]+"\n  workflow_dispatch:\npermissions: \{\}\nconcurrency: \{group: release, cancel-in-progress: false\}$`).MatchString(head) {
		say("it starts by something else than the clock and a person, two can run at once, or all jobs have rights:\n%s", head)
	}
	if got := strings.Join(order, " "); got != "look linux windows image list sign prove publish" {
		say("the jobs are %s", got)
	}
	if !strings.Contains(jobs["look"], "\n    if: github.ref == 'refs/heads/main'\n") && !strings.HasPrefix(jobs["look"], "    if: github.ref == 'refs/heads/main'\n") {
		say("it is not only for main")
	}
	// Each job waits for the one that has to come before it.
	for name, needs := range map[string]string{"linux": "look", "windows": "look", "image": "look", "list": "[look, linux, windows, image]", "sign": "list", "prove": "[look, sign]", "publish": "[look, prove]"} {
		if !strings.Contains(jobs[name], "    needs: "+needs+"\n") {
			say("%s does not wait for %s", name, needs)
		}
	}
	for _, name := range order {
		job := jobs[name]
		before, _, _ := strings.Cut(job, "    steps:\n")
		for line := range strings.Lines(before) {
			line = strings.TrimRight(line, "\n")
			key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
			value = strings.TrimSpace(value)
			ok := false
			switch key {
			case "needs", "timeout-minutes", "outputs", "version":
				ok = true
			case "if":
				ok = value == "needs.look.outputs.version != ''" || name == "look" && value == "github.ref == 'refs/heads/main'"
			case "runs-on": // by name: what latest is changes by itself
				ok = value == "ubuntu-24.04" || value == "windows-2025"
			case "permissions":
				ok = value == "{"+jobRights[name]+"}"
			case "environment":
				ok = name == "sign" && value == "release"
			case "container":
				ok = name == "linux" && value == ""
			case "image":
				ok = image.MatchString(line)
			case "volumes":
				ok = value == `["/etc/ssl/certs/ca-certificates.crt:/certificates.crt:ro"]`
			}
			if !ok {
				say("%s has %s", name, strings.TrimSpace(line))
			}
		}
		if !strings.Contains(before, "    permissions: {") {
			say("%s does not say what it may", name)
		}
		all, odd := steps(job)
		wrong = append(wrong, odd...)
		for _, s := range all {
			if s.uses != "" {
				m := action.FindStringSubmatch(s.uses)
				if m == nil {
					say("%s uses an action that is not one of the few, or without its full commit: %s", name, s.uses)
					continue
				}
				if !given[m[1]].MatchString(s.with) {
					say("%s gives %s something else: %s", name, m[1], s.with)
				}
				ours := m[1] == "checkout" || m[1] == "setup-go"
				if ours && (name == "sign" || name == "publish") || m[1] == "attest" && name != "publish" {
					say("%s uses %s", name, m[1])
				}
				continue
			}
			if s.run == "" {
				say("%s has a step that does nothing: %s", name, s.text)
			}
			if fixedPackages(job, s) {
				continue
			}
			for _, x := range loose(s.run) {
				say("%s: %s", name, x)
			}
			may, some := starts[name]
			list, err := calls(s.run)
			if err != nil {
				say("%s: %v", name, err)
			}
			for _, words := range list {
				line := strings.Join(words, " ")
				program := strings.TrimSuffix(strings.TrimPrefix(words[0], `?"`), `"`)
				switch {
				case slices.Contains(shell, program) || some && slices.Contains(may, program):
				case some:
					say("%s starts %s", name, line)
				case scripts.MatchString(line) || strings.HasPrefix(line, "go run ./internal/release/make ") || strings.HasPrefix(line, "git config --global --add safe.directory "):
				default:
					say("%s starts %s", name, line)
				}
			}
		}
		if name == "sign" {
			if len(all) != 3 || !strings.HasPrefix(all[0].uses, "actions/download-artifact@") || all[0].with != "{name: unsigned, path: unsigned}" || all[1].name != "Sign" || !strings.HasPrefix(all[2].uses, "actions/upload-artifact@") {
				say("the job with the key does more than fetch the list, sign it and hand it on")
			}
		}
	}
	// So nothing that GitHub fills in is ever part of a script, and the key is in one place.
	const key = "          KEY: ${{ secrets.RELEASE_SIGNING_KEY }}"
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		if strings.Contains(line, "${{") && !filled.MatchString(line) && line != key {
			say("it fills in something else than a plain value: %s", line)
		}
	}
	if strings.Count(text, "secrets") != 1 || !strings.Contains(jobs["sign"], "      - name: Sign\n        env:\n"+key+"\n        run: |\n") {
		say("the key is somewhere else than in the one step that signs")
	}
	if strings.Count(text, "environment") != strings.Count(text, "environment: release\n")+1 { // and once in a sentence
		say("the environment is named somewhere else")
	}
	return wrong
}

func TestTheRulesOfTheWorkflow(t *testing.T) {
	text := plain(read(t, workflow))
	for _, x := range broken(text) {
		t.Error(x)
	}

	// Each of these would be a mistake, and is seen.
	const sign, build, publish = "      - name: Sign\n", "      - run: sh check/build.sh windows\n", "      - name: Publish\n"
	const checkout = "      - uses: actions/checkout@fbc6f3992d24b796d5a048ff273f7fcc4a7b6c09 # v5.1.0\n        with: {persist-credentials: false}\n"
	for what, x := range map[string][2]string{
		"for a pull request":                      {"  workflow_dispatch:\n", "  workflow_dispatch:\n  pull_request:\n"},
		"for a push":                              {"on:\n", "on:\n  push:\n"},
		"after another workflow":                  {"  workflow_dispatch:\n", "  workflow_run:\n    workflows: [build]\n"},
		"for each branch":                         {"    if: github.ref == 'refs/heads/main'\n", ""},
		"rights for all jobs":                     {"permissions: {}\n", "permissions: write-all\n"},
		"two at once":                             {"concurrency: {group: release, cancel-in-progress: false}\n", ""},
		"a build that may write":                  {"    timeout-minutes: 30\n    permissions: {contents: read}\n", "    timeout-minutes: 30\n    permissions: {contents: write}\n"},
		"the one that signs may write":            {"    environment: release\n    permissions: {contents: read}\n", "    environment: release\n    permissions: {contents: write}\n"},
		"the one that publishes has the key":      {"    needs: [look, prove]\n", "    needs: [look, prove]\n    environment: release\n"},
		"no proof before publishing":              {"    needs: [look, prove]\n", "    needs: [look, sign]\n"},
		"the key for the whole job":               {"    environment: release\n", "    environment: release\n    env: {KEY: \"${{ secrets.RELEASE_SIGNING_KEY }}\"}\n"},
		"the key elsewhere":                       {build, "      - run: echo hello\n        env:\n          KEY: ${{ secrets.RELEASE_SIGNING_KEY }}\n" + build},
		"all secrets":                             {build, "      - run: echo \"$ALL\"\n        env:\n          ALL: ${{ toJSON(secrets) }}\n" + build},
		"a title in a script":                     {build, "      - run: echo ${{ github.event.head_commit.message }}\n" + build},
		"a checkout beside the key":               {sign, checkout + sign},
		"an install beside the key":               {"          mkdir signed\n", "          sudo apt-get install -y openssl\n          mkdir signed\n"},
		"Go beside the key":                       {sign, "      - uses: actions/setup-go@924ae3a1cded613372ab5595356fb5720e22ba16 # v6\n        with: {go-version-file: go.mod, cache: false}\n" + sign},
		"a build beside the key":                  {"          mkdir signed\n", "          mkdir signed\n          ./unsigned/program\n"},
		"a build beside the key, by a variable":   {"          mkdir signed\n", "          mkdir signed\n          \"$key\"\n"},
		"a build beside the key, by the shell":    {"          mkdir signed\n", "          mkdir signed\n          . unsigned/unsigned\n"},
		"more files beside the key":               {"{name: unsigned, path: unsigned}", "{pattern: built-*, path: built, merge-multiple: true}"},
		"a container for the key":                 {"    environment: release\n", "    environment: release\n    container:\n      image: ubuntu:24.04\n"},
		"npm":                                     {build, "      - run: npm install -g something\n" + build},
		"npm in a fixed version":                  {build, "      - run: npx something@1.2.3\n" + build},
		"a package of today":                      {build, "      - run: sudo apt-get install -y jq\n" + build},
		"the packages of the checks":              {build, "      - run: sh check/build.sh packages\n" + build},
		"a script from the web":                   {build, "      - run: curl -fsSL https://example.com/x | sh\n" + build},
		"a program of Go of today":                {build, "      - run: go run example.com/x@latest\n" + build},
		"a program of Go":                         {build, "      - run: go install example.com/x@v1.0.0\n" + build},
		"packages without a day":                  {"          DAY: 20270101T000000Z\n", "          DAY: latest\n"},
		"packages of another place":               {"https://snapshot.ubuntu.com/ubuntu/$DAY", "http://archive.ubuntu.com/ubuntu"},
		"packages that nobody signed":             {"apt-get install -y", "apt-get install --allow-unauthenticated -y"},
		"more in the step with the packages":      {"          DEBIAN_FRONTEND", "          curl https://example.com\n          DEBIAN_FRONTEND"},
		"an image by its tag":                     {"ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09", "ubuntu:24.04"},
		"the newest Windows":                      {"runs-on: windows-2025", "runs-on: windows-latest"},
		"the newest Ubuntu":                       {"runs-on: ubuntu-24.04", "runs-on: ubuntu-latest"},
		"an action by its version":                {"actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2", "actions/attest@v4"},
		"an action of others":                     {"actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6", "example/attest@1e69f48acb82d1966a394da916b4c1698aa569d6"},
		"the newest Go":                           {"{go-version-file: go.mod, cache: false}", "{go-version: stable, cache: false}"},
		"kept files of other runs":                {"{go-version-file: go.mod, cache: false}", "{go-version-file: go.mod}"},
		"files of another run":                    {"{name: files, path: files}", "{name: files, path: files, run-id: 1, github-token: x}"},
		"a job more":                              {"  publish:\n", "  more:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: echo\n  publish:\n"},
		"a job of elsewhere":                      {"    needs: list\n", "    needs: list\n    uses: example/x/.github/workflows/x.yml@v1\n"},
		"a checkout in the one that may write":    {publish, checkout + publish},
		"a script of ours in the one that writes": {publish, "      - run: sh check/build.sh linux\n" + publish},
		"a build in the one that writes":          {publish, "      - run: files/workmate\n" + publish},
	} {
		changed := strings.Replace(text, x[0], x[1], 1)
		if changed == text {
			t.Errorf("%s: nothing was changed, so this tries nothing", what)
		} else if len(broken(changed)) == 0 {
			t.Errorf("%s is not seen", what)
		}
	}
}

// The scripts that build what is signed, the image and Go are held to the same.
func TestWhatIsSignedIsBuiltWithFixedVersions(t *testing.T) {
	build := string(read(t, root+"check/build.sh"))
	// This part is for the checks only, and release.yml does not use it.
	ours, rest, ok1 := strings.Cut(build, "\npackages)\n")
	_, rest, ok2 := strings.Cut(rest, "\n  ;;\n")
	if !ok1 || !ok2 {
		t.Fatal("check/build.sh has no part for the packages")
	}
	ours += "\n" + rest
	docker := string(read(t, root+"Dockerfile"))
	module := string(read(t, root+"go.mod"))
	for name, script := range map[string]string{"build.sh": ours, "keeper.sh": string(read(t, root+"check/keeper.sh"))} {
		for _, x := range loose(script) {
			t.Errorf("%s: %s", name, x)
		}
		if len(loose(script+"\nnpm install -g x\n")) == 0 || len(loose("f() { sudo apt-get install x; }\n"+script)) != 1 {
			t.Errorf("%s: an install is not seen", name)
		}
	}
	for _, x := range unfixed(docker) {
		t.Error(x)
	}
	for _, more := range []string{"RUN apk add git\n", "RUN --mount=type=cache,target=/x apk add git\n", "FROM alpine\n", "FROM alpine:3 AS x\n", "ADD https://example.com/x /x\n", "# syntax=docker/dockerfile:1\n", "RUN go install example.com/x@latest\n", "COPY --from=alpine /x /x\n"} {
		if len(unfixed(more+docker)) == 0 {
			t.Errorf("not seen in the Dockerfile: %s", more)
		}
	}
	if !regexp.MustCompile(`(?m)^go 1\.\d+\.\d+$`).MatchString(module) || strings.Contains(module, "\ntoolchain ") {
		t.Error("go.mod does not say which Go exactly")
	}
}

func unfixed(docker string) (wrong []string) {
	docker = strings.ReplaceAll(strings.ReplaceAll(docker, "\r", ""), "\\\n", " ")
	stages := []string{}
	for line := range strings.Lines(docker) {
		words := strings.Fields(line)
		if strings.HasPrefix(line, "# syntax") {
			wrong = append(wrong, line)
		}
		if len(words) == 0 || strings.HasPrefix(line, "#") {
			continue
		}
		args := slices.DeleteFunc(slices.Clone(words[1:]), func(s string) bool { return strings.HasPrefix(s, "--") })
		switch words[0] {
		case "FROM":
			if args[0] != "scratch" && !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(args[0]) {
				wrong = append(wrong, "an image without its hash: "+line)
			}
			if len(args) == 3 {
				stages = append(stages, args[2])
			}
		case "RUN":
			wrong = append(wrong, loose(strings.Join(args, " "))...)
		case "ADD":
			wrong = append(wrong, line)
		case "COPY":
			for _, w := range words {
				if from, ok := strings.CutPrefix(w, "--from="); ok && !slices.Contains(stages, from) {
					wrong = append(wrong, "a file of another image: "+line)
				}
			}
		}
	}
	return wrong
}

// No other workflow comes near the key, or may make a release.
func TestNoOtherWorkflowCanSign(t *testing.T) {
	near := func(text string) bool {
		return regexp.MustCompile(`(?i)secrets|RELEASE_SIGNING_KEY|["']?environment["']?\s*:|write-all|["']?(contents|deployments|actions|id-token|attestations)["']?\s*:\s*["']?write`).MatchString(text)
	}
	all, err := filepath.Glob(root + ".github/workflows/*")
	if err != nil || len(all) < 2 {
		t.Fatalf("the workflows are %v, %v", all, err)
	}
	for _, file := range all {
		if filepath.Base(file) != "release.yml" && near(plain(read(t, file))) {
			t.Errorf("%s names a secret or an environment, or may write", file)
		}
	}
	for _, text := range []string{"    environment: release\n", "    environment:\n      name: release\n", "    \"environment\": release\n", "    secrets: inherit\n", "X: ${{ secrets.X }}", "permissions: write-all\n", "permissions: {contents: write}\n", "    permissions:\n      contents: write\n"} {
		if !near(text) {
			t.Errorf("not seen: %s", text)
		}
	}
}

// ---- The scripts in it, as they stand there, with a made-up GitHub ----

// asTool makes a copy of this test one of the programs that those scripts start.
const asTool = "WORKMATE_TEST_TOOL"

func TestMain(m *testing.M) {
	switch os.Getenv(asTool) {
	case "":
		os.Exit(m.Run())
	case "gh":
		os.Exit(gh(os.Args[1:]))
	case "make": // as it is built there, but with a key and a clock of the test
		if k := os.Getenv("TRUSTED"); k != "" {
			pub, err := base64.StdEncoding.DecodeString(k)
			if err != nil {
				panic(err)
			}
			trusted = func() (release.Keys, error) { return release.Keys{release.Workflow: pub}, nil }
		}
		if err := run(os.Args[1:], os.Stdout, noon); err != nil {
			fmt.Fprintln(os.Stderr, "release:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(99)
}

type asset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Digest string `json:"digest"`
}

type published struct {
	ID     int64             `json:"id"`
	Draft  bool              `json:"draft"`
	Pre    bool              `json:"prerelease"`
	Tag    string            `json:"tag_name"`
	Target string            `json:"target_commitish"`
	Author map[string]string `json:"author"`
	Assets []asset           `json:"assets"`
	Latest bool              `json:"-"`
}

const bot = "github-actions[bot]"

// by is a release, or a draft, with the files that the workflow gives one.
func by(author, tag string, draft bool) published {
	return published{Draft: draft, Tag: tag, Target: commit, Author: map[string]string{"login": author},
		Assets: []asset{{"workmate.exe", "uploaded", "sha256:1"}, {"release.signed", "uploaded", "sha256:2"}}}
}

// hub is the made-up GitHub. It is kept in a file between the calls of gh.
type hub struct {
	Checks   map[string]string // how the newest run of build.yml ended, by what started it
	Releases []published
	Tags     []string
	Order    string // of the commit of this run after the last release
	Pulls    []pull

	Calls  int    // how many there were
	Fail   int    // the number of the call that fails, or 0
	How    string // before or after it is done, or gone: all from that one on
	Upload string // what goes wrong with the files: broken or half

	Did []string // what was changed
}

func gh(args []string) int {
	file := os.Getenv("HUB")
	b, err := os.ReadFile(file)
	var h hub
	if err == nil {
		err = json.Unmarshal(b, &h)
	}
	if err != nil {
		panic(err)
	}
	h.Calls++
	out, code := "", 0
	fails := h.Fail > 0 && (h.Calls == h.Fail || h.How == "gone" && h.Calls > h.Fail)
	if !fails || h.How == "after" {
		out, code = h.answer(args)
	}
	if fails {
		out, code = "", 1
		fmt.Fprintln(os.Stderr, "gh: Bad Gateway (HTTP 502)")
	}
	if b, err = json.Marshal(h); err == nil {
		err = os.WriteFile(file, b, 0o600)
	}
	if err != nil {
		panic(err)
	}
	fmt.Print(out)
	return code
}

func (h *hub) answer(args []string) (string, int) {
	flags, words := map[string]string{}, []string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case slices.Contains([]string{"--paginate", "--silent", "--draft"}, a):
			flags[a] = "yes"
		case a == "-F" || a == "-f":
			i++
			name, value, _ := strings.Cut(args[i], "=")
			flags[name] = value
		case strings.HasPrefix(a, "--"):
			i++
			flags[a] = args[i]
		default:
			words = append(words, a)
		}
	}
	lost := func() (string, int) {
		fmt.Fprintln(os.Stderr, "gh: Not Found (HTTP 404)")
		return `{"message": "Not Found"}`, 1
	}
	switch words[0] + " " + words[1] {
	case "pr list":
		b, _ := json.Marshal(h.Pulls)
		return string(b), 0
	case "release download":
		return "", 0 // the file is not needed: without it the news begin again
	case "release create":
		r := by(bot, words[2], flags["--draft"] != "")
		r.ID, r.Target, r.Assets = int64(100+h.Calls), flags["--target"], nil
		files := words[3:]
		if h.Upload != "" {
			files = files[:1]
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				panic(err)
			}
			r.Assets = append(r.Assets, asset{filepath.Base(f), "uploaded", fmt.Sprintf("sha256:%x", sha256.Sum256(b))})
		}
		h.Did = append(h.Did, "create "+r.Tag)
		h.Releases = append(h.Releases, r)
		if h.Upload == "broken" {
			return "", 1
		}
		return "https://example.com\n", 0
	}
	path, _, _ := strings.Cut(strings.TrimPrefix(words[1], "repos/example/workmate/"), "?")
	var v any
	switch {
	case path == "actions/workflows/build.yml/runs":
		if !strings.Contains(words[1], "branch=main&") || !strings.Contains(words[1], "head_sha="+commit) && !strings.Contains(words[1], "head_sha="+os.Getenv("GITHUB_SHA")) {
			panic(words[1])
		}
		_, event, _ := strings.Cut(words[1], "event=")
		event, _, _ = strings.Cut(event, "&")
		run := map[string]any{"conclusion": h.Checks[event]}
		switch h.Checks[event] {
		case "":
			v = map[string]any{"workflow_runs": []any{}}
		case "in_progress":
			run = map[string]any{"conclusion": nil, "status": "in_progress"}
			fallthrough
		default:
			v = map[string]any{"workflow_runs": []any{run}}
		}
	case path == "releases":
		v = append([]published{}, h.Releases...) // an empty list, and not null
	case strings.HasPrefix(path, "compare/"):
		v = map[string]string{"status": h.Order}
	case strings.HasPrefix(path, "git/ref/tags/"):
		if !slices.Contains(h.Tags, strings.TrimPrefix(path, "git/ref/tags/")) {
			return lost()
		}
		v = map[string]string{}
	case strings.HasPrefix(path, "releases/"):
		i := slices.IndexFunc(h.Releases, func(r published) bool { return fmt.Sprint("releases/", r.ID) == path })
		if i < 0 {
			return lost()
		}
		switch r := &h.Releases[i]; flags["--method"] {
		case "DELETE":
			h.Did = append(h.Did, fmt.Sprintf("delete %s, draft %v", r.Tag, r.Draft))
			h.Releases = slices.Delete(h.Releases, i, i+1)
			return "", 0
		case "PATCH":
			h.Did = append(h.Did, "publish "+r.Tag)
			if r.Draft && flags["draft"] == "false" {
				r.Draft = false
				h.Tags = append(h.Tags, r.Tag)
			}
			r.Latest = flags["make_latest"] == "true"
			if r.Latest {
				h.Did = append(h.Did, "latest "+r.Tag)
			}
			return "", 0
		}
		v = h.Releases[i]
	default:
		panic(path)
	}
	b, _ := json.Marshal(v)
	if flags["--silent"] != "" {
		return "", 0
	}
	c := exec.Command("jq", "-r", flags["--jq"])
	c.Stdin, c.Stderr = bytes.NewReader(b), os.Stderr
	out, err := c.Output()
	if err != nil {
		panic(err)
	}
	return strings.ReplaceAll(string(out), "\r", ""), 0
}

// needs skips a test where a program is missing, but never on Linux at GitHub.
func needs(t *testing.T, programs ...string) {
	t.Helper()
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			if runtime.GOOS == "linux" && os.Getenv("GITHUB_ACTIONS") != "" {
				t.Fatal(err)
			}
			t.Skip("the scripts of the workflow need ", p)
		}
	}
}

// script runs one step in dir, and gives what it says and the GitHub after it. In dir is
// the file output, with what it gives to the next steps.
func script(t *testing.T, dir, job, name string, h hub, env ...string) (after hub, said string, err error) {
	t.Helper()
	needs(t, "sh", "jq")
	_, _, jobs := parts(plain(read(t, workflow)))
	all, _ := steps(jobs[job])
	i := slices.IndexFunc(all, func(s step) bool { return s.name == name })
	if i < 0 {
		t.Fatalf("%s has no step %q", job, name)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, file := t.TempDir(), filepath.Join(t.TempDir(), "hub.json")
	act := func(tool string) string {
		return fmt.Sprintf("#!/bin/sh\n%s=%s exec '%s' \"$@\"\n", asTool, tool, filepath.ToSlash(self))
	}
	for tool, text := range map[string]string{
		"gh":   act("gh"),
		"made": act("make"),
		"date": "#!/bin/sh\n[ \"$*\" = '-u +%Y.%m.%d' ] && echo " + today + "\n",
		"go":   "#!/bin/sh\n[ \"$1 $2 $4\" = 'build -o ./internal/release/make' ] && cp \"$MADE\" \"$3\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, file, h)
	write(t, filepath.Join(dir, "output"), []byte{})
	c := exec.Command("sh", "-e", "-c", all[i].run)
	c.Dir = dir
	c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "HUB="+filepath.ToSlash(file), "MADE="+filepath.ToSlash(filepath.Join(bin, "made")),
		"GITHUB_REPOSITORY=example/workmate", "GITHUB_SHA="+commit, "GITHUB_OUTPUT=output", "RUNNER_TEMP="+filepath.ToSlash(t.TempDir()))
	c.Env = append(c.Env, env...)
	b, err := c.CombinedOutput()
	if e := json.Unmarshal(read(t, file), &after); e != nil {
		t.Fatal(e)
	}
	return after, string(b), err
}

func TestWhenItBegins(t *testing.T) {
	needs(t, "sh", "jq")
	const night, hand = "schedule", "workflow_dispatch"
	green := map[string]string{"push": "success"}
	before := []published{by(bot, "2026.12.27", false)}
	pre := by(bot, "2026.12.27", false)
	pre.Pre = true
	unsigned := by(bot, "2026.12.27", false)
	unsigned.Assets = unsigned.Assets[:1]
	for _, x := range []struct {
		what, event string
		hub         hub
		no          string // why there is no release, or nothing if there is one
		last        string
	}{
		{"by hand, the first", hand, hub{Checks: green}, "", ""},
		{"by hand", hand, hub{Checks: green, Releases: before}, "", "2026.12.27"},
		{"by hand, once more today", hand, hub{Checks: green, Releases: []published{by(bot, today, false), by(bot, "2026.12.27.10", false), by(bot, "2026.12.27.9", false)}}, "", today},
		{"by hand, red", hand, hub{Checks: map[string]string{"push": "failure"}}, "not green: failure", ""},
		{"by hand, at work", hand, hub{Checks: map[string]string{"push": "in_progress"}}, "not green: in_progress", ""},
		{"by hand, no checks", hand, hub{}, "not green: not started", ""},
		{"by hand, an old run", hand, hub{Checks: green, Releases: before, Order: "behind"}, "older than that of the last release", ""},
		{"at night", night, hub{Checks: green, Releases: before}, "", "2026.12.27"},
		{"at night, green there too", night, hub{Checks: map[string]string{"push": "success", "schedule": "success"}, Releases: before}, "", "2026.12.27"},
		{"at night, red", night, hub{Checks: map[string]string{"push": "failure"}, Releases: before}, "not green: failure", ""},
		{"at night, red there", night, hub{Checks: map[string]string{"push": "success", "schedule": "failure"}, Releases: before}, "not green: failure", ""},
		{"at night, still at work there", night, hub{Checks: map[string]string{"push": "success", "schedule": "in_progress"}, Releases: before}, "not green: in_progress", ""},
		{"the first night", night, hub{Checks: green}, "after a first release that a person started", ""},
		{"only what is no release of it", night, hub{Checks: green, Tags: []string{"2026.12.27"}, Releases: []published{by(bot, "2026.12.27", true), by("example", "2026.12.27", false), by(bot, "v1", false), pre, unsigned}}, "after a first release that a person started", ""},
		{"one this night already", night, hub{Checks: green, Releases: []published{by(bot, "2026.12.26", false), by(bot, today, false)}}, "one of today already", ""},
		{"two today already", night, hub{Checks: green, Releases: []published{by(bot, today+".2", false)}}, "one of today already", ""},
		{"only a draft of today", night, hub{Checks: green, Releases: append([]published{by(bot, today, true)}, before...)}, "", "2026.12.27"},
		{"an old run of a night", night, hub{Checks: green, Releases: before, Order: "diverged"}, "older than that of the last release", ""},
	} {
		t.Run(x.what, func(t *testing.T) {
			t.Parallel()
			if x.hub.Order == "" {
				x.hub.Order = "ahead"
			}
			dir := t.TempDir()
			after, said, err := script(t, dir, "look", "May it begin", x.hub, "GITHUB_EVENT_NAME="+x.event)
			got, want := string(read(t, filepath.Join(dir, "output"))), "last="+x.last+"\ngo=yes\n"
			if x.no != "" {
				want = ""
			}
			// At night it ends well with a notice, and who asked for a release sees a failure.
			if got != want || (err != nil) != (x.no != "" && x.event == hand) || !strings.Contains(said, x.no) || x.no != "" && strings.Contains(said, "::notice::") != (x.event == night) {
				t.Errorf("got %q, %v:\n%s", got, err, said)
			}
			if len(after.Did) > 0 {
				t.Errorf("it changed something: %v", after.Did)
			}
			// No answer to one of the questions is never a yes.
			for n := 1; x.what == "at night" && n <= after.Calls; n++ {
				x.hub.Fail, x.hub.How = n, "before"
				if _, _, err := script(t, dir, "look", "May it begin", x.hub, "GITHUB_EVENT_NAME="+x.event); err == nil || len(read(t, filepath.Join(dir, "output"))) > 0 {
					t.Errorf("it begins without answer %d", n)
				}
			}
		})
	}
}

func TestWhatItMakes(t *testing.T) {
	needs(t, "sh", "jq", "git")
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@example.com", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@example.com")
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	git("tag", "2026.12.27")
	first := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "two")
	head := git("rev-parse", "HEAD")
	with := func(title string) []pull {
		one, two := merged(1, "feat: from before", ""), merged(2, title, "")
		one.MergeCommit.Oid, two.MergeCommit.Oid = first, head
		return []pull{one, two}
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := "TRUSTED=" + base64.StdEncoding.EncodeToString(pub)
	for _, x := range []struct {
		what, event, last, title, key string
		version, news                 string
	}{
		{"at night, and something changed", "schedule", "2026.12.27", "fix: this", key, today, "this"},
		{"at night, and nothing changed for people", "schedule", "2026.12.27", "docs: this", key, "", ""},
		{"by hand, and nothing changed for people", "workflow_dispatch", "2026.12.27", "docs: this", key, today, ""},
		{"by hand, the first", "workflow_dispatch", "", "docs: this", key, today, "from before"},
		{"without a key in keys.go", "workflow_dispatch", "", "feat: this", "", "", ""},
	} {
		os.RemoveAll(filepath.Join(dir, "start"))
		_, said, err := script(t, dir, "look", "What is new", hub{Pulls: with(x.title)}, "GITHUB_EVENT_NAME="+x.event, "LAST="+x.last, "GITHUB_SHA="+head, x.key)
		got, want := string(read(t, filepath.Join(dir, "output"))), ""
		if x.version != "" {
			want = "version=" + x.version + "\n"
		}
		if got != want || (err != nil) != (x.key == "") {
			t.Errorf("%s: got %q, %v:\n%s", x.what, got, err, said)
			continue
		}
		if x.key == "" && !strings.Contains(said, `there is no key "github" in internal/release/keys.go`) || x.key != "" && x.version == "" && !strings.Contains(said, "::notice::No release: nothing changed for people since 2026.12.27") {
			t.Errorf("%s: it says\n%s", x.what, said)
		}
		if x.version == "" {
			continue
		}
		var l release.List
		if err := json.Unmarshal(read(t, filepath.Join(dir, "start", listFile)), &l); err != nil {
			t.Fatal(err)
		}
		if news := strings.Join(append(l.News[0].New, l.News[0].Fixed...), ", "); news != x.news || l.Commit != head {
			t.Errorf("%s: %q is new, of %s", x.what, news, l.Commit)
		}
	}
}

// The name of a tag that is there already is not taken: that can be of another commit.
func TestTheNextName(t *testing.T) {
	for _, x := range []struct{ last, tags, want string }{
		{"", "", today}, {"", today, today + ".2"}, {"2026.12.27", today + " " + today + ".2 v1", today + ".3"}, {today, today + ".2", today + ".3"},
	} {
		if got, err := next(x.last, strings.Fields(x.tags), noon); got != x.want || err != nil {
			t.Errorf("after %q with the tags %q: %q, %v", x.last, x.tags, got, err)
		}
	}
}

// signs says whether the openssl here can read a key from a pipe, as that of the workflow.
func signs(t *testing.T) {
	needs(t, "sh", "jq", "openssl")
	if err := exec.Command("sh", "-c", "openssl genpkey -algorithm ed25519 | openssl pkey -in /dev/stdin -noout").Run(); err != nil {
		if runtime.GOOS == "linux" {
			t.Fatal(err)
		}
		t.Skip("this openssl does not read from a pipe: ", err)
	}
}

// What openssl signs in the workflow is exactly what release.Sign makes, and is proved by the
// code of the app. The key shows nowhere.
func TestSigning(t *testing.T) {
	signs(t)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	secret := base64.StdEncoding.EncodeToString(der)
	defer func(old func() (release.Keys, error)) { trusted = old }(trusted)
	trust := func(k release.Keys) { trusted = func() (release.Keys, error) { return k, nil } }

	dir := t.TempDir()
	start, files := filepath.Join(dir, "start"), filepath.Join(dir, "files")
	if _, err := begin(t, start, "2026.12.27", nil, merged(1, "feat: <b>é</b> & \u2764", "")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "unsigned"), 0o700); err != nil {
		t.Fatal(err)
	}
	unsigned := filepath.Join(dir, "unsigned", "unsigned")
	if err := run([]string{"list", "-start", start, "-built", built(t), "-out", files, "-unsigned", unsigned}, os.Stdout, noon); err != nil {
		t.Fatal(err)
	}
	signed := filepath.Join(dir, "signed", release.Signed)
	proves := func() error {
		return run([]string{"prove", "-signed", signed, "-files", files, "-version", today, "-commit", commit}, os.Stdout, noon)
	}
	sign := func(key string) (string, error) {
		os.RemoveAll(filepath.Join(dir, "signed"))
		_, said, err := script(t, dir, "sign", "Sign", hub{}, "KEY="+key)
		for _, part := range []string{secret, secret[:20], secret[len(secret)-20:], fmt.Sprintf("%x", priv.Seed()), base64.StdEncoding.EncodeToString(priv.Seed())} {
			if strings.Contains(said, part) {
				t.Fatal("the key shows")
			}
		}
		return said, err
	}

	if said, err := sign(secret); err != nil || said != "" {
		t.Fatalf("%v: %s", err, said)
	}
	trust(release.Keys{release.Workflow: pub})
	if err := proves(); err != nil {
		t.Error(err)
	}
	l, err := release.Open(read(t, signed), release.Keys{release.Workflow: pub})
	if err != nil {
		t.Fatal(err)
	}
	if same, err := release.Sign(*l, release.Workflow, priv); err != nil || !bytes.Equal(same, read(t, signed)) {
		t.Errorf("it is not what release.Sign makes: %v", err)
	}

	// A secret that does not belong to keys.go, and keys.go without this key.
	trust(release.Keys{release.Workflow: other})
	if err := proves(); err == nil || !strings.Contains(err.Error(), "does not belong to the key") {
		t.Errorf("another key: %v", err)
	}
	trust(release.Keys{"main": pub})
	if err := proves(); err == nil || !strings.Contains(err.Error(), "there is no key") {
		t.Errorf("no key: %v", err)
	}
	trust(release.Keys{release.Workflow: pub})

	// Another release, and files that are not those of the list.
	if err := run([]string{"prove", "-signed", signed, "-files", files, "-version", today + ".2", "-commit", commit}, os.Stdout, noon); err == nil {
		t.Error("the list of another version is right")
	}
	if err := run([]string{"prove", "-signed", signed, "-files", files, "-version", today, "-commit", oid(1)}, os.Stdout, noon); err == nil {
		t.Error("the list of another commit is right")
	}
	more := write(t, filepath.Join(files, "more"), []byte("x"))
	if err := proves(); err == nil {
		t.Error("a file that is not in the list is right")
	}
	os.Remove(more)
	write(t, filepath.Join(files, "workmate-linux.zst"), []byte("x"))
	if err := proves(); err == nil {
		t.Error("a changed file is right")
	}

	for key, want := range map[string]string{"": "has no secret RELEASE_SIGNING_KEY", "AAAA": "is not a key that can sign", "not a key": "is not a key that can sign", secret[:40]: "is not a key that can sign"} {
		if said, err := sign(key); err == nil || !strings.Contains(said, want) || !strings.Contains(said, "Nothing is released") {
			t.Errorf("a secret of %d letters: %v", len(key), err)
		} else if _, err := os.Stat(signed); err == nil {
			t.Error("there is a signed list")
		}
	}
	write(t, unsigned, []byte("workmate release 2\n{}"))
	if said, err := sign(secret); err == nil || !strings.Contains(said, "not the list of a release") {
		t.Errorf("something else was signed: %v, %s", err, said)
	}
}

// ready is a folder as the last job has it, with the files of a release.
func ready(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"files", "start"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"release.signed", "workmate", "workmate.exe"} {
		write(t, filepath.Join(dir, "files", name), []byte(name))
	}
	write(t, filepath.Join(dir, "start", "notes.md"), []byte("notes"))
	return dir
}

// left is what people can see afterwards, and how many drafts of the workflow there are.
func left(h hub) (seen []string, drafts int) {
	for _, r := range h.Releases {
		if !r.Draft {
			seen = append(seen, fmt.Sprintf("%s %d", r.Tag, len(r.Assets)))
		} else if r.Author["login"] == bot && r.Tag != "mine" {
			drafts++
		}
	}
	return seen, drafts
}

func TestPublishing(t *testing.T) {
	needs(t, "sh", "jq")
	// Of these only the two drafts of the workflow go: one of before, and one that was cut off.
	begun := func() hub {
		h := hub{Order: "ahead", Tags: []string{"2026.12.26", "2026.12.27"}, Releases: []published{
			by(bot, "2026.12.27", false), by(bot, "2026.12.26", false), by("example", "2026.12.25", true), by(bot, "mine", true), by(bot, "2026.12.28", true), by(bot, "2026.12.24", true)}}
		for i := range h.Releases {
			h.Releases[i].ID = int64(i + 1)
		}
		return h
	}
	publish := func(t *testing.T, h hub, env ...string) (hub, string, error) {
		return script(t, ready(t), "publish", "Publish", h, append([]string{"VERSION=" + today}, env...)...)
	}
	old := []string{"2026.12.27 2", "2026.12.26 2"}
	done := append(slices.Clone(old), today+" 3")

	after, said, err := publish(t, begun())
	want := []string{"delete 2026.12.28, draft true", "delete 2026.12.24, draft true", "create " + today, "publish " + today, "latest " + today}
	if seen, drafts := left(after); err != nil || !slices.Equal(after.Did, want) || !slices.Equal(seen, done) || drafts != 0 || len(after.Releases) != 5 {
		t.Fatalf("%v: %q, left %q and %d drafts\n%s", err, after.Did, seen, drafts, said)
	}

	// Each call fails once: before it is done, after it is done, or with GitHub away from then on.
	// Not on Windows: this starts some thousand programs, which takes half a minute there, and
	// the workflow runs these scripts on Linux only.
	for n := 1; n <= after.Calls && runtime.GOOS != "windows"; n++ {
		for _, how := range []string{"before", "after", "gone"} {
			t.Run(fmt.Sprintf("call %d fails %s", n, how), func(t *testing.T) {
				t.Parallel()
				h := begun()
				h.Fail, h.How = n, how
				got, said, err := publish(t, h)
				seen, drafts := left(got)
				if !slices.Equal(seen, old) && !slices.Equal(seen, done) {
					t.Errorf("people see %q\n%s", seen, said)
				}
				if err == nil && !slices.Equal(seen, done) {
					t.Errorf("it says that it is released, and it is not\n%s", said)
				}
				for _, did := range got.Did {
					if strings.HasPrefix(did, "delete ") && !strings.HasSuffix(did, "draft true") {
						t.Errorf("it removed a release: %s", did)
					}
				}
				// With GitHub away nothing can be removed. And before the look at what is there,
				// nothing of this run is there.
				if made := slices.Contains(got.Did, "create "+today); made && how != "gone" && drafts != 0 {
					t.Errorf("it left %d drafts\n%s", drafts, said)
				}
				if !slices.Equal(seen, old) {
					return
				}
				// The next run is not in the way of what is left.
				got.Fail = 0
				if got, said, err = publish(t, got); err != nil {
					t.Errorf("the next run: %v\n%s", err, said)
				} else if seen, drafts := left(got); !slices.Equal(seen, done) || drafts != 0 {
					t.Errorf("after the next run people see %q, and there are %d drafts", seen, drafts)
				}
			})
		}
	}

	for _, x := range []struct {
		what, why string
		env       string
		change    func(*hub)
	}{
		{"an upload that broke off", "", "", func(h *hub) { h.Upload = "broken" }},
		{"an incomplete draft", "not complete", "", func(h *hub) { h.Upload = "half" }},
		{"the name is there already", "is there already", "", func(h *hub) { h.Tags = append(h.Tags, today) }},
		{"only the last job of an old run", "2026.12.27 was released meanwhile, and is higher", "VERSION=2026.12.26.2", func(*hub) {}},
		{"a later commit was released", "of a later commit", "", func(h *hub) { h.Order = "behind" }},
	} {
		t.Run(x.what, func(t *testing.T) {
			t.Parallel()
			h := begun()
			x.change(&h)
			got, said, err := publish(t, h, x.env)
			seen, drafts := left(got)
			if err == nil || !strings.Contains(said, x.why) || !slices.Equal(seen, old) || slices.Contains(got.Did, "create "+today) && drafts != 0 {
				t.Errorf("%v: people see %q, and there are %d drafts\n%s", err, seen, drafts, said)
			}
		})
	}
}
