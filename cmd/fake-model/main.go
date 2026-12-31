// Command fake-model answers like the Anthropic Messages API and the OpenAI
// Responses API, without a model. The checks use it to run the real Claude Code
// and the real Codex without an account.
//
// A message "run: <command>" makes it ask for the Bash tool, and "behind:
// <command>" for that in the background. "write: <file>"
// makes it ask for the Write tool, "read: <file>" for the Read tool,
// "search: <folder>" for Grep, "find: <pattern>" for Glob, and
// "outside: <path>", "propose: <changes>", "push" and "call: <tool> <input>"
// for those of Workmate. "which notes?" gives back what stands between double
// brackets in what the model gets to know beforehand. "fill: <tokens>" gets a
// long answer, and a request for a summary a short one. "words: <n>" gets so many words,
// one by one and without a pause.
// "the summary takes <n>s", anywhere in the conversation, lets the next ones take that long.
// "agent with: <model> <message>" gives the message to a subagent with that model.
// "page: <address>" reads a web page.
// "agent: <name> <message>" gives the message to a subagent.
// "together: <one> also: <other>" gives each of them to a subagent of its own, at
// the same time. "part 1" is what the first one is for.
// A picture in the answer of a tool gets "I see a picture of <n> bytes".
// "change: <file>" makes it ask for the Edit tool, that puts another word for each "old" there,
// and "patch: <n> <name>" asks Codex to make so many files with one patch.
// With -keep, GET /requests gives what the agents asked last, each as it came, with the time.
// "twice: call: <tool> <input>" does that two times in one turn, and
// "first: <one> then: <other>" does two things in one turn.
// "each:" and then lines does what is on each line, one after the other in one turn, until an empty
// one. "[seen]" in a line is the first word with quince in it that a tool gave.
// "load: <tool>" makes it ask for the tool search of Claude Code, and what that
// gives is refused, as the templates of own models do.
// After Ask again of a person it runs the command of the first question that nobody answered.
// "busy: <times>" is refused that often as too busy, and then answered.
// "beside: <answer>" gives that answer, also if the agent puts words of its own
// around the question, and "count: <word>" tells how often that word is in all that
// the model gets. Spaces in the word do not count, so the question itself does not.
// Anything else is echoed.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

func blocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var b []block
	json.Unmarshal(raw, &b)
	return b
}

func plain(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		if b.Type == "image" || b.Type == "input_image" {
			b.Text = "[" + b.Type + "]"
		}
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n")
}

// pictured finds a picture in what a tool gave back, for either API.
var pictured = regexp.MustCompile(`"(?:data"\s*:\s*"|image_url"\s*:\s*"data:image/jpeg;base64,)([A-Za-z0-9+/=]+)"`)

