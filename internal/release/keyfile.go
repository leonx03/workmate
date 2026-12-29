package release

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

// The private keys are with the owner, each in a file of its own that opens only with
// its password. The program of the owner makes and reads them, and nothing else does.

const (
	mainKey  = "main"
	spareKey = "spare"
	keyForm  = "workmate release key 1"
	maxFile  = 64 << 10
)

// cost is what each try of a password takes.
type cost struct {
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory"` // in KiB
	Threads uint8  `json:"threads"`
}

var usualCost = cost{Time: 4, Memory: 256 << 10, Threads: 4}

// right keeps a damaged file from taking all memory.
func (c cost) right() bool {
	return c.Time >= 1 && c.Time <= 64 && c.Memory >= 8 && c.Memory <= 1<<20 && c.Threads >= 1 && c.Threads <= 16
}

// keyFile is what is on disk. All of it but Sealed can be read without the password, and
// nothing of it can be changed without that being seen when it opens.
type keyFile struct {
	Form   string `json:"form"`
	Name   string `json:"name"`
	Keys   string `json:"keys"` // both public ones, as keys.go has them
	Cost   cost   `json:"argon2id"`
	Salt   []byte `json:"salt"`
	Nonce  []byte `json:"nonce"`
	Sealed []byte `json:"sealed,omitempty"`
}

var (
	errPassword = errors.New("that is not the password of this key")
	errKeyFile  = errors.New("this is not a whole key file of Workmate")
	errInside   = errors.New("that folder is in a repository, and a key never goes in one")
)

// lock gives the cipher of a password, and what is sealed together with the key.
func (f keyFile) lock(password []byte) (cipher.AEAD, []byte, error) {
	f.Sealed = nil
	with, err := json.Marshal(f)
	if err != nil {
		return nil, nil, err
	}
	key := argon2.IDKey(password, f.Salt, f.Cost.Time, f.Cost.Memory, f.Cost.Threads, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	return gcm, with, err
}

func seal(name, keys string, private ed25519.PrivateKey, password []byte, c cost) ([]byte, error) {
	f := keyFile{Form: keyForm, Name: name, Keys: keys, Cost: c, Salt: make([]byte, 16), Nonce: make([]byte, 12)}
	rand.Read(f.Salt) // it never fails: Go ends the program instead
	rand.Read(f.Nonce)
	gcm, with, err := f.lock(password)
	if err != nil {
		return nil, err
	}
	seed := private.Seed()
	defer clear(seed)
	f.Sealed = gcm.Seal(nil, f.Nonce, seed, with)
	b, err := json.MarshalIndent(f, "", "  ")
	return append(b, '\n'), err
}

// readKey gives what can be known without the password.
func readKey(file string) (*keyFile, error) {
	in, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	b, err := io.ReadAll(io.LimitReader(in, maxFile))
	if err != nil {
		return nil, err
	}
	var f keyFile
	if json.Unmarshal(b, &f) != nil || f.Form != keyForm || !f.Cost.right() || len(f.Salt) != 16 || len(f.Nonce) != 12 || len(f.Sealed) != ed25519.SeedSize+16 {
		return nil, errKeyFile
	}
	if k, err := parse(f.Keys); err != nil || k[f.Name] == nil {
		return nil, errKeyFile
	}
	return &f, nil
}

func (f keyFile) open(password []byte) (ed25519.PrivateKey, error) {
	gcm, with, err := f.lock(password)
	if err != nil {
		return nil, err
	}
	seed, err := gcm.Open(nil, f.Nonce, f.Sealed, with)
	if err != nil {
		return nil, errPassword
	}
	defer clear(seed)
	key := ed25519.NewKeyFromSeed(seed)
	k, err := parse(f.Keys)
	if err != nil || !k[f.Name].Equal(key.Public()) {
		return nil, errKeyFile
	}
	return key, nil
}

// inRepository reports whether a folder is in one, also through a link. What it cannot
// look at counts as one.
func inRepository(dir string) bool {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true
	}
	there := func(parts ...string) bool {
		_, err := os.Lstat(filepath.Join(parts...))
		return !errors.Is(err, os.ErrNotExist)
	}
	for _, at := range []string{dir, real} {
		for {
			if there(at, ".git") || there(at, "HEAD") && there(at, "objects") {
				return true
			}
			up := filepath.Dir(at)
			if up == at {
				break
			}
			at = up
		}
	}
	return false
}

// writeKey makes a new file and never replaces one. What fails halfway is taken away.
func writeKey(file string, b []byte) (err error) {
	if inRepository(filepath.Dir(file)) {
		return errInside
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		var got []byte
		if got, err = os.ReadFile(file); err == nil && !bytes.Equal(got, b) {
			err = errors.New("the disk gives back something else than what was written")
		}
	}
	if err != nil {
		os.Remove(file)
	}
	return err
}

// makeKeys makes both keys and their files, and gives the line for keys.go. The main one
// is written last: as long as that is not there, nothing was made.
func makeKeys(mainFile, spareFile string, mainWord, spareWord []byte, c cost) (line string, err error) {
	names, files, words := []string{mainKey, spareKey}, []string{mainFile, spareFile}, [][]byte{mainWord, spareWord}
	private := make([]ed25519.PrivateKey, len(names))
	for i, name := range names {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return "", err
		}
		defer clear(key)
		private[i] = key
		if i > 0 {
			line += ","
		}
		line += name + ":" + base64.StdEncoding.EncodeToString(pub)
	}
	sealed := make([][]byte, len(names))
	for i, name := range names {
		if sealed[i], err = seal(name, line, private[i], words[i], c); err != nil {
			return "", err
		}
	}
	if err := writeKey(spareFile, sealed[1]); err != nil {
		return "", fmt.Errorf("the spare key: %w", err)
	}
	if err = writeKey(mainFile, sealed[0]); err == nil {
		err = opens(files, words, private)
		if err != nil {
			os.Remove(mainFile)
		}
	}
	if err != nil {
		os.Remove(spareFile) // made just now, and of no use without the other
		return "", fmt.Errorf("the key: %w", err)
	}
	return line, nil
}

// opens looks whether each file gives its key back, before anybody counts on it.
func opens(files []string, words [][]byte, private []ed25519.PrivateKey) error {
	for i, file := range files {
		f, err := readKey(file)
		if err != nil {
			return err
		}
		key, err := f.open(words[i])
		if err != nil {
			return err
		}
		if !key.Equal(private[i]) {
			return errKeyFile
		}
		clear(key)
	}
	return nil
}
