package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"llm_proxy/config"
)

func TestHomeHandlerDisplaysConfigSettings(t *testing.T) {
	cfg := &config.Config{
		Server: config.ServerConfig{
			Host:           "127.0.0.1",
			Port:           11435,
			EnableCORS:     true,
			LogMessages:    true,
			LogRawRequests: true,
			Verbose:        true,
		},
		Database: config.DatabaseConfig{
			Path:            "/tmp/llm_proxy.db",
			MaxRequests:     250,
			CleanupInterval: 15,
		},
		Backends: map[string]*config.BackendConfig{
			"seaslug": {
				Type:     "openai",
				Endpoint: "http://seaslug:8008",
				Timeout:  123,
				Models: map[string]*config.ModelSettings{
					"gemma4-31b": {
						Gemma4Fix:         true,
						ToolBlacklist:     []string{"shell", "browser"},
						StreamOverride:    "always",
						MaxTokensPolicy:   "drop_above",
						MaxTokensLimit:    4096,
						ChatTextInjection: config.ChatTextInjectionConfig{Text: "extra instruction", Mode: "system"},
						ExtraBody:         map[string]any{"top_k": 20},
					},
					"plain-model": {StreamOverride: "passthrough", MaxTokensPolicy: "preserve"},
				},
			},
			"ollama": {Type: "ollama", Endpoint: "http://ollama:11434", Timeout: 300, AllowedModels: []string{"gemma4:31b", "qwen4:8b"}},
		},
		BackendOrder: []string{"seaslug", "ollama"},
		Aliases: map[string]config.AliasConfig{
			"house": {Backend: "seaslug", Model: "gemma4-31b"},
			"homeassistant": {
				Backend: "seaslug",
				Model:   "gemma4-31b",
				ModelSettingsOverride: config.ModelSettingsOverride{
					Gemma4Fix:       boolPtr(false),
					ToolBlacklist:   &[]string{"HassMediaSearchAndPlay"},
					MaxTokensPolicy: strPtr("drop_above"),
					MaxTokensLimit:  intPtr(8000),
					ExtraBody:       map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": false}},
				},
			},
		},
	}

	rec := httptest.NewRecorder()
	NewWebHandler(nil, NewHomeData(cfg)).HomeHandler(rec, httptest.NewRequest("GET", "/", nil))

	if rec.Code != 200 {
		t.Fatalf("HomeHandler status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Backend: seaslug",
		"http://seaslug:8008",
		"123s",
		"Backend: ollama",
		"http://ollama:11434",
		"Model: gemma4-31b",
		"gemma_4_fix",
		"tool_blacklist: shell, browser",
		"stream_override: always",
		"max_tokens_policy: drop_above 4096",
		"chat_text_injection (system): extra instruction",
		`extra_body: {&#34;top_k&#34;:20}`,
		"Model: plain-model",
		"no tweaks",
		"Aliases",
		"house",
		"gemma4-31b on seaslug",
		"homeassistant",
		"gemma_4_fix: false",
		"tool_blacklist: HassMediaSearchAndPlay",
		"max_tokens_policy: drop_above 8000",
		`extra_body: {&#34;chat_template_kwargs&#34;:{&#34;enable_thinking&#34;:false}}`,
		"Allowed Models",
		"gemma4:31b, qwen4:8b",
		"Verbose Logs",
		"/tmp/llm_proxy.db",
		"250",
		"15 min",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing %q", want)
		}
	}
	if strings.Index(body, "Backend: seaslug") > strings.Index(body, "Backend: ollama") {
		t.Error("backends not shown in config order")
	}
	if strings.Contains(body, "<no value>") {
		t.Error("home page rendered a missing template value")
	}
}

func TestHomeHandlerWithoutAliases(t *testing.T) {
	cfg := &config.Config{
		Backends:     map[string]*config.BackendConfig{"main": {Type: "openai", Endpoint: "http://x"}},
		BackendOrder: []string{"main"},
	}

	rec := httptest.NewRecorder()
	NewWebHandler(nil, NewHomeData(cfg)).HomeHandler(rec, httptest.NewRequest("GET", "/", nil))

	body := rec.Body.String()
	if !strings.Contains(body, "none configured") {
		t.Fatal("home page should say no aliases are configured")
	}
	if strings.Contains(body, "<no value>") {
		t.Error("home page rendered a missing template value")
	}
}

func TestReasoningFromResponse(t *testing.T) {
	cases := map[string]struct{ raw, want string }{
		"openai json":        {`{"choices":[{"message":{"content":"323","reasoning_content":"17*19=323"}}]}`, "17*19=323"},
		"openai sse":         {"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think \"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"reasoning_content\":\"hard\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]", "think hard"},
		"vllm reasoning":     {`{"choices":[{"message":{"reasoning":"hmm"}}]}`, "hmm"},
		"ollama chat ndjson": {"{\"message\":{\"role\":\"assistant\",\"thinking\":\"a\"}}\n{\"message\":{\"role\":\"assistant\",\"thinking\":\"b\"}}\n{\"message\":{\"content\":\"x\"},\"done\":true}", "ab"},
		"ollama generate":    {`{"response":"x","thinking":"why"}`, "why"},
		"none":               {`{"choices":[{"message":{"content":"323"}}]}`, ""},
		"empty":              {"", ""},
	}
	for name, tc := range cases {
		if got := reasoningFromResponse(tc.raw); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func boolPtr(v bool) *bool    { return &v }
func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }
