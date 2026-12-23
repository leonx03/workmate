package desk

import "testing"

func TestPick(t *testing.T) {
	list := []Program{{`C:\Windows\System32\notepad.exe`, "Notepad"}, {`C:\Apps\Invoices\inv.exe`, "Invoices"}, {`C:\Apps\Invoices Pro\pro.exe`, "Invoices Pro"}}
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
