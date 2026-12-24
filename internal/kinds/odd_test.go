package kinds

import (
	"fmt"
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
