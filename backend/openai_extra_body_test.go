package backend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"

	"llm_proxy/models"
)

func TestOpenAIBackendChatExtraBodyDeepMerge(t *testing.T) {
	t.Run("ollama translated request merges extra_body", func(t *testing.T) {
		var captured map[string]any
		b := NewOpenAIBackend("http://backend.test", 10)
		b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("ReadAll() error = %v", err)
			}
			if err := json.Unmarshal(body, &captured); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			return textResponse("application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`), nil
		})

		respChan, meta, err := b.Chat(context.Background(), models.ChatRequest{
			Model:    "qwen4-35b-a3b",
			Stream:   false,
			Messages: []models.Message{{Role: "user", Content: "turn on lights"}},
			Options:  map[string]any{"temperature": 0.2},
			Proxy: models.ProxyOptions{
				ExtraBody: map[string]any{
					"chat_template_kwargs": map[string]any{"enable_thinking": false},
					"reasoning_effort":     "low",
				},
			},
		})
		if err != nil {
			t.Fatalf("Chat() error = %v", err)
		}
		for range respChan {
		}

		wantKwargs := map[string]any{"enable_thinking": false}
		if !reflect.DeepEqual(captured["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("chat_template_kwargs = %#v, want %#v", captured["chat_template_kwargs"], wantKwargs)
		}
		if captured["reasoning_effort"] != "low" {
			t.Fatalf("reasoning_effort = %#v, want low", captured["reasoning_effort"])
		}
		if captured["model"] != "qwen4-35b-a3b" {
			t.Fatalf("model = %#v, want qwen4-35b-a3b", captured["model"])
		}
		if captured["temperature"] != 0.2 {
			t.Fatalf("temperature = %#v, want 0.2", captured["temperature"])
		}

		// RawRequest recorded in metadata must match the merged payload.
		var logged map[string]any
		if err := json.Unmarshal([]byte(meta.RawRequest), &logged); err != nil {
			t.Fatalf("metadata.RawRequest unmarshal error = %v", err)
		}
		if !reflect.DeepEqual(logged["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("logged chat_template_kwargs = %#v, want %#v", logged["chat_template_kwargs"], wantKwargs)
		}
	})

	t.Run("openai raw request deep-merges and overwrites conflicting client fields", func(t *testing.T) {
		var captured map[string]any
		b := NewOpenAIBackend("http://backend.test", 10)
		b.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("ReadAll() error = %v", err)
			}
			if err := json.Unmarshal(body, &captured); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			return textResponse("application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`), nil
		})

		rawReq := map[string]json.RawMessage{
			"model":                json.RawMessage(`"homeassistant"`),
			"messages":             json.RawMessage(`[{"role":"user","content":"hi"}]`),
			"reasoning_effort":     json.RawMessage(`"high"`),
			"stop":                 json.RawMessage(`["END"]`),
			"null_obj":             json.RawMessage(`null`),
			"chat_template_kwargs": json.RawMessage(`{"enable_thinking":true,"add_generation_prompt":true,"nested":{"a":1,"b":2}}`),
		}

		respChan, _, err := b.Chat(context.Background(), models.ChatRequest{
			Model:     "qwen4-35b-a3b",
			Stream:    false,
			Messages:  []models.Message{{Role: "user", Content: "hi"}},
			OpenAIRaw: rawReq,
			Proxy: models.ProxyOptions{
				ExtraBody: map[string]any{
					"reasoning_effort": "low",
					"stop":             []any{"STOP"},
					"null_obj":         map[string]any{"x": true},
					"chat_template_kwargs": map[string]any{
						"enable_thinking": false,
						"nested":          map[string]any{"b": 99, "c": 3},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("Chat() error = %v", err)
		}
		for range respChan {
		}

		if captured["reasoning_effort"] != "low" {
			t.Fatalf("reasoning_effort = %#v, want low", captured["reasoning_effort"])
		}
		if !reflect.DeepEqual(captured["stop"], []any{"STOP"}) {
			t.Fatalf("stop = %#v, want [STOP]", captured["stop"])
		}
		if !reflect.DeepEqual(captured["null_obj"], map[string]any{"x": true}) {
			t.Fatalf("null_obj = %#v, want {x:true}", captured["null_obj"])
		}

		wantKwargs := map[string]any{
			"enable_thinking":       false,
			"add_generation_prompt": true,
			"nested": map[string]any{
				"a": float64(1),
				"b": float64(99),
				"c": float64(3),
			},
		}
		if !reflect.DeepEqual(captured["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("chat_template_kwargs = %#v, want %#v", captured["chat_template_kwargs"], wantKwargs)
		}

		// Caller's rawReq map must not be mutated.
		if got := string(rawReq["reasoning_effort"]); got != `"high"` {
			t.Fatalf("caller rawReq mutated: reasoning_effort = %s", got)
		}
	})
}
