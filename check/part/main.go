// Part runs the tests of this repository in parts, on a computer each:
//
//	go run ./check/part 1 3
//
// runs the first of three, with the tags of the app that people get. Which test is in which part follows from its name
// alone, so a new test is in one of them by itself. What ran is compared with
// what is in the part: a test that is left out is a failure, and so is a part
// without tests. On Windows a part runs the tests of internal/app as two programs; see
// divide. It says which tests skipped themselves and why, and a test that
// did so only for want of WORKMATE_TEST_LISTEN is a failure too.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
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
	if len(args) != 2 {
		return errors.New("which part, and of how many?")
	}
	part, err1 := strconv.Atoi(args[0])
	of, err2 := strconv.Atoi(args[1])
	if err1 != nil || err2 != nil || part < 1 || part > of {
		return fmt.Errorf("there is no part %s of %s", args[0], args[1])
	}
	tags, err := os.ReadFile("cmd/workmate/tags")
	if err != nil {
		return err
	}
	with := "-tags=" + strings.TrimSpace(string(tags))
	list := exec.Command("go", "test", with, "-list", ".", "./...")
	list.Stderr = os.Stderr
	out, err := list.Output()
	if err != nil {
		os.Stdout.Write(out)
		return fmt.Errorf("listing the tests: %w", err)
	}
	all, err := listed(string(out))
	if err != nil {
		return err
	}
	mine := pick(all, part, of)
	if len(mine) == 0 {
		return errors.New("there are no tests in this part")
	}
	// As go test ./... finds them, so also those without a test in this part: they have to compile.
	list = exec.Command("go", "list", with, "./...")
	list.Stderr = os.Stderr
	if out, err = list.Output(); err != nil {
		return fmt.Errorf("listing the packages: %w", err)
	}
	queues := divide(mine, strings.Fields(string(out)), runtime.GOOS)
	pipes, ends := []io.Reader{}, make(chan error, len(queues))
	for _, queue := range queues {
		r, w := io.Pipe()
		pipes = append(pipes, r)
		go func() {
			errs := []error{}
			for _, g := range queue { // also after one that failed, so that one run tells all of it
				// Without -count=1, Go looks up every file that a test touched, to see if it may keep
				// the result. Those are millions, and on Windows that takes longer than the tests.
				c := exec.Command("go", slices.Concat([]string{"test", with, "-json", "-count=1", "-timeout", limit(runtime.GOOS), "-p", strconv.Itoa(max(1, runtime.GOMAXPROCS(0)-len(queues)+1)), "-run", g.names()}, g.pkgs)...)
				c.Stdout, c.Stderr = w, os.Stderr
				errs = append(errs, c.Run())
			}
			ends <- errors.Join(errs...)
			w.Close()
		}()
	}
	ran, err := follow(os.Stdout, pipes...)
	for range queues {
		err = errors.Join(err, <-ends)
	}
	if err != nil {
		return fmt.Errorf("the tests: %w", err)
	}
	fmt.Printf("part %d of %d ran %d of the %d tests\n", part, of, len(ran), len(all))
	return same(mine, ran)
}

// long is the package whose tests take most of the time on Windows. They wait and start
// programs, one after another.
const long = "github.com/leonx03/workmate/internal/app"

// group is what one go test runs: these tests of these packages.
type group struct {
	pkgs  []string
	tests []test
}

// names is the -run of a group.
func (g group) names() string {
	names := []string{}
	for _, t := range g.tests {
		names = append(names, regexp.QuoteMeta(t.name))
	}
	slices.Sort(names)
	return "^(" + strings.Join(slices.Compact(names), "|") + ")$"
}

// divide gives the groups of one part: the queues run beside each other, and what is in a queue one
// after another. On Windows the long package is in both. Its second program only begins when the
// other packages are done, so no more runs at once than without it: these tests write a lot and wait
// for each write, and on a disk that is too busy they are not in time. Until then the first one is
// under way alone, so that has two of each three tests. A test that falls out here did not run, and
// same says so.
func divide(mine []test, pkgs []string, system string) [][]group {
	if system != "windows" {
		return [][]group{{{pkgs, mine}}}
	}
	is := func(t test) bool { return t.pkg == long }
	app := slices.DeleteFunc(slices.Clone(mine), func(t test) bool { return !is(t) })
	if len(app) == 0 {
		return [][]group{{{pkgs, mine}}}
	}
	late := pick(app, 3, 3)
	first := slices.DeleteFunc(slices.Clone(app), func(t test) bool { return slices.Contains(late, t) })
	others := []group{{
		slices.DeleteFunc(slices.Clone(pkgs), func(p string) bool { return p == long }),
		slices.DeleteFunc(slices.Clone(mine), is),
	}}
	if len(late) > 0 {
		others = append(others, group{[]string{long}, late})
	}
	return [][]group{{{[]string{long}, first}}, others}
}

