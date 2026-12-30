package agent

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

func (h *Host) command(ctx context.Context, a Account, args ...string) (*exec.Cmd, error) {
	path, err := h.program(a.Kind)
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, path, args...)
	c.Env = h.env(a)
	c.WaitDelay = time.Second
	ownGroup(c)
	return c, nil
}

// SignIn lets the agent open its own sign-in page in the browser, and waits
// until that is done. Workmate does not see the sign-in itself.
func (h *Host) SignIn(ctx context.Context, a Account) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	args := []string{"auth", "login"}
	if a.Kind == wire.OpenAI {
		args = []string{"login"}
	}
	c, err := h.command(ctx, a, args...)
	if err != nil {
		return err
	}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("the sign-in did not finish: %s", cut(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// Look asks how an account is doing, and which models it has. It costs no
// tokens. The agent itself asks its provider, so Workmate never handles the
// sign-in.
func (h *Host) Look(ctx context.Context, a Account) (wire.Account, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out wire.Account
	var err error
	switch a.Kind {
	case wire.OpenAI:
		err = h.lookCodex(ctx, a, &out)
	case wire.Own:
		if _, err = h.program(a.Kind); err == nil {
			_, out.Models, err = ownModels(ctx, a)
			out.SignedIn = err == nil
		}
	default:
		err = h.lookClaude(ctx, a, &out)
	}
	if err == nil {
		out.Checked = time.Now().UnixMilli()
	}
	return out, err
}

// ask starts an agent, sends it lines and gives every line that comes back to
// take, until that has what it needs. What the agent started by then ends with it: Codex
// gets its plugins with git, and that would go on for a while in the home of the account.
func (h *Host) ask(ctx context.Context, a Account, args []string, lines []any, take func([]byte) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	c, err := h.command(ctx, a, args...)
	if err != nil {
		cancel()
		return err
	}
	g := newGroup(c, h.Mark)
	c.Cancel = func() error { g.kill(); return nil } // all of it, or the rest keeps the output open
	in, err := c.StdinPipe()
	if err == nil {
		var out io.ReadCloser
		if out, err = c.StdoutPipe(); err == nil {
			if err = c.Start(); err == nil {
				g.started()
				defer func() { g.kill(); c.Wait(); cancel() }()
				enc := json.NewEncoder(in)
				for _, l := range lines {
					if err := enc.Encode(l); err != nil {
						return err
					}
				}
				sc := bufio.NewScanner(out)
				sc.Buffer(nil, 4<<20)
				for sc.Scan() {
					if take(sc.Bytes()) {
						return nil
					}
				}
				return errors.New("the agent did not tell how this account is doing")
			}
		}
	}
	cancel()
	return err
}

func (h *Host) lookClaude(ctx context.Context, a Account, out *wire.Account) error {
	status, err := h.command(ctx, a, "auth", "status")
	if err != nil {
		return err
	}
	if status.Run() != nil {
		return ctx.Err() // not signed in
	}
	out.SignedIn = true
	ask := func(what string) any {
		return map[string]any{"type": "control_request", "request_id": what, "request": map[string]any{"subtype": what, "skip_behaviors": true}}
	}
	left := 2
	return h.ask(ctx, a, claudeArgs(Job{}), []any{ask("initialize"), ask("get_usage")}, func(line []byte) bool {
		if readClaude(line, out) {
			left--
		}
		return left == 0
	})
}

func readClaude(line []byte, out *wire.Account) bool {
	var m struct {
		Type     string `json:"type"`
		Response struct {
			ID       string `json:"request_id"`
			Response struct {
				Plan   string                     `json:"subscription_type"`
				Limits map[string]json.RawMessage `json:"rate_limits"`
				Models []struct {
					ID      string   `json:"value"`
					Name    string   `json:"displayName"`
					Real    string   `json:"resolvedModel"`
					Efforts []string `json:"supportedEffortLevels"`
				} `json:"models"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "control_response" {
		return false
	}
	r := m.Response.Response
	if m.Response.ID == "initialize" {
		var real []string
		usual := ""
		for _, x := range r.Models {
			if x.ID == "default" { // which model that is may change
				usual = x.Real
			} else {
				out.Models = append(out.Models, wire.Model{ID: x.ID, Name: modelName(x.Name, x.Real), Real: x.Real, Efforts: x.Efforts})
				if x.Real == "" {
					x.Real = x.ID
				}
				real = append(real, x.Real)
			}
		}
		out.Models = withOlder(out.Models, real)
		if slices.ContainsFunc(out.Models, func(m wire.Model) bool { return usual != "" && cmp.Or(m.Real, m.ID) == usual }) {
			out.Usual = usual // the rights know it by that name
		}
		return true
	}
	// This part of Claude Code may change, so take what looks like a limit and
	// leave the rest.
	out.Plan = r.Plan
	for name, raw := range r.Limits {
		var l struct {
			Used   *float64 `json:"utilization"`
			Resets string   `json:"resets_at"`
		}
		if json.Unmarshal(raw, &l) == nil && l.Used != nil {
			out.Limits = append(out.Limits, wire.Limit{Name: name, Used: *l.Used, Resets: l.Resets})
		}
	}
	inorder.Sort(out.Limits, func(a, b wire.Limit) int { return strings.Compare(a.Name, b.Name) })
	return true
}

// modelName adds the version: "Opus" of claude-opus-5-6 is Opus 5.6.
func modelName(name, real string) string {
	if family, v := version(real); len(v) > 0 && strings.HasSuffix(family, "-"+strings.ToLower(name)) {
		return name + " " + dotted(v)
	}
	return name
}

func (h *Host) lookCodex(ctx context.Context, a Account, out *wire.Account) error {
	left := 3
	return h.ask(ctx, a, []string{"app-server"}, []any{
		map[string]any{"id": 1, "method": "initialize", "params": hello}, map[string]any{"method": "initialized"},
		map[string]any{"id": "account", "method": "account/read", "params": map[string]any{}},
		map[string]any{"id": "models", "method": "model/list", "params": map[string]any{}},
		map[string]any{"id": "limits", "method": "account/rateLimits/read"},
	}, func(line []byte) bool {
		if readCodex(line, out) {
			left--
		}
		return left == 0
	})
}

func readCodex(line []byte, out *wire.Account) bool {
	type window struct {
		Used    float64 `json:"usedPercent"`
		Minutes int64   `json:"windowDurationMins"`
		Resets  int64   `json:"resetsAt"`
	}
	var m struct {
		ID     any `json:"id"`
		Result struct {
			Account *struct {
				Plan string `json:"planType"`
			} `json:"account"`
			NeedsAccount bool `json:"requiresOpenaiAuth"`
			Data         []struct {
				ID      string `json:"model"`
				Name    string `json:"displayName"`
				Hidden  bool   `json:"hidden"`
				Usual   bool   `json:"isDefault"`
				Next    string `json:"upgrade"` // the model that replaces it
				Efforts []struct {
					ID string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
				Effort string   `json:"defaultReasoningEffort"`
				Takes  []string `json:"inputModalities"` // nothing from an older Codex
			} `json:"data"`
			Limits struct {
				First  *window `json:"primary"`
				Second *window `json:"secondary"`
			} `json:"rateLimits"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &m) != nil {
		return false
	}
	switch m.ID {
	case "account":
		out.SignedIn = m.Result.Account != nil || !m.Result.NeedsAccount
		if m.Result.Account != nil {
			out.Plan = m.Result.Account.Plan
		}
	case "models":
		var real []string
		for _, x := range m.Result.Data {
			if x.Hidden {
				continue
			}
			m := wire.Model{ID: x.ID, Name: x.Name, Effort: x.Effort, Older: x.Next != "", Images: seesImages(x.Takes, "image")}
			for _, e := range x.Efforts {
				m.Efforts = append(m.Efforts, e.ID)
			}
			out.Models, real = append(out.Models, m), append(real, x.ID)
			if x.Usual {
				out.Usual = x.ID
			}
		}
		markOlder(out.Models, real)
	case "limits":
		for _, w := range []*window{m.Result.Limits.First, m.Result.Limits.Second} {
			if w == nil {
				continue
			}
			l := wire.Limit{Name: map[int64]string{300: "five_hour", 10080: "seven_day"}[w.Minutes], Used: w.Used}
			if l.Name == "" {
				l.Name = fmt.Sprintf("%d hours", w.Minutes/60)
			}
			if w.Resets > 0 {
				l.Resets = time.Unix(w.Resets, 0).UTC().Format(time.RFC3339)
			}
			out.Limits = append(out.Limits, l)
		}
	default:
		return false
	}
	return true
}

// seesImages looks for a word in the list of what a model can do.
func seesImages(list []string, word string) string {
	switch {
	case len(list) == 0:
		return ""
	case slices.Contains(list, word):
		return wire.Yes
	}
	return wire.No
}

// ownModels asks a server with own models what it has. The first number per
// model is how much text it can hold, if the server says so.
func ownModels(ctx context.Context, a Account) (map[string]int, []wire.Model, error) {
	r, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(a.URL, "/")+"/v1/models", nil)
	if err != nil {
		return nil, nil, err
	}
	if a.Key != "" {
		r.Header.Set("Authorization", "Bearer "+a.Key)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, nil, errors.New("this server does not answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("this server answers with %s", resp.Status)
	}
	var m struct {
		Data []struct {
			ID   string `json:"id"`
			Size int    `json:"max_model_len"` // vLLM
			Meta struct {
				Size int `json:"n_ctx"` // llama.cpp
			} `json:"meta"`
		} `json:"data"`
		More []struct { // llama.cpp
			Name string   `json:"name"`
			Can  []string `json:"capabilities"`
		} `json:"models"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&m) != nil || len(m.Data) == 0 {
		return nil, nil, errors.New("this server has no models")
	}
	sizes, out := map[string]int{}, []wire.Model{}
	for _, x := range m.Data {
		sizes[x.ID] = max(x.Size, x.Meta.Size)
		own := wire.Model{ID: x.ID, Name: x.ID, Size: sizes[x.ID]}
		for _, y := range m.More {
			if y.Name == x.ID {
				own.Images = seesImages(y.Can, "multimodal")
			}
		}
		out = append(out, own)
	}
	return sizes, out, nil
}

// ownModel makes Claude Code use one model for everything it does, within
// what that model can hold. If the server does not say how much that is, a
// person may have. It returns 0 if nobody knows.
func ownModel(a Account, model string, size int) ([]string, int) {
	env := []string{"ANTHROPIC_DEFAULT_OPUS_MODEL=" + model, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + model,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model, "CLAUDE_CODE_SUBAGENT_MODEL=" + model}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if sizes, _, _ := ownModels(ctx, a); sizes[model] > 0 {
		size = sizes[model]
	}
	if size > 0 {
		// Claude Code keeps the room for one answer free, so in a small model
		// a long answer would cost much of the conversation.
		env = append(env, fmt.Sprintf("CLAUDE_CODE_MAX_CONTEXT_TOKENS=%d", size),
			fmt.Sprintf("CLAUDE_CODE_MAX_OUTPUT_TOKENS=%d", min(32000, size/8)))
	}
	return env, size
}
