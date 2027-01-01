// Part runs the tests of this repository in parts, on a computer each:
//
//	go run ./check/part 1 3
//
// runs the first of three, with the tags of the app that people get. Which test is in which part
// follows from the list of all tests and from times.txt, which are the same on each of those
// computers. A new test is in one part by itself, also if times.txt does not have it. What ran is
// compared with what is in the part: a test that is left out is a failure, and so is a part
// without tests. It says which tests skipped themselves and why, and a test that
// did so only for want of WORKMATE_TEST_LISTEN is a failure too.
//
// The time of each test comes from the log of a run at GitHub. To measure again:
//
//	gh run view RUN --log | go run ./check/part times > times.new && mv times.new check/part/times.txt
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/filetest"
)

// test is one test of one package.
type test struct{ pkg, name string }

func (t test) String() string { return t.pkg + " " + t.name }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "part:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if slices.Equal(args, []string{"times"}) {
		return measured(os.Stdin, os.Stdout)
	}
	if len(args) != 2 {
		return errors.New("which part, and of how many?")
	}
	part, err1 := strconv.Atoi(args[0])
	of, err2 := strconv.Atoi(args[1])
	if err1 != nil || err2 != nil || part < 1 || part > of {
		return fmt.Errorf("there is no part %s of %s", args[0], args[1])
	}
	took, err := readTimes(times, runtime.GOOS)
	if err != nil {
		return err
	}
	dir, done, err := filetest.Folder()
	if err != nil {
		return err
	}
	defer done()
	programs, err := build(dir)
	if err != nil {
		return err
	}
	all, err := list(programs)
	if err != nil {
		return err
	}
	mine := pick(all, took, part, of)
	if len(mine) == 0 {
		return errors.New("there are no tests in this part")
	}
	todo := rounds(mine, took)
	beside := atOnce(runtime.GOOS, runtime.GOMAXPROCS(0))
	fmt.Printf("part %d of %d: %d rounds of tests, %d beside each other, %.0f seconds of tests by %s\n", part, of, len(todo), beside, took.of(mine), timesFile)
	began := time.Now()
	out := &oneByOne{w: os.Stdout}
	results, errs := make([]result, len(todo)), make([]error, len(todo))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(beside, len(todo)) {
		wg.Go(func() {
			for i := range next {
				results[i], errs[i] = programs[todo[i].pkg].run(todo[i], todo[i].limit(), out)
			}
		})
	}
	for i := range todo {
		next <- i
	}
	close(next)
	wg.Wait()
	var whole result
	for _, r := range results {
		whole.add(r)
	}
	whole.tell(os.Stdout)
	fmt.Printf("part %d of %d ran %d of the %d tests, in %.0f seconds\n", part, of, len(whole.ran), len(all), time.Since(began).Seconds())
	return errors.Join(errors.Join(errs...), errors.Join(whole.held...), same(mine, whole.ran))
}

// atOnce is how many rounds run beside each other. It is never more than go test has packages at
// work. On Windows it is one less: there a test starts many programs, and that takes the processor. With
// one for each processor the same test took almost twice as long, and some have a clock of their own.
func atOnce(system string, processors int) int {
	if system == "windows" {
		processors--
	}
	return max(1, processors)
}

// program is the test program of a package. It runs in the folder of that package.
type program struct{ pkg, file, dir string }

// build makes the test programs of all packages in dir, each of them once. It also runs go vet,
// as go test does by itself; this one has all of its checks.
func build(dir string) (map[string]program, error) {
	tags, err := os.ReadFile("cmd/workmate/tags")
	if err != nil {
		return nil, err
	}
	with := "-tags=" + strings.TrimSpace(string(tags))
	said := func(args ...string) (string, error) {
		c := exec.Command("go", args...)
		c.Stderr = os.Stderr
		out, err := c.Output()
		if err != nil {
			os.Stdout.Write(out)
			err = fmt.Errorf("go %s: %w", args[0], err)
		}
		return string(out), err
	}
	out, err := said("list", with, "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}\t{{.Dir}}{{end}}", "./...")
	if err != nil {
		return nil, err
	}
	all, names := map[string]program{}, map[string]string{}
	for line := range strings.Lines(out) {
		pkg, in, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		name := path.Base(pkg) + ".test" // the name that go test gives it
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if names[name] != "" {
			return nil, fmt.Errorf("%s and %s have a test program with the same name", names[name], pkg)
		}
		names[name] = pkg
		all[pkg] = program{pkg, filepath.Join(dir, name), in}
	}
	// By name, because two packages without tests can have one name, and -c takes that for a mistake.
	if _, err := said(append([]string{"test", with, "-c", "-o", dir + string(filepath.Separator)}, slices.Sorted(maps.Keys(all))...)...); err != nil {
		return nil, err
	}
	_, err = said("vet", with, "./...")
	return all, err
}

