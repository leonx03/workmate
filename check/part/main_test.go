package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const list = `TestOne
TestTwo
ExampleThree
BenchmarkFour
ok  	made/up/a	0.1s
?   	made/up/none	[no test files]
TestTwo
TestFive
ok  	made/up/b	(cached)
`

func TestEveryTestIsInOnePart(t *testing.T) {
	all, err := listed(list)
	if err != nil || fmt.Sprint(all) != "[made/up/a TestOne made/up/a TestTwo made/up/a ExampleThree made/up/b TestTwo made/up/b TestFive]" {
		t.Fatal(all, err)
	}
	if all, err := listed(list + "TestLost\n"); err == nil || err.Error() != "the list names no package for TestLost" {
		t.Error(all, err)
	}
	for i := range 40 {
		all = append(all, test{"made/up/c", fmt.Sprint("TestMore", i)})
	}
	for of := 1; of <= 5; of++ {
		count, most := map[test]int{}, 0
		for part := 1; part <= of; part++ {
			mine := pick(all, part, of)
			most = max(most, len(mine))
			for _, x := range mine {
				count[x]++
			}
		}
		for _, x := range all {
			if count[x] != 1 {
				t.Errorf("of %d: %v is in %d parts", of, x, count[x])
			}
		}
		if most > len(all)/of+2 {
			t.Errorf("of %d: one part has %d of the %d tests", of, most, len(all))
		}
	}
	if got := pick(all[:1], 2, 2); len(got) != 0 {
		t.Error(got)
	}
}

// On Windows a part runs as more than one program. Together those are the part, whatever is in it.
func TestEveryTestIsInOneGroup(t *testing.T) {
	pkgs := []string{"made/up/a", long, "made/up/none"}
	some := []test{{"made/up/a", "TestOne"}, {"made/up/a", "TestTwo"}, {long, "TestTwo"}, {long, "TestTwo"}}
	many := slices.Clone(some)
	for i := range 41 {
		many = append(many, test{long, fmt.Sprint("TestMore", i)})
	}
	for _, x := range []struct {
		mine   []test
		system string
		groups []int // in each queue
	}{{many, "linux", []int{1}}, {many, "windows", []int{1, 2}}, {some, "windows", []int{1, 1}}, {some[:2], "windows", []int{1}}, {some[2:], "windows", []int{1, 1}}} {
		queues := divide(x.mine, pkgs, x.system)
		// What go test would run: in each package of a group, what its -run fits.
		ran, compiled, groups := []test{}, map[string]bool{}, []int{}
		for _, queue := range queues {
			groups = append(groups, len(queue))
			for _, g := range queue {
				names := regexp.MustCompile(g.names())
				for _, p := range g.pkgs {
					compiled[p] = true
					for _, y := range x.mine {
						if y.pkg == p && names.MatchString(y.name) {
							ran = append(ran, y)
						}
					}
				}
			}
		}
		if err := same(x.mine, ran); err != nil || len(compiled) != len(pkgs) || !slices.Equal(groups, x.groups) {
			t.Errorf("%s, %d tests: %v, in %v, and %v groups", x.system, len(x.mine), err, compiled, groups)
		}
	}
	// The second one of the long package waits for all others, and has a third of it.
	queues := divide(many, pkgs, "windows")
	if first, last := queues[0][0], queues[1][1]; !slices.Equal(queues[1][0].pkgs, []string{"made/up/a", "made/up/none"}) || !slices.Equal(last.pkgs, []string{long}) || len(first.tests) != 28 || len(last.tests) != 15 {
		t.Errorf("%d and %d tests, after %v", len(first.tests), len(last.tests), queues[1][0].pkgs)
	}
}

// The parts together are all tests only if the workflow runs each of them, and nothing else decides
// which part a job takes. That goes for the pictures too.
func TestTheWorkflowRunsEveryPart(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "\r", "")
	const which = " $((${{ strategy.job-index }} + 1)) ${{ strategy.job-total }}\n"
	for name, run := range map[string]string{
		"linux-test":   "\n      - run: go run ./check/part" + which,
		"windows-test": "\n      - run: go run ./check/part" + which,
		"linux-look":   "\n      - name: Look\n        run: NODE_PATH=$(npm root -g) node check/look.js --part" + which,
	} {
		_, job, _ := strings.Cut(text, "\n  "+name+":\n")
		if next := regexp.MustCompile(`(?m)^  \S`).FindStringIndex(job); next != nil {
			job = job[:next[0]]
		}
		if !regexp.MustCompile(`\n    strategy:\n      fail-fast: false\n      matrix:\n        part: \[1(, \d+)+\]\n    runs-on: `).MatchString(job) {
			t.Errorf("the parts of %s are not a plain list, so one could be left out:\n%s", name, job)
		}
		_, step, ok := strings.Cut(job, run)
		step, _, _ = strings.Cut("\n"+step, "\n      - ") // all that belongs to it, so also a condition at its end
		if !ok || strings.Contains(step, "\n        if:") || strings.Contains(job, "continue-on-error") {
			t.Errorf("%s does not run each part that it has, with%s", name, run)
		}
	}
}

