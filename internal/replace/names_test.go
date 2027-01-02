package replace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A script for the server has a name that other programs have too, such as back.cmd. With its
// full path, as the README says, only that one starts, wherever the system would look for one
// with that name.
func TestNothingElseWithTheNameOfAScriptStarts(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	end, shell := ".sh", []string{"sh"}
	text := func(line string) string { return "#!/bin/sh\n" + line + "\n" }
	system := "/usr/bin" + string(os.PathListSeparator) + "/bin"
	if runtime.GOOS == "windows" {
		end, shell = ".cmd", []string{"cmd", "/c"}
		text = func(line string) string { return "@" + line + "\r\n" }
		system = filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	write := func(file, line string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text(line)), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// What somebody installed: on the PATH, and where Windows has programs of one person. They
	// come before all else. Each leaves a mark when it starts.
	marks, local := filepath.Join(p.dir, "marks"), filepath.Join(p.dir, "local")
	if err := os.Mkdir(marks, 0o700); err != nil {
		t.Fatal(err)
	}
	places := []string{filepath.Join(p.dir, "installed"), filepath.Join(local, "Microsoft", "WindowsApps"), filepath.Join(local, "Workmate")}
	names := []string{"renew" + end, "back" + end}
	for _, dir := range places {
		for _, name := range names {
			write(filepath.Join(dir, name), `echo x > "`+filepath.Join(marks, filepath.Base(dir)+"-"+name)+`"`)
		}
	}
	marked := func() (out []string) {
		t.Helper()
		all, err := os.ReadDir(marks)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			out = append(out, x.Name())
			os.Remove(filepath.Join(marks, x.Name()))
		}
		return out
	}
	env := []string{"PATH=" + strings.Join(append(places, system), string(os.PathListSeparator)), "LOCALAPPDATA=" + local}

	// Else no mark says nothing: by its name alone it does start the other one.
	for _, name := range names {
		c := exec.Command("sh", "-c", name)
		if runtime.GOOS == "windows" {
			c = exec.Command("cmd", "/c", name)
		}
		c.Dir, c.Env = t.TempDir(), p.env(env...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if got := marked(); len(got) != 1 || got[0] != "installed-"+name {
			t.Fatalf("by its name %s starts %q", name, got)
		}
	}

	// The person's own scripts: the new server does not come, so the old one comes back.
	own := filepath.Join(p.dir, "my scripts")
	for i, how := range []string{"fails", "old"} {
		write(filepath.Join(own, names[i]), p.quoted(p.self, "renew", p.at, how))
	}
	script := func(name string) string { return strings.Join(shell, " ") + " " + p.quoted(filepath.Join(own, name)) }
	out, err := p.command(env, "-replace", script(names[0]), "-back", script(names[1])).CombinedOutput()
	if got := code(err); got != exitBack || !strings.Contains(string(out), "the command failed") || p.server().Version != "old" || p.server().Phase != wire.UpdateOff {
		t.Errorf("it ended with %d: %s\n%+v", got, out, p.server())
	}
	if got := marked(); len(got) > 0 {
		t.Errorf("another program with that name started: %q", got)
	}
}
