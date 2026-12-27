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
