package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
)

// keys are the public keys that may sign a release, each as name:base64, with a comma
// between them. The private ones are with the owner, and never on GitHub. A test build
// gets others: -ldflags "-X github.com/leonx03/workmate/internal/release.keys=..."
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
		if err != nil || len(pub) != ed25519.PublicKeySize || !keyName.MatchString(name) || k[name] != nil {
			return nil, errors.New("the keys in this build are not right")
		}
		k[name] = pub
	}
	return k, nil
}
