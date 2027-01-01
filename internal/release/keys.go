package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// Workflow is the name of the key with which .github/workflows/release.yml signs. Its private
// half is only a secret of the environment release at GitHub, see cmd/workmate-release-key.
const Workflow = "github"

// keys are the public keys that may sign a release, each as name:base64, with a comma
// between them. The private ones are never in the repository. A test build gets others:
// -ldflags "-X github.com/leonx03/workmate/internal/release.keys=..."
//
// There is none yet, so every release is refused with ErrNoKey.
var keys = ""

// Keys are public keys by their name.
type Keys map[string]ed25519.PublicKey

// ErrNoKey is a build that cannot prove a release.
var ErrNoKey = errors.New("this build has no key to prove a release with")

// Trusted are the keys of this build.
func Trusted() (Keys, error) { return parse(keys) }

var keyName = regexp.MustCompile(`^[0-9a-z-]{1,20}$`)

func parse(list string) (Keys, error) {
	if list == "" {
		return nil, ErrNoKey
	}
	k := Keys{}
	for _, one := range strings.Split(list, ",") {
		name, text, _ := strings.Cut(one, ":")
		pub, err := base64.StdEncoding.DecodeString(text)
		if err != nil || len(pub) != ed25519.PublicKeySize || weak(pub) || !keyName.MatchString(name) || k[name] != nil {
			return nil, errors.New("the keys in this build are not right")
		}
		k[name] = pub
	}
	return k, nil
}

// small are the points of small order, without the bit for their sign. With one of those
// as the public key, anybody can make a signature that counts. 32 zero bytes are one.
var small = [...]string{
	"0000000000000000000000000000000000000000000000000000000000000000",
	"0100000000000000000000000000000000000000000000000000000000000000",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	// The first two once more, in another way to write them.
	"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
}

func weak(pub []byte) bool {
	b := bytes.Clone(pub)
	b[len(b)-1] &= 0x7f
	return slices.Contains(small[:], hex.EncodeToString(b))
}
