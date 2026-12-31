package desk

import (
	"errors"
	"path"
	"slices"
	"strings"
	"time"
)

// Program is one that is open.
type Program struct {
	Path string // of its exe, which is how it is told apart
	Name string // for a person

	Terminal bool // no window of it is anything else
	Elevated bool // it runs as administrator, or Windows does not tell
}

// Window is one of a program.
type Window struct {
	ID      uintptr
	Program Program
	Bounds  Rect
	Shows   Rect     // the part of it that one can see: Windows counts an edge along that is not there
	Classes []string // of the window, and of what is in it at the place that was asked for
	Process uint32   // that the window belongs to, or 0 if Windows does not tell
}

// since is the time between two moments of the clock of Windows, which counts in
// milliseconds and starts again after 49 days. It can tell of input a little too late.
func since(now, at uint32) time.Duration {
	if at-now < 1000 {
		return 0
	}
	return time.Duration(now-at) * time.Millisecond
}

var errSystem = errors.New("the desktop can only be used on Windows")

// base is the name of the exe, in small letters and without what is behind it.
func (p Program) base() string {
	return strings.TrimSuffix(strings.ToLower(path.Base(strings.ReplaceAll(p.Path, `\`, "/"))), ".exe")
}

// Same reports whether two are the same program.
func (p Program) Same(q Program) bool { return p.Path != "" && strings.EqualFold(p.Path, q.Path) }

// never may be used: with these a click is as good as a command, or reaches
// what guards the rest. They are Workmate and its parts, terminals, what shows
// another computer or a phone, what starts other programs, and parts of Windows itself.
var never = []string{"workmate", "workmate-server", "deskdive", "explorer", "phoneexperiencehost",
	"cmd", "powershell", "pwsh", "powershell_ise", "windowsterminal", "wt", "conhost", "openconsole", "wsl", "bash", "sh", "zsh", "fish", "git-bash", "git-cmd", "mintty",
	"alacritty", "wezterm", "wezterm-gui", "conemu", "conemu64", "conemuc", "conemuc64", "cmder", "tabby", "terminus", "hyper", "warp", "fluentterminal", "fluentterminal.app",
	"putty", "puttytel", "pterm", "plink", "kitty", "kitty_portable", "ssh", "telnet", "termius", "mobaxterm", "securecrt", "xshell", "xshellcore", "ttermpro", "bvterm", "bvssh",
	"ghostty", "rio", "waveterm", "nu", "elvish", "xonsh", "tcsh", "ksh", "dash", "superputty", "solar-putty", "extraputty", "mremoteng", "royalts",
	"mstsc", "msrdc", "msrdcw", "wslhost", "wslg", "vncviewer", "tvnviewer", "teamviewer", "anydesk", "rustdesk",
	"windows365", "windowsapp", "quickassist", "msra", "remote_assistance_host", "remoting_host", "remoting_desktop", "nxplayer", "nxplayer.bin", "parsecd", "moonlight", "strwinclt", "splashtop",
	"screenconnect.windowsclient", "dwrcc", "radmin", "ultraviewer_desktop", "supremo", "aeroadmin", "dwagent", "getscreen", "hoptodesk", "remotedesktopmanager", "wfica32", "cdviewer",
	"vmware-view", "horizon-client", "virt-viewer", "remote-viewer", "vmconnect", "virtualbox", "virtualboxvm", "vmware", "vmplayer", "vmrc", "geforcenow", "remoteplay",
	"yourphone", "phonelink", "scrcpy", "qtscrcpy", "escrcpy", "vysor", "airdroid", "samsungflow", "samsungdex", "apowermirror", "letsview", "mirroid", "tenorshare phone mirror", "airserver", "lonelyscreen", "5kplayer", "reflector", "reflector4",
	"powertoys", "powertoys.powerlauncher", "microsoft.cmdpal.ui", "flow.launcher", "wox", "listary", "keypirinha", "ueli", "launchy", "raycast", "everything",
	"totalcmd", "totalcmd64", "doublecmd", "freecommander", "xyplorer", "dopus", "onecommander", "explorer++", "files",
	"rundll32", "wscript", "cscript", "mshta", "autohotkey", "control", "msconfig", "procexp", "procexp64", "processhacker", "systeminformer", "autoruns", "autoruns64",
	"consent", "credentialuibroker", "logonui", "lockapp", "searchhost", "startmenuexperiencehost", "shellexperiencehost", "taskmgr", "regedit", "mmc"}

// begins are the first letters of some that have a version in their name.
var begins = []string{"putty", "kitty", "conemu", "mobaxterm", "windowsterminal", "anydesk", "teamviewer", "rustdesk", "vnc-viewer", "scrcpy", "autohotkey"}

// consoles are the classes of windows that are a terminal, or a screen of
// another computer, whatever program they belong to: the window of a console
// belongs to the program that runs in it.
var consoles = []string{"ConsoleWindowClass", "PseudoConsoleWindow", "CASCADIA_HOSTING_WINDOW_CLASS", "HwndTerminalClass", "mintty", "PuTTY", "KiTTY",
	"VirtualConsoleClass", "VirtualConsoleClassMain", "VirtualConsoleClassWork", "VirtualConsoleClassBack", "org.wezfurlong.wezterm", "VTWin32",
	"TscShellContainerClass", "RAIL_WINDOW"}

// Allowed reports whether a program may be used at all. own is the exe of
// Workmate itself, which can have another name.
func Allowed(p Program, own string) bool {
	return p.Path != "" && !p.Terminal && !strings.EqualFold(p.Path, own) && !slices.Contains(never, p.base()) &&
		!slices.ContainsFunc(begins, func(s string) bool { return strings.HasPrefix(p.base(), s) })
}

// Terminal reports whether a window, or what is in it at that place, is one.
func (w Window) Terminal() bool {
	return slices.ContainsFunc(w.Classes, func(c string) bool {
		return slices.ContainsFunc(consoles, func(k string) bool { return strings.EqualFold(c, k) })
	})
}

// Usable reports whether a window, as it is now, may be used where a person chose no program:
// it is of one that is allowed, no terminal, and not of an administrator. Windows passes no
// input to such a one from a program without those rights, and does not tell so.
func (w Window) Usable(own string) bool {
	return Allowed(w.Program, own) && !w.Terminal() && !w.Program.Elevated
}

// Of reports whether a window is one of a program that may be used.
func (w Window) Of(p Program) bool { return w.Program.Same(p) && !w.Terminal() }

// Pick finds the program that a name means. More than one means that the name
// is not clear.
func Pick(list []Program, name string) []Program {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe")
	if name == "" {
		return nil
	}
	find := func(fits func(string) bool) (out []Program) {
		for _, p := range list {
			if (fits(p.base()) || fits(strings.ToLower(p.Name))) && !slices.ContainsFunc(out, p.Same) {
				out = append(out, p)
			}
		}
		return out
	}
	if out := find(func(s string) bool { return s == name }); len(out) > 0 {
		return out
	}
	return find(func(s string) bool { return strings.Contains(s, name) })
}

var keys = []string{"ctrl", "control", "alt", "shift", "esc", "escape", "enter", "return", "tab", "backspace", "space", "home", "end", "insert", "delete", "del",
	"left", "right", "up", "down", "arrowleft", "arrowright", "arrowup", "arrowdown", "pageup", "pagedown",
	"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12"}

// Chord checks keys that go down together. Those with which one leaves a
// program for another, or for Windows itself, are refused, and so is every
// name that is not known.
func Chord(list []string) error {
	if len(list) == 0 || len(list) > 4 {
		return errors.New("give 1 to 4 keys")
	}
	has := func(names ...string) bool {
		return slices.ContainsFunc(list, func(k string) bool { return slices.Contains(names, strings.ToLower(k)) })
	}
	for _, k := range list {
		if !slices.Contains(keys, strings.ToLower(k)) && !(len(k) == 1 && k[0] > ' ' && k[0] < 0x7f) {
			return errors.New("the key " + k + " cannot be used")
		}
	}
	alt, ctrl := has("alt"), has("ctrl", "control")
	if alt && has("tab", "esc", "escape") || ctrl && has("esc", "escape") || alt && ctrl && has("del", "delete", "tab") {
		return errors.New("these keys leave the program, so they cannot be used")
	}
	return nil
}
