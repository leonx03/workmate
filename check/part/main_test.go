package main

import (
	"fmt"
	"os"
	"regexp"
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
			mine := pick(all, nil, part, of)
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
	if got := pick(all[:1], nil, 2, 2); len(got) != 0 {
		t.Error(got)
	}
}

// What takes long is dealt out by its time, and that loses nothing either: not a test with the same
// name in two packages, one that is not in the list, or a name in the list that is no test any more.
func TestSlowTestsAreSpread(t *testing.T) {
	all := []test{{"app", "TestA"}, {"app", "TestB"}, {"other", "TestB"}, {"app", "TestC"}, {"app", "TestD"}}
	for i := range 40 {
		all = append(all, test{"app", fmt.Sprint("TestMore", i)})
	}
	slow := map[string]int{"TestA": 90, "TestB": 50, "TestC": 45, "TestD": 9, "TestGone": 500}
	for of := 1; of <= 6; of++ {
		ran, most, least := []test{}, 0, len(all)
		for part := 1; part <= of; part++ {
			mine := pick(all, slow, part, of)
			ran, most, least = append(ran, mine...), max(most, len(mine)), min(least, len(mine))
			if of == 2 {
				took := 0
				for _, x := range mine {
					if x.pkg == "app" {
						took += slow[x.name]
					}
				}
				if took < 95 || took > 99 {
					t.Errorf("part %d has %d of the 194 seconds", part, took)
				}
			}
		}
		if err := same(all, ran); err != nil || most-least > 5 {
			t.Errorf("of %d: %v, and between %d and %d tests", of, err, least, most)
		}
	}
	if slow, err := slowOn("windows"); err != nil || len(slow) < 20 {
		t.Error(len(slow), err)
	}
	if slow, err := slowOn("linux"); err != nil || len(slow) != 0 {
		t.Error(slow, err)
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
	ran, err := follow(strings.NewReader(`{"Action":"output","Package":"p","Test":"TestGood","Output":"nobody reads this\n"}
{"Action":"pass","Package":"p","Test":"TestGood","Elapsed":1}
{"Action":"output","Package":"p","Test":"TestBad/deeper","Output":"what went wrong\n"}
{"Action":"fail","Package":"p","Test":"TestBad/deeper"}
{"Action":"fail","Package":"p","Test":"TestBad","Elapsed":2}
{"Action":"output","Package":"p","Test":"TestHangs","Output":"panic: test timed out\n"}
{"Action":"output","Package":"p","Output":"FAIL\tp\t3s\n"}
{"Action":"fail","Package":"p"}
{"Action":"build-output","ImportPath":"q","Output":"does not compile\n"}
not JSON
`), &out)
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

func TestWhatWasSkippedAndWhy(t *testing.T) {
	const other = `{"Action":"output","Package":"p","Test":"TestUnix","Output":"=== RUN   TestUnix\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"    a_test.go:1: not on this system\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"--- SKIP: TestUnix (0.00s)\n"}
{"Action":"skip","Package":"p","Test":"TestUnix"}
`
	var out strings.Builder
	ran, err := follow(strings.NewReader(other), &out)
	if err != nil || len(ran) != 1 || !strings.Contains(out.String(), "skipped: 1, of which for want of WORKMATE_TEST_LISTEN: 0\n  p TestUnix: a_test.go:1: not on this system\n") {
		t.Errorf("%v %v\n%s", ran, err, &out)
	}
	for _, name := range []string{"TestNet", "TestNet/deeper"} {
		_, err := follow(strings.NewReader(other+`{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:1: to run it: WORKMATE_TEST_LISTEN=1\n"}
{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:9: cleaned up\n"}
{"Action":"skip","Package":"p","Test":"`+name+`"}
`), &out)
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