func picture(raw json.RawMessage) string {
	m := pictured.FindSubmatch(raw)
	if m == nil {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(string(m[1]))
	if err != nil {
		return " I see a broken picture"
	}
	return fmt.Sprintf(" I see a picture of %d bytes", len(b))
}

// stage gives what a message asks for now, after so many results of tools, and
// whether there is anything left of it.
func stage(text string, results int) (now string, more bool) {
	if c, ok := strings.CutPrefix(text, "twice: "); ok {
		return c, results < 2
	}
	if c, ok := strings.CutPrefix(text, "first: "); ok {
		one, other, _ := strings.Cut(c, " then: ")
		if results > 0 {
			one = other
		}
		return one, results < 2
	}
	if c, ok := strings.CutPrefix(text, "each:\n"); ok {
		c, _, _ = strings.Cut(c, "\n\n")
		if lines := strings.Split(c, "\n"); results < len(lines) {
			return lines[results], true
		}
	}
	return text, results == 0
}

// asked is the command in what a session hears of Ask again.
var asked = regexp.MustCompile(`^This comes from a button in Workmate [^\n]*\n- Bash: (.*)\n`)

var quince = regexp.MustCompile(`quince[a-z-]*`)

// answer decides what the "model" does: text, or a tool with its input.
func answer(msgs []message, dir string) (text, tool string, input map[string]any) {
	if len(msgs) == 0 {
		return "Nothing to answer.", "", nil
	}
	// Claude Code adds its own notes, as system messages and as extra text, so
	// only the last message of the user counts.
	last, results, told, seen := "", 0, "", ""
	for i := len(msgs) - 1; i >= 0 && last == ""; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		for _, b := range blocks(msgs[i].Content) {
			if m := beside.FindStringSubmatch(b.Text); m != nil {
				return m[1], "", nil
			}
			if b.Type == "tool_result" {
				if word := quince.FindString(plain(b.Content)); word != "" {
					seen = word
				}
				if results++; results > 1 {
					continue
				}
				told = "The tool said: " + plain(b.Content) + picture(b.Content)
				if b.IsError {
					told = "The tool did not run: " + plain(b.Content)
				}
			}
			t := strings.TrimSpace(b.Text)
			if b.Type == "text" && t != "" && !strings.HasPrefix(t, "<") && !strings.HasPrefix(t, "# ") {
				last = t
			}
		}
	}
	if m := asked.FindStringSubmatch(last); m != nil {
		last = "run: " + m[1]
	}
	last, more := stage(last, results)
	if results > 0 && !more {
		return told, "", nil
	}
	last = strings.ReplaceAll(last, "[seen]", seen)
	if n, ok := strings.CutPrefix(last, "words: "); ok {
		return words(n), "", nil
	}
	if strings.Contains(last, "detailed summary") {
		return "<summary>A made-up summary: the secret word was plum.</summary>", "", nil
	}
	if n, ok := strings.CutPrefix(last, "fill: "); ok {
		return fill(n), "", nil
	}
	if c, ok := strings.CutPrefix(last, "run: "); ok {
		return "I will run that.", "Bash", map[string]any{"command": c, "description": "Run the requested command"}
	}
	if c, ok := strings.CutPrefix(last, "behind: "); ok {
		return "I will start that.", "Bash", map[string]any{"command": c, "description": "Run the requested command", "run_in_background": true}
	}
	if f, ok := strings.CutPrefix(last, "write: "); ok {
		return "I will write that file.", "Write", map[string]any{"file_path": place(dir, f), "content": "written by the fake model\n"}
	}
	if f, ok := strings.CutPrefix(last, "change: "); ok {
		return "I will change that file.", "Edit", map[string]any{"file_path": place(dir, f), "old_string": "old", "new_string": "new", "replace_all": true}
	}
	if f, ok := strings.CutPrefix(last, "read: "); ok {
		return "I will read that file.", "Read", map[string]any{"file_path": place(dir, f)}
	}
	if p, ok := strings.CutPrefix(last, "search: "); ok {
		return "I will search there.", "Grep", map[string]any{"pattern": "SECRET", "path": place(dir, p), "output_mode": "content"}
	}
	if p, ok := strings.CutPrefix(last, "find: "); ok {
		return "I will look for that.", "Glob", map[string]any{"pattern": p}
	}
	if p, ok := strings.CutPrefix(last, "load: "); ok {
		return "I will load that.", "ToolSearch", map[string]any{"query": "select:" + p, "max_results": 5}
	}
	if p, ok := strings.CutPrefix(last, "outside: "); ok {
		return "I will ask for that.", "mcp__workmate__read_outside", map[string]any{"path": p, "reason": "You asked for it."}
	}
	if c, ok := strings.CutPrefix(last, "propose: "); ok {
		return "I will propose that.", "mcp__workmate__propose_setup", map[string]any{"reason": "You asked for it.", "changes": json.RawMessage(c)}
	}
	if r, ok := strings.CutPrefix(last, "push: "); ok {
		return "I will push that.", "mcp__workmate__push", map[string]any{"repo": r}
	}
	if c, ok := strings.CutPrefix(last, "call: "); ok {
		name, in, _ := strings.Cut(c, " ")
		input = map[string]any{}
		json.Unmarshal([]byte(in), &input)
		return "I will call that.", "mcp__workmate__" + name, input
	}
	if c, ok := strings.CutPrefix(last, "agent with: "); ok {
		model, prompt, _ := strings.Cut(c, " ")
		return "I will ask a subagent.", "Agent", map[string]any{"subagent_type": "general-purpose", "description": "do a part", "prompt": prompt, "model": model, "run_in_background": false}
	}
	if c, ok := strings.CutPrefix(last, "together: "); ok {
		var all []any
		for i, prompt := range strings.Split(c, " also: ") {
			all = append(all, map[string]any{"subagent_type": "general-purpose", "description": fmt.Sprint("part ", i+1), "prompt": prompt})
		}
		return "I will ask some subagents.", "Agent", map[string]any{"together": all}
	}
	if c, ok := strings.CutPrefix(last, "agent: "); ok {
		name, prompt, _ := strings.Cut(c, " ")
		return "I will ask a subagent.", "Agent", map[string]any{"subagent_type": name, "description": "do a part", "prompt": prompt}
	}
	if u, ok := strings.CutPrefix(last, "page: "); ok {
		return "I will read that page.", "WebFetch", map[string]any{"url": u, "prompt": "What is this page about?"}
	}
	if last == "push" {
		return "I will push that.", "mcp__workmate__push", map[string]any{}
	}
	return "You said: " + last, "", nil
}

