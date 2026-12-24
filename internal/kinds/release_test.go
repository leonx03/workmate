package kinds

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func inShop(power bool) Where {
	home := filepath.FromSlash("/home/me")
	return Where{Power: power, Dir: filepath.Join(home, "shop"), Home: home}
}

func TestRelease(t *testing.T) {
	for _, x := range []struct {
		power, want bool
		list        []string
	}{
		{false, true, []string{
			"npm publish", "npm publish --access public", "pnpm -r publish", "pnpm --filter app publish", "yarn npm publish", "yarn workspace app npm publish", "yarn workspaces foreach -A npm publish", "bun publish", "cargo publish -p x", "poetry publish --build", "uv publish", "hatch publish", "flit publish",
			"twine upload dist/*", "python3 -m twine upload dist/*", "uvx twine upload dist/*", "gem push x.gem", "nuget push x.nupkg", "dotnet nuget push x.nupkg", "mvn clean deploy", "./mvnw -B deploy", "gradle publish", "./gradlew :lib:publish",
			"docker push x/y", "sudo docker push x/y", "podman push x/y", "docker image push x/y", "docker compose push", "docker buildx build --push -t x/y .", "docker --context far push x/y",
			"terraform apply", "terraform -chdir=infra apply -auto-approve", "tofu destroy", "terragrunt run-all apply", "pulumi up", "npx cdk deploy", "ansible-playbook site.yml",
			"kubectl apply -f x.yml", "kubectl -n shop delete pod x", "kubectl rollout restart deploy/x", "kubectl apply --dry-run=none -f x.yml", "helm upgrade x ./x", "helm -n shop install x ./x",
			"vercel --prod", "npx vercel@latest --prod", "netlify deploy", "wrangler pages deploy dist", "pnpm dlx wrangler deploy", "flyctl deploy", "firebase deploy", "sls deploy", "gcloud run deploy x", "aws cloudformation deploy", "az webapp deploy",
			"npm run deploy", "npm run deploy:prod", "npm run-script release", "yarn deploy", "pnpm run publish", "bun run release", "deno task deploy", "make release", "make -C web deploy", "just deploy", "./deploy.sh", "scripts/release.sh patch", "bash deploy.sh", "sh ./scripts/publish.sh", "node scripts/deploy.mjs", "pwsh -File deploy.ps1", "bash -x deploy.sh",
			"gh workflow run x", "gh -R me/shop workflow run x", "gh release create v1", "gh release upload v1 x.zip", "gh release delete v1", "gh api -X POST repos/me/shop/releases", "gh api repos/me/shop/dispatches -f event_type=x", "gh api repos/me/shop/actions/workflows/x.yml/dispatches -f ref=main", "gh api --method POST repos/me/shop/deployments",
			"git push --tags", "git push origin --tags", "git push --follow-tags", "git push origin v1.2.3", "git push origin tag x", "git push origin refs/tags/x", "git tag x && git push origin x", "git push --mirror",
			"npm test && npm publish", "cd web; npm publish", "(npm ci; npm run deploy)", "for p in a b; do npm publish $p; done", "if x; then docker push x/y; fi", `bash -c "npm publish"`, "CI=1 npm publish", "env CI=1 npm publish", "timeout 60 npm publish", "$(npm publish)", "npm publish 2>&1 | tail -3", "P=publish; npm $P", `X="docker push"; $X x/y`,
			"bash <<'E'\nnpm publish\nE", "echo npm publish | sh", "echo x | xargs docker push", `powershell -NoProfile -Command "npm publish"`, "npm publish \\\n --access public", `cmd /c "npm publish"`,
		}},
		{false, false, []string{
			"git status", "ls -la", "grep -r deploy .", "npm ci && npm test", "go build ./... > build.log 2>&1", `git commit -m "docker push and npm publish"`, "git commit -m 'npm run deploy'", `echo "npm publish"`, "grep -rn 'npm publish' .", "cat deploy.sh", "vim deploy.sh", "chmod +x deploy.sh", "git add deploy.sh", "git log --grep release",
			`gh pr create --title "npm publish" --body "docker push x"`, "gh pr create --body-file - <<'E'\nnpm publish\nE", "cat > notes.md <<'E'\nnpm publish\nE",
			"docker build -t x .", "docker compose up -d", "docker pull x", "terraform plan", "terraform plan -destroy", "terraform init", "kubectl get pods", "kubectl rollout status deploy/x", "helm list", "helm template x", "pulumi preview", "cdk synth", "aws s3 ls", "vercel logs", "gradle publishToMavenLocal", "mvn verify",
			"npm publish --dry-run", "npm run deploy -- --dry-run", "kubectl apply --dry-run=client -f x.yml", "npm run deploy:preview", "npm run deploy:staging", "make release:test", "npm run release-notes", "npm run build", "npm install publish", "npm view x", "make", "make test", "cargo build --release", "go test ./deploy", "npm run",
			"gh release list", "gh release view v1", "gh release download v1", "gh workflow view x", "gh run watch 3", "gh api repos/me/shop/releases/latest", "gh api repos/me/shop/pulls -f title=x",
			"git push", "git push -u origin workmate/abc", "git push --force", "git push origin main", "git push --tags --dry-run", "git push origin --delete v1", "git push origin :refs/tags/v1", "git tag v1", "git stash push -m release",
			"", "   ", "$x", "((", "'",
		}},
		{true, true, []string{"npm publish", "npm ci; npm run deploy", "npm.cmd publish", "& npm publish", "$p = 'publish'; npm $p", "$x = npm publish", ".\\deploy.ps1", "foreach ($p in 'a','b') { npm publish $p }", "git push --tags", "bash -c 'docker push x/y'", "npm `\n publish"}},
		{true, false, []string{"git commit -m 'npm publish'", "Write-Output \"npm publish\"", "Select-String 'npm publish' x", "# npm publish\nnpm test", "gh pr create --body @'\nnpm publish\n'@", "npm publish --dry-run", "Get-Content deploy.ps1"}},
	} {
		for _, c := range x.list {
			if got := Release(c, inShop(x.power)); (got != "") != x.want {
				t.Errorf("PowerShell %v: %q: %q", x.power, c, got)
			}
		}
	}
	if got := Release("npm test && docker push x/"+strings.Repeat("y", 100), inShop(false)); !strings.HasPrefix(got, "docker push x/y") || len([]rune(got)) != 61 {
		t.Errorf("it says %q", got)
	}
}

