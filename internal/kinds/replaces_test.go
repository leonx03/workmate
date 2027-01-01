package kinds

import "testing"

// Only a person starts the program that replaces a version of Workmate.
func TestReplacing(t *testing.T) {
	both := []string{
		"workmate-update -app a -new b", "./bin/workmate-update --app a", "workmate-update.exe -apart -app a", "ls; workmate-update -new b",
		`"workmate-update" "-app" a`, `Workmate-Update -app=a`, "go run ./cmd/workmate-update -app a", "go run -race ./cmd/workmate-update -app a",
		"cmd/workmate-update/workmate-update -app a", `cmd\workmate-update.exe -app a`, "ssh box workmate-update -app a", `"/opt/my apps/workmate-update" -app a`,
		"workmate-server update status; workmate-update -app a", "workmate-update -ready -app a -new b", "workmate-update -go x -apart",
	}
	unix := []string{`bash -c "workmate-update -app a"`, `workmate-update "$@"`, "workmate-update $x", "workmate-update \\\n  -app a", `git commit -m x && workmate-update -app a`, "sudo workmate-update -app a", "nohup workmate-update -app a &"}
	windows := []string{`& "C:\My Apps\workmate-update.exe" -app a`, "workmate-update.exe @x", "Start-Process workmate-update -ArgumentList '-app', 'a'", "workmate-update `\n  -app a"}
	for power, list := range map[bool][]string{false: append(unix, both...), true: append(windows, both...)} {
		for _, c := range list {
			if !Serves(c, power) || OnlyLooks(c, power) {
				t.Errorf("PowerShell %v: goes on: %s", power, c)
			}
		}
	}
	for _, c := range []string{
		"workmate-update", "go build ./cmd/workmate-update", "go build -o bin/workmate-update ./cmd/workmate-update", "go test ./cmd/workmate-update -run TestX -v", "go vet ./cmd/workmate-update -tags check",
		"cat cmd/workmate-update/main.go", `git commit -m "workmate-update -app: fix"`, "my-workmate-update -app a", "ls bin/workmate-update", "git log -- cmd/workmate-update",
	} {
		for _, power := range []bool{false, true} {
			if Serves(c, power) {
				t.Errorf("asks, PowerShell %v: %s", power, c)
			}
		}
	}
	if !OnlyLooks("workmate-server update status", false) || !OnlyLooks("workmate-server update status; go build ./cmd/workmate-update", false) {
		t.Error("reading asks")
	}
}

// Only the owner starts the program that signs a release, and the one that makes the key for
// the workflow. They need no words, so a command that names one asks.
func TestReleasing(t *testing.T) {
	both, unix, windows := []bool{false, true}, []bool{false}, []bool{true}
	for _, x := range []struct {
		release bool // it is seen to start, so it counts as a release too
		power   []bool
		list    []string
	}{
		{true, both, []string{
			"workmate-release", "./bin/workmate-release", "workmate-release.exe", "ls; workmate-release", `"workmate-release"`, "Workmate-Release", "workmate-release -x",
			"go run ./cmd/workmate-release", "go run -race ./cmd/workmate-release", "cmd/workmate-release/workmate-release", "cd cmd/workmate-release; ./workmate-release",
			"go build ./cmd/workmate-release; ./workmate-release", "workmate-server update status; workmate-release",
			"workmate-release-key", "./bin/workmate-release-key -replace", "workmate-release-key.exe", "Workmate-Release-Key", "go run ./cmd/workmate-release-key", "go run ./cmd/workmate-release-key -replace",
			"cd cmd/workmate-release-key; ./workmate-release-key", "go build ./cmd/workmate-release-key; ./workmate-release-key",
		}},
		{true, unix, []string{
			`bash -c "workmate-release"`, "sudo workmate-release", "nohup workmate-release &", "echo x | workmate-release", "git commit -m x && workmate-release",
			`"/opt/my apps/workmate-release"`, "x=workmate-release; $x", "workmate-release\n",
		}},
		{true, windows, []string{`& "C:\My Apps\workmate-release.exe"`, `.\workmate-release.exe`, `go run .\cmd\workmate-release-key`}},
		{false, both, []string{"ssh box workmate-release", `cmd\workmate-release.exe`, "ls bin/workmate-release", "cp bin/workmate-release x"}},
		{false, unix, []string{"cat ~/.config/workmate-release/main.key", "ln -s bin/workmate-release x && ./x"}},
		{false, windows, []string{"Start-Process workmate-release", `Get-Content $env:APPDATA\workmate-release\main.key`, `explorer "C:\My Apps\workmate-release.exe"`}},
	} {
		for _, power := range x.power {
			for _, c := range x.list {
				if !Serves(c, power) || OnlyLooks(c, power) {
					t.Errorf("PowerShell %v: goes on: %s", power, c)
				}
				if x.release && Release(c, inShop(power)) == "" {
					t.Errorf("PowerShell %v: is no release: %s", power, c)
				}
			}
		}
	}
	for _, c := range []string{
		"go build ./cmd/workmate-release", "go test ./cmd/workmate-release -run TestX -v", "go vet ./cmd/workmate-release", "cat cmd/workmate-release/main.go", "git log -- cmd/workmate-release",
		`git commit -m "workmate-release: fix"`, "my-workmate-release", "cat workmate-release-notes.md", "cat docs/workmate-release.md", "go run ./internal/release/make name 2026.12.28",
		"go build ./cmd/workmate-release-key", "go test ./cmd/workmate-release-key", "cat cmd/workmate-release-key/main.go", "my-workmate-release-key", "cat workmate-release-keys.md",
	} {
		for _, power := range both {
			if Serves(c, power) || Release(c, inShop(power)) != "" {
				t.Errorf("asks, PowerShell %v: %s", power, c)
			}
		}
	}
}
