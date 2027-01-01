package main

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheListOfAProgram(t *testing.T) {
	all, err := listed("p", "TestOne\nExampleTwo\nBenchmarkThree\nFuzzFour\n")
	if err != nil || fmt.Sprint(all) != "[p TestOne p ExampleTwo p FuzzFour]" {
		t.Error(all, err)
	}
	for _, line := range []string{"something else", "TestOne and more", "ok"} {
		if all, err := listed("p", "TestOne\n"+line+"\n"); err == nil {
			t.Errorf("%q could hide a test: %v", line, all)
		}
	}
}

// madeUp has slow tests whose names follow each other, tests without a time, and the same names
// in several packages and twice in one.
func madeUp() (all []test, took seconds) {
	took = seconds{}
	for _, pkg := range []string{splits[0], splits[1], "p", "q"} {
		for i := range 60 {
			x := test{pkg, fmt.Sprint("TestMore", i)}
			if all = append(all, x); i < 9 {
				took[x] = float64(20 * (i + 1))
			}
		}
	}
	return append(all, test{"p", "TestMore3"}), took
}

func TestEveryTestIsInOnePart(t *testing.T) {
	all, took := madeUp()
	want := map[test]int{}
	for _, x := range all {
		want[x]++
	}
	for of := 1; of <= 7; of++ {
		count := map[test]int{}
		least, most := took.of(all), 0.0
		for part := 1; part <= of; part++ {
			mine := pick(all, took, part, of)
			ran, sum := map[test]int{}, 0.0
			for _, r := range rounds(mine, took) {
				sum += r.takes
				for _, x := range r.tests {
					if x.pkg != r.pkg {
						t.Errorf("%v is in a round of %s", x, r.pkg)
					}
					ran[x]++
				}
			}
			least, most = min(least, sum), max(most, sum)
			for _, x := range mine {
				count[x]++
				if ran[x] != 1 { // -run counts for both of two with one name
					t.Errorf("part %d of %d: %v is in %d rounds", part, of, x, ran[x])
				}
			}
			if len(ran) > len(mine) {
				t.Errorf("part %d of %d: the rounds have more tests than the part", part, of)
			}
		}
		for _, x := range all {
			if count[x] != want[x] {
				t.Errorf("of %d: %v is %d times in a part, not %d", of, x, count[x], want[x])
			}
		}
		if of > 1 && most-least > 20 {
			t.Errorf("of %d: one part has %.0f seconds and another one %.0f", of, most, least)
		}
	}
	if got := pick(all[:1], took, 2, 2); len(got) != 0 {
		t.Error(got)
	}
}

// Each computer deals for itself, so all of them have to come to the same.
func TestTheDealIsTheSameEverywhere(t *testing.T) {
	all, took := madeUp()
	other := slices.Clone(all)
	slices.Reverse(other)
	if a, b := fmt.Sprint(deal(all, took, 3)), fmt.Sprint(deal(other, took, 3)); a != b {
		t.Errorf("%s\n%s", a, b)
	}
}

func TestOnlySomePackagesAreSplit(t *testing.T) {
	all, took := madeUp()
	count := map[string]int{}
	last := 1e9
	for _, r := range rounds(all, took) {
		if count[r.pkg]++; r.takes > last {
			t.Errorf("a round of %.0f seconds comes after one of %.0f", r.takes, last)
		}
		last = r.takes
		if slowest := took.one(r.tests[0]); slices.Contains(splits, r.pkg) && r.takes > 2*full && r.takes > slowest+full {
			t.Errorf("a round of %.0f seconds, and its slowest test takes %.0f", r.takes, slowest)
		}
		if limit := r.limit().Seconds(); limit > most.Seconds() || limit < min(most.Seconds(), 299+3*r.takes) {
			t.Errorf("a round of %.0f seconds may take %.0f", r.takes, limit)
		}
	}
	if count["p"] != 1 || count["q"] != 1 || count[splits[0]] < 10 || count[splits[1]] < 10 {
		t.Error(count)
	}
}