// list asks each program which tests it has.
func list(programs map[string]program) (all []test, err error) {
	for _, pkg := range slices.Sorted(maps.Keys(programs)) {
		c := exec.Command(programs[pkg].file, "-test.list=.")
		c.Dir, c.Stderr = programs[pkg].dir, os.Stderr
		out, err := c.Output()
		if err != nil {
			return nil, fmt.Errorf("listing the tests of %s: %w", pkg, err)
		}
		some, err := listed(pkg, string(out))
		if err != nil {
			return nil, err
		}
		all = append(all, some...)
	}
	return all, nil
}

// run runs one round, and shows it as follow does.
func (p program) run(r round, limit time.Duration, w io.Writer) (result, error) {
	names := []string{}
	for _, t := range r.tests {
		names = append(names, regexp.QuoteMeta(t.name))
	}
	slices.Sort(names)
	// At its limit the program itself says what it was doing. Only if it cannot, it is ended.
	ctx, stop := context.WithTimeout(context.Background(), limit+time.Minute)
	defer stop()
	c := exec.CommandContext(ctx, p.file, "-test.v=test2json", "-test.paniconexit0", "-test.timeout="+limit.String(), "-test.run=^("+strings.Join(slices.Compact(names), "|")+")$")
	c.Dir, c.WaitDelay = p.dir, time.Minute // for what it started and did not end, as go test has it
	events := exec.Command("go", "tool", "test2json", "-t", "-p", p.pkg)
	events.Stderr = os.Stderr
	in, err1 := events.StdinPipe()
	from, err2 := events.StdoutPipe()
	if err := errors.Join(err1, err2); err != nil {
		return result{}, err
	}
	if err := events.Start(); err != nil {
		return result{}, err
	}
	began, ended := time.Now(), make(chan error, 1)
	go func() {
		both := struct{ io.Writer }{in} // the same one twice, so that no line comes in the middle of another
		c.Stdout, c.Stderr = both, both
		err := c.Run()
		in.Close()
		ended <- err
	}()
	got, readErr := follow(from, w)
	if readErr != nil {
		io.Copy(io.Discard, from) // else the program waits for somebody who reads
	}
	err := errors.Join(readErr, <-ended, events.Wait())
	how := "ok  "
	if err != nil {
		how, err = "FAIL", fmt.Errorf("the tests of %s: %w", p.pkg, err)
	}
	fmt.Fprintf(w, "%s\t%s\t%.1fs, %d tests\n", how, p.pkg, time.Since(began).Seconds(), len(got.ran))
	return got, err
}

// oneByOne lets several write, and each of them all that it has to say at once.
type oneByOne struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *oneByOne) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.w.Write(b)
}

// listed reads what a test program says to -test.list. It also names benchmarks, which only run
// when somebody asks for them. A line that is no test could hide one, so that is an error.
func listed(pkg, out string) (all []test, err error) {
	for line := range strings.Lines(out) {
		name := strings.TrimSpace(line)
		switch {
		case name == "" || strings.HasPrefix(name, "Benchmark"):
		case strings.ContainsAny(name, " \t") || !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Example") && !strings.HasPrefix(name, "Fuzz"):
			return nil, fmt.Errorf("the list of %s has a line that is no test: %s", pkg, name)
		default:
			all = append(all, test{pkg, name})
		}
	}
	return all, nil
}

// result is what came of a round, or of all of them.
type result struct {
	ran     []test
	took    map[test]time.Duration
	how     map[test]string
	skipped []string
	held    []error // tests that skipped themselves and had to run
}

func (r *result) add(x result) {
	if r.took == nil {
		r.took, r.how = map[test]time.Duration{}, map[test]string{}
	}
	r.ran, r.skipped, r.held = append(r.ran, x.ran...), append(r.skipped, x.skipped...), append(r.held, x.held...)
	for t, d := range x.took {
		r.took[t], r.how[t] = d, x.how[t]
	}
}

