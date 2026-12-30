package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// given is one part of the conversation as Codex sends it.
type given struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Output  json.RawMessage `json:"output"`
}

// responses answers Codex. Its newer models get their tools as functions of a
// piece of JavaScript, so that is how a command is asked for here.
func responses(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model     string `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Input []given `json:"input"`
	}
	body, _ := io.ReadAll(r.Body)
	requests.add(body)
	if busy(w, body) {
		return
	}
	err := json.Unmarshal(body, &req)
	// A note of Codex itself about commands of earlier turns that ended. It can come after
	// the output of a script, and is nothing to answer.
	req.Input = slices.DeleteFunc(req.Input, func(x given) bool {
		return x.Type == "message" && strings.HasPrefix(strings.TrimSpace(plain(x.Content)), "<command_sessions>")
	})
	if err != nil || len(req.Input) == 0 {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	last := req.Input[len(req.Input)-1]
	id := fmt.Sprint(time.Now().UnixNano())
	say := func(text string) map[string]any {
		return map[string]any{"type": "message", "id": "msg_" + id, "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}
	}
	use := func(tool, input string) map[string]any {
		return map[string]any{"type": "custom_tool_call", "id": "ctc_" + id, "call_id": "call_" + id, "name": tool, "input": input}
	}
	var item map[string]any
	text := strings.TrimSpace(plain(last.Content))
	if strings.Contains(text, "CONTEXT CHECKPOINT COMPACTION") { // so Codex asks an own provider for a summary
		slowly(body)
	}
	runs := goesOn.FindSubmatch(last.Output)
	for i, results := len(req.Input)-1, 0; i >= 0 && results < 2 && runs == nil; i-- {
		if strings.HasSuffix(req.Input[i].Type, "_output") {
			if !goesOn.Match(req.Input[i].Output) {
				results++
			}
		} else if req.Input[i].Role == "user" {
			if now, more := stage(strings.TrimSpace(plain(req.Input[i].Content)), results); more && (results > 0 || i == len(req.Input)-1) {
				text = now
			}
			break
		}
	}
	if runs != nil { // a script that takes long: a model waits for it
		arg, _ := json.Marshal(map[string]any{"cell_id": string(runs[1]), "yield_time_ms": 10000})
		item = map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "name": "wait", "arguments": string(arg)}
	} else if c, ok := strings.CutPrefix(text, "behind: "); ok { // it does not wait for the end
		arg, _ := json.Marshal(map[string]any{"cmd": c, "yield_time_ms": 250})
		item = use("exec", "text(JSON.stringify(await tools.exec_command("+string(arg)+")))")
	} else if c, ok := strings.CutPrefix(text, "run with: "); ok { // the program that a model may choose as its shell
		shell, c, _ := strings.Cut(c, " ")
		arg, _ := json.Marshal(map[string]any{"cmd": c, "shell": shell, "login": false})
		item = use("exec", "text(JSON.stringify(await tools.exec_command("+string(arg)+")))")
	} else if c, ok := strings.CutPrefix(text, "run: "); ok {
		arg, _ := json.Marshal(map[string]string{"cmd": c})
		item = use("exec", "text(JSON.stringify(await tools.exec_command("+string(arg)+")))")
	} else if f, ok := strings.CutPrefix(text, "write: "); ok {
		arg, _ := json.Marshal("*** Begin Patch\n*** Add File: " + f + "\n+written by the fake model\n*** End Patch\n")
		item = use("exec", "text(await tools.apply_patch("+string(arg)+"))")
	} else if c, ok := strings.CutPrefix(text, "patch: "); ok {
		n, name, _ := strings.Cut(c, " ")
		many, _ := strconv.Atoi(n)
		patch := "*** Begin Patch\n"
		for i := range min(many, 10000) {
			patch += fmt.Sprintf("*** Add File: %s-%d.txt\n+written by the fake model\n", name, i)
		}
		arg, _ := json.Marshal(patch + "*** End Patch\n")
		item = use("exec", "text(await tools.apply_patch("+string(arg)+"))")
	} else if c, ok := strings.CutPrefix(text, "propose: "); ok {
		item = use("exec", `text(JSON.stringify(await tools.propose_setup({"reason":"You asked for it.","changes":`+c+`})))`)
	} else if c, ok := strings.CutPrefix(text, "call: "); ok {
		name, in, _ := strings.Cut(c, " ")
		item = use("exec", "text(JSON.stringify(await tools."+name+"("+in+")))")
	} else if c, ok := strings.CutPrefix(text, "look: "); ok { // a tool that may give a picture
		name, in, _ := strings.Cut(c, " ")
		item = use("exec", "const r = await tools."+name+"("+in+"); const at = r.lastIndexOf('data:image/'); text(at < 0 ? r : r.slice(0, at)); if (at >= 0) image(r.slice(at).trim())")
	} else if c, ok := strings.CutPrefix(text, "agent with: "); ok {
		model, prompt, _ := strings.Cut(c, " ")
		arg, _ := json.Marshal(map[string]any{"task_name": "part", "message": prompt, "model": model, "fork_turns": "none"})
		where := "collaboration"
		if strings.Contains(string(body), "multi_agent_v1") { // what older models get
			where = "multi_agent_v1"
			arg, _ = json.Marshal(map[string]any{"message": prompt, "model": model})
		}
		item = map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "namespace": where, "name": "spawn_agent", "arguments": string(arg)}
	} else if text == "which notes?" {
		var before []json.RawMessage
		for _, x := range req.Input {
			if x.Role == "developer" {
				before = append(before, x.Content)
			}
		}
		item = say(known(before...))
	} else if p, ok := strings.CutPrefix(text, "outside: "); ok {
		arg, _ := json.Marshal(map[string]string{"path": p, "reason": "You asked for it."})
		item = use("exec", "text(JSON.stringify(await tools.read_outside("+string(arg)+")))")
	} else if text == "push" {
		item = use("exec", "text(JSON.stringify(await tools.push({})))")
	} else if last.Type == "compaction_trigger" {
		slowly(body)
		item = map[string]any{"type": "compaction", "id": "cmp_" + id, "encrypted_content": "made up"}
	} else if n, ok := strings.CutPrefix(text, "fill: "); ok {
		item = say(fill(n))
	} else if n, ok := strings.CutPrefix(text, "words: "); ok {
		item = say(words(n))
	} else if m := beside.FindStringSubmatch(text); m != nil {
		item = say(m[1])
	} else if word, ok := strings.CutPrefix(text, "count: "); ok {
		item = say(counted(word, body))
	} else if text == "which model?" {
		item = say(req.Model + ", effort " + req.Reasoning.Effort)
	} else if last.Type != "message" {
		item = say("The tool said: " + told(last.Output))
	} else {
		item = say("You said: " + text)
	}
	answer, _ := json.Marshal(item)
	said := len(answer) / 4
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		w.(http.Flusher).Flush()
	}
	send("response.created", map[string]any{"response": map[string]any{"id": "resp_" + id}})
	if item["type"] == "message" {
		send("response.output_item.added", map[string]any{"output_index": 0, "item": map[string]any{"type": "message", "id": item["id"], "role": "assistant", "content": []any{}}})
		whole := item["content"].([]any)[0].(map[string]any)["text"].(string)
		for _, piece := range strings.SplitAfter(whole, " ") {
			send("response.output_text.delta", map[string]any{"item_id": item["id"], "output_index": 0, "content_index": 0, "delta": piece})
		}
	}
	send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	send("response.completed", map[string]any{"response": map[string]any{"id": "resp_" + id,
		"usage": map[string]any{"input_tokens": len(body) / 4, "output_tokens": said, "total_tokens": len(body)/4 + said}}})
}

// goesOn is what Codex says of a script that did not end yet.
var goesOn = regexp.MustCompile(`Script running with cell ID ([\w-]+)`)

// told is what a tool gave back, with a picture as a few words.
func told(output json.RawMessage) string {
	return pictured.ReplaceAllString(string(output), `""`) + picture(output)
}
