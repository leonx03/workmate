package ready

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Begin starts the program that does it, for a person who pressed a button. That
// one goes on without whoever started it, also once the app is closed for it. It looks
// anew whether a session started it, so this is no way around that. Begin returns once
// the program said that it goes on, or why not. Running is the name of the release that
// this app is, or nothing: its file does not say that.
func (x Offer) Begin(dir, running string) error {
	args := []string{"-go", x.ID, "-settings", dir, "-apart"}
	if x.List != nil {
		// Nobody can change the program between the look at its hash and its start.
		var free func()
		if err := patient(func() (err error) { free, err = hold(x.Program.Path); return err }); err != nil {
			return err
		}
		defer free()
		if running != "" { // the program of an own build can be too old to know this
			args = append(args, "-running", running)
		}
	}
	if err := Same(x.Program); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, x.Program.Path, args...)
	c.Dir, c.WaitDelay = filepath.Dir(x.Program.Path), 5*time.Second
	quiet(c)
	out, err := c.Output()
	if err == nil {
		return nil
	}
	if why := strings.TrimSpace(string(out)); why != "" {
		return errors.New(why)
	}
	return fmt.Errorf("the program that updates did not begin: %w", err)
}

// Run starts this program with these words, waits until it ends and gives what it said.
// Nobody can change it between the look at its hash and its start, as far as the system
// lets that be kept. The app uses it for the program of a release that it proved.
func (f File) Run(ctx context.Context, args ...string) (string, error) {
	var free func()
	if err := patient(func() (err error) { free, err = hold(f.Path); return err }); err != nil {
		return "", err
	}
	defer free()
	if err := Same(f); err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, f.Path, args...)
	c.Dir, c.WaitDelay = filepath.Dir(f.Path), 5*time.Second
	quiet(c)
	out, err := c.Output()
	return strings.TrimSpace(string(out)), err
}
