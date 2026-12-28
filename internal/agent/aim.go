package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Spot is where a model points in a picture.
type Spot struct{ X, Y float64 }

// Outcome is what a test found of how an own model points.
type Outcome struct {
	Model string `json:"model"` // its full name
	Way   string `json:"way"`   // Scale or Pixels; empty if it aims badly in both
	Hits  int    `json:"hits"`  // buttons that it hit, in the best way
	Of    int    `json:"of"`
	Off   int    `json:"off"` // the furthest hit from the middle of its button, in pixels of the screen
	At    int64  `json:"at"`
}

// Ways in which a model points in a picture.
const (
	Scale  = "scale"  // from 0 to 1000, both ways
	Pixels = "pixels" // of the picture
)

// Aim asks an own model to point at the middle of buttons in a picture, all in
// one question, and gives the places in that order. How tells the model in what
// it points. It uses the API that Claude Code uses for own models too.
func Aim(ctx context.Context, a Account, model string, jpeg []byte, names []string, how string) ([]Spot, error) {
	number := map[string]any{"type": "number"}
	body, err := json.Marshal(map[string]any{
		"model": model, "max_tokens": 4000,
		"tools": []any{map[string]any{"name": "use_desktop", "description": "Uses the mouse. " + how,
			"input_schema": map[string]any{"type": "object", "required": []string{"steps"}, "properties": map[string]any{
				"steps": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"do", "x", "y"}, "properties": map[string]any{
					"do": map[string]any{"type": "string", "enum": []string{"click"}}, "x": number, "y": number}}}}}}},
		"tool_choice": map[string]any{"type": "tool", "name": "use_desktop"},
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(jpeg)}},
			map[string]any{"type": "text", "text": how + " In one call, click the middle of these buttons in this order: " + strings.Join(names, ", ") + "."}}}},
	})
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(a.URL, "/")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("the address of this server is not right")
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("anthropic-version", "2023-06-01")
	if a.Key != "" {
		r.Header.Set("Authorization", "Bearer "+a.Key)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, ErrNoAnswer
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%w: it says %s", ErrNoAnswer, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, ErrNoAnswer
	}
	var m struct {
		Content []struct {
			Type  string
			Input json.RawMessage
		}
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil, errNoPlaces
	}
	for _, c := range m.Content {
		if c.Type != "tool_use" {
			continue
		}
		var q struct {
			Steps []struct{ X, Y *float64 }
		}
		if json.Unmarshal(c.Input, &q) != nil || len(q.Steps) != len(names) {
			return nil, errNoPlaces
		}
		out := make([]Spot, len(names))
		for i, s := range q.Steps {
			if s.X == nil || s.Y == nil {
				return nil, errNoPlaces
			}
			out[i] = Spot{*s.X, *s.Y}
		}
		return out, nil
	}
	return nil, errNoPlaces
}

// ErrNoAnswer says that the server was not there or refused, so that nothing is
// known about the model. Any other error of Aim is about the model.
var ErrNoAnswer = errors.New("the server of this model did not answer")

var errNoPlaces = errors.New("this model did not say where the buttons are")