func TestWhatRanIsWhatIsInThePart(t *testing.T) {
	a, b := test{"p", "TestA"}, test{"p", "TestB"}
	for _, x := range []struct {
		mine, ran []test
		says      string
	}{
		{[]test{a, b}, []test{b, a}, ""},
		{[]test{a, b}, []test{a}, "p TestB ran 0 times, not 1"},
		{[]test{a}, []test{a, a}, "p TestA ran 2 times, not 1"},
		{[]test{a, a}, []test{a, a}, ""}, // also in the _test package
		{[]test{a, a}, []test{a}, "p TestA ran 1 times, not 2"},
		{[]test{a}, []test{a, b}, "p TestB is not in this part, and ran"},
	} {
		if err := same(x.mine, x.ran); x.says == "" && err != nil || x.says != "" && (err == nil || err.Error() != x.says) {
			t.Errorf("%v and %v: %v", x.mine, x.ran, err)
		}
	}
}

func TestAFailureShowsAllOfIt(t *testing.T) {
	var out strings.Builder
	ran, err := follow(&out, strings.NewReader(`{"Action":"output","Package":"p","Test":"TestGood","Output":"nobody reads this\n"}
{"Action":"pass","Package":"p","Test":"TestGood","Elapsed":1}
{"Action":"output","Package":"p","Test":"TestBad/deeper","Output":"what went wrong\n"}
{"Action":"fail","Package":"p","Test":"TestBad/deeper"}
{"Action":"fail","Package":"p","Test":"TestBad","Elapsed":2}
{"Action":"output","Package":"p","Test":"TestHangs","Output":"panic: test timed out\n"}
{"Action":"output","Package":"p","Output":"FAIL\tp\t3s\n"}
{"Action":"fail","Package":"p"}
{"Action":"build-output","ImportPath":"q","Output":"does not compile\n"}
not JSON
`))
	if err != nil || fmt.Sprint(ran) != "[p TestGood p TestBad]" {
		t.Errorf("%v %v", ran, err)
	}
	for _, want := range []string{"what went wrong\n", "panic: test timed out\n", "FAIL\tp\t3s\n", "does not compile\n", "not JSON\n", "fail    2.00s p TestBad\npass    1.00s p TestGood\n"} {
		if strings.Count(out.String(), want) != 1 {
			t.Errorf("not once: %q in\n%s", want, &out)
		}
	}
	if strings.Contains(out.String(), "nobody reads this") {
		t.Error(&out)
	}
}

// Two programs run tests of the same package. When one of them fails, the other still goes on.
func TestTwoOfOnePackage(t *testing.T) {
	var out strings.Builder
	first, more := io.Pipe()
	second, late := io.Pipe()
	go func() {
		fmt.Fprintln(late, `{"Action":"output","Package":"p","Test":"TestSlow","Output":"half of it\n"}`)
		fmt.Fprintln(more, `{"Action":"output","Package":"p","Test":"TestHangs","Output":"panic: test timed out\n"}`)
		fmt.Fprintln(more, `{"Action":"fail","Package":"p"}`)
		more.Close()
		fmt.Fprintln(late, `{"Action":"pass","Package":"p","Test":"TestSlow","Elapsed":3}`)
		late.CloseWithError(errors.New("cut off"))
	}()
	ran, err := follow(&out, first, second)
	if err == nil || err.Error() != "cut off" || fmt.Sprint(ran) != "[p TestSlow]" {
		t.Errorf("%v %v", ran, err)
	}
	if s := out.String(); !strings.Contains(s, "panic: test timed out\n") || strings.Contains(s, "half of it") {
		t.Error(s)
	}
}

func TestWhatWasSkippedAndWhy(t *testing.T) {
	const other = `{"Action":"output","Package":"p","Test":"TestUnix","Output":"=== RUN   TestUnix\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"    a_test.go:1: not on this system\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"--- SKIP: TestUnix (0.00s)\n"}
{"Action":"skip","Package":"p","Test":"TestUnix"}
`
	var out strings.Builder
	ran, err := follow(&out, strings.NewReader(other))
	if err != nil || len(ran) != 1 || !strings.Contains(out.String(), "skipped: 1, of which for want of WORKMATE_TEST_LISTEN: 0\n  p TestUnix: a_test.go:1: not on this system\n") {
		t.Errorf("%v %v\n%s", ran, err, &out)
	}
	for _, name := range []string{"TestNet", "TestNet/deeper"} {
		_, err := follow(&out, strings.NewReader(other+`{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:1: to run it: WORKMATE_TEST_LISTEN=1\n"}
{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:9: cleaned up\n"}
{"Action":"skip","Package":"p","Test":"`+name+`"}
`))
		if err == nil || err.Error() != "p "+name+" was skipped, because WORKMATE_TEST_LISTEN is not 1" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAPartThatIsNotThere(t *testing.T) {
	for _, args := range [][]string{nil, {"1"}, {"0", "3"}, {"4", "3"}, {"x", "3"}, {"1", ""}} {
		if run(args) == nil {
			t.Error(args)
		}
	}
}
