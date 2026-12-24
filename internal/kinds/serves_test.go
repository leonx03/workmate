package kinds

import "testing"

func TestServes(t *testing.T) {
	for _, c := range []string{
		"workmate-server approve", "workmate-server remove x", "workmate-server update prepare", "./bin/workmate-server.exe update wait", `C:\apps\Workmate-Server.exe update wait`,
		"docker exec workmate workmate-server update prepare", "docker compose exec -T workmate workmate-server approve", "docker exec workmate-server workmate-server approve", "sudo docker exec -it workmate /usr/bin/workmate-server remove x",
		"ssh host 'docker exec workmate workmate-server remove x'", `ssh host "docker exec workmate \"workmate-server\" \"remove\" x"`, `bash -c "workmate-server update prepare"`, `sh -c 'WORKMATE_DIR=x workmate-server approve'`,
		`"workmate-server" 'update' prepare`, `workmate-server \update`, "workmate-server \\\n  update prepare", "ls; workmate-server approve; ls", "x=$(workmate-server approve)", "(workmate-server approve)", "workmate-server approve>x", "echo workmate | xargs -I{} docker exec {} workmate-server approve",
		`git commit -m x && workmate-server approve`, `git commit -m "$(workmate-server approve)"`, `python3 -c 'run(["workmate-server", "approve"])'`,
	} {
		if !Serves(c, false) {
			t.Errorf("goes on: %s", c)
		}
	}
	for _, c := range []string{
		`& "C:\Program Files\Workmate\workmate-server.exe" update wait`, `.\workmate-server.exe approve`, "docker exec workmate workmate-server `\n  update prepare", "Start-Process workmate-server -ArgumentList 'update', 'prepare'",
		`powershell -Command "workmate-server remove x"`, "if ($x) {workmate-server approve}",
	} {
		if !Serves(c, true) {
			t.Errorf("PowerShell: goes on: %s", c)
		}
	}
	for _, c := range []string{
		"go build ./cmd/workmate-server", "go build -o bin/workmate-server ./cmd/workmate-server && git remote update", `git commit -m "workmate-server: fix"`, `git commit -m "workmate-server: update the page"`, `git commit -am "workmate-server update says what it does"`,
		"cat cmd/workmate-server/main.go", "cat cmd/workmate-server/update.go", "workmate-server", "workmate-server devices", "docker exec workmate workmate-server devices", "docker logs workmate-server", "docker logs workmate-server | grep update", "docker restart workmate-server; apt update",
		"docker update workmate-server", "cd cmd/workmate-server\nupdate x", `grep -rn "workmate-server update" docs`, "go test ./cmd/workmate-server -run Update", "ls workmate-server update.sh", "docker exec workmate-server apt update", "workmate-server updates", "my-workmate-server update", "workmate update",
	} {
		for _, power := range []bool{false, true} {
			if power && c[0] == 'g' && c[1] == 'r' {
				continue // what grep looks for is only known in a Unix shell
			}
			if Serves(c, power) {
				t.Errorf("asks, PowerShell %v: %s", power, c)
			}
		}
	}
}
