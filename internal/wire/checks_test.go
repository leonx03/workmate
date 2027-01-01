package wire

import "testing"

func TestWhenChecksEnded(t *testing.T) {
	runs := func(states ...string) (list []Check) {
		for _, x := range states {
			list = append(list, Check{Name: "a", State: x})
		}
		return list
	}
	for what, x := range map[string]struct {
		pr   PR
		want string // or nothing if they did not
	}{
		"all passed":                  {PR{Checks: ChecksPassed, Runs: runs(ChecksPassed, ChecksPassed)}, ChecksPassed},
		"one was skipped":             {PR{Checks: ChecksPassed, Runs: runs(ChecksPassed, ChecksSkipped)}, ChecksPassed},
		"no name did fit":             {PR{Checks: ChecksPassed, More: 2}, ChecksPassed},
		"all were skipped":            {PR{Checks: ChecksPassed, Runs: runs(ChecksSkipped)}, ""},
		"one still runs":              {PR{Checks: ChecksPassed, Runs: runs(ChecksRunning, ChecksPassed)}, ""},
		"one still waits":             {PR{Checks: ChecksPassed, Runs: runs(ChecksWaiting, ChecksPassed)}, ""},
		"it is not known what ran":    {PR{Checks: ChecksPassed}, ""},
		"they run":                    {PR{Checks: ChecksRunning, Runs: runs(ChecksRunning)}, ""},
		"no checks":                   {PR{}, ""},
		"one failed":                  {PR{Checks: ChecksFailed, Runs: runs(ChecksFailed, ChecksPassed)}, ChecksFailed},
		"one failed and another runs": {PR{Checks: ChecksFailed, Runs: runs(ChecksFailed, ChecksRunning)}, ChecksFailed},
		"it is merged":                {PR{State: Merged, Checks: ChecksPassed, Runs: runs(ChecksPassed)}, ""},
		"it is closed":                {PR{State: Closed, Checks: ChecksFailed, Runs: runs(ChecksFailed)}, ""},
	} {
		x.pr.Repo, x.pr.Number, x.pr.Commit = "a/b", 1, "c1"
		got, is := x.pr.Checked()
		if is != (x.want != "") || is && got != (Checked{"a/b", 1, "c1", x.want}) {
			t.Errorf("%s: %+v %v", what, got, is)
		}
	}
	if _, is := (PR{Checks: ChecksFailed}).Checked(); is {
		t.Error("an older app does not say of which commit it is")
	}
}
