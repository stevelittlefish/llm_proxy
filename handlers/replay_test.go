package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"llm_proxy/config"
)

// What a model generated must come back to it unchanged on the next request, or the
// backend can't reuse its prompt cache: first through the proxy to the client, then
// from the client through the proxy to the backend.
func TestReplyAndReplayPassThroughUnchanged(t *testing.T) {
	t.Parallel()
	const args = `{"path": "a.go", "content": "x < y && z", "line": 3}`
	quoted, _ := json.Marshal(args)
	chunk := `data: {"choices":[{"index":0,"delta":{"reasoning_content":"hmm","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write","arguments":` + string(quoted) + `}}]},"finish_reason":"tool_calls"}]}` + "\n\n"

	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	url, _ := proxyTo(t, config.BackendTypeOpenAI, false, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		send(chunk, sseDone)(w, r)
	})

	// The client replays a reply with its thinking, under either field name.
	sent := `{"model":"` + testModelName + `","stream":true,"messages":[
		{"role":"user","content":"hey"},
		{"role":"assistant","content":"one","reasoning_content":"first thought"},
		{"role":"assistant","content":"two","reasoning":"second thought"}]}`
	resp, err := http.Post(url+"/v1/chat/completions", "application/json", strings.NewReader(sent))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	want := []map[string]any{
		{"role": "user", "content": "hey"},
		{"role": "assistant", "content": "one", "reasoning_content": "first thought"},
		{"role": "assistant", "content": "two", "reasoning": "second thought"},
	}
	if !reflect.DeepEqual(got.Messages, want) {
		t.Errorf("backend got %v, want %v", got.Messages, want)
	}

	var gotArgs string
	for _, line := range strings.Split(string(body), "\n") {
		var c struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Function struct{ Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &c) != nil || len(c.Choices) == 0 {
			continue
		}
		for _, tc := range c.Choices[0].Delta.ToolCalls {
			gotArgs += tc.Function.Arguments
		}
	}
	if gotArgs != args {
		t.Errorf("client got arguments %s, want them as written: %s", gotArgs, args)
	}
}