// limit is how long the tests of one package may take in one part. Windows starts
// programs much slower. The others keep the limit that Go has by itself.
func limit(system string) string {
	if system == "windows" {
		return "20m"
	}
	return "10m"
}

// listed reads what go test -list says: the tests of a package, and then its
// name. It also names benchmarks, which only run when somebody asks for them. A test
// without a package after it would be in no part, so that is an error.
func listed(out string) (all []test, err error) {
	names := []string{}
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		switch {
		case len(f) == 1 && !strings.HasPrefix(f[0], "Benchmark"):
			names = append(names, f[0])
		case len(f) > 1 && f[0] == "ok":
			for _, name := range names {
				all = append(all, test{f[1], name})
			}
			names = nil
		}
	}
	if len(names) > 0 {
		return nil, fmt.Errorf("the list names no package for %s", strings.Join(names, ", "))
	}
	return all, nil
}

// pick gives the tests of one part. All names are dealt out in turn, like cards.
// Tests with the same name in several packages are in the same part, because one
// -run counts for all packages.
func pick(all []test, part, of int) (mine []test) {
	names := []string{}
	for _, t := range all {
		names = append(names, t.name)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	for _, t := range all {
		if i, _ := slices.BinarySearch(names, t.name); i%of == part-1 {
			mine = append(mine, t)
		}
	}
	return mine
}

// follow reads go test -json, of one or more beside each other, and shows what go test shows without it: a line
// for each package, and all of a test that failed. After that it names all that
// ran, the slowest first; GitHub folds that, and what was skipped stands below
// it. It gives the tests that ran.
func follow(w io.Writer, from ...io.Reader) (ran []test, err error) {
	type line struct {
		of   int
		text []byte
		err  error
	}
	lines := make(chan line)
	for i, r := range from {
		go func() {
			in := bufio.NewReader(r)
			for {
				text, err := in.ReadBytes('\n')
				lines <- line{i, text, err}
				if err != nil {
					return
				}
			}
		}()
	}
	// A package can be in two of them, and the end of one says nothing about the other.
	type talk struct {
		of int
		test
	}
	said, took, how := map[talk]*bytes.Buffer{}, map[test]float64{}, map[test]string{}
	skipped, held, unread := []string{}, []error{}, []error{}
	for left := len(from); left > 0; {
		l := <-lines
		var ev struct {
			Action, Package, Test, Output string
			Elapsed                       float64
		}
		if len(l.text) > 0 && json.Unmarshal(l.text, &ev) != nil {
			w.Write(l.text)
		}
		name, _, sub := strings.Cut(ev.Test, "/")
		t := talk{l.of, test{ev.Package, name}}
		switch ev.Action {
		case "build-output":
			fmt.Fprint(w, ev.Output)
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
				skipped = append(skipped, fmt.Sprintf("%s %s: %s", ev.Package, ev.Test, reason(all)))
				if strings.Contains(all, setting) { // also when it said more after that
					held = append(held, fmt.Errorf("%s %s was skipped, because %s is not 1", ev.Package, ev.Test, setting))
				}
			}
			if name != "" && !sub {
				ran, took[t.test], how[t.test] = append(ran, t.test), ev.Elapsed, ev.Action
			}
			if ev.Action == "fail" && !sub {
				for x, text := range said { // of a package: also what had no end
					if x == t || name == "" && x.of == t.of && x.pkg == t.pkg {
						w.Write(text.Bytes())
						delete(said, x)
					}
				}
			} else if !sub {
				delete(said, t)
			}
		}
		if l.err != nil {
			left--
		}
		if l.err != nil && l.err != io.EOF {
			unread = append(unread, l.err)
		}
	}
	slow := slices.Clone(ran)
	slices.SortStableFunc(slow, func(a, b test) int { return cmp.Compare(took[b], took[a]) })
	fmt.Fprintln(w, "::group::What ran, the slowest first")
	for _, t := range slow {
		fmt.Fprintf(w, "%s %7.2fs %v\n", how[t], took[t], t)
	}
	fmt.Fprintln(w, "::endgroup::")
	fmt.Fprintf(w, "skipped: %d, of which for want of %s: %d\n", len(skipped), setting, len(held))
	for _, s := range skipped {
		fmt.Fprintln(w, "  "+s)
	}
	return ran, errors.Join(append(held, unread...)...)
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
