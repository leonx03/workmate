package agent

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// Claude Code can leave out what a tool is for until its model searches for it.
// The mark says which tools the model gets whole from the start.
func TestOnlySomeToolsAlwaysShow(t *testing.T) {
	out, in := io.Pipe()
	c := &claude{r: &run{stdin: in, tools: []Tool{
		{Name: "lead", Description: "leads", Input: map[string]any{"type": "object"}, Always: true},
		{Name: "plain", Description: "waits", Input: map[string]any{"type": "object"}}}}}
	var l line
	l.RequestID = "r1"
	l.Request.Message = json.RawMessage(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`)
	go c.tool(l)
	var got struct {
		Response struct {
			Response struct {
				Reply struct {
					Result struct{ Tools []map[string]json.RawMessage }
				} `json:"mcp_response"`
			}
		}
	}
	if err := json.NewDecoder(out).Decode(&got); err != nil {
		t.Fatal(err)
	}
	list := got.Response.Response.Reply.Result.Tools
	if len(list) != 2 {
		t.Fatalf("%+v", got)
	}
	if meta := string(list[0]["_meta"]); meta != `{"anthropic/alwaysLoad":true}` || !strings.Contains(string(list[0]["description"]), "leads") {
		t.Errorf("a tool that always shows: %s", list[0])
	}
	if meta, ok := list[1]["_meta"]; ok {
		t.Errorf("another tool has the mark too: %s", meta)
	}
}
