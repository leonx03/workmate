// Package packed puts the program that holds agents in the app, and takes it out again.
// The app has it packed, because it has to stay below the limit of its size.
package packed

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

// File is where the packed program lies when the app is built. Git does not know it. An app
// that is built without it works too, and says that it has none.
const File = "cmd/workmate/holder/workmate-holder.exe.zst"

// most is far more than the program is, so that a broken pack cannot fill the memory.
const most = 32 << 20

// least is the memory that opening any pack may take: the smallest need more than they hold.
const least = 64 << 10

// Pack gives the same for the same program, so that others can compare it.
func Pack(program []byte) ([]byte, error) {
	w, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer w.Close()
	return w.EncodeAll(program, nil), nil
}

// Open gives the program that holds agents.
func Open(pack []byte) ([]byte, error) { return OpenTo(pack, most) }

// OpenTo gives what is in a pack, and fails if that is more than so many bytes.
func OpenTo(pack []byte, size int64) ([]byte, error) {
	if size <= 0 {
		return nil, errors.New("a pack is only opened up to a size")
	}
	r, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(max(size, least))))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := r.DecodeAll(pack, nil)
	if err == nil && int64(len(b)) > size {
		err = zstd.ErrDecoderSizeExceeded
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// Build makes the program from the source, of the repository with this root. It is the same
// for the same source, whatever commit that is in and wherever it lies.
func Build(root string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "workmate-holder")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "workmate-holder.exe")
	c := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -H windowsgui", "-o", file, "./cmd/workmate-holder")
	c.Dir = root
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=windows")
	if out, err := c.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the program that holds agents cannot be built: %w\n%s", err, out)
	}
	return os.ReadFile(file)
}

// Check says what is wrong if this app does not carry exactly this program.
func Check(app, program []byte) error {
	pack, err := Pack(program)
	if err != nil {
		return err
	}
	if !bytes.Contains(app, pack) {
		return errors.New("this app has no program that holds agents, or another one than the source gives")
	}
	return nil
}
