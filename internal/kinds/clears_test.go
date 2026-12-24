package kinds

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestTheFormOfADeletion(t *testing.T) {
	now := t.TempDir()
	in := func(p ...string) string { return filepath.Join(append([]string{now}, p...)...) }
	full := filepath.ToSlash(now)
	for _, x := range []struct {
		command string
		power   bool
		want    []string
		rest    string
		now     string
	}{
		{"rm -rf a 'b c'", false, []string{in("a"), in("b c")}, "", now},
		{"rm -rf a; ./x; rm -rf $y", false, []string{in("a")}, " ./x; rm -rf $y", now},
		{"rm -rf 'a;b' && x", false, []string{in("a;b")}, " x", now},
		{"rm -rf a\nx", false, []string{in("a")}, "x", now},
		{"cd " + full + "/d && rm -rf a && x", false, []string{in("d", "a")}, " x", in("d")},
		{"cd " + full + "/d && rm -rf a; x", false, []string{in("d", "a")}, " x", ""},
		{"Remove-Item -Recurse -Force a; x", true, []string{in("a")}, " x", now},
	} {
		c, ok := Clears(x.command, now, x.power)
		if !ok || !slices.Equal(c.Paths, x.want) || c.Rest != x.rest || c.Now != x.now {
			t.Errorf("%q: %v %+v", x.command, ok, c)
		}
	}
	for _, c := range []string{"rm -rf ~/x", "rm -rf ~", "rm -rf a/../b", "rm -rf ..", "rm -rf a*", "rm -rf 'a*'", "rm -rf a?", "rm -rf '[a]'", "rm -rf {a,b}", "rm -rf '{a}'", "rm -rf ''", "rm -rf", "rm -rf '-x'", "rm -rf -- a", "rm -rf a | x", "x | rm -rf a", "rm -rf a &", "rm -rf a &\nx", "'rm' -rf a", "/bin/rm -rf a", "cd d && rm -rf a", "cd " + full + "; rm -rf a", "cd " + full + " || rm -rf a", "cd " + full + " && x && rm -rf a", "git rm -rf a", "git rm --force a", "git -C .. rm -r a", "rm -rf a\\ b", "rm -rf a\"b\"", "rm -rf a > x", "rm -rf a < x", "rm -rf a # x", "rm -rf a\x00b", "rm -rf a |\nx"} {
		if got, ok := Clears(c, now, false); ok {
			t.Errorf("%q: %+v", c, got)
		}
	}
	for _, c := range []string{"Remove-Item -Recurse a,b", "Remove-Item -Recurse 'a*'", "Remove-Item -Recurse .GI*", "Remove-Item -Recurse -Path:a", "Remove-Item '-Recurse' a", "Remove-Item -Recurse Env:a", "rm -rf a", "Remove-Item -Recurse ../a", "Remove-Item -Recurse a -Filter x", "cd " + full + " && Remove-Item -Recurse a", "Remove-Item -Recurse “a”"} {
		if got, ok := Clears(c, now, true); ok {
			t.Errorf("PowerShell: %q: %+v", c, got)
		}
	}
	// Where it is not known where it runs, only a full path says enough.
	if c, ok := Clears("rm -rf a", "", false); ok {
		t.Errorf("without a folder: %+v", c)
	}
	if c, ok := Clears("rm -rf '"+full+"/a'", "", false); !ok || c.Paths[0] != in("a") {
		t.Errorf("a full path: %+v", c)
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{`Remove-Item -Recurse /tmp/x`, `Remove-Item -Recurse \tmp\x`, `Remove-Item -Recurse 'C:x'`, `Remove-Item -Recurse 'a::$DATA'`, `Remove-Item -Recurse \\server\share\x`} {
			if got, ok := Clears(c, now, true); ok {
				t.Errorf("PowerShell on Windows: %q: %+v", c, got)
			}
		}
	}
}

func TestWhatACommandMoves(t *testing.T) {
	now := t.TempDir()
	full := filepath.ToSlash(now)
	in := func(p string) string { return filepath.Join(now, p) }
	for c, want := range map[string][]Take{
		"mv a b":            {{in("a"), in("b")}},
		"mv -f a c d; x $y": {{in("a"), in("d")}, {in("c"), in("d")}},
		"mkdir d && mv a d && rm -rf e && mv b c": {{in("a"), in("d")}, {in("b"), in("c")}},
		"cd " + full + "/d && mv a b":             {{in("d/a"), in("d/b")}},
		"echo mv a b":                             nil,
		"git mv a b":                              nil,
		"ls":                                      nil,
	} {
		if got, ok := Moves(c, now, false); !ok || !slices.Equal(got, want) {
			t.Errorf("%q: %v %v", c, ok, got)
		}
	}
	for _, c := range []string{"x; mv a b", "ln -s x l; mv l/a b", "x | mv a b", "mv a b | x", "mv $x b", "mv a* b", "mv ../a b", "mv a", "mv -t a b", "cd " + full + "; mv a b", "cd " + full + " && mkdir x; mv a b", "cd d && mv a b", "/bin/mv a b", "echo 'mv a b' | sh", "echo 'mv a b' |\nsh", "bash -c 'mv a b'", "'mv' a b", "mv a b && mv $x c"} {
		if got, ok := Moves(c, now, false); ok {
			t.Errorf("%q: %v", c, got)
		}
	}
}