var beside = regexp.MustCompile(`(?m)^beside: (.*)$`)

// counted answers "count: <word>".
func counted(word string, body []byte) string {
	return fmt.Sprintf("That is there %d times.", strings.Count(string(body), strings.ReplaceAll(word, " ", "")))
}

var marked = regexp.MustCompile(`\[\[.*?\]\]`)

// known tells what is marked in the texts that come before the conversation.
func known(texts ...json.RawMessage) string {
	all := ""
	for _, t := range texts {
		all += plain(t) + "\n"
	}
	return "I know: " + strings.Join(marked.FindAllString(all, -1), " ")
}

// fill makes a text of about so many tokens, in one piece.
func fill(tokens string) string {
	n, _ := strconv.Atoi(strings.TrimSpace(tokens))
	return strings.Repeat("lorem-", min(max(n, 1), 1<<20)*4/6)
}

// words is a text of so many words.
func words(n string) string {
	many, _ := strconv.Atoi(strings.TrimSpace(n))
	return strings.Repeat("word ", min(max(many, 1), 1<<20))
}

var takes = regexp.MustCompile(`the summary takes (\d+)s`)

// slowly waits as long as the conversation says that a summary takes, by its last word.
func slowly(body []byte) {
	if all := takes.FindAllSubmatch(body, -1); len(all) > 0 {
		n, _ := strconv.Atoi(string(all[len(all)-1][1]))
		if n > 0 {
			log.Printf("a summary of %d seconds begins, of %d bytes", n, len(body))
			time.Sleep(time.Duration(n) * time.Second)
			log.Printf("a summary of %d seconds ends", n)
		}
	}
}

var refused atomic.Int32

// busy refuses a request as a provider does that has too much to do.
func busy(w http.ResponseWriter, body []byte) bool {
	_, after, asked := strings.Cut(string(body), `"busy: `)
	n, _, _ := strings.Cut(after, `"`)
	times, _ := strconv.Atoi(n)
	if !asked {
		return false
	}
	if int(refused.Load()) >= times {
		refused.Store(0) // for the next one
		return false
	}
	refused.Add(1)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `{"type":"error","error":{"type":"overloaded_error","message":"Too busy"}}`)
	return true
}

// strange tells whether there is a part in the result of a tool that the
// template of an own model does not know. llama.cpp then answers with an error.
func strange(msgs []message) bool {
	for _, m := range msgs {
		for _, b := range blocks(m.Content) {
			if b.Type == "tool_result" && slices.ContainsFunc(blocks(b.Content), func(b block) bool { return b.Type == "tool_reference" }) {
				return true
			}
		}
	}
	return false
}