func TestLandings(t *testing.T) {
	say := func(list []Landing) string {
		out := []string{}
		for _, g := range list {
			s := []string{"push"}
			if g.Merge {
				s[0] = "merge"
			}
			if g.Dir == "$" {
				s = append(s, "somewhere")
			} else if rel, err := filepath.Rel(inShop(false).Dir, g.Dir); err != nil || rel != "." {
				s = append(s, "in "+filepath.ToSlash(rel))
			}
			for _, on := range g.On {
				s = append(s, fmt.Sprintf("on %s %v", on.Name, on.Made))
			}
			s = append(s, g.Repo+g.Remote, strings.Join(g.To, ","))
			if g.All {
				s = append(s, "all")
			}
			if g.Vague {
				s = append(s, "vague")
			}
			s = slices.DeleteFunc(s, func(x string) bool { return x == "" })
			out = append(out, strings.Join(s, " "))
		}
		return strings.Join(out, "; ")
	}
	for c, want := range map[string]string{
		"git push": "push HEAD", "git push origin": "push origin HEAD", "git push -u origin workmate/abc": "push origin workmate/abc", "git push --force origin main": "push origin main", "git push origin +main": "push origin main",
		`git push -u origin "$(git branch --show-current)"`: "push origin HEAD", "git push origin $(git rev-parse --abbrev-ref HEAD)": "push origin HEAD", "git push origin `git branch --show-current`": "push origin HEAD", `git push origin "HEAD:refs/heads/$(git symbolic-ref --short HEAD 2>/dev/null)"`: "push origin HEAD",
		"git switch -c x && git push -u origin $(git branch --show-current)": "push on x true origin HEAD", `git -C ../x push origin "$(git -C ../x branch --show-current)"`: "push in ../x origin HEAD", `git -C ../x push origin "$(git branch --show-current)"`: "push in ../x origin vague", `git push origin "$(git -C ../x branch --show-current)"`: "push origin vague",
		`B=$(git branch --show-current); git push -u origin "$B"`: "push origin HEAD", `B="$(git branch --show-current)" && git push origin HEAD:$B`: "push origin HEAD", "B=$(git branch --show-current); git switch -c x; git push origin $B": "push on x true origin vague", "B=$(git branch --show-current); cd ../x; git push origin $B": "push in ../x origin vague",
		"git push origin $(git branch --show-current; echo x)": "push origin vague", "git push origin $(git branch --show-current)x": "push origin HEADx",
		"git push origin HEAD:main": "push origin main", "git push origin x:refs/heads/main": "push origin main", "git push origin HEAD": "push origin HEAD", "git push -fu origin x main": "push origin x,main", "git push origin --delete main": "push origin main", "git push origin :main": "push origin main",
		"git push --all": "push all", "git push origin 'refs/heads/*'": "push origin all", "git push --force-with-lease=x origin y": "push origin y", "git push -o ci.skip origin x": "push origin x", "git push https://github.com/me/shop.git main": "push https://github.com/me/shop.git main",
		"git push --dry-run origin main": "", "git push -n origin main": "", "git stash push": "", "git log push": "", `git commit -m "git push origin main"`: "", "echo git push origin main": "", "grep 'git push' x": "", "git subtree split": "",
		"git -C ../other push": "push in ../other HEAD", "cd web && git push": "push in web HEAD", "cd ~/x; git push": "push in ../x HEAD", "cd ~ && git -C x push": "push in ../x HEAD", "cd $(cat x) && git push origin x": "push somewhere origin x", "git -c a.b=c push origin main": "push origin main",
		"git checkout main && git push": "push on main false HEAD", "git switch -c x && git push -u origin HEAD": "push on x true origin HEAD", "git checkout main -- file; git push": "push HEAD", "git checkout -b x origin/main; git push": "push on x true HEAD", "git switch - && git push": "push on $ true HEAD",
		"B=main; git push origin $B": "push origin main", "git push origin $(cat x)": "push origin vague", `git push origin "$B"`: "push origin vague", "for b in x main; do git push origin $b; done": "push origin x,main", "git commit -m x && git push && gh pr create --fill": "push HEAD",

		"gh pr merge 3": "merge", "gh pr merge 3 -R me/shop": "merge me/shop", "gh -R me/shop pr merge 3": "merge me/shop", "gh pr merge --repo=github.com/me/shop 3": "merge me/shop", "gh pr merge https://github.com/me/shop/pull/3": "merge me/shop", "cd web && gh pr merge": "merge in web",
		"gh api -X PUT repos/me/shop/pulls/3/merge": "merge me/shop", "gh api -X PUT repos/{owner}/{repo}/pulls/3/merge": "merge", "curl -X PUT https://api.github.com/repos/me/shop/pulls/3/merge": "merge me/shop", "R=me/shop; gh api -X PUT repos/$R/pulls/3/merge": "merge me/shop",
		`gh api graphql -f query='mutation { mergePullRequest(input: {pullRequestId: "x"}) { clientMutationId } }'`: "merge vague", "GH_REPO=me/x gh pr merge 3": "merge vague", "gh pr merge 3 -R $(cat x)": "merge $ vague",
		"for n in 3 4; do gh pr merge $n; done": "merge", `gh pr ${x:-merge} 3`: "merge", `m() { gh pr "$@"; }; m merge 3`: "merge", "alias g=gh; g pr merge 3": "merge", "echo 3 | xargs gh pr merge": "merge", `bash -c "gh pr merge 3"`: "merge", "echo gh pr merge 3 | sh": "merge",
		"gh pr comment 3 --body '/merge'": "merge", `python3 -c "import subprocess; subprocess.run(['gh','pr','merge','3'])"`: "merge vague",
		"curl -X PUT $API/pulls/3/merge": "merge vague", "flock x curl -X PUT https://api.github.com/repos/me/shop/pulls/3/merge": "merge me/shop", `node -e "fetch('https://api.github.com/repos/me/shop/pulls/3/merge', {method: 'PUT'})"`: "merge me/shop", "gh api -X POST repos/me/shop/merges -f base=main -f head=x": "merge me/shop", "gh api -X POST repos/me/shop/merge-upstream -f branch=main": "merge me/shop",
		"gofmt -d internal/github/merge.go": "", "test -f src/merge.go": "", "test -d src/merge": "", "tar -xzf out/merge.tgz": "", "python3 tools/merge.py -d x": "", "node scripts/merge.js --data x": "", "curl -d @out/merge.json https://example.com/x": "", "gh api -X PUT repos/me/shop/contents/docs/merge.md -f message=x": "",
		"gh pr view 3": "", "gh pr diff 3": "", "gh pr create --fill": "", "gh pr view 3 --json mergeable": "", "gh api repos/o/n/pulls/3 --jq .mergeable": "", "gh api repos/o/n/pulls/3/merge": "", "git merge main": "", "git merge-base main x": "", "gh pr list --state merged": "", `gh pr create --title "Say when a merge asks" --body "run gh pr merge 3"`: "", `git commit -m "gh pr merge 3"`: "", "echo gh pr merge 3": "", "grep 'gh pr merge' x": "",
	} {
		if got := say(Landings(c, inShop(false))); got != want {
			t.Errorf("%q: %q, want %q", c, got, want)
		}
	}
	for c, want := range map[string]string{
		"gh pr merge 3 --squash": "merge", "$a = 'pr'; gh $a merge 3": "merge", "$g = 'gh'; & $g pr merge 3": "merge", "Set-Alias g gh; g pr merge 3": "merge", "gh pr `\n merge 3": "merge", "git status; git push origin main": "push origin main", "Set-Location web; git push": "push in web HEAD",
		`git push -u origin "$(git branch --show-current)"`: "push origin HEAD", "git push origin $(git rev-parse --abbrev-ref HEAD)": "push origin HEAD", "$b = git branch --show-current; git push origin $b": "push origin HEAD", "$b = $(git branch --show-current 2>$null); git push origin $b": "push origin HEAD",
		"$b = git branch --show-current; git switch -c x; git push origin $b": "push on x true origin vague", "git -C ../x push origin $(git branch --show-current)": "push in ../x origin vague", "gofmt -d internal/github/merge.go": "",
		"git push origin $b": "push origin vague", "git commit -m 'git push origin main'": "", "gh pr view 3 --json mergeable": "", "Invoke-RestMethod -Method Put https://api.github.com/repos/me/shop/pulls/3/merge": "merge me/shop",
	} {
		if got := say(Landings(c, inShop(true))); got != want {
			t.Errorf("PowerShell: %q: %q, want %q", c, got, want)
		}
	}
}

