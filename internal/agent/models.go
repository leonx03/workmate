package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// olderClaude are the earlier models that Claude Code still runs but does not
// list. The newest ones are never here: those come from Claude Code itself.
// From platform.claude.com/docs/en/about-claude/model-deprecations.
var olderClaude = []string{"claude-opus-5-5", "claude-opus-5", "claude-opus-4-8", "claude-opus-4-7", "claude-opus-4-6",
	"claude-fable-5-1", "claude-fable-5", "claude-sonnet-5-5", "claude-sonnet-5", "claude-sonnet-4-6", "claude-haiku-4-5"}

// withOlder adds those to what Claude Code lists. The names in real are the
// full ones of the models in list.
func withOlder(list []wire.Model, real []string) []wire.Model {
	for _, id := range olderClaude {
		family, v := version(id)
		if slices.ContainsFunc(real, func(r string) bool { f, w := version(r); return f == family && slices.Equal(v, w) }) {
			continue
		}
		_, name, _ := strings.Cut(family, "-")
		m := wire.Model{ID: id, Name: strings.ToUpper(name[:1]) + name[1:] + " " + dotted(v)}
		switch {
		case id == "claude-haiku-4-5": // does not know effort
		case strings.HasSuffix(id, "-4-6"):
			m.Efforts = []string{"low", "medium", "high", "max"}
		default:
			m.Efforts = []string{"low", "medium", "high", "xhigh", "max"}
		}
		list, real = append(list, m), append(real, id)
	}
	markOlder(list, real)
	return list
}

func dotted(v []int) string { return strings.Trim(strings.ReplaceAll(fmt.Sprint(v), " ", "."), "[]") }

// version splits the full name of a model: claude-opus-5-6 is version 5.6 of
// claude-opus, and gpt-6.3-astra is version 6.3 of gpt-astra.
func version(id string) (family string, v []int) {
	id, _, _ = strings.Cut(id, "[") // a variant, such as [1m]
	var words []string
	for _, w := range strings.FieldsFunc(id, func(r rune) bool { return r == '-' || r == '.' }) {
		if n, err := strconv.Atoi(w); err != nil {
			words = append(words, w)
		} else if len(w) < 6 { // longer is a date
			v = append(v, n)
		}
	}
	return strings.Join(words, "-"), v
}

// markOlder leaves the newest model of each family and marks the others.
func markOlder(list []wire.Model, real []string) {
	newest := map[string]int{}
	for i, id := range real {
		if list[i].Older {
			continue
		}
		family, v := version(id)
		if j, ok := newest[family]; ok {
			if _, best := version(real[j]); slices.Compare(v, best) <= 0 {
				list[i].Older = true
				continue
			}
			list[j].Older = true
		}
		newest[family] = i
	}
}

// updateTime is how long an update may take.
const updateTime = 15 * time.Minute

// Update brings the agent of an account up to date, with its own command. New
// models often need that. Whoever switched updates off, as Claude Code
// describes it, gets none.
func (h *Host) Update(ctx context.Context, a Account) error {
	for _, e := range append(os.Environ(), h.Env...) {
		name, v, _ := strings.Cut(e, "=")
		if (name == "DISABLE_AUTOUPDATER" || name == "DISABLE_UPDATES") && v != "" && v != "0" {
			return nil
		}
	}
	if a.Kind == wire.Own { // it is Claude Code too, and the update is not on that server
		a = Account{Kind: wire.Claude}
	}
	// An update that is stopped halfway leaves an agent that no longer starts,
	// and so cannot repair itself either. So nothing here stops it: if Workmate
	// closes, it goes on. That is also why it writes to a file and not to us.
	c, err := h.command(context.WithoutCancel(ctx), a, "update")
	if err != nil {
		return err
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	os.MkdirAll(dir, 0o700)
	name := filepath.Join(dir, "workmate-update-"+a.Kind+".log")
	if i, err := os.Stat(name); err == nil && time.Since(i.ModTime()) > updateTime {
		os.Remove(name)
	}
	log, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil // one goes on from before Workmate started again
	}
	if err != nil {
		return err
	}
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		log.Close()
		os.Remove(name)
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := c.Wait()
		if err != nil {
			out, _ := os.ReadFile(name)
			err = errors.New(cut(strings.TrimSpace(string(out)+"\n"+err.Error()), 300))
		}
		log.Close()
		os.Remove(name)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	case <-time.After(updateTime):
		return errors.New("the update takes very long")
	}
}
