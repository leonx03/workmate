package desk

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// Version is the one release of DeskDive that Workmate works with. Another one
// needs a look at what it does and new numbers here.
const Version = "0.4.2"

// release is an archive and what must be true of it.
type release struct {
	url  string
	size int64
	sum  string // SHA-256
}

var pinned = release{
	url:  "https://github.com/lymvista/DeskDive/releases/download/v" + Version + "/deskdive-x86_64-pc-windows-msvc.zip",
	size: 6525609,
	sum:  "1f327ca41c5c63f5c1246e41d80a4d2813bb3d4949fbf4a8949c67f90bc01003",
}

const (
	fetchTime  = 5 * time.Minute
	maxArchive = 20 << 20
	maxProgram = 40 << 20
	program    = "deskdive.exe"
	alone      = "run" // the folder with the program and nothing else
)

var errOther = errors.New("DeskDive is not the version that Workmate knows, so it does not run. Switch the desktop off and on to fetch it again")

// Fetch gets DeskDive, unless it is there already. Nothing in dir is run.
func Fetch(ctx context.Context, dir string, client *http.Client) error {
	return pinned.fetch(ctx, dir, client)
}

func (r release) archive(dir string) string { return filepath.Join(dir, "deskdive-"+r.sum[:12]+".zip") }

func (r release) fetch(ctx context.Context, dir string, client *http.Client) error {
	if _, err := r.read(dir); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(q)
	if err != nil {
		return fmt.Errorf("DeskDive could not be fetched: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DeskDive could not be fetched: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxArchive+1))
	if err != nil {
		return fmt.Errorf("DeskDive could not be fetched: %w", err)
	}
	if err := r.check(b); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return replace(r.archive(dir), b, 0o600)
}

func (r release) check(b []byte) error {
	sum := sha256.Sum256(b)
	if len(b) > maxArchive || int64(len(b)) != r.size || hex.EncodeToString(sum[:]) != r.sum {
		return errOther
	}
	return nil
}

// read gives the archive, if it is the right one.
func (r release) read(dir string) ([]byte, error) {
	f, err := os.Open(r.archive(dir))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxArchive+1))
	if err != nil {
		return nil, err
	}
	return b, r.check(b)
}

// program unpacks the program and returns where it is. It gets a folder that is
// emptied each time: Windows also takes libraries from beside a program.
func (r release) program(dir string) (string, error) {
	b, err := r.read(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("DeskDive is not on this computer yet. Switch the desktop off and on in Settings")
	} else if err != nil {
		return "", err
	}
	want, err := unpack(b)
	if err != nil {
		return "", err
	}
	in := filepath.Join(dir, alone)
	for try := 0; ; try++ {
		if err = os.RemoveAll(in); err == nil {
			err = os.Mkdir(in, 0o700) // and not one that is there
		}
		if err == nil {
			break
		}
		if try == 10 {
			return "", fmt.Errorf("the folder of DeskDive cannot be emptied: %w", err)
		}
		time.Sleep(100 * time.Millisecond) // Windows can hold the last one for a moment
	}
	path := filepath.Join(in, program)
	return path, os.WriteFile(path, want, 0o700)
}

// unpack takes the program out of the archive, and nothing else.
func unpack(b []byte) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if f.Name != program {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer in.Close()
		out, err := io.ReadAll(io.LimitReader(in, maxProgram+1))
		if err == nil && len(out) > maxProgram {
			err = errors.New("the program in the archive of DeskDive is too large")
		}
		return out, err
	}
	return nil, errors.New("there is no program in the archive of DeskDive")
}

func replace(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Close()); err != nil {
		return err
	}
	return store.Replace(f.Name(), path)
}
