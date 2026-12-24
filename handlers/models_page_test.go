package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/models"
)

type fakeInventory struct{ inv backend.Inventory }

func (f fakeInventory) Inventory(context.Context) backend.Inventory { return f.inv }

func TestModelsPage(t *testing.T) {
	inv := backend.Inventory{
		Aliases: []backend.InventoryEntry{
			{Name: "house", Alias: true, BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true,
				Info: models.ModelInfo{ContextLength: 558144}},
			{Name: "homeassistant", Alias: true, BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true,
				Info: models.ModelInfo{ContextLength: 558144}},
			{Name: "offline", Alias: true, BackendName: "gemma", BackendType: "openai", Model: "gemma4-31b", Allowed: true},
		},
		Models: []backend.InventoryEntry{
			{Name: "qwen4-35b-a3b", BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true},
			{Name: "gemma4:31b", BackendName: "ollama", BackendType: "ollama", Model: "gemma4:31b", Live: true, Allowed: true,
				Info: models.ModelInfo{Details: models.ModelDetails{Family: "gemma4", ParameterSize: "31B", QuantizationLevel: "Q4_K_M"}}},
			{Name: "qwen4-35b-a3b", BackendName: "ollama", BackendType: "ollama", Model: "qwen4-35b-a3b", Live: true, Allowed: true, ShadowedBy: "vllm"},
			{Name: "ministral:fp16", BackendName: "ollama", BackendType: "ollama", Model: "ministral:fp16", Live: true},
		},
		Backends: []backend.BackendStatus{
			{Name: "vllm", Type: "openai", Reachable: true, ModelCount: 1},
			{Name: "ollama", Type: "ollama", Reachable: true, ModelCount: 3},
			{Name: "gemma", Type: "openai", Error: "dial tcp: connection refused"},
		},
	}
	cfg := &config.Config{
		Backends: map[string]*config.BackendConfig{
			"ollama": {Type: "ollama", Endpoint: "http://ai.lemon.com:11434/"},
			"vllm": {Type: "openai", Endpoint: "http://qwen4-trial:8000", PublicEndpoint: "http://ai.lemon.com:8012", Models: map[string]*config.ModelSettings{
				"qwen4-35b-a3b": {ToolBlacklist: []string{"HassMediaSearchAndPlay"}, MaxTokensPolicy: "drop_above", MaxTokensLimit: 8000},
			}},
		},
		Aliases: map[string]config.AliasConfig{
			"house": {Backend: "vllm", Model: "qwen4-35b-a3b"},
			"homeassistant": {
				Backend: "vllm",
				Model:   "qwen4-35b-a3b",
				ModelSettingsOverride: config.ModelSettingsOverride{
					ExtraBody: map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": false}},
				},
			},
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/models", nil)
	req.Host = "proxy.lan:11435"
	NewModelsPageHandler(fakeInventory{inv}, cfg).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{
		"3 aliases", "3 listed models", "1 hidden",
		"house", "homeassistant", "→ qwen4-35b-a3b", "558144",
		"Target not running",
		"gemma4 · 31B · Q4_K_M",
		"Shadowed by vllm",
		"Hidden (not in allowed_models)", `data-hidden="1"`,
		"tool_blacklist: HassMediaSearchAndPlay", "max_tokens_policy: drop_above 8000",
		`extra_body: {&#34;chat_template_kwargs&#34;:{&#34;enable_thinking&#34;:false}}`,
		"unreachable", "dial tcp: connection refused", "1 model<", "3 models",
		// Connection details: proxy URL from the request, direct URL from
		// public_endpoint when set, else endpoint (trailing slash trimmed).
		"http://proxy.lan:11435/v1", "http://ai.lemon.com:8012/v1", "http://ai.lemon.com:11434/v1",
		"Copy for agent",
		"Through the proxy this name goes to backend vllm, not ollama.",
		"Not available through the proxy (not in this backend&#39;s allowed_models).",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("models page missing %q", want)
		}
	}
	if strings.Contains(body, "<no value>") {
		t.Error("models page rendered a missing template value")
	}
	// Aliases come before models.
	if strings.Index(body, ">offline<") > strings.Index(body, ">gemma4:31b<") {
		t.Error("aliases should be listed before models")
	}
}

func TestModelsPageEmpty(t *testing.T) {
	rec := httptest.NewRecorder()
	NewModelsPageHandler(fakeInventory{}, &config.Config{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/models", nil))
	if !strings.Contains(rec.Body.String(), "No aliases configured") {
		t.Fatalf("empty page body = %s", rec.Body.String())
	}
}

func TestModelsPageCopyText(t *testing.T) {
	cfg := &config.Config{Backends: map[string]*config.BackendConfig{
		"vllm":   {Type: "openai", Endpoint: "http://qwen4-trial:8000", PublicEndpoint: "http://ai.lemon.com:8012"},
		"ollama": {Type: "ollama", Endpoint: "http://ai.lemon.com:11434"},
	}}
	inv := backend.Inventory{
		Aliases: []backend.InventoryEntry{
			{Name: "house", Alias: true, BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true,
				Info: models.ModelInfo{ContextLength: 558144}},
		},
		Models: []backend.InventoryEntry{
			{Name: "llama3.2:3b", BackendName: "ollama", BackendType: "ollama", Model: "llama3.2:3b", Live: true, Allowed: true},
			{Name: "big:fp16", BackendName: "ollama", BackendType: "ollama", Model: "big:fp16", Live: true},
		},
	}
	data := NewModelsPageHandler(fakeInventory{inv}, cfg).pageData(inv, "http://proxy.lan:11435")

	want := `Model "house": proxy alias for "qwen4-35b-a3b" on backend vllm (openai)
Context length: 558144 tokens
No API key needed (send any placeholder if a tool insists on one).

Through the LLM proxy (recommended):
- OpenAI-compatible API: base URL http://proxy.lan:11435/v1, model "house"
- Ollama API: base URL http://proxy.lan:11435, model "house"

Direct to the backend (bypasses the proxy, its logging and settings):
- OpenAI-compatible API: base URL http://ai.lemon.com:8012/v1, model "qwen4-35b-a3b"`
	if got := data.Rows[0].CopyText; got != want {
		t.Errorf("alias CopyText =\n%s\nwant\n%s", got, want)
	}

	ollama := data.Rows[1].CopyText
	for _, s := range []string{
		`- Ollama API: base URL http://ai.lemon.com:11434, model "llama3.2:3b"`,
		`- OpenAI-compatible API: base URL http://ai.lemon.com:11434/v1, model "llama3.2:3b"`,
	} {
		if !strings.Contains(ollama, s) {
			t.Errorf("ollama CopyText missing %q:\n%s", s, ollama)
		}
	}

	hidden := data.Rows[2]
	if hidden.ProxyModel != "" || strings.Contains(hidden.CopyText, "http://proxy.lan") {
		t.Errorf("hidden model offers a proxy URL: %+v", hidden)
	}
	if !strings.Contains(hidden.CopyText, "Not available through the proxy") {
		t.Errorf("hidden CopyText = %s", hidden.CopyText)
	}
}

func TestModelsPageAliasEffectiveSettingsCopyText(t *testing.T) {
	cfg := &config.Config{
		Backends: map[string]*config.BackendConfig{
			"vllm": {Type: "openai", Endpoint: "http://qwen4-trial:8000", Models: map[string]*config.ModelSettings{
				"qwen4-35b-a3b": {ForcePromptCache: true},
			}},
		},
		Aliases: map[string]config.AliasConfig{
			"coding": {Backend: "vllm", Model: "qwen4-35b-a3b"},
			"homeassistant": {
				Backend: "vllm",
				Model:   "qwen4-35b-a3b",
				ModelSettingsOverride: config.ModelSettingsOverride{
					ToolBlacklist: &[]string{"HassMediaSearchAndPlay"},
					ExtraBody:     map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": false}},
				},
			},
		},
	}
	inv := backend.Inventory{
		Aliases: []backend.InventoryEntry{
			{Name: "coding", Alias: true, BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true},
			{Name: "homeassistant", Alias: true, BackendName: "vllm", BackendType: "openai", Model: "qwen4-35b-a3b", Live: true, Allowed: true},
		},
	}
	data := NewModelsPageHandler(fakeInventory{inv}, cfg).pageData(inv, "http://proxy.lan:11435")

	codingCopy := data.Rows[0].CopyText
	if !strings.Contains(codingCopy, "- The proxy applies: force_prompt_cache") || strings.Contains(codingCopy, "extra_body") {
		t.Fatalf("coding CopyText unexpected:\n%s", codingCopy)
	}
	haCopy := data.Rows[1].CopyText
	wantLine := `- The proxy applies: force_prompt_cache; tool_blacklist: HassMediaSearchAndPlay; extra_body: {"chat_template_kwargs":{"enable_thinking":false}}`
	if !strings.Contains(haCopy, wantLine) {
		t.Fatalf("homeassistant CopyText missing %q:\n%s", wantLine, haCopy)
	}
}
