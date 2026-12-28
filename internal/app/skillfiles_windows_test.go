package app

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/wire"
)

// What a program has in use cannot go. The rest goes, the person hears it once, and it is
// tried again.
func TestFilesOfASkillInUse(t *testing.T) {
	for what, use := range map[string]func(t *testing.T, dir string) (free func()){
		"a file that is open": func(t *testing.T, dir string) func() {
			name, err := windows.UTF16PtrFromString(filepath.Join(dir, "lib", "say.sh"))
			if err != nil {
				t.Fatal(err)
			}
			h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			return func() { windows.CloseHandle(h) }
		},
		"a program in the folder": func(t *testing.T, dir string) func() {
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			c := exec.Command(self)
			c.Dir, c.Env = filepath.Join(dir, "lib"), append(os.Environ(), actsAsAgent+"=1")
			in, err := c.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
			out, err := c.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			// It only holds the folder once it runs, so it has to say something first.
			io.WriteString(in, `{"type":"user","message":{"content":"a (ends)"}}`+"\n")
			if line, err := bufio.NewReader(out).ReadString('\n'); err != nil {
				t.Fatalf("the program does not run: %q, %v", line, err)
			}
			return func() { in.Close(); c.Wait() }
		},
	} {
		t.Run(what, func(t *testing.T) {
			n := newNoted(t, wire.Claude)
			told := func() (list []string) {
				for _, ev := range (&memoryTest{App: n.a, t: t}).events("s") {
					if ev.Tool == wire.Self {
						list = append(list, ev.Text)
					}
				}
				return list
			}
			n.brings("paint", "1")
			n.brings("sing", "1")
			n.says("a (ends)")
			free := use(t, filepath.Join(n.at(), "paint"))
			defer func() { free() }()
			n.brings("paint", "1", "chatgpt")
			n.learns()
			const line = "take away the files of the skill paint"
			eventually(t, "the person hears it", func() bool { return slices.Equal(told(), []string{line}) })
			if got := lying(n.at()); strings.Contains(got, "SKILL.md") || !strings.HasSuffix(got, "sing 1") {
				t.Errorf("the rest stays: %q", got)
			}
			n.a.closeFiles()
			n.says("b (ends)")
			if got := told(); len(got) != 1 {
				t.Errorf("the person hears it more than once: %q", got)
			}
			free()
			free = func() {}
			n.a.closeFiles()
			n.lie("once it is free", "sing 1")
		})
	}
}
