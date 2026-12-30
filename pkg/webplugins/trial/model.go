// Package trial tries a web plugin on a page of its own before it is installed.
package trial

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// These phrases, in a message, choose what the scripted model does. Any other
// message gets sampleReply.
const (
	UseTools    = "trial: use tools"
	ReplySlowly = "trial: reply slowly"
	Fail        = "trial: fail"
)

// slowReply leaves time to look at an unfinished reply, but less than a script waits.
const slowReply = 3 * time.Second

//go:embed sample.md
var sampleReply string

var toolCalls = []map[string]any{
	{"command": "echo Lint passed", "description": "Run the linter", "timeout": 10},
	{"command": "echo 12 tests passed; echo 1 test failed >&2; exit 3", "description": "Run the tests", "timeout": 10},
}

// Model answers chats in a trial, so that it needs no credentials and costs nothing.
type Model struct{}

type modelMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// text returns a message's text, which is a string or a list of parts.
func (m modelMessage) text() string {
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return text
	}
	var parts []struct{ Text string }
	_ = json.Unmarshal(m.Content, &parts)
	var all []string
	for _, part := range parts {
		all = append(all, part.Text)
	}
	return strings.Join(all, "\n")
}

// ServeHTTP implements a streaming OpenAI Chat Completions endpoint.
func (Model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Messages []modelMessage    `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
		http.Error(w, `{"error":{"message":"invalid request"}}`, http.StatusBadRequest)
		return
	}
	var asked string
	for _, message := range slices.Backward(request.Messages) {
		if message.Role == "user" {
			asked = message.text()
			break
		}
	}
	if strings.Contains(asked, Fail) {
		http.Error(w, `{"error":{"message":"the scripted model was asked to fail","type":"invalid_request_error"}}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	answered := request.Messages[len(request.Messages)-1].Role == "tool"
	if strings.Contains(asked, UseTools) && !answered && len(request.Tools) > 0 {
		var calls []map[string]any
		for i, input := range toolCalls {
			arguments, _ := json.Marshal(input)
			calls = append(calls, map[string]any{
				"index": i, "id": fmt.Sprintf("trial-%d", i), "type": "function",
				"function": map[string]any{"name": "bash", "arguments": string(arguments)},
			})
		}
		sendChunk(w, map[string]any{"role": "assistant", "tool_calls": calls}, "")
		sendChunk(w, map[string]any{}, "tool_calls")
		return
	}
	words := strings.SplitAfter(sampleReply, " ")
	delay := 5 * time.Millisecond
	if strings.Contains(asked, ReplySlowly) {
		delay = slowReply / time.Duration(len(words))
	}
	for _, word := range words {
		sendChunk(w, map[string]any{"role": "assistant", "content": word}, "")
		select {
		case <-r.Context().Done():
			return
		case <-time.After(delay):
		}
	}
	sendChunk(w, map[string]any{}, "stop")
}

func sendChunk(w http.ResponseWriter, delta map[string]any, finish string) {
	choice := map[string]any{"index": 0, "delta": delta, "finish_reason": nil}
	chunk := map[string]any{"id": "trial", "object": "chat.completion.chunk", "model": "trial", "choices": []any{choice}}
	if finish != "" {
		choice["finish_reason"] = finish
		chunk["usage"] = map[string]int{"prompt_tokens": 1200, "completion_tokens": 90, "total_tokens": 1290}
	}
	data, _ := json.Marshal(chunk)
	fmt.Fprintf(w, "data: %s\n\n", data)
	if finish != "" {
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}
