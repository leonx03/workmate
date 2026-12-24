package kinds

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// What the parser takes and the rest does not expect has no kind. It must not
// stop the app, and not keep it busy.
func TestOddCommandsOnlyAsk(t *testing.T) {
	double := "a0=xxxxxxxx"
	for i := range 60 {
		double += fmt.Sprintf("; a%d=$a%d$a%d", i+1, i, i)
	}
	list := []string{
		`x=a; rm -rf "${x@P}"`, `x=a; ls ${x@A}`, `x=a; ls ${x@a}`, `x=a; ls ${x@K}`,
		`ls {1..999999999}`, `ls {1..99999}{1..99999}`, `ls {1..900}{1..900}{1..900}`, "ls " + strings.Repeat("{a,b}", 40), "ls {" + strings.Repeat("a,", 3000) + "}{" + strings.Repeat("a,", 3000) + "}{" + strings.Repeat("a,", 3000) + "}",
		double + "; ls $a60", strings.Repeat("(", 8000), "ls " + strings.Repeat("$(", 5000),
	}
	// These may have a kind or not, but have to give an answer.
	free := []string{"$'\\x'", `$"x"`, "$((1/0))", "$((1%0))", "$((1<<-1))", "$((2**-1))", "$((x=1))", "$((x++))", "$((1?2))", "$[1]", "@(a|b)", "<(ls)", "{1..3}", "{a..z..0}", "{1..3..0}", "~x", "''"}
	for _, op := range []string{"!x", "#x", "!x*", "!x@", "!x[@]", "x[0]", "x[@]", "x[-1]", "#x[@]", "x:1", "x:-1", "x: -9", "x:0:-9", "x:9:9", "x:$y", "x:1/0", "x/a/b", "x//a", "x/#a/b", "x/%a/b", "x/[/b", "x#[", "x##*", "x%[a", "x%%*", "x^", "x^^", "x^^[", "x,", "x,,", "x:-a", "x-a", "x:=a", "x=a", "x:?a", "x?a", "x:+a", "x+a", "x@Q", "x@E", "x@U", "x@u", "x@L", "x@k", "x@Z", "y@Q", "@", "*", "#", "?", "!", "$", "-", "1", "10", "@Q", "*@P", "@:1", "@:0:1", "*/a/b"} {
		free = append(free, "${"+op+"}", `"${`+op+`}"`)
	}
	try := func(command string, w Where) []string {
		done := make(chan []string, 1)
		go func() { done <- Of(command, w) }()
		select {
		case got := <-done:
			return got
		case <-time.After(5 * time.Second):
			t.Fatalf("%.80s takes too long", command)
			return nil
		}
	}
	for _, w := range []Where{at(t, false), {Dir: "/work/x"}} {
		for _, c := range list {
			if got := try(c, w); got != nil {
				t.Errorf("%.80s has %q", c, got)
			}
		}
		for _, f := range free {
			for _, c := range []string{"x=abc; ls " + f, "x=" + f + "; ls $x", "for x in " + f + "; do ls $x; done", "ls < " + f, "cd " + f, f, "x[0]=" + f, "x=(" + f + "); ls", "ls >&" + f, "{x}>a ls", "case " + f + " in " + f + ") ls;; esac", "[[ " + f + " =~ " + f + " ]]", "(( " + f + " ))", "time ls " + f, "! ls " + f, "for ((;;)); do ls " + f + "; done", "function f { ls " + f + "; }", "ls &> " + f, "ls <<E\n" + f + "\nE", "if ls " + f + "; then ls; elif ls; then ls; else ls; fi", "declare x=" + f, "let x=" + f, "coproc ls " + f} {
				try(c, w)
			}
		}
	}
	for c, want := range map[string]string{"ls {a,b}": "run ls", "ls x{1..3}": "run ls"} {
		if got := strings.Join(try(c, Where{Dir: "/work/x"}), ", "); got != want {
			t.Errorf("%s has %q", c, got)
		}
	}
}

