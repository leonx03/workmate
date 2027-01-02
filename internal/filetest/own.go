package filetest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Own runs the tests of a package with a folder for temporary files of their own, takes
// that away afterwards, and gives the exit code. It is not 0 if a test left its folder
// behind, or if something still holds a file in it. What an earlier run left behind never counts;
// see Folder.
//
// Go fails a test whose folder cannot go. It does not see that a program which the test
// started, and did not end, makes the folder once more after that.
func Own(run func() int) int {
	sweep(os.TempDir(), time.Now())
	dir, release, err := fresh(os.TempDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} { // of Unix, and of Windows
		was, is := os.LookupEnv(name)
		os.Setenv(name, dir)
		defer func() {
			if os.Unsetenv(name); is {
				os.Setenv(name, was)
			}
		}()
	}
	code := run()
	release()
	for _, problem := range left(dir, patience) {
		fmt.Fprintln(os.Stderr, "FAIL:", problem)
		code = max(code, 1)
	}
	return code
}

// left takes the folder of all tests away, and tells what is wrong with what was still there.
func left(dir string, wait time.Duration) (problems []string) {
	tests, _ := filepath.Glob(filepath.Join(dir, "Test*")) // the names that t.TempDir gives
	for _, x := range tests {
		var size int64
		filepath.WalkDir(x, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if i, err := d.Info(); err == nil {
					size += i.Size()
				}
			}
			return nil
		})
		problems = append(problems, fmt.Sprintf("a test left its folder behind, with %d MB: %s. Something that it started still ran after its end", size>>20, filepath.Base(x)))
	}
	err := remove(dir)
	for end := time.Now().Add(wait); err != nil && time.Now().Before(end); err = remove(dir) {
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		problems = append(problems, "the folder of the tests cannot go: "+err.Error())
	}
	return problems
}