// A command cannot keep Workmate busy, nor take its memory.
func TestLongCommandsAreReadSoon(t *testing.T) {
	r := strings.Repeat
	double := "$a = '" + r("x", 1000) + "'; " + r(`$a = "$a$a"; `, 24) // 16 GB, if all of it were filled in
	for name, c := range map[string]string{
		"variables": "a=" + r("x", 4000) + "; b=" + r("$a", 4000) + "; " + r("git push $b; ", 200), "signs": r("$ ", 8000), "in each other": r("$(", 2000) + r(")", 2000), "shells": r("bash -c '", 1000), "pipes": r("a | ", 4000) + "sh",
		"names": "git push origin " + r("x ", 8000), "a text": "gh pr create --body-file - <<'E'\n" + r("npm publish a line of text\n", 9000) + "E", "programs": r("echo x | sh; git tag x; git switch x; cd x; ", 700),
		"variables from each other": double + "git push origin $a", "the same, not to be read": double + "git push origin $a; if (", "many in one word": "a=" + r("x", 4000) + "; git push origin " + r("$a", 20_000), "many in one word of PowerShell": "$a = '" + r("x", 4000) + "'; git push origin " + r("$a", 20_000),
		"many in quotes": "a=" + r("x", 4000) + "; git push origin \"" + r("$a", 20_000) + "\"", "many words": "$a = '" + r("x", 4000) + "'; git push origin" + r(" $a", 20_000), "a long word": "git push origin " + r("x", 200_000), "set again": r("a=xx; ", 20_000) + "git push origin $a",
		"an alias": "alias a='" + r("x ", 8000) + "'; " + r("a; ", 8000), "tags": r("git tag x; ", 8000), "folders": r("cd xxxxxxxx; a; ", 8000), "names of gh": "x '" + r("gh a ", 50_000) + "'", "names and tags": "git tag " + r("x ", 20_000) + "; git push o " + r("y ", 20_000), "closed": r("$(", 9000) + r(")", 9000),
		"deep": r("(", 400_000), "deep in words": r("if ", 200_000),
	} {
		for _, power := range []bool{false, true} {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			from := time.Now()
			Release(c, inShop(power))
			list := Landings(c, inShop(power))
			took := time.Since(from)
			runtime.ReadMemStats(&after)
			size := (after.TotalAlloc - before.TotalAlloc) >> 20
			t.Logf("%s (PowerShell %v): %v, %d MB", name, power, took, size)
			if took > 5*time.Second || size > 100 { // it is about minutes; a busy computer can take a second
				t.Errorf("%s (PowerShell %v): %v, %d MB", name, power, took, size)
			}
			// What is too much cannot be known, so it can be the main branch.
			if power == strings.HasPrefix(c, "$a") && strings.Contains(c, "$a = '") && (len(list) != 1 || !list[0].Vague) {
				t.Errorf("%s: %d pushes", name, len(list))
			}
		}
	}
}

// Nothing that a command can be stops the reader.
func FuzzOutside(f *testing.F) {
	for _, c := range []string{"git push origin main", "$x = 'a'; git push $x", "a() { b; }; a", "x=${x}; gh pr $x", "@'\n", "bash <<E\nE", "git -C"} {
		f.Add(c, false)
		f.Add(c, true)
	}
	f.Fuzz(func(t *testing.T, c string, power bool) {
		Release(c, inShop(power))
		Landings(c, inShop(power))
	})
}
