package main

import (
	"bufio"
	"cmp"
	_ "embed"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// times are the seconds that tests took at GitHub. It has only those of a second or more.
//
//go:embed times.txt
var times string

const (
	timesFile = "check/part/times.txt"
	module    = "github.com/leonx03/workmate/"
	// short is what a test counts for that is not in times: most take less, and one that is new can take more.
	short = 0.2
	// full is when a round has enough. It is short, so that what hangs is noticed soon.
	full = 60.0
	most = 15 * time.Minute
)

// splits are the packages of which several rounds may run beside each other, each in a program
// of its own. Their tests share nothing on a computer: each has folders, a home and a free port of
// its own. What they do share is the settings of the package, so they do not run beside each other in
// one program. Nobody looked at the others in this way, so each of those is one round.
var splits = []string{module + "internal/app", module + "internal/server"}

type seconds map[test]float64

func (s seconds) one(t test) float64 {
	if d, ok := s[t]; ok {
		return d
	}
	return short
}

func (s seconds) of(all []test) (sum float64) {
	for _, t := range all {
		sum += s.one(t)
	}
	return sum
}

// readTimes reads a line for each test: the seconds on Linux, those on Windows, its package and its
// name. A test that is not there any more does no harm.
func readTimes(text, system string) (seconds, error) {
	s := seconds{}
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "#" {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("%s: not four words: %s", timesFile, line)
		}
		column := 0
		if system == "windows" {
			column = 1
		}
		d, err := strconv.ParseFloat(f[column], 64)
		if err != nil || d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			return nil, fmt.Errorf("%s: no time: %s", timesFile, line)
		}
		s[test{module + f[2], f[3]}] = max(d, short)
	}
	return s, nil
}

// deal deals tests out over n hands: the slowest first, and each to the hand that has the least
// until then. It only depends on what it gets, and not on the order of that.
func deal(all []test, took seconds, n int) [][]test {
	all = slices.Clone(all)
	slices.SortFunc(all, func(a, b test) int {
		return cmp.Or(cmp.Compare(took.one(b), took.one(a)), cmp.Compare(a.String(), b.String()))
	})
	hands, has := make([][]test, n), make([]float64, n)
	for i, t := range all {
		if i > 0 && t == all[i-1] { // also in the _test package, and -run counts for both
			continue
		}
		least := slices.Index(has, slices.Min(has))
		hands[least] = append(hands[least], t)
		has[least] += took.one(t)
	}
	return hands
}

// pick gives the tests of one part.
func pick(all []test, took seconds, part, of int) (mine []test) {
	in := map[test]bool{}
	for _, t := range deal(all, took, of)[part-1] {
		in[t] = true
	}
	for _, t := range all {
		if in[t] {
			mine = append(mine, t)
		}
	}
	return mine
}

// round is a number of tests of one package that run in one program, one after another.
type round struct {
	pkg   string
	tests []test
	takes float64
}

// rounds makes rounds of the tests of a part, the longest first, so that none of those is
// still at work when all others are done.
func rounds(mine []test, took seconds) (all []round) {
	by := map[string][]test{}
	for _, t := range mine {
		by[t.pkg] = append(by[t.pkg], t)
	}
	for _, pkg := range slices.Sorted(maps.Keys(by)) {
		n := 1
		if slices.Contains(splits, pkg) {
			n = max(1, int(math.Ceil(took.of(by[pkg])/full)))
		}
		for _, tests := range deal(by[pkg], took, n) {
			if len(tests) > 0 {
				all = append(all, round{pkg, tests, took.of(tests)})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b round) int { return cmp.Compare(b.takes, a.takes) })
	return all
}

// limit is when a round hangs. A slow computer makes all of it slower, so it gets a few times what it
// took before, and a few minutes for a new test that is slow. It is never
// more than most: GitHub ends the job after 30 minutes, and before that the program has to say what
// hangs and where.
func (r round) limit() time.Duration {
	return min(most, 5*time.Minute+time.Duration(3*r.takes*float64(time.Second)).Round(time.Second))
}

var (
	ofJob  = regexp.MustCompile(`^(linux|windows)-test \(\d+\)\t`)
	ofTest = regexp.MustCompile(`(?:pass|skip) +([\d.]+)s ` + regexp.QuoteMeta(module) + `(\S+) (\S+)\s*$`)
)

// measured makes times from the log of a run. If a test is there more than once, the longest time counts.
func measured(log io.Reader, w io.Writer) error {
	all := map[string]*[2]float64{}
	var has [2]bool
	in := bufio.NewReader(log)
	for {
		line, err := in.ReadString('\n')
		job, t := ofJob.FindStringSubmatch(line), ofTest.FindStringSubmatch(line)
		if job != nil && t != nil {
			i := map[string]int{"linux": 0, "windows": 1}[job[1]]
			d, err := strconv.ParseFloat(t[1], 64)
			if err != nil {
				return err
			}
			name := t[2] + " " + t[3]
			if all[name] == nil {
				all[name] = &[2]float64{}
			}
			all[name][i], has[i] = max(all[name][i], d), true
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if !has[0] || !has[1] {
		return fmt.Errorf("the log has no times of Linux or none of Windows")
	}
	fmt.Fprint(w, "# Seconds that a test took at GitHub: on Linux, on Windows. Only to deal the tests out evenly, so it\n# may be out of date. check/part/main.go says how to measure again.\n")
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if d := all[name]; max(d[0], d[1]) >= 1 {
			fmt.Fprintf(w, "%.1f %.1f %s\n", d[0], d[1], name)
		}
	}
	return nil
}
