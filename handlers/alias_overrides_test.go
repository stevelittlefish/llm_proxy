package handlers

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/database"
	"llm_proxy/models"
)

func TestAliasOverridesEndToEndWithSharedModel(t *testing.T) {
	var capturedBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen4-35b-a3b","object":"model"}]}`)
		case "/v1/chat/completions":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("ReadAll() error = %v", err)
			}
			capturedBody = nil
			if err := json.Unmarshal(body, &capturedBody); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfgContent := `
[backends.qwen4-trial]
type = "openai"
endpoint = "` + upstream.URL + `"

[aliases]
coding = { backend = "qwen4-trial", model = "qwen4-35b-a3b" }

[aliases.homeassistant]
backend = "qwen4-trial"
model = "qwen4-35b-a3b"
tool_blacklist = ["HassMediaSearchAndPlay"]
max_tokens_policy = "drop_above"
max_tokens_limit = 8000
extra_body = { chat_template_kwargs = { enable_thinking = false } }
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	router, err := backend.NewRouterFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewRouterFromConfig() error = %v", err)
	}
	db, err := database.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.New() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ollamaHandler := NewChatHandler(router, db, cfg)
	openaiHandler := NewOpenAIChatCompletionsHandler(router, db, cfg)

	tools := []map[string]any{
		{"type": "function", "function": map[string]any{"name": "HassMediaSearchAndPlay"}},
		{"type": "function", "function": map[string]any{"name": "HassTurnOn"}},
	}

	t.Run("ollama /api/chat homeassistant applies overrides", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"model":    "homeassistant",
			"stream":   false,
			"messages": []map[string]any{{"role": "user", "content": "turn on kitchen light"}},
			"options":  map[string]any{"num_predict": 16000},
			"tools":    tools,
		})
		rec := httptest.NewRecorder()
		ollamaHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		if capturedBody["model"] != "qwen4-35b-a3b" {
			t.Fatalf("upstream model = %#v, want qwen4-35b-a3b", capturedBody["model"])
		}
		if _, hasMax := capturedBody["max_tokens"]; hasMax {
			t.Fatalf("max_tokens should have been dropped, got %#v", capturedBody["max_tokens"])
		}
		gotTools, _ := capturedBody["tools"].([]any)
		if len(gotTools) != 1 {
			t.Fatalf("tools len = %d, want 1 (blacklisted tool stripped): %#v", len(gotTools), gotTools)
		}
		wantKwargs := map[string]any{"enable_thinking": false}
		if !reflect.DeepEqual(capturedBody["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("chat_template_kwargs = %#v, want %#v", capturedBody["chat_template_kwargs"], wantKwargs)
		}
	})

	t.Run("ollama /api/chat coding is unaffected", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"model":    "coding",
			"stream":   false,
			"messages": []map[string]any{{"role": "user", "content": "write a parser"}},
			"options":  map[string]any{"num_predict": 16000},
			"tools":    tools,
		})
		rec := httptest.NewRecorder()
		ollamaHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		if capturedBody["max_tokens"] != float64(16000) {
			t.Fatalf("max_tokens = %#v, want 16000", capturedBody["max_tokens"])
		}
		gotTools, _ := capturedBody["tools"].([]any)
		if len(gotTools) != 2 {
			t.Fatalf("tools len = %d, want 2: %#v", len(gotTools), gotTools)
		}
		if _, hasKwargs := capturedBody["chat_template_kwargs"]; hasKwargs {
			t.Fatalf("coding should not get homeassistant chat_template_kwargs: %#v", capturedBody["chat_template_kwargs"])
		}
	})

	t.Run("openai /v1/chat/completions homeassistant overwrites client extra_body and deep-merges", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"model":      "homeassistant",
			"stream":     false,
			"max_tokens": 16000,
			"messages":   []map[string]any{{"role": "user", "content": "status?"}},
			"tools":      tools,
			"chat_template_kwargs": map[string]any{
				"enable_thinking":       true,
				"add_generation_prompt": true,
			},
		})
		rec := httptest.NewRecorder()
		openaiHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		if _, hasMax := capturedBody["max_tokens"]; hasMax {
			t.Fatalf("max_tokens should have been dropped, got %#v", capturedBody["max_tokens"])
		}
		gotTools, _ := capturedBody["tools"].([]any)
		if len(gotTools) != 1 {
			t.Fatalf("tools len = %d, want 1", len(gotTools))
		}
		wantKwargs := map[string]any{
			"enable_thinking":       false,
			"add_generation_prompt": true,
		}
		if !reflect.DeepEqual(capturedBody["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("chat_template_kwargs = %#v, want %#v", capturedBody["chat_template_kwargs"], wantKwargs)
		}
	})

	t.Run("openai /v1/chat/completions coding preserves client fields", func(t *testing.T) {
		payload, _ := json.Marshal(map[string]any{
			"model":      "coding",
			"stream":     false,
			"max_tokens": 16000,
			"messages":   []map[string]any{{"role": "user", "content": "status?"}},
			"tools":      tools,
			"chat_template_kwargs": map[string]any{
				"enable_thinking": true,
			},
		})
		rec := httptest.NewRecorder()
		openaiHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		if capturedBody["max_tokens"] != float64(16000) {
			t.Fatalf("max_tokens = %#v, want 16000", capturedBody["max_tokens"])
		}
		wantKwargs := map[string]any{"enable_thinking": true}
		if !reflect.DeepEqual(capturedBody["chat_template_kwargs"], wantKwargs) {
			t.Fatalf("chat_template_kwargs = %#v, want %#v", capturedBody["chat_template_kwargs"], wantKwargs)
		}
	})
}

func TestOpenAIToOllamaChatMapsReasoningToThinking(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		for _, stream := range []bool{false, true} {
			mode := "non-streaming"
			if stream {
				mode = "streaming"
			}
			t.Run(field+"/"+mode, func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						sse := strings.Join([]string{
							`data: {"choices":[{"delta":{"role":"assistant","` + field + `":"Checking light state. "},"finish_reason":null}]}`,
							`data: {"choices":[{"delta":{"` + field + `":"It is off."},"finish_reason":null}]}`,
							`data: {"choices":[{"delta":{"content":"The kitchen light is off."},"finish_reason":null}]}`,
							`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
							`data: [DONE]`,
							"",
						}, "\n")
						_, _ = io.WriteString(w, sse)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"The kitchen light is off.","`+field+`":"Checking light state. It is off."},"finish_reason":"stop"}]}`)
				}))
				defer upstream.Close()

				cfg := &config.Config{
					Server: config.ServerConfig{Host: "127.0.0.1", Port: 11434},
					Backends: map[string]*config.BackendConfig{
						"ai3": {Type: config.BackendTypeOpenAI, Endpoint: upstream.URL},
					},
					BackendOrder: []string{"ai3"},
					Aliases: map[string]config.AliasConfig{
						"homeassistant": {Backend: "ai3", Model: "nemochonk-nano"},
					},
				}
				router, err := backend.NewRouterFromConfig(cfg)
				if err != nil {
					t.Fatalf("NewRouterFromConfig() error = %v", err)
				}
				db, err := database.New(filepath.Join(t.TempDir(), "test.db"))
				if err != nil {
					t.Fatalf("database.New() error = %v", err)
				}
				t.Cleanup(func() { _ = db.Close() })

				payload, _ := json.Marshal(map[string]any{
					"model":    "homeassistant",
					"stream":   stream,
					"messages": []map[string]any{{"role": "user", "content": "Is the kitchen light on?"}},
				})
				rec := httptest.NewRecorder()
				NewChatHandler(router, db, cfg).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewReader(payload)))
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
				}

				var content, thinking strings.Builder
				scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
				for scanner.Scan() {
					line := strings.TrimSpace(scanner.Text())
					if line == "" {
						continue
					}
					var chunk models.ChatResponse
					if err := json.Unmarshal([]byte(line), &chunk); err != nil {
						t.Fatalf("Unmarshal chunk error = %v (line=%s)", err, line)
					}
					if chunk.Model != "homeassistant" {
						t.Fatalf("chunk.Model = %q, want homeassistant", chunk.Model)
					}
					content.WriteString(chunk.Message.Content)
					thinking.WriteString(chunk.Message.Thinking)
				}
				if content.String() != "The kitchen light is off." {
					t.Fatalf("content = %q, want final answer only", content.String())
				}
				if thinking.String() != "Checking light state. It is off." {
					t.Fatalf("thinking = %q, want mapped reasoning", thinking.String())
				}
			})
		}
	}
}