// kept holds the last requests, for a check that has to know what a model got.
type kept struct {
	mu   sync.Mutex
	most int
	list []request
}

type request struct {
	At   int64           `json:"at"` // when it came, in Unix milliseconds
	Body json.RawMessage `json:"body"`
}

var requests kept

func (k *kept) add(body []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.most == 0 || !json.Valid(body) {
		return
	}
	k.list = append(k.list, request{time.Now().UnixMilli(), slices.Clone(body)})
	k.list = k.list[max(len(k.list)-k.most, 0):]
}

func (k *kept) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	json.NewEncoder(w).Encode(k.list)
}

func place(dir, file string) string {
	if strings.HasPrefix(file, "/") || filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(dir, file)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "address to listen on")
	dir := flag.String("dir", "/", "folder in which files are written")
	pause := flag.Duration("pause", 10*time.Millisecond, "pause between pieces of text")
	flag.IntVar(&requests.most, "keep", 0, "how many requests to keep for GET /requests")
	flag.Parse()

	n := 0
	http.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string          `json:"model"`
			Stream   bool            `json:"stream"`
			Messages []message       `json:"messages"`
			System   json.RawMessage `json:"system"`
			Output   struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		}
		body, _ := io.ReadAll(r.Body)
		requests.add(body)
		if busy(w, body) {
			return
		}
		used := len(body) / 4 // about as many tokens as a real model would count
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strange(req.Messages) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"code":500,"message":"Unexpected content part type tool_reference","type":"server_error"}}`)
			return
		}
		n++
		text, tool, input := answer(req.Messages, *dir)
		if strings.HasSuffix(text, "which model?") {
			text = req.Model + ", effort " + req.Output.Effort
		}
		if word, ok := strings.CutPrefix(text, "You said: count: "); ok {
			text = counted(word, body)
		}
		if strings.HasSuffix(text, "which notes?") {
			text = known(req.System)
		}
		if strings.HasPrefix(text, "<summary>") {
			slowly(body)
		}
		stop := "end_turn"
		content := []any{map[string]any{"type": "text", "text": text}}
		if tool != "" {
			stop = "tool_use"
			all, ok := input["together"].([]any)
			if !ok {
				all = []any{input}
			}
			for i, in := range all {
				content = append(content, map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_fake%d_%d_%d", time.Now().UnixNano(), n, i), "name": tool, "input": in})
			}
		}
		msg := map[string]any{
			"id": fmt.Sprintf("msg_fake%d", n), "type": "message", "role": "assistant", "model": req.Model,
			"stop_reason": nil, "stop_sequence": nil, "content": []any{},
			"usage": map[string]any{"input_tokens": used, "output_tokens": len(text)/4 + 1},
		}
		if !req.Stream {
			msg["content"], msg["stop_reason"] = content, stop
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(msg)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(kind string, v map[string]any) {
			v["type"] = kind
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
			w.(http.Flusher).Flush()
		}
		send("message_start", map[string]any{"message": msg})
		send("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		for _, piece := range strings.SplitAfter(text, " ") {
			send("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "text_delta", "text": piece}})
			if !strings.HasPrefix(text, "word word ") {
				time.Sleep(*pause)
			}
		}
		send("content_block_stop", map[string]any{"index": 0})
		for i, c := range content[1:] {
			use := c.(map[string]any)
			in, _ := json.Marshal(use["input"])
			send("content_block_start", map[string]any{"index": i + 1, "content_block": map[string]any{"type": "tool_use", "id": use["id"], "name": tool, "input": map[string]any{}}})
			send("content_block_delta", map[string]any{"index": i + 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(in)}})
			send("content_block_stop", map[string]any{"index": i + 1})
		}
		send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": len(text)/4 + 1}})
		send("message_stop", map[string]any{})
	})
	http.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"own-model","max_model_len":65536}]}`)
	})
	http.HandleFunc("POST /v1/responses", responses)
	http.Handle("GET /requests", &requests)
	log.Printf("fake model on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
