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
// the program said that it goes on, or why not.
func (x Offer) Begin(dir string) error {
	if err := Same(x.Program); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, x.Program.Path, "-go", x.ID, "-settings", dir, "-apart")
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
