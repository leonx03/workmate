package desk

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSince: what was long ago is never now.
func TestSince(t *testing.T) {
	const day = 24 * 60 * 60 * 1000
	for _, x := range []struct {
		now, at uint32
		want    time.Duration
	}{{5000, 5000, 0}, {5000, 3000, 2 * time.Second}, {5000, 5016, 0}, {30 * day, 0, 30 * 24 * time.Hour}, {45 * day, day, 44 * 24 * time.Hour},
		{1000, 1<<32 - 1000, 2 * time.Second}, {1<<32 - 10, 5, 0}, {1<<32 - 10, 1<<32 - 5, 0}} {
		if got := since(x.now, x.at); got != x.want {
			t.Errorf("from %d to %d: %v, not %v", x.at, x.now, got, x.want)
		}
	}
}

func TestPick(t *testing.T) {
	list := []Program{{Path: `C:\Windows\System32\notepad.exe`, Name: "Notepad"}, {Path: `C:\Apps\Invoices\inv.exe`, Name: "Invoices"}, {Path: `C:\Apps\Invoices Pro\pro.exe`, Name: "Invoices Pro"}}
	for name, want := range map[string]int{"Notepad": 1, "notepad.exe": 1, "NOTE": 1, "invoices": 1, "inv": 1, "invoice": 2, "": 0, "Mail": 0} {
		if got := Pick(list, name); len(got) != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

func TestAllowed(t *testing.T) {
	const own = `C:\Programs\Workmate\wm.exe`
	for path, want := range map[string]bool{`C:\Windows\System32\notepad.exe`: true, `C:\Windows\EXPLORER.EXE`: false, own: false, `c:\programs\workmate\WM.exe`: false,
		`C:\x\WindowsTerminal.exe`: false, `C:\x\PowerShell.exe`: false, `C:\x\deskdive.exe`: false, `C:\x\Workmate.exe`: false, "": false} {
		if got := Allowed(Program{Path: path}, own); got != want {
			t.Errorf("%q: %v", path, got)
		}
	}
}

// TestNoTerminal walks all of both lists, so that a name with a mistake in it
// does not stand there for nothing.
func TestNoTerminal(t *testing.T) {
	const own, editor = `C:\Programs\Workmate\wm.exe`, `C:\Apps\Editor.exe`
	refused := func(name string) {
		t.Helper()
		for _, s := range []string{name + ".exe", strings.ToUpper(name) + ".EXE", name} {
			for _, dir := range []string{`C:\Program Files\x\`, `c:/tools/`} {
				if Allowed(Program{Path: dir + s}, own) {
					t.Errorf("%s%s can be used", dir, s)
				}
			}
		}
	}
	for _, name := range never {
		if name != strings.ToLower(name) || strings.HasSuffix(name, ".exe") {
			t.Errorf("%q is never the name of a program", name)
		}
		refused(name)
	}
	for _, name := range begins {
		refused(name)
		refused(name + "_portable-1.2")
	}
	for _, name := range []string{"cmd", "powershell", "pwsh", "WindowsTerminal", "wsl", "putty", "putty-64bit", "ConEmu64", "ConEmuC", "Tabby", "ssh", "mstsc", "msrdc", "MobaXterm_Personal_24.0", "alacritty", "wezterm-gui", "explorer", "Workmate", "deskdive"} {
		refused(name)
	}

	p := Program{Path: editor}
	if !Allowed(p, own) || !(Window{Program: p, Classes: []string{"Editor", "Edit"}}).Of(p) {
		t.Error("an ordinary program cannot be used")
	}
	if Allowed(Program{Path: editor, Terminal: true}, own) {
		t.Error("a program with only the window of a console can be used")
	}
	for _, c := range consoles {
		for _, name := range []string{c, strings.ToUpper(c)} {
			// The window itself, and a part of it.
			for _, all := range [][]string{{name}, {"Editor", name, "Pane"}} {
				if w := (Window{Program: p, Classes: all}); !w.Terminal() || w.Of(p) {
					t.Errorf("a window of %v can be used", all)
				}
			}
		}
	}
	for _, c := range []string{"ConsoleWindowClass", "CASCADIA_HOSTING_WINDOW_CLASS", "mintty", "PuTTY", "VirtualConsoleClass", "TscShellContainerClass"} {
		if !slices.Contains(consoles, c) {
			t.Errorf("%s is not in the list", c)
		}
	}
}

func TestChord(t *testing.T) {
	for _, good := range [][]string{{"ctrl", "s"}, {"Enter"}, {"F5"}, {"ctrl", "shift", "Tab"}, {"a"}, {"alt", "f4"}, {"+"}} {
		if err := Chord(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range [][]string{{}, {"win"}, {"super", "r"}, {"meta"}, {"cmd"}, {"Alt", "Tab"}, {"alt", "shift", "tab"}, {"alt", "Esc"}, {"ctrl", "esc"}, {"ctrl", "shift", "escape"},
		{"ctrl", "alt", "del"}, {"alt+tab"}, {"alt tab"}, {"lwin"}, {"\t"}, {"\x1b"}, {"a", "b", "c", "d", "e"}} {
		if Chord(bad) == nil {
			t.Errorf("%q can be used", bad)
		}
	}
}

// TestNever has each name once more, by what it is, so that none can go from the list unseen.
func TestNever(t *testing.T) {
	const own = `C:\Programs\Workmate\wm.exe`
	for what, names := range map[string][]string{
		"Workmate and its parts": {"workmate", "workmate-server", "deskdive"},
		"a part of Windows":      {"explorer", "consent", "credentialuibroker", "logonui", "lockapp", "searchhost", "startmenuexperiencehost", "shellexperiencehost", "taskmgr", "regedit", "mmc", "control", "msconfig"},
		"a terminal": {"cmd", "powershell", "pwsh", "powershell_ise", "windowsterminal", "wt", "conhost", "openconsole", "wsl", "bash", "sh", "zsh", "fish", "git-bash", "git-cmd", "mintty",
			"alacritty", "wezterm", "wezterm-gui", "conemu", "conemu64", "conemuc", "conemuc64", "cmder", "tabby", "terminus", "hyper", "warp", "fluentterminal", "fluentterminal.app",
			"putty", "puttytel", "pterm", "plink", "kitty", "kitty_portable", "ssh", "telnet", "termius", "mobaxterm", "securecrt", "xshell", "xshellcore", "ttermpro", "bvterm", "bvssh",
			"ghostty", "rio", "waveterm", "nu", "elvish", "xonsh", "tcsh", "ksh", "dash", "superputty", "solar-putty", "extraputty", "mremoteng", "royalts", "putty-0.83", "ConEmu-2"},
		"another computer": {"mstsc", "msrdc", "msrdcw", "wslhost", "wslg", "vncviewer", "tvnviewer", "teamviewer", "anydesk", "rustdesk",
			"windows365", "windowsapp", "quickassist", "msra", "remote_assistance_host", "remoting_host", "remoting_desktop", "nxplayer", "nxplayer.bin", "parsecd", "moonlight", "strwinclt", "splashtop",
			"screenconnect.windowsclient", "dwrcc", "radmin", "ultraviewer_desktop", "supremo", "aeroadmin", "dwagent", "getscreen", "hoptodesk", "remotedesktopmanager", "wfica32", "cdviewer",
			"vmware-view", "horizon-client", "virt-viewer", "remote-viewer", "vmconnect", "virtualbox", "virtualboxvm", "vmware", "vmplayer", "vmrc", "geforcenow", "remoteplay", "AnyDesk-9", "VNC-Viewer-7.5.1-Windows"},
		"a phone": {"phoneexperiencehost", "yourphone", "phonelink", "scrcpy", "qtscrcpy", "escrcpy", "vysor", "airdroid", "samsungflow", "samsungdex", "apowermirror", "letsview", "mirroid", "tenorshare phone mirror",
			"airserver", "lonelyscreen", "5kplayer", "reflector", "reflector4", "scrcpy-noconsole"},
		"what starts other programs": {"powertoys", "powertoys.powerlauncher", "microsoft.cmdpal.ui", "flow.launcher", "wox", "listary", "keypirinha", "ueli", "launchy", "raycast", "everything",
			"totalcmd", "totalcmd64", "doublecmd", "freecommander", "xyplorer", "dopus", "onecommander", "explorer++", "files",
			"rundll32", "wscript", "cscript", "mshta", "autohotkey", "AutoHotkey64", "AutoHotkeyU32", "procexp", "procexp64", "processhacker", "systeminformer", "autoruns", "autoruns64"},
	} {
		for _, name := range names {
			w := Window{Program: Program{Path: `C:\Apps\` + strings.ToUpper(name) + ".EXE"}}
			if Allowed(w.Program, own) || w.Usable(own) {
				t.Errorf("%s: %s can be used", what, name)
			}
		}
	}

	good := Window{Program: Program{Path: `C:\Apps\Editor.exe`}, Classes: []string{"Editor", "Edit"}}
	if !good.Usable(own) {
		t.Error("an ordinary program cannot be used")
	}
	for what, change := range map[string]func(w *Window){
		"Workmate under another name":            func(w *Window) { w.Program.Path = own },
		"a program that Windows does not tell":   func(w *Window) { w.Program.Path = "" },
		"a program of an administrator":          func(w *Window) { w.Program.Elevated = true },
		"a program with only a console":          func(w *Window) { w.Program.Terminal = true },
		"a terminal with the name of an editor":  func(w *Window) { w.Classes = []string{"CASCADIA_HOSTING_WINDOW_CLASS"} },
		"a terminal in the window of an editor":  func(w *Window) { w.Classes = []string{"Editor", "PseudoConsoleWindow"} },
		"another computer, with another program": func(w *Window) { w.Classes = []string{"tscshellcontainerclass"} },
	} {
		w := good
		if change(&w); w.Usable(own) {
			t.Errorf("%s can be used", what)
		}
	}
}
