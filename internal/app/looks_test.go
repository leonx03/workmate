package app

import (
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// What only reads at the server of Workmate, in each form that is used.
var (
	looksAtServer = []string{
		"workmate-server update status", "/usr/bin/workmate-server update status", "workmate-server.exe update status",
		"docker exec workmate workmate-server update status", "docker exec -it workmate /usr/bin/workmate-server update status", "docker exec -i -t workmate-server workmate-server update status",
		"docker compose exec server workmate-server update status", "docker compose exec -T server workmate-server update status", "docker.exe compose exec --index 1 -T server workmate-server update status",
		"docker compose -p workmate -f ./compose.yaml exec -T server workmate-server update status", "docker compose -f /srv/x/compose.yml exec -T server workmate-server update status",
		`bash -lc 'docker compose exec -T server workmate-server update status'`, `bash -c "workmate-server update status"`, `sh -c 'docker exec workmate workmate-server update status'`,
		`wsl.exe -d Debian -e bash -lc 'docker exec workmate workmate-server update status'`, "wsl -e docker compose exec -T server workmate-server update status",
		// In a line with others.
		`wsl.exe -d Debian -e bash -lc 'cd /srv/x && git log --oneline -3; ls -la; docker compose ps; docker compose exec -T server workmate-server update status'`,
		"workmate-server devices; workmate-server update status", "docker compose exec -T server workmate-server update status 2>&1 | head -40", "docker compose ps && docker compose exec -T server workmate-server update status || true",
		"docker logs --tail 5 x; docker exec x ls /data; docker exec x workmate-server update status",
	}
	// These are only for a Unix shell.
	looksInShell = []string{
		`"workmate-server" 'update' "status"`, // in PowerShell that is only a text
		`workmate-server update status; echo "ended with $?"`, `x=$(docker compose exec -T server workmate-server update status); echo "$x"`, "workmate-server update \\\n  status",
		`for i in 1 2 3; do docker exec workmate workmate-server update status; sleep 5; done`, `docker ps --format '{{.Names}}'; (workmate-server update status)`,
		`workmate-server update status | python3 -c 'import json, sys; print(json.load(sys.stdin)["phase"])'`, "if [ -f compose.yaml ]; then docker compose exec -T server workmate-server update status; fi",
		"workmate-server update status > status.json",
		"cat <<E; workmate-server update status\n$(workmate-server update status)\nE\n./x other", // in another order for the parser
	}
	// What changes something, or cannot be read for sure.
	changesServer = []string{
		"workmate-server approve", "workmate-server remove x", "workmate-server update prepare", "workmate-server update prepare status", "workmate-server update wait", "workmate-server update stop x", "workmate-server update cancel",
		// Not known in full.
		"workmate-server update", "workmate-server update status x", "workmate-server update status --on", "workmate-server update other", "workmate-server update Status", "workmate-server -a update status", "./workmate-server update status", "/tmp/workmate-server update status",
		// Options that are not known, or that do more.
		"docker exec -e A=b workmate workmate-server update status", "docker exec -u root workmate workmate-server update status", "docker exec --privileged workmate workmate-server update status", "docker exec -d workmate workmate-server update status", "docker exec -w /x workmate workmate-server update status",
		"docker exec -T workmate workmate-server update status", "docker --context far exec workmate workmate-server update status", "docker -H tcp://box exec workmate workmate-server update status", "docker compose --env-file x exec server workmate-server update status",
		"docker compose -f https://example.com/compose.yaml exec server workmate-server update status", "docker compose -f example.com/x/compose.yaml exec server workmate-server update status", "docker run x workmate-server update status", "docker compose run server workmate-server update status",
		"./docker exec workmate workmate-server update status", "podman exec workmate workmate-server update status", "sudo docker exec workmate workmate-server update status", "ssh box workmate-server update status", "wsl -u root -e workmate-server update status", "wsl -- workmate-server update status",
		// Something else beside it.
		"workmate-server update status; workmate-server update cancel", "workmate-server update status && docker exec workmate workmate-server approve", "workmate-server update status | workmate-server approve", "workmate-server update prepare; workmate-server update status",
		`bash -lc 'workmate-server update status; workmate-server update prepare'`, `wsl.exe -d Debian -e bash -lc 'docker compose ps; docker compose exec -T server workmate-server update status; docker compose exec -T server workmate-server update cancel'`,
		"workmate-server update status; WORKMATE-SERVER approve", "workmate-server update status; workmate-server", "workmate-server update status; docker exec workmate-server other", `bash -c 'workmate-server update status' workmate-server approve`,
		// What is read is carried out.
		"workmate-server update status | sh", "workmate-server update status | bash -s", "workmate-server update status | python3", "workmate-server update status | python3 -", "workmate-server update status | xargs echo", "workmate-server update status | docker exec -i x sh", "workmate-server update status | bash /dev/stdin", "workmate-server update status | wsl -e bash",
		"workmate-server update status | timeout 5 sh", "workmate-server update status | nohup bash", "workmate-server update status | busybox sh",
	}
	hidesInShell = []string{
		"x=approve; workmate-server update status; workmate-server $x", `workmate-server update "$x"`, "workmate-server update $(echo cancel)", "workmate-server update `echo cancel`", "workmate-server update stat*", "workmate-server update {status,cancel}", `workmate-server update stat\us`, `workmate-server update $'status'`, "workmate-server update status $x",
		"docker exec $x workmate-server update status", "docker exec workmate workmate-server update status; docker exec workmate $x approve", `docker exec workmate workmate-server update status; docker exec workmate work"mate-server" approve`, `workmate-server update status; work\mate-server approve`, "workmate-server update status; $x approve", `workmate-server update status; eval "$x"`,
		"docker() { ./x; }; docker exec workmate workmate-server update status", "function workmate-server { ./x; }; workmate-server update status", "alias docker=./x; docker exec workmate workmate-server update status", "PATH=./x; workmate-server update status", "PATH=./x workmate-server update status", "export DOCKER_HOST=tcp://box; docker exec workmate workmate-server update status", "export $x; workmate-server update status",
		"for PATH in ./x; do workmate-server update status; done", "printf -v PATH ./x; workmate-server update status", ". ./x; workmate-server update status", "hash -p ./x docker; docker exec workmate workmate-server update status",
		"$(workmate-server update status)", `eval "$(workmate-server update status)"`, "bash <(workmate-server update status)", "workmate-server update status > >(sh)", "bash <<< $(workmate-server update status)", "workmate-server update status | while read x; do $x; done", "for x in $(workmate-server update status); do $x; done",
		"bash <<E\nworkmate-server update status\nworkmate-server approve\nE", `bash -c "workmate-server update status; $x"`, `bash -c "bash -c \"workmate-server update cancel\"; workmate-server update status"`, "workmate-server update status; (", "# workmate-server approve\nworkmate-server update status",
		// The parser does not give these readings in the order in which they stand.
		"cat <<E; workmate-server update status\n$(docker compose exec -T server workmate-server update status)\nE\n./x workmate-server approve",
		"cat <<E; docker exec x workmate-server update status\n$(docker compose -p workmate exec -T server workmate-server update status)\nE\nfind . -exec workmate-server approve +",
		">$(workmate-server update status) docker compose exec -T server workmate-server update status; ./x workmate-server approve",
		"bash -lc 'cat <<E; workmate-server update status\n$(docker compose exec -T server workmate-server update status)\nE\n./x workmate-server approve'",
		"wsl.exe -d Debian -e bash -lc '>$(workmate-server update status) docker compose exec -T server workmate-server update status; ./x workmate-server approve'",
	}
	hidesInPower = []string{
		"Import-Module ./x; docker exec workmate workmate-server update status",
		"workmate-server update $x", "$x = 'cancel'; workmate-server update $x; workmate-server update status", "workmate-server update `\n  cancel; workmate-server update status", "& workmate-server update status", "Set-Alias docker ./x; docker exec workmate workmate-server update status", "function docker { ./x }; docker exec workmate workmate-server update status",
		"Set-Content function:docker ./x; docker exec workmate workmate-server update status", "$env:PATH = './x'; workmate-server update status", `powershell -Command "workmate-server update status"`, "Start-Process workmate-server -ArgumentList 'update', 'status'", "workmate-server update status | iex", "workmate-server update (echo cancel)", "workmate-server update @x",
	}
)

// Where commands go on by themselves, so does what only reads at the server.
func TestLookingAtTheServerGoesOn(t *testing.T) {
	a, dir, _ := direct(t)
	let(t, a, onward(dir)...)
	check := func(list []string, power bool, want, why string) {
		t.Helper()
		for _, c := range list {
			act := agent.Action{What: wire.Run, Command: c, Power: power}
			if got, says := a.decide("s", act), a.why("s", act); got != want || says != why {
				t.Errorf("PowerShell %v: %s, %q, want %s: %s", power, got, says, want, c)
			}
		}
	}
	check(looksAtServer, false, wire.Yes, "")
	check(looksAtServer, true, wire.Yes, "")
	check(looksInShell, false, wire.Yes, "")
	check(changesServer, false, wire.Asks, whyServer)
	check(changesServer, true, wire.Asks, whyServer)
	check(hidesInShell, false, wire.Asks, whyServer)
	check(hidesInPower, true, wire.Asks, whyServer)

	// The other rules still count for the rest of the line.
	const look = "docker compose exec -T server workmate-server update status"
	if got := a.decide("s", agent.Action{What: wire.Run, Command: look + "; npm publish"}); got != wire.Asks {
		t.Error("a release beside it:", got)
	}
	if got := a.decide("s", agent.Action{What: wire.Run, Command: look + "; rm -rf /srv/x"}); got != wire.Asks {
		t.Error("deleting beside it:", got)
	}
}

// Elsewhere nothing changes: it asks each time, for the same reason, and cannot
// be approved for longer.
func TestLookingAtTheServerAsksElsewhere(t *testing.T) {
	act := agent.Action{What: wire.Run, Command: "docker exec workmate workmate-server update status"}
	a, dir, _ := direct(t)
	check := func(when string) {
		t.Helper()
		if got, why, kind := a.decide("s", act), a.why("s", act), a.kindsOf("s", act); got != wire.Asks || why != whyServer || kind != nil {
			t.Errorf("%s: %s, %q, %q", when, got, why, kind)
		}
	}
	check("ask first")
	let(t, a, always(dir, "run docker exec workmate", wire.Yes))
	check("a kind that is approved")
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Yes})
	check("commands on yes")
	let(t, a, onward(dir)...)
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.Asks})
	check("a right on ask")
	let(t, a, always(dir, kinds.Auto, wire.No))
	check("auto mode off")
}
