package admin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Mark says in an app which helper belongs to it: MarkOf that program. check/build.sh
// builds the helper first and gives this to the app, so an own build has it as well as a
// release: -ldflags "-X github.com/leonx03/workmate/internal/admin.Mark=...". A build
// without it works too, but sets no helper up.
var Mark string

const (
	markIs = "workmate-admin-sha256:"
	most   = 32 << 20 // far more than the helper may be, see check/build.sh
)

var (
	ErrNoMark  = errors.New("this build of Workmate does not say which workmate-admin.exe belongs to it, so it cannot set up Admin. A release can, and so can a build of check/build.sh")
	ErrNoMatch = errors.New("the workmate-admin.exe in the folder of Workmate does not belong to this version, so it was not started. Put the one there that came with this version")
)

var marked = regexp.MustCompile(markIs + "[0-9a-f]{64}")

// MarkOf is the mark of a helper.
func MarkOf(helper []byte) string {
	sum := sha256.Sum256(helper)
	return markIs + hex.EncodeToString(sum[:])
}

// Marked gives the hash of the helper that an app names, from the bytes of that app.
func Marked(app []byte) (sum string, err error) {
	for _, m := range marked.FindAll(app, -1) {
		one := strings.TrimPrefix(string(m), markIs)
		if sum != "" && sum != one {
			return "", errors.New("the app names more than one workmate-admin.exe")
		}
		sum = one
	}
	if sum == "" {
		return "", ErrNoMark
	}
	return sum, nil
}

// matching reads a helper once, and gives it only if it has this mark. What it gives is
// used from memory, so what happens to the file after this does not count.
func matching(file, mark string) ([]byte, error) {
	if !marked.MatchString(mark) {
		return nil, ErrNoMark
	}
	b, err := readMost(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("workmate-admin.exe is not in the folder of Workmate. Put it there; it comes with each version")
	} else if err != nil {
		return nil, fmt.Errorf("workmate-admin.exe cannot be read: %w", err)
	}
	if MarkOf(b) != mark {
		return nil, ErrNoMatch
	}
	return b, nil
}

func readMost(file string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil {
		return nil, err
	} else if !i.Mode().IsRegular() {
		return nil, errors.New("it is not a file")
	}
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && len(b) > most {
		err = errors.New("it is too large")
	}
	return b, err
}
