//go:build check

package app

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/leonx03/workmate/internal/release"
)

// TakeKeeper lets this program take another keeper than the one of a release, from an address
// on this computer: for TestKeyChange in the folder check. It stands in a file with the tag of
// those checks, and no app is built with that one: see TestTheMadeUpPartIsInNoKeeper. As with
// a real one it is only started if it is the file with these numbers.
func TakeKeeper(t interface{ Cleanup(func()) }, program, pack []byte, at string) {
	of := func(b []byte) release.Content {
		sum := sha256.Sum256(b)
		return release.Content{Size: int64(len(b)), Sum: hex.EncodeToString(sum[:])}
	}
	was := keeperNow
	keeperNow = keeperRelease{version: "2000.01.01", pack: of(pack), program: of(program), at: at}
	t.Cleanup(func() { keeperNow = was })
}
