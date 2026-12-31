package toolbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Action is one thing that a tool can do, as the service describes it.
type Action struct {
	Name  string          `json:"name"`
	Title string          `json:"title,omitempty"`
	Text  string          `json:"text,omitempty"`
	Input json.RawMessage `json:"input"` // a JSON schema
	Reads bool            `json:"reads,omitempty"`
	Sum   string          `json:"sum"` // of all that the service says of it
}

func actionOf(x *mcp.Tool) (a Action, ok bool) {
	schema, _ := x.InputSchema.(map[string]any)
	if schema == nil {
		schema = map[string]any{}
	}
	if schema["type"] == nil {
		schema["type"] = "object"
	}
	if x.Name == "" || len(x.Name) > 200 || schema["type"] != "object" {
		return a, false
	}
	a = Action{Name: x.Name, Title: x.Title, Text: x.Description}
	if a.Input, ok = marshal(schema); !ok {
		return a, false
	}
	if m := x.Annotations; m != nil {
		a.Reads = m.ReadOnlyHint
		if a.Title == "" {
			a.Title = m.Title
		}
	}
	all, ok := marshal([]any{x.Name, x.Title, x.Description, schema, x.Annotations})
	sum := sha256.Sum256(all)
	a.Sum = hex.EncodeToString(sum[:])
	return a, ok
}

func marshal(v any) ([]byte, bool) {
	b, err := json.Marshal(v)
	return b, err == nil
}