// tell names all that ran, the slowest first; GitHub folds that, and what was skipped stands below it.
func (r *result) tell(w io.Writer) {
	slow := slices.Clone(r.ran)
	slices.SortStableFunc(slow, func(a, b test) int { return cmp.Compare(r.took[b], r.took[a]) })
	fmt.Fprintln(w, "::group::What ran, the slowest first")
	for _, t := range slow {
		fmt.Fprintf(w, "%s %7.2fs %v\n", r.how[t], r.took[t].Seconds(), t)
	}
	fmt.Fprintln(w, "::endgroup::")
	fmt.Fprintf(w, "skipped: %d, of which for want of %s: %d\n", len(r.skipped), setting, len(r.held))
	for _, s := range r.skipped {
		fmt.Fprintln(w, "  "+s)
	}
}

// follow reads what test2json makes of a test program, and shows what go test shows: what the
// package says, and all of a test that failed. Of each test it takes the time by the clock, without
// that in which it was paused. Go itself leaves out the parts of a test that run beside each other,
// and those can be most of it.
func follow(r io.Reader, w io.Writer) (got result, err error) {
	got.add(result{})
	said, since := map[test]*bytes.Buffer{}, map[test]time.Time{}
	in := bufio.NewReader(r)
	for {
		line, err := in.ReadBytes('\n')
		var ev struct {
			Time                          time.Time
			Action, Package, Test, Output string
		}
		if len(line) > 0 && json.Unmarshal(line, &ev) != nil {
			w.Write(line)
		}
		name, _, sub := strings.Cut(ev.Test, "/")
		t := test{ev.Package, name}
		own := name != "" && !sub
		switch ev.Action {
		case "run", "cont":
			if own {
				since[t] = ev.Time
			}
		case "pause":
			if own {
				got.took[t] += ev.Time.Sub(since[t])
			}
		case "output":
			if name == "" {
				if ev.Output != "PASS\n" {
					fmt.Fprint(w, ev.Output)
				}
				break
			}
			if said[t] == nil {
				said[t] = &bytes.Buffer{}
			}
			said[t].WriteString(ev.Output)
		case "pass", "skip", "fail":
			if ev.Action == "skip" && name != "" {
				all := ""
				if said[t] != nil {
					all = said[t].String()
				}
				got.skipped = append(got.skipped, fmt.Sprintf("%s %s: %s", ev.Package, ev.Test, reason(all)))
				if strings.Contains(all, setting) { // also when it said more after that
					got.held = append(got.held, fmt.Errorf("%s %s was skipped, because %s is not 1", ev.Package, ev.Test, setting))
				}
			}
			if own {
				got.ran, got.how[t] = append(got.ran, t), ev.Action
				got.took[t] += ev.Time.Sub(since[t])
			}
			if ev.Action == "fail" && !sub {
				if said[t] != nil {
					w.Write(said[t].Bytes())
				}
			}
			if !sub {
				delete(said, t)
			}
		}
		if err == io.EOF {
			// A program that was cut off, such as at its limit, says no more how it went. What its
			// last tests said then tells where that was.
			for _, text := range said {
				w.Write(text.Bytes())
			}
			return got, nil
		}
		if err != nil {
			return got, err
		}
	}
}

// setting lets the tests run that listen on all addresses, see internal/madeup.
const setting = "WORKMATE_TEST_LISTEN"

// reason is the last thing that a test said before it skipped itself.
func reason(said string) string {
	last := ""
	for line := range strings.Lines(said) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "--- ") && !strings.HasPrefix(line, "=== ") {
			last = line
		}
	}
	return last
}

// same compares what is in a part with what ran. A package and its _test package
// can both have a test with the same name; then both have to run.
func same(mine, ran []test) error {
	var errs []error
	want, count := map[test]int{}, map[test]int{}
	for _, t := range mine {
		want[t]++
	}
	for _, t := range ran {
		count[t]++
	}
	for t, n := range want {
		if count[t] != n {
			errs = append(errs, fmt.Errorf("%v ran %d times, not %d", t, count[t], n))
		}
	}
	for t := range count {
		if want[t] == 0 {
			errs = append(errs, fmt.Errorf("%v is not in this part, and ran", t))
		}
	}
	return errors.Join(errs...)
}
