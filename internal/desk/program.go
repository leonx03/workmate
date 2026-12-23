package desk

import (
	"errors"
	"path"
	"slices"
	"strings"
)

// Program is one that is open.
type Program struct {
	Path string // of its exe, which is how it is told apart
	Name string // for a person
}

// Window is one of a program.
type Window struct {
	ID      uintptr
	Program Program
	Bounds  Rect
}

var errSystem = errors.New("the desktop can only be used on Windows")

// base is the name of the exe, in small letters and without what is behind it.
func (p Program) base() string {
	return strings.TrimSuffix(strings.ToLower(path.Base(strings.ReplaceAll(p.Path, `\`, "/"))), ".exe")
}

// Same reports whether two are the same program.
func (p Program) Same(q Program) bool { return p.Path != "" && strings.EqualFold(p.Path, q.Path) }

// never may be used: with these a click is as good as a command, or reaches
// what guards the rest.
var never = []string{"workmate", "workmate-server", "deskdive", "explorer", "phoneexperiencehost",
	"cmd", "powershell", "pwsh", "powershell_ise", "windowsterminal", "conhost", "openconsole", "wsl", "bash", "mintty", "alacritty", "wezterm-gui",
	"wslhost", "wslg", "msrdc", "consent", "credentialuibroker", "logonui", "lockapp", "searchhost", "startmenuexperiencehost", "shellexperiencehost", "taskmgr", "regedit", "mmc"}

// Allowed reports whether a program may be used at all. own is the exe of
// Workmate itself, which can have another name.
func Allowed(p Program, own string) bool {
	return p.Path != "" && !strings.EqualFold(p.Path, own) && !slices.Contains(never, p.base())
}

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
