package kinds

import (
	"fmt"
	"os"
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

// landed says what a list of landings is, with folders as seen from this one.
func landed(list []Landing, from string) string {
	out := []string{}
	for _, g := range list {
		s := []string{"push"}
		if g.Merge {
			s[0] = "merge"
		}
		if g.Dir == "$" {
			s = append(s, "somewhere")
		} else if rel, err := filepath.Rel(from, g.Dir); err != nil || rel != "." {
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

func TestLandings(t *testing.T) {
	say := func(list []Landing) string { return landed(list, inShop(false).Dir) }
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
		"for n in 3 4; do gh pr merge $n; done": "merge", `gh pr ${x:-merge} 3`: "merge vague", `m() { gh pr "$@"; }; m merge 3`: "merge vague", "alias g=gh; g pr merge 3": "merge", "echo 3 | xargs gh pr merge": "merge vague", `bash -c "gh pr merge 3"`: "merge", "echo gh pr merge 3 | sh": "merge",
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

// The project of a merge is the one that is merged, and not one that the command
// only talks about. Where that cannot be told, none is named.
func TestTheProjectOfAMerge(t *testing.T) {
	both := map[string]string{
		// A text, or the value of another option.
		"gh pr merge 3 --body 'as in https://github.com/me/site/pull/3'": "merge", "gh pr merge 3 -b https://github.com/me/site/pull/3": "merge", "gh pr merge 3 --body=https://github.com/me/site/pull/3 --squash": "merge",
		"gh pr merge 3 -R me/shop -t 'see https://github.com/me/site/pull/3'": "merge me/shop", "gh pr merge 3 -t '-R me/site' -R me/shop": "merge me/shop", "gh pr merge 3 -b -R -R me/shop": "merge me/shop", "gh pr merge 3 --match-head-commit abc -A a@b.c": "merge",
		"gh pr merge 3 -R me/shop -F repos/me/site/x": "merge me/shop", "gh pr comment 3 -R me/shop --body '/merge https://github.com/me/site/pull/3'": "merge me/shop",
		"gh api -X PUT repos/me/shop/pulls/3/merge -f commit_message='as repos/me/site/pulls/3/merge'": "merge me/shop", "gh api -X PUT -f x=https://github.com/me/site/pull/3 repos/me/shop/pulls/3/merge": "merge me/shop", "gh api -X PUT repos/me/shop/pulls/3/merge -f x='{owner}'": "merge me/shop",
		"curl -X PUT https://api.github.com/repos/me/shop/pulls/3/merge -d 'https://api.github.com/repos/me/site/pulls/3/merge'": "merge me/shop",

		// Each way to write it.
		"gh pr merge 3 -Rme/shop": "merge me/shop", "gh pr merge 3 -R=me/shop": "merge me/shop", "gh pr merge 3 -sdR me/shop": "merge me/shop", "gh pr merge 3 -sdRme/shop": "merge me/shop", "gh pr merge 3 --repo me/shop": "merge me/shop", "gh pr merge 3 --repo=me/shop": "merge me/shop", "gh pr -R me/shop merge 3": "merge me/shop", "gh -R me/shop pr merge 3": "merge me/shop",
		"gh pr merge 3 -R github.com/me/shop": "merge me/shop", "gh pr merge 3 -R https://github.com/me/shop": "merge me/shop", "gh pr merge https://github.com/me/shop/pull/3/files -s": "merge me/shop", "gh pr merge -s -- https://github.com/me/shop/pull/3": "merge me/shop", "gh pr merge workmate/abc": "merge", "gh pr merge '#3'": "merge",
		"gh pr merge https://github.com/me/shop/pull/3 -R ME/Shop": "merge ME/Shop",

		// More of them, each with its own.
		"gh pr merge 3 -R me/shop; gh pr merge 4 -R me/site": "merge me/shop; merge me/site", "gh pr merge 3; gh pr merge https://github.com/me/site/pull/3; gh pr merge 4": "merge; merge me/site", "gh pr merge 3; cd ../site; gh pr merge 3": "merge; merge in ../site",

		// It cannot be told.
		"gh pr merge https://github.com/me/site/pull/3 -R me/shop": "merge vague", "gh pr merge 3 -R me/shop -R me/site": "merge vague", "gh pr merge 3 -R me/shop --repo me/site": "merge vague", "gh pr merge 3 -R": "merge vague", "gh pr merge 3 --new-option me/site -R me/shop": "merge vague",
		"gh pr merge 3 -R example.com/me/shop": "merge vague", "gh pr merge https://example.com/me/shop/pull/3": "merge vague", "gh pr merge https://notgithub.com/me/shop/pull/3": "merge vague", "gh api --hostname example.com -X PUT repos/me/shop/pulls/3/merge": "merge vague", "curl -X PUT https://example.com/api/v3/repos/me/shop/pulls/3/merge": "merge vague",
		"gh pr merge $(cat x)": "merge vague", "gh pr merge 3 $MORE": "merge vague", "gh merge-it 3 -R me/shop": "merge vague",
		"gh api -X PUT repos/me/shop/../site/pulls/3/merge": "merge vague", "curl -X PUT https://api.github.com/repos/me/shop/pulls/3/merge https://api.github.com/repos/me/site/pulls/3/merge": "merge vague", "curl -K x -X PUT https://api.github.com/repos/me/shop/pulls/3/merge": "merge vague",
		"flock x gh pr merge 3 -b https://github.com/me/shop/pull/3": "merge vague",
	}
	unix := map[string]string{
		"gh api -X PUT repos/{owner}/site/pulls/3/merge": "merge vague", "GH_HOST=example.com gh pr merge 3 -R me/shop": "merge me/shop vague",
		"curl -s -H \"Authorization: token $TOKEN\" -X PUT https://api.github.com/repos/me/shop/pulls/3/merge": "merge me/shop", "curl -X PUT $URL -d https://api.github.com/repos/me/shop/pulls/3/merge": "merge vague",
		"for r in me/shop me/site; do gh pr merge 3 -R $r; done": "merge me/shop; merge me/site", `for r in me/shop me/site; do gh pr merge 3 -R "$r"; done`: "merge me/shop; merge me/site", `for r in shop site; do gh pr merge 3 -R "me/$r" --squash; done`: "merge me/shop; merge me/site",
		"for p in 3 https://github.com/me/site/pull/4; do gh pr merge $p; done": "merge; merge me/site", "for n in 3 4; do gh pr merge $n -R me/shop; done": "merge me/shop", "for n in 3 4; do gh pr merge $n -s; done": "merge",
		"R=; if ls x; then R='-R me/site'; fi; gh pr merge 3 $R": "merge; merge me/site", "R=me/site; R=me/shop; gh pr merge 3 -R $R": "merge me/site; merge me/shop", "cat x | xargs gh pr merge -R me/shop": "merge me/shop vague", "(cd ../site; gh pr merge 3); gh pr merge 3": "merge in ../site; merge", "[ -e x ] && cd ../site; gh pr merge 3": "merge; merge in ../site",
	}
	power := map[string]string{
		"gh pr merge (Get-Content x)": "merge vague", "gh pr merge 3 -R (Get-Content x)": "merge vague", "gh pr merge 3 @more": "merge vague", "$r = 'me/shop'; gh pr merge 3 -R $r": "merge me/shop", "$r = 'me/shop'; if (Test-Path x) { $r = 'me/site' }; gh pr merge 3 -R $r": "merge me/site vague",
		"foreach ($n in 3, 4) { $r = 'me/shop'; gh pr merge 3 -R $r }": "merge me/shop", "$r = 'me/shop'; $r = (Get-Content x); gh pr merge 3 -R $r": "merge $ vague", "$env:GH_HOST = 'example.com'; gh pr merge 3 -R me/shop": "merge me/shop vague",
		"irm -Method Put -Uri https://api.github.com/repos/me/shop/pulls/3/merge -Body 'https://github.com/me/site/pull/3'": "merge me/shop", "Invoke-RestMethod -Method:Put https://api.github.com/repos/me/shop/pulls/3/merge -Headers $h": "merge me/shop",
	}
	for _, x := range []struct {
		power bool
		list  map[string]string
	}{{false, both}, {true, both}, {false, unix}, {true, power}} {
		for c, want := range x.list {
			if got := landed(Landings(c, inShop(x.power)), inShop(false).Dir); got != want {
				t.Errorf("PowerShell %v: %q: %q, want %q", x.power, c, got, want)
			}
		}
	}
}

// Each repository of a command is judged by its own branch and tags.
func TestEachRepositoryByItsOwn(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shop/.git/objects", "shop/.git/refs", "shop/web", "shop/empty/.git", "site/.git/objects", "site/.git/refs", "site/web", "copy", "loose"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(name)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"shop/.git/HEAD", "site/.git/HEAD", "copy/.git"} { // copy is another copy of shop, with the same tags
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(name)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shop := filepath.Join(home, "shop")
	both := map[string]string{
		"git switch -c x; cd ../site; git push": "push in ../site HEAD", "git switch -c x; git -C ../site push": "push in ../site HEAD", "git -C ../site switch -c x; git push": "push HEAD", "git -C ../site checkout main; git push origin HEAD": "push origin HEAD",
		"cd ../site; git switch -c x; cd ../shop; git push": "push HEAD", "cd ../site; git switch -c x; git push; cd ../shop; git push": "push in ../site on x true HEAD; push HEAD",
		// A chain that comes back.
		"git switch main; cd ../site; git push; cd ../shop; git push": "push in ../site HEAD; push on main true HEAD", "git switch main; cd ../site; git switch -c y; git push; cd ../shop; git push": "push in ../site on y true HEAD; push on main true HEAD",
		"pushd ../site; git switch -c x; popd; git push": "push in ../site on x true HEAD; push somewhere HEAD vague; push on x true HEAD", "git switch main; pushd ../site; popd; git push": "push in ../site HEAD; push somewhere HEAD vague; push HEAD", "popd; git push": "push HEAD; push somewhere HEAD",
		// The same repository in another folder.
		"git switch main; cd web; git push": "push in web on main true HEAD", "cd web; git switch main; cd ..; git push": "push on main true HEAD", "git switch main; cd empty; git push": "push in empty HEAD vague", "git switch main; git -C web push": "push in web on main true HEAD",
		"git switch -c x; cd ../copy; git push": "push in ../copy HEAD",
		// It cannot be told.
		"git switch -c x; cd ../loose; git push": "push in ../loose HEAD vague", "git switch -c x; cd ../loose; git push origin y": "push in ../loose origin y", "cd ../loose; git switch -c x; git push": "push in ../loose on x true HEAD", "git switch -c x; cd ../gone; git push": "push in ../gone HEAD vague",
		"git switch -c x; git --git-dir ../site/.git push": "push on x true $ HEAD vague", "git --git-dir=../site/.git push origin x": "push $ x vague", "git --work-tree ../site switch -c x; git push": "push HEAD vague",
		"git switch -c x; cd -; git push": "push somewhere HEAD vague; push HEAD vague", "cd -; git switch -c x; git push": "push somewhere on x true HEAD; push on x true HEAD", "cd -; git switch -c x; cd -; git push": "push somewhere HEAD vague; push HEAD vague",
		"git -C ~/site push": "push in ../site HEAD",
	}
	unix := map[string]string{
		// What another shell does stays there.
		"(cd ../site && git switch -c x); git push": "push HEAD", "(cd ../site && git push); git push": "push in ../site HEAD; push HEAD", "x=$(cd ../site && git log); git push": "push HEAD", "bash -c 'cd ../site; git switch -c x'; git push": "push HEAD", "cd ../site && sleep 9 & git push": "push HEAD", "{ cd ../site; ls; } | cat; git push": "push HEAD",
		"eval 'cd ../site'; git push": "push in ../site HEAD", "{ cd ../site; }; git push": "push in ../site HEAD",
		// It can be in one or the other.
		"cd ../site && ls; git push": "push in ../site HEAD", "cd ../site || exit 1; git push": "push in ../site HEAD", "cd ../site || { echo no; exit 1; }; git push": "push in ../site HEAD", "cd ../site || true; git push": "push in ../site HEAD; push HEAD", "ls x && cd ../site && git push": "push in ../site HEAD", "ls x && cd ../site; git push": "push HEAD; push in ../site HEAD",
		"if ls x; then cd ../site; fi; git push": "push in ../site HEAD; push HEAD", "if ls x; then cd ../site; else cd web; fi; git push": "push in ../site HEAD; push in web HEAD", "case $x in a) cd ../site;; esac; git push": "push HEAD; push in ../site HEAD", "ls x && cd ../site; git switch -c x; cd ../shop; git push": "push HEAD vague",
		"ls x && cd ../site; git switch -c x; git push": "push on x true HEAD; push in ../site on x true HEAD",
		// More of them in a loop.
		"for r in ../shop ../site; do git -C $r push; done": "push HEAD; push in ../site HEAD", `for r in shop site; do git -C "../$r" push origin HEAD; done`: "push origin HEAD; push in ../site origin HEAD", "for r in ../shop ../site; do cd $r; git push; done": "push $ HEAD vague; push in ../site $ HEAD vague", "for r in ../shop ../site; do (cd $r && git switch -c x && git push); done": "push on x true HEAD; push in ../site on x true HEAD",
		"for i in 1 2; do git push; cd ../site; done": "push $ HEAD vague; push in ../site $ HEAD vague",
		// Where a function runs is not known.
		"p() { git push; }; cd ../site; p":               "push $ HEAD vague; push in ../site $ HEAD vague",
		"p() { git push; }; git switch main; p":          "push $ HEAD vague",
		"git switch -c x; GIT_DIR=../site/.git git push": "push $ HEAD vague", "env -C ../site git push": "push $ HEAD vague", "cat x | xargs git push origin": "push $ HEAD vague",
		// Tags.
		"git tag autumn; git push origin autumn": "push origin", "git tag autumn; cd ../site; git push origin autumn": "push in ../site origin autumn", "git tag autumn; cd ../copy; git push origin autumn": "push in ../copy origin", "git tag autumn; cd ../loose; git push origin autumn": "push in ../loose origin", "git tag autumn; cd ../site; cd ../shop/web; git push origin autumn": "push in web origin",
		"alias n=; n; git push": "push HEAD",
	}
	power := map[string]string{
		"if (Test-Path x) { Set-Location ../site }; git push": "push HEAD; push in ../site HEAD", "Set-Location -Path ../site -ErrorAction Stop; git push": "push in ../site HEAD", "Push-Location ../site; git switch -c x; Pop-Location; git push": "push in ../site on x true HEAD; push somewhere HEAD vague; push on x true HEAD", "cd ../site && git status; git push": "push in ../site HEAD", "ls x && cd ../site; git push": "push HEAD; push in ../site HEAD",
		"cd ../site || exit 1; git push": "push in ../site HEAD", "cmd /c 'cd /d ../site & git push'; git push": "push in ../site HEAD; push HEAD", "powershell -Command 'cd ../site'; git push": "push HEAD", "git push origin (Get-Content x)": "push $ HEAD vague", "Set-Location (Get-Content x); git push": "push HEAD; push somewhere HEAD",
		"git switch -c x; $env:GIT_DIR = '../site/.git'; git push": "push $ HEAD vague", "foreach ($i in 1, 2) { git push; cd ../site }": "push $ HEAD vague; push in ../site $ HEAD vague",
	}
	for _, x := range []struct {
		power bool
		list  map[string]string
	}{{false, both}, {true, both}, {false, unix}, {true, power}} {
		for c, want := range x.list {
			w := Where{Power: x.power, Dir: shop, Home: home, Look: func(string) bool { return true }}
			if got := landed(Landings(c, w), shop); got != want {
				t.Errorf("PowerShell %v: %q: %q, want %q", x.power, c, got, want)
			}
		}
	}
	for c, want := range map[string]bool{"f() { cd ../site; }; git tag autumn; f; git push origin autumn": true, "git tag autumn; git push origin autumn": true, "git tag autumn; cd ../site; git push origin autumn": false, "git tag autumn; cd ../copy; git push origin autumn": true, "git tag autumn; cd ../loose; git push origin autumn": true} {
		if got := Release(c, Where{Dir: shop, Look: func(string) bool { return true }}); (got != "") != want {
			t.Errorf("%q is a release: %q", c, got)
		}
	}

	// Where there may be no look, it cannot be told.
	looked := false
	for _, w := range []Where{{Dir: shop}, {Dir: shop, Look: func(string) bool { looked = true; return false }}} {
		if got := landed(Landings("git switch -c x; cd ../site; git push", w), shop); got != "push in ../site HEAD vague" {
			t.Errorf("without a look: %q", got)
		}
	}
	if !looked {
		t.Error("it did not ask whether it may look")
	}
}

// What may not have run, or ran in a folder that depends on that, counts as not
// known: then a person is asked. The first of each list is how it was found.
func TestWhatMayNotHaveRunIsNotKnown(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shop/web", "site/web"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(name)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"shop", "site"} {
		for _, in := range []string{"objects", "refs", "HEAD"} {
			if err := os.MkdirAll(filepath.Join(home, name, ".git", in), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	const both, unix, power = "both", "unix", "power"
	for _, x := range []struct {
		what, shell string
		list        []string
	}{
		{"popd", unix, []string{
			"f() { pushd ../site; git pull || return 1; popd; }; f; git push", "for i in 1 2; do pushd ../site; git pull || continue; popd; done; git push", "for i in 1 2; do pushd ../site; git pull || break; popd; done; git push", "bash -c 'pushd ../site; ls x && popd; git push'", "pushd ../site; ls x && popd; git push", "pushd ../site; popd || true; git push",
			"f() { cd ../site; git pull || return 1; cd ../shop; }; f; git push", "for i in 1 2; do cd ../site; git pull || continue; cd ../shop; done; git push", "while ls x; do cd ../site; git pull || break; cd ../shop; done; git push",
		}},
		{"popd", both, []string{"pushd ../site; pushd ../gone; popd; gh pr merge 3", "pushd ../site; popd; git push", "pushd ../site; popd; popd; git push", "popd; gh pr merge 3"}},
		{"popd", power, []string{
			"function F { Push-Location ../site; git pull; if (!$?) { return }; Pop-Location }; F; git push", "try { Push-Location ../site; git pull; Pop-Location } catch { }; git push", "foreach ($i in 1, 2) { pushd ../site; git pull; if (!$?) { continue }; popd }; git push", "foreach ($i in 1, 2) { cd ../site; git pull; if (!$?) { continue }; cd ../shop }; git push",
			"function F { cd ../site; git pull; if (!$?) { return }; cd ../shop }; F; gh pr merge 3",
		}},
		{"a function", power, []string{
			"function Sync { git switch main }; cd ../site; Sync; git push", "function Sync($x) { git switch main }; cd ../site; Sync; git push", "function Sync\n{ git switch main }\ncd ../site; Sync; git push", "filter Sync { git switch main }; cd ../site; Sync; git push", "$s = { git switch main }; cd ../site; & $s; git push", "function Go { cd ../site }; Go; git push",
			"function Go { cd .. }; cd ../site/web; Go; git push", "function Sync { git switch main }; git switch -c y; Sync; git push", "function Put { git push }; cd ../site; Put", "function Put { gh pr merge 3 }; cd ../site; Put", "Invoke-Command -ScriptBlock { git push }", "function A { if ($x) { git switch main } }; cd ../site; A; git push",
		}},
		{"a function", unix, []string{
			"sync() { git switch main; }; cd ../site; sync; git push", "function sync { git switch main; }; cd ../site; sync; git push", "sync() { git switch main; }; git switch -c y; time sync; git push", "go() { cd ..; }; cd ../site/web; go; git push", "put() { git push; }; cd ../site; put", "put() { gh pr merge 3; }; cd ../site; eval put", "sync() (git switch main); cd ../site; sync; git push",
		}},
		{"a loop", power, []string{
			"foreach ($i in 1, 2) { git switch main; cd ../site }; git push", "for ($i = 0; $i -lt 2; $i++) { git switch main; cd ../site }; git push", "while ($x) { git switch main; cd ../site }; git push", "do { git switch main; cd ../site } while ($x); git push", "1..2 | ForEach-Object { git switch main; cd ../site }; git push", "1..2 | % { git switch main; cd ../site }; git push", "foreach ($i in 1, 2)\n{\ngit switch main\ncd ../site\n}\ngit push",
			"foreach ($i in 1, 2) { git push; git switch main }", "cmd /c 'for /L %i in (1,1,2) do (git switch main & cd ../site) & git push'",
		}},
		{"a loop", unix, []string{"for i in 1 2; do git switch main; cd ../site; done; git push", "while ls x; do git switch main; cd ../site; done; git push", "until ls x; do git switch main; cd ../site; done; git push", "for ((i=0; i<2; i++)); do git switch main; cd ../site; done; git push", "for i in 1 2; do git push; git switch main; done"}},
		{"a step that may not have run", both, []string{
			"git switch main; ls x && git switch -c y; git -C ../site switch main; git push", "git switch main; ls x && git checkout -b y; git push", "git switch main; ls x || git switch -c y; git push", "git switch main; ls x && ls y && git switch -c y; git push", "git switch main; git switch -c y || ls; git push", "git switch main; ls x && git switch -c y; gh pr merge 3; git push origin HEAD",
		}},
		{"a step that may not have run", unix, []string{
			"git switch main; if ls x; then git switch -c y; fi; git push", "git switch main; if ls x; then ls; else git switch -c y; fi; git push", "git switch main; if git switch -c y; then ls; fi; git push", "git switch main; for i in $x; do git switch -c y; done; git push", "git switch main; while ls x; do git switch -c y; done; git push", "git switch main; case $x in a) git switch -c y;; esac; git push",
			"{ ls; git push; } | git switch main", "{ ls; git push; } & git switch main", "coproc { ls; git push; }; git switch main", "git switch main; bash -c 'exit; git switch -c y'; git push", "git switch main; (ls x || exit 1; git switch -c y); git push", "git switch main; git switch -c y & git push", "git switch main; ls x && { git switch -c y; }; git push", "git switch main; ls x && eval 'git switch -c y'; git push", "git switch main; x=$(ls x && git switch -c y); git push", "coproc { git switch -c y; }; git push",
		}},
		{"a step that may not have run", power, []string{
			"git switch main; if (Test-Path x) { git switch -c y }; git push", "git switch main; if (Test-Path x) { ls } else { git switch -c y }; git push", "git switch main; try { ls x; git switch -c y } catch { }; git push", "git switch main; foreach ($i in $x) { git switch -c y }; git push", "git switch main; cmd /c 'ls x && git switch -c y'; git push", "git switch main; cmd /c 'if exist x (git switch -c y) & git push'",
		}},
		{"a quote", power, []string{
			"gh pr merge 3 --body \"see `\" -R me/site\"", "gh pr merge 3 --body \"see \"\" -R me/site \"\" x\"", "gh pr merge 3 --body 'see \" -R me/site \" x'", "gh pr merge 3 --body \"$(Get-Content \"a\")\" -R me/site", "gh pr merge 3 --body \u201csee\" -R me/site \"x\u201d", "gh pr merge 3 --body a,-R,me/site", "gh pr merge 3 --body a{b}c -R me/site",
			"gh pr merge 3 --body @\"\nsee \" -R me/site \"\n\"@", "cmd /c \"gh pr merge 3 --body 'see -R me/site x'\"", "cmd /c 'gh pr merge 3 --body ^\"see -R me/site ^\"'",
		}},
		{"a path", both, []string{
			`cd "$X/.."; git push`, `cd "$X/../shop"; git push`, `cd "$X/web"; cd ../..; git push`, `git -C "$X/.." push`, `git -C "$X/.." push origin x`, `cd "$X/.."; gh pr merge 3`, `git switch -c y; cd "$X/.."; git push`, `pushd "$X/.."; git push`, "cd ~else/..; git push", "cd */..; git push", `git -C "$X/.." switch main; git push`,
		}},
		{"a path", power, []string{"cd $env:X/..; git push", "Set-Location \"$X\\..\"; git push", "cd (Get-Content x)/..; git push", "cmd /c 'cd %X%/.. & git push'"}},
	} {
		for _, in := range []bool{false, true} {
			if x.shell == unix && in || x.shell == power && !in {
				continue
			}
			for _, c := range x.list {
				list := Landings(c, Where{Power: in, Dir: filepath.Join(home, "shop"), Home: home, Look: func(string) bool { return true }})
				if !slices.ContainsFunc(list, func(g Landing) bool { return g.Vague || strings.Contains(g.Dir, "$") }) {
					t.Errorf("%s (PowerShell %v): %q: %q", x.what, in, c, landed(list, filepath.Join(home, "shop")))
				}
			}
		}
	}

	// These are known.
	for c, want := range map[string]string{
		"gh pr merge 3 --body \"see `$x\"": "merge", "gh pr merge 3 --body \"a `n b\" -R me/shop": "merge me/shop", "gh pr merge 3 --body see` -R` me/site": "merge", "gh pr merge 3 --squash 2>&1": "merge", "gh pr merge 3 --body 'it''s'": "merge",
		"git switch -c y && git push": "push on y true HEAD", "if (Test-Path x) { git switch -c y; git push }": "push on y true HEAD", "git switch -c y; if (Test-Path x) { git push }": "push on y true HEAD", "foreach ($i in 1, 2) { gh pr merge 3 }": "merge",
	} {
		if got := landed(Landings(c, inShop(true)), inShop(true).Dir); got != want {
			t.Errorf("PowerShell: %q: %q, want %q", c, got, want)
		}
	}
	for c, want := range map[string]string{
		"ls x && git switch -c y && git push": "push on y true HEAD", "ls x && { git switch -c y; git push; }": "push on y true HEAD", "git switch -c y || exit 1; git push": "push on y true HEAD", "git switch -c y 2>&1 | tail -1; git push": "push on y true HEAD", "if ls x; then git switch -c y; git push; fi": "push on y true HEAD",
		"for b in x y; do git switch $b; git push origin $b; done": "push origin x,y",
	} {
		if got := landed(Landings(c, inShop(false)), inShop(false).Dir); got != want {
			t.Errorf("%q: %q, want %q", c, got, want)
		}
	}
}

// A command cannot keep Workmate busy, nor take its memory.
// A folder that the command goes to can have a rule that says no. So it is
// judged too, also where a loop, a function or a step back makes it unsure.
func TestAFolderThatIsNamedIsJudged(t *testing.T) {
	start, site := inShop(false).Dir, filepath.Join(filepath.Dir(inShop(false).Dir), "site")
	const deep = "../../../site" // from the copy of a session; twice is somewhere else
	copy := filepath.Join(start, ".workmate", "one")
	both := []string{
		"pushd " + deep + "; cd web; popd; git push", "cd " + deep + "; pushd web; popd; git push", "cd " + deep + "; cd web; cd -; git push", "cd " + deep + "; pushd web; pushd; git push", "cd " + deep + "; pushd web; popd; git switch -c b; git push", "cd " + deep + "; pushd web; popd; cd web; cd ..; git push",
		"pushd web; popd; cd " + deep + "; git push", "pushd web; popd; git -C " + deep + " push", "pushd web; git push origin x; popd; git -C " + deep + " push",
	}
	unix := []string{
		"for i in 1 2; do git switch -c b; cd " + deep + "; done; git push", "while ls x; do git switch -c b; cd " + deep + "; done; git push", "until ls x; do git switch -c b; cd " + deep + "; done; git push", "for ((i=0; i<2; i++)); do git checkout -b b; cd " + deep + "; done; git push", "for i in 1 2; do for j in 1 2; do git switch -c b; cd " + deep + "; done; done; git push",
		"for i in 1 2; do git switch -c b; cd " + deep + "; git push; done", "for i in 1 2; do git push; git switch -c b; cd " + deep + "; done", "for i in 1 2; do cd " + deep + "; break; cd web; done; git push", "for i in 1 2; do cd " + deep + "; ls x && continue; cd web; done; git push",
		"go() { cd " + deep + "; }; cd web; go; git push", "go() { cd ../site; }; cd ../..; go; git push", "put() { git -C ../site push; }; cd ../..; put", "go() { git switch -c b; cd " + deep + "; cd web; }; go; git push", "put() { git push; }; cd " + deep + "; put", "put() { git push; }; cd " + deep + "; cd /tmp; cd -; put",
		"for d in a b c d e f g h " + deep + "; do (cd $d; git push origin x); done", "for d in a b c d e f g h " + deep + " i; do cd $d; git push origin x; done",
	}
	power := []string{
		"foreach ($i in 1, 2) { git switch -c b; cd " + deep + " }; git push", "1..2 | % { git switch -c b; cd " + deep + " }; git push", "do { git switch -c b; cd " + deep + "; cd web } while ($x); git push", "foreach ($i in 1, 2) { cd " + deep + "; if ($x) { break }; cd web }; git push", "foreach ($i in 1, 2) { git push; cd " + deep + " }",
		"cmd /c 'for /L %i in (1,1,2) do (git switch -c b & cd " + deep + ") & git push'", "function Go { cd " + deep + " }; cd web; Go; git push", "function Put { git push }; cd " + deep + "; Put", "$put = { git push }; cd " + deep + "; & $put", "Set-Location " + deep + "; Push-Location web; Pop-Location; git push",
	}
	for i, list := range [][]string{both, unix, both, power} {
		w := Where{Power: i > 1, Dir: copy}
		for _, c := range list {
			if !slices.ContainsFunc(Landings(c, w), func(g Landing) bool { return g.Dir == site }) {
				t.Errorf("PowerShell %v: a push there is not judged: %q: %q", w.Power, c, landed(Landings(c, w), copy))
			}
			if c = strings.NewReplacer("git push origin x", "gh pr view 3", "git push", "gh pr view 3").Replace(c); !strings.Contains(c, "-C") && !slices.Contains(AtGitHub(c, w), site) {
				t.Errorf("PowerShell %v: gh there is not judged: %q: %q", w.Power, c, AtGitHub(c, w))
			}
		}
	}

	// It is not judged where nothing runs there.
	for _, c := range []string{"(cd " + deep + "; ls); git push", "git push; pushd " + deep + "; ls; popd", "for i in 1 2; do (cd " + deep + "; ls); done; git push", "git push origin x; cd " + deep} {
		if list := Landings(c, Where{Dir: copy}); slices.ContainsFunc(list, func(g Landing) bool { return g.Dir == site }) {
			t.Errorf("%q: %q", c, landed(list, copy))
		}
	}
	for _, back := range []string{"..", "../", `..\`} { // the folder around it is not named
		if list := Landings("foreach ($d in 'web', 'app') { cd web; git pull; cd "+back+" }; git push", Where{Power: true, Dir: copy}); slices.ContainsFunc(list, func(g Landing) bool { return g.Dir == filepath.Dir(copy) }) {
			t.Errorf("%q", landed(list, copy))
		}
	}
}

// A program can read a \ before a closing quote as if the text goes on. Then
// what comes after it does not name the project.
func TestABackslashBeforeAQuote(t *testing.T) {
	known := func(c string) bool {
		list := Landings(c, inShop(true))
		return len(list) == 1 && !list[0].Vague
	}
	for _, c := range []string{
		`cmd /c 'gh pr merge 3 --body "see \" -R me/site"'`, `cmd /c 'gh pr merge 3 --body "see\" -R me/site"'`, `cmd /c 'gh pr merge 3 --body see\" -R me/site"'`, `cmd /c 'gh pr merge 3 --body "see \\\" -R me/site"'`,
		`gh pr merge 3 --body "see \" -R me/site`, `gh pr merge 3 --body 'see \' -R me/site`, `gh pr merge 3 --body "see this\" -R me/site`, `gh pr merge 3 --body "see "'x\' -R me/site`, `$t = "see \"; gh pr merge 3 --body $t -R me/site`, `$t = 'see '; gh pr merge 3 --body "$t\" -R me/site`, "gh pr merge 3 --body @\"\nsee \\\n\"@ -R me/site", "gh pr merge 3 --body see` \\ -R me/site",
	} {
		if known(c) {
			t.Errorf("the project is known: %q: %q", c, landed(Landings(c, inShop(true)), inShop(true).Dir))
		}
	}
	for _, c := range []string{`gh pr merge 3 --body "see \n this" -R me/site`, `gh pr merge 3 --body "see\" -R me/site`, `cmd /c 'gh pr merge 3 --body "see a\b" -R me/site'`, `ls "my dir\"; gh pr merge 3 -R me/site`} {
		if !known(c) {
			t.Errorf("the project is not known: %q: %q", c, landed(Landings(c, inShop(true)), inShop(true).Dir))
		}
	}
	for _, c := range []string{`cd "..\my site\"; git push`, `cmd /c 'cd "..\my site\" & git push'`} { // no program gets that
		if list := Landings(c, inShop(true)); len(list) != 1 || list[0].Vague || strings.Contains(list[0].Dir, "$") {
			t.Errorf("the folder is not known: %q: %q", c, landed(list, inShop(true).Dir))
		}
	}
}

// PowerShell asks git for the branch of now between brackets.
func TestTheBranchOfNowInPowerShell(t *testing.T) {
	for c, want := range map[string]string{
		"git push -u origin (git branch --show-current)": "push origin HEAD", "git push origin (git rev-parse --abbrev-ref HEAD)": "push origin HEAD", "git push origin ( git symbolic-ref --short HEAD 2>$null )": "push origin HEAD", "git push -u origin (git branch --show-current) --force; ls": "push origin HEAD", "git switch -c y; git push -u origin (git branch --show-current)": "push on y true origin HEAD",
		"if ($x) { git push -u origin (git branch --show-current)}": "push origin HEAD", "git -C ../x push origin (git -C ../x branch --show-current)": "push in ../x origin HEAD",
		// Only that, and of the same folder.
		"git -C ../x push origin (git branch --show-current)": "push in ../x origin vague", "git push origin (git -C ../x branch --show-current)": "push origin vague", "git push origin (git branch --show-current; echo x)": "push $ HEAD vague", "git push origin (git branch)": "push $ HEAD vague", "git push origin (git branch --show-current),main": "push $ HEAD vague",
		"git push origin (git\nbranch --show-current)": "push $ HEAD vague", "git push origin HEAD:(git branch --show-current)": "push $ all vague", "git push origin (git branch --show-current)x": "push $ HEAD vague", "git push origin (git branch --show-current).Trim()": "push $ HEAD vague", "cmd /c 'git push origin (git branch --show-current)'": "push $ HEAD vague",
	} {
		if got := landed(Landings(c, inShop(true)), inShop(true).Dir); got != want {
			t.Errorf("%q: %q, want %q", c, got, want)
		}
	}
}

func TestLongCommandsAreReadSoon(t *testing.T) {
	r := strings.Repeat
	double := "$a = '" + r("x", 1000) + "'; " + r(`$a = "$a$a"; `, 24) // 16 GB, if all of it were filled in
	for name, c := range map[string]string{
		"variables": "a=" + r("x", 4000) + "; b=" + r("$a", 4000) + "; " + r("git push $b; ", 200), "signs": r("$ ", 8000), "in each other": r("$(", 2000) + r(")", 2000), "shells": r("bash -c '", 1000), "pipes": r("a | ", 4000) + "sh",
		"names": "git push origin " + r("x ", 8000), "a text": "gh pr create --body-file - <<'E'\n" + r("npm publish a line of text\n", 9000) + "E", "programs": r("echo x | sh; git tag x; git switch x; cd x; ", 700),
		"variables from each other": double + "git push origin $a", "the same, not to be read": double + "git push origin $a; if (", "many in one word": "a=" + r("x", 4000) + "; git push origin " + r("$a", 20_000), "many in one word of PowerShell": "$a = '" + r("x", 4000) + "'; git push origin " + r("$a", 20_000),
		"many in quotes": "a=" + r("x", 4000) + "; git push origin \"" + r("$a", 20_000) + "\"", "many words": "$a = '" + r("x", 4000) + "'; git push origin" + r(" $a", 20_000), "a long word": "git push origin " + r("x", 200_000), "set again": r("a=xx; ", 20_000) + "git push origin $a",
		"an alias": "alias a='" + r("x ", 8000) + "'; " + r("a; ", 8000), "tags": r("git tag x; ", 8000), "folders": r("cd xxxxxxxx; a; ", 8000), "steps back": r("pushd xx; popd; git push; ", 3000), "steps back from many": r("cd xx; ", 1000) + r("popd; gh pr view; ", 4000), "names of gh": "x '" + r("gh a ", 50_000) + "'", "names and tags": "git tag " + r("x ", 20_000) + "; git push o " + r("y ", 20_000), "closed": r("$(", 9000) + r(")", 9000),
		"deep": r("(", 400_000), "deep in words": r("if ", 200_000), "loops in each other": r("for i in a b; do cd $i; ", 100) + "git push; " + r("done; ", 100), "functions": r("f() { cd x; f; }; f; ", 500), "many ways": "for a in 1 2 3 4 5 6 7 8 9; do b=$a; " + r("cd $a$b; git push; ", 300) + "done", "blocks": r("if (x) { cd y; git push; ", 500) + r("}", 500), "loops": r("foreach (x) { cd y; git push; ", 500) + r("}", 500),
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
