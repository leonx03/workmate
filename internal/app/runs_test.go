package app

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// saysServer names the file where the made-up server, and the script that starts it, write how
// far they came. What they print goes nowhere, and a test that fails has to tell.
const (
	saysServer = "WORKMATE_TEST_SERVER_SAYS"
	clock      = "15:04:05.000"
)

// modelServer is the made-up model server: it loads for a moment, and wants a key.
func modelServer(port string) {
	say := func(text string) {
		if f, err := os.OpenFile(os.Getenv(saysServer), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600); err == nil {
			fmt.Fprintf(f, "%s %s\n", time.Now().Format(clock), text)
			f.Close()
		}
	}
	say("the server began")
	if len(os.Args) > 1 && os.Args[1] == "break" {
		os.Exit(3)
	}
	from := time.Now()
	http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		if time.Since(from) < time.Second {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	http.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer made-up" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "own-model"}}})
	})
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		say("the server cannot listen: " + err.Error())
		return
	}
	say("the server listens")
	http.Serve(l, nil)
}

// script writes a script that starts the made-up server as a child, as a person would.
func script(t *testing.T, dir, port string) string {
	t.Helper()
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder(t, dir, "secrets")
	os.WriteFile(filepath.Join(dir, "secrets", "api-key.txt"), []byte("made-up\r\n"), 0o600)
	name, text := "start.sh", fmt.Sprintf("root=$(dirname \"$0\")\n# --port %s --api-key-file \"$root/secrets/api-key.txt\"\n"+
		"echo \"$(date +%%T) the script began\" >> \"$%s\"\n'%s' \"$@\"\nexit 0\n", port, saysServer, me)
	if runtime.GOOS == "windows" {
		name, text = "start.ps1", fmt.Sprintf("$root = $PSScriptRoot\r\n$keyFile = \"$root\\secrets\\api-key.txt\"\r\n# --port %s\r\n"+
			"[IO.File]::AppendAllText($env:%s, [DateTime]::Now.ToString('HH:mm:ss.fff') + \" the script began`n\")\r\n& '%s' @args\r\n", port, saysServer, me)
	}
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestOwnServerStartsAndStops(t *testing.T) {
	a, home := newApp(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	t.Setenv("WORKMATE_TEST_SERVER", port)
	says := filepath.Join(home, "says.txt")
	t.Setenv(saysServer, says)
	file := script(t, folder(t, home, "model"), port)
	if err := a.AddServer(t.Context(), agent.Account{Name: "Mine", Kind: wire.Own}, file); err != nil {
		t.Fatal(err)
	}
	list := a.Config().Accounts
	x := list[len(list)-1]
	if x.URL != "http://127.0.0.1:"+port || x.Key != "made-up" || x.Start != file {
		t.Fatalf("the file was read as %+v", x)
	}
	t.Cleanup(func() { a.RunServer(x.ID, false) })
	until := func(want string) wire.Account {
		t.Helper()
		var got wire.Account
		began := time.Now()
		for range 200 {
			a.lookAtServer(t.Context(), x)
			for _, got = range a.accounts() {
				if got.ID == x.ID && got.Runs == want {
					return got
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		// Is it slow, or has another program its port?
		said, _ := os.ReadFile(says)
		var answer string
		if resp, err := plainly.Get(x.URL + "/health"); err != nil {
			answer = err.Error()
		} else {
			resp.Body.Close()
			answer = resp.Status
		}
		t.Fatalf("it is %q (%s), not %q, from %s to %s\nwhat Workmate started still runs: %v\nits port answers: %s\nwhat it wrote down:\n%s",
			got.Runs, got.Problem, want, began.Format(clock), time.Now().Format(clock), a.runs.ours(x.ID), answer, said)
		return got
	}
	until(wire.RunsOff)
	if a.answers(x) == nil {
		t.Error("a message goes to a model that is off")
	}
	if err := a.RunServer(x.ID, true); err != nil {
		t.Fatal(err)
	}
	until(wire.RunsStarting)
	until(wire.RunsOn)
	if err := a.answers(x); err != nil {
		t.Error(err)
	}
	// Starting twice does nothing, and neither the account nor its file can go.
	p := a.runs.get(x.ID)
	if err := a.RunServer(x.ID, true); err != nil || a.runs.get(x.ID) != p {
		t.Error("it started twice", err)
	}
	if a.RemoveAccount(x.ID) == nil || a.ForgetStart(x.ID) == nil {
		t.Error("the account of a running server can go")
	}
	// The app starts again, and still knows it as its own.
	path := a.runs.path
	a.runs.open(path)
	until(wire.RunsOn)
	if err := a.RunServer(x.ID, false); err != nil {
		t.Fatal(err)
	}
	until(wire.RunsOff)
	if answering(t.Context(), x.URL) != "" {
		t.Error("what the script started goes on")
	}

	// It ends by itself.
	if err := a.SetStart(x.ID, "", " break "); err != nil {
		t.Fatal(err)
	}
	a.RunServer(x.ID, true)
	if got := until(wire.RunsOff); !strings.Contains(got.Problem, "stopped by itself") {
		t.Errorf("it says %q", got.Problem)
	}

	// An agent changes the file.
	f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n# more\n")
	f.Close()
	if err := a.RunServer(x.ID, true); err == nil || !strings.Contains(err.Error(), "changed") || a.runs.ours(x.ID) {
		t.Error("a changed file starts:", err)
	}
	if !a.starts()[x.ID].Changed {
		t.Error("the window does not say that the file changed")
	}

	// Somebody else starts it.
	me, _ := os.Executable()
	c := exec.Command(me)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	until(wire.RunsOutside)
	if a.RunServer(x.ID, false) == nil || answering(t.Context(), x.URL) == "" {
		t.Error("Workmate stops what it did not start")
	}
}

func TestOnlyOwnServersStart(t *testing.T) {
	a, home := newApp(t)
	file := script(t, folder(t, home, "model"), "1")
	if a.SetStart("c", file, "") == nil || a.SetStart("o", "", "x") == nil || a.SetStart("o", "start.sh", "") == nil || a.RunServer("o", true) == nil {
		t.Error("it takes what it should not")
	}
	os.WriteFile(filepath.Join(home, "key.txt"), []byte("not yours"), 0o600)
	os.WriteFile(file, []byte("--port 80 $root/../key.txt /etc/key.txt"), 0o600)
	if _, key := guess(file); key != "" {
		t.Error("a key from outside the folder of the script:", key)
	}
}