// A round has room for a slow computer, and what hangs still ends before GitHub ends the job.
func TestEachRoundHasRoom(t *testing.T) {
	for system, of := range map[string]int{"linux": 3, "windows": 5} {
		took, err := readTimes(times, system)
		if err != nil || len(took) < 100 {
			t.Fatal(len(took), err)
		}
		all := slices.Collect(maps.Keys(took))
		for part := 1; part <= of; part++ {
			for _, r := range rounds(pick(all, took, part, of), took) {
				if limit := r.limit(); limit > most || limit.Seconds() < 2*r.takes {
					t.Errorf("%s, part %d: a round of %s with %d tests may take %v", system, part, r.pkg, len(r.tests), limit)
				}
			}
		}
	}
}

func TestTheTimesAreGood(t *testing.T) {
	for _, text := range []string{"1 2 p", "1 2 p TestA more", "x 2 p TestA", "-1 2 p TestA", "NaN 2 p TestA"} {
		if got, err := readTimes(text, "linux"); err == nil {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestTheTimesComeFromALog(t *testing.T) {
	const log = "linux-test (1)\tRun\t2000-01-01T00:00:00Z pass    7.25s " + module + "internal/a TestOne\r\n" +
		"linux-test (2)\tRun\t2000-01-01T00:00:00Z pass    0.50s " + module + "internal/a TestShort\n" +
		"windows-test (1)\tRun\t2000-01-01T00:00:00Z pass   12.00s " + module + "internal/a TestOne\n" +
		"windows-test (1)\tRun\t2000-01-01T00:00:00Z pass    9.00s " + module + "internal/a TestOne\n" +
		"windows-test (1)\tRun\t2000-01-01T00:00:00Z skip    2.00s " + module + "b TestTwo\n" +
		"linux-check (rest)\tRun\t2000-01-01T00:00:00Z pass    9.00s " + module + "b TestOther\n"
	var out strings.Builder
	if err := measured(strings.NewReader(log), &out); err != nil {
		t.Fatal(err)
	}
	if got := regexp.MustCompile(`(?m)^#.*\n`).ReplaceAllString(out.String(), ""); got != "0.0 2.0 b TestTwo\n7.2 12.0 internal/a TestOne\n" {
		t.Error(got)
	}
	took, err := readTimes(out.String(), "windows")
	if err != nil || took[test{module + "internal/a", "TestOne"}] != 12 {
		t.Error(took, err)
	}
	if err := measured(strings.NewReader(strings.ReplaceAll(log, "windows", "other")), &out); err == nil {
		t.Error("a log without Windows gives times")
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

// both follows what a program says, and tells it as a part does.
func both(said string, out *strings.Builder) (result, error) {
	got, err := follow(strings.NewReader(said), out)
	got.tell(out)
	return got, err
}

func TestAFailureShowsAllOfIt(t *testing.T) {
	var out strings.Builder
	got, err := both(`{"Time":"2000-01-01T00:00:00Z","Action":"run","Package":"p","Test":"TestGood"}
{"Action":"output","Package":"p","Test":"TestGood","Output":"nobody reads this\n"}
{"Time":"2000-01-01T00:00:01Z","Action":"pass","Package":"p","Test":"TestGood"}
{"Time":"2000-01-01T00:00:01Z","Action":"run","Package":"p","Test":"TestBad"}
{"Action":"output","Package":"p","Test":"TestBad/deeper","Output":"what went wrong\n"}
{"Time":"2000-01-01T00:00:02Z","Action":"fail","Package":"p","Test":"TestBad/deeper"}
{"Time":"2000-01-01T00:00:03Z","Action":"fail","Package":"p","Test":"TestBad"}
{"Action":"output","Package":"p","Test":"TestHangs","Output":"panic: test timed out\n"}
{"Action":"output","Package":"p","Output":"FAIL: a folder stays\n"}
{"Action":"fail","Package":"p"}
not JSON
`, &out)
	if err != nil || fmt.Sprint(got.ran) != "[p TestGood p TestBad]" {
		t.Errorf("%v %v", got.ran, err)
	}
	for _, want := range []string{"what went wrong\n", "panic: test timed out\n", "FAIL: a folder stays\n", "not JSON\n", "fail    2.00s p TestBad\npass    1.00s p TestGood\n"} {
		if strings.Count(out.String(), want) != 1 {
			t.Errorf("not once: %q in\n%s", want, &out)
		}
	}
	if strings.Contains(out.String(), "nobody reads this") {
		t.Error(&out)
	}
}

// The parts of a test that run beside each other count, and the time in which a test was paused does not.
func TestTheTimeIsThatOfTheClock(t *testing.T) {
	var out strings.Builder
	got, err := both(`{"Time":"2000-01-01T00:00:00Z","Action":"run","Package":"p","Test":"TestParts"}
{"Time":"2000-01-01T00:00:00Z","Action":"run","Package":"p","Test":"TestParts/one"}
{"Time":"2000-01-01T00:00:00Z","Action":"pause","Package":"p","Test":"TestParts/one"}
{"Time":"2000-01-01T00:00:01Z","Action":"cont","Package":"p","Test":"TestParts/one"}
{"Time":"2000-01-01T00:00:40Z","Action":"pass","Package":"p","Test":"TestParts/one","Elapsed":39}
{"Time":"2000-01-01T00:00:40Z","Action":"pass","Package":"p","Test":"TestParts","Elapsed":1}
{"Time":"2000-01-01T00:00:40Z","Action":"run","Package":"p","Test":"TestPaused"}
{"Time":"2000-01-01T00:00:41Z","Action":"pause","Package":"p","Test":"TestPaused"}
{"Time":"2000-01-01T00:00:50Z","Action":"cont","Package":"p","Test":"TestPaused"}
{"Time":"2000-01-01T00:00:52Z","Action":"pass","Package":"p","Test":"TestPaused"}
`, &out)
	if a, b := got.took[test{"p", "TestParts"}], got.took[test{"p", "TestPaused"}]; err != nil || a != 40*time.Second || b != 3*time.Second {
		t.Error(a, b, err)
	}
}

func TestWhatWasSkippedAndWhy(t *testing.T) {
	const other = `{"Action":"output","Package":"p","Test":"TestUnix","Output":"=== RUN   TestUnix\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"    a_test.go:1: not on this system\n"}
{"Action":"output","Package":"p","Test":"TestUnix","Output":"--- SKIP: TestUnix (0.00s)\n"}
{"Action":"skip","Package":"p","Test":"TestUnix"}
`
	var out strings.Builder
	got, err := both(other, &out)
	if err != nil || len(got.held) != 0 || len(got.ran) != 1 || !strings.Contains(out.String(), "skipped: 1, of which for want of WORKMATE_TEST_LISTEN: 0\n  p TestUnix: a_test.go:1: not on this system\n") {
		t.Errorf("%v %v\n%s", got.ran, err, &out)
	}
	for _, name := range []string{"TestNet", "TestNet/deeper"} {
		got, err := both(other+`{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:1: to run it: WORKMATE_TEST_LISTEN=1\n"}
{"Action":"output","Package":"p","Test":"`+name+`","Output":"    b_test.go:9: cleaned up\n"}
{"Action":"skip","Package":"p","Test":"`+name+`"}
`, &out)
		if err != nil || len(got.held) != 1 || got.held[0].Error() != "p "+name+" was skipped, because WORKMATE_TEST_LISTEN is not 1" {
			t.Errorf("%s: %v %v", name, got.held, err)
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

// acts is what TestActs does in the program that TestARound starts.
const acts = "WORKMATE_TEST_ACTS"

func TestActs(t *testing.T) {
	switch os.Getenv(acts) {
	case "hangs":
		select {}
	case "fails":
		t.Error("what went wrong")
	case "ends":
		os.Exit(0)
	case "ends badly":
		t.Cleanup(func() { os.Exit(3) })
	}
}

func TestARound(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for how, says := range map[string][]string{
		"passes":     nil,
		"fails":      {"what went wrong"},
		"hangs":      {"panic: test timed out after 2s", "TestActs (", "main_test.go:"}, // and so where
		"ends":       {"unexpected call to os.Exit(0) during test"},
		"ends badly": {},
	} {
		t.Run(how, func(t *testing.T) {
			t.Setenv(acts, how)
			limit := time.Minute
			if how == "hangs" {
				limit = 2 * time.Second
			}
			var out strings.Builder
			r := round{pkg: "p", tests: []test{{"p", "TestActs"}}}
			got, err := program{"p", self, "."}.run(r, limit, &oneByOne{w: &out})
			if good := says == nil; good != (err == nil) || good && same(r.tests, got.ran) != nil {
				t.Errorf("%v: %v", got.ran, err)
			}
			for _, want := range says {
				if !strings.Contains(out.String(), want) {
					t.Errorf("it does not say %q:\n%s", want, &out)
				}
			}
		})
	}
}