// Filling in the words of a short command must not use much memory. These are
// kept small enough for a computer to go through also if the limit is gone.
func TestShortCommandsStaySmall(t *testing.T) {
	x := "x=" + strings.Repeat("a", 200) + "; "
	big := "y=" + strings.Repeat("a", 4000) + "; "
	for _, c := range []string{
		x + "ls ${x//a/${x//a/${x//a/bb}}}",
		x + `ls "${x//a/"${x//a/${x//a/bb}}"}"`,
		x + "ls ${x//${x//a/b}/c}",
		x + "ls ${x//a/${z:-${x//a/b}}}",
		x + "ls ${z:-${x//a/${x//a/${x//a/bb}}}}",
		x + "ls ${x//a/" + strings.Repeat("$x", 800) + "}",
		big + "ls ${y//a/$y}${y//a/$y}${y//a/$y}",
		big + "ls {" + strings.Repeat("a,", 2000) + "}$y$y$y$y",
		big + "ls ${y##" + strings.Repeat("$y", 30) + "}${y%%" + strings.Repeat("$y", 30) + "}",
		big + "for i in {1..400}; do ls " + strings.Repeat("$y", 60) + "; done",
		"for a in {1..300}; do for b in {1..300}; do for c in; do ls; done; done; done",
	} {
		var from, to runtime.MemStats
		runtime.ReadMemStats(&from)
		start := time.Now()
		got := Of(c, Where{Dir: "/work/x"})
		took := time.Since(start)
		runtime.ReadMemStats(&to)
		if used := (to.TotalAlloc - from.TotalAlloc) >> 20; got != nil || used > 60 || took > 3*time.Second {
			t.Errorf("%.90s has %q, and used %d MB in %s", c, got, used, took)
		}
	}
	for _, c := range []string{x + "ls ${x//a/b}", "f=a.ts; ls ${f%.ts}.js ${f/a/b} ${f:-c}", "for f in a.ts b.ts; do ls ${f%.ts}.js; done", big + "ls $y ${y%b}"} {
		if got := strings.Join(Of(c, Where{Dir: "/work/x"}), ", "); got != "run ls" {
			t.Errorf("%.90s has %q", c, got)
		}
	}
}

// Braces that a shell leaves as they are do not count.
func TestBracesThatStay(t *testing.T) {
	many := strings.Repeat("if (a) { b(1, 2) } ", 30)
	for c, want := range map[string]string{
		"git diff HEAD@{2}..HEAD@{1}": "run git diff", "git log main@{2024-01-01}..HEAD": "run git log", "git show stash@{0} HEAD@{1}": "run git show",
		`node -e "` + many + `"`: "run node", `node -e '` + many + `'`: "run node", `x=a; node -e "$x ` + many + `"`: "run node",
		"ls {a,b}{c,{d,e}}": "run ls", "ls {1..999}": "run ls", "ls {a..e..2}": "run ls",
	} {
		if got := strings.Join(Of(c, Where{Dir: "/work/x"}), ", "); got != want {
			t.Errorf("%.90s has %q", c, got)
		}
	}
	for _, c := range []string{
		"ls {1..1000}", "ls {0001..2}", "ls {1..99}{1..99}", "ls {{1..99},a}{1..99}", "ls {9223372036854775806..9223372036854775807}", "ls {-9223372036854775808..9223372036854775807}", "ls {1..2..3..99999}",
		"ls " + strings.Repeat("{a,b}", 13), "ls " + strings.Repeat("{", 16000), "ls " + strings.Repeat("{a,", 5000), "ls " + strings.Repeat("{x}", 5000), "ls " + strings.Repeat("{a,b}", 12) + strings.Repeat("x", 9000),
	} {
		start := time.Now()
		if got := Of(c, Where{Dir: "/work/x"}); got != nil || time.Since(start) > time.Second {
			t.Errorf("%.90s has %q after %s", c, got, time.Since(start))
		}
	}
}
