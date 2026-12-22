package backend

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"llm_proxy/models"
)

func TestOpenAIBackendStreamingPreservesDeltaOnFinishReasonChunk(t *testing.T) {
	// Speculative-decoding backends (e.g. vLLM DFlash-2) emit up to N accepted
	// tokens in a single chunk, so the final chunk commonly carries both
	// delta.content / delta.reasoning and finish_reason:"stop".
	sse := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"content":"1, 2, 3, ","reasoning":"done."},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"content":"4, 5, 6, 7, 8, 9"},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"content":", 10, DONE"},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
		"",
	}, "\n")

	for _, tt := range []struct {
		name      string
		gemma4Fix bool
	}{
		{"standard streaming", false},
		{"gemma4 fix streaming", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := NewOpenAIBackend("http://backend.test", 10)
			b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return textResponse("text/event-stream", sse), nil
			})

			content, thinking := collectChat(t, b, true, tt.gemma4Fix)
			if content != "1, 2, 3, 4, 5, 6, 7, 8, 9, 10, DONE" {
				t.Fatalf("content = %q, want full text including final chunk", content)
			}
			if thinking != "done." {
				t.Fatalf("thinking = %q, want %q", thinking, "done.")
			}
		})
	}
}

func TestOpenAIBackendStreamingPreservesToolCallsAndContentOnSameAndFinalChunk(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"Checking ","reasoning":"need tool","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"London\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
		"",
	}, "\n")

	for _, tt := range []struct {
		name      string
		gemma4Fix bool
	}{
		{"standard streaming", false},
		{"gemma4 fix streaming", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := NewOpenAIBackend("http://backend.test", 10)
			b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return textResponse("text/event-stream", sse), nil
			})

			respChan, _, err := b.Chat(context.Background(), models.ChatRequest{
				Model:    "muse-glimmer-1.5",
				Stream:   true,
				Proxy:    models.ProxyOptions{Gemma4Fix: tt.gemma4Fix},
				Messages: []models.Message{{Role: "user", Content: "weather?"}},
			})
			if err != nil {
				t.Fatalf("Chat() error = %v", err)
			}

			var content, thinking string
			var toolCalls []interface{}
			var doneReason string
			for resp := range respChan {
				content += resp.Message.Content
				thinking += resp.Message.Thinking
				if len(resp.Message.ToolCalls) > 0 {
					toolCalls = append(toolCalls, resp.Message.ToolCalls...)
				}
				if resp.Done {
					doneReason = resp.DoneReason
				}
			}

			if content != "Checking " {
				t.Fatalf("content = %q, want %q", content, "Checking ")
			}
			if thinking != "need tool" {
				t.Fatalf("thinking = %q, want %q", thinking, "need tool")
			}
			if doneReason != "tool_calls" {
				t.Fatalf("doneReason = %q, want %q", doneReason, "tool_calls")
			}
			if len(toolCalls) != 1 {
				t.Fatalf("len(toolCalls) = %d, want 1 (%v)", len(toolCalls), toolCalls)
			}
			tcMap := toolCalls[0].(map[string]interface{})
			fnMap := tcMap["function"].(map[string]interface{})
			argsMap, ok := fnMap["arguments"].(map[string]interface{})
			if !ok || argsMap["city"] != "London" {
				t.Fatalf("tool call arguments = %#v, want city=London", fnMap["arguments"])
			}
		})
	}
}

func TestOpenAIBackendStreamingCompletionPreservesTextOnFinishReasonChunk(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"index":0,"text":"Hello, ","finish_reason":null}]}`,
		`data: {"choices":[{"index":0,"text":"world!","finish_reason":"stop"}]}`,
		`data: [DONE]`,
		"",
	}, "\n")

	b := NewOpenAIBackend("http://backend.test", 10)
	b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return textResponse("text/event-stream", sse), nil
	})

	respChan, _, err := b.Generate(context.Background(), models.GenerateRequest{
		Model:  "muse-glimmer-1.5",
		Prompt: "hi",
		Stream: true,
	})
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	var out strings.Builder
	var done bool
	var doneReason string
	for resp := range respChan {
		out.WriteString(resp.Response)
		if resp.Done {
			done = true
			doneReason = resp.DoneReason
		}
	}

	if out.String() != "Hello, world!" {
		t.Fatalf("output = %q, want %q", out.String(), "Hello, world!")
	}
	if !done || doneReason != "stop" {
		t.Fatalf("done=%v doneReason=%q, want true/stop", done, doneReason)
	}
}
