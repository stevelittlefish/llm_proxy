package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const minimalBackend = `
[backends.main]
type = "openai"
endpoint = "http://localhost:8008"
`

func TestLoadMultiBackendConfig(t *testing.T) {
	path := writeTestConfig(t, `
[backends.seaslug]
type = "openai"
endpoint = "http://seaslug:8008"
timeout = 120

[backends.strix]
type = "openai"
endpoint = "http://strix:8080"

[backends.ollama]
type = "ollama"
endpoint = "http://ollama:11434"

[aliases]
house = { backend = "seaslug", model = "qwen4-32b" }
coding-fast = { backend = "ollama", model = "qwen4:8b" }

[backends.seaslug.models."gemma4-31b"]
gemma_4_fix = true
force_prompt_cache = true
tool_blacklist = ["shell"]
stream_override = "always"
max_tokens_policy = "drop_above"
max_tokens_limit = 8192

[backends.seaslug.models."gemma4-31b".chat_text_injection]
text = "/nothink"
mode = "system"

[backends.ollama.models."qwen4:8b"]
ollama_thinking = "off"
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if want := []string{"seaslug", "strix", "ollama"}; !reflect.DeepEqual(cfg.BackendOrder, want) {
		t.Fatalf("BackendOrder = %v, want %v", cfg.BackendOrder, want)
	}
	if got := cfg.Backends["seaslug"]; got.Type != "openai" || got.Endpoint != "http://seaslug:8008" || got.Timeout != 120 {
		t.Fatalf("seaslug backend = %+v", got)
	}
	if got := cfg.Backends["strix"].Timeout; got != 300 {
		t.Fatalf("strix timeout = %d, want default 300", got)
	}
	if got := cfg.Aliases["house"]; !reflect.DeepEqual(got, AliasConfig{Backend: "seaslug", Model: "qwen4-32b"}) {
		t.Fatalf("house alias = %+v", got)
	}
	if got := cfg.Aliases["coding-fast"]; !reflect.DeepEqual(got, AliasConfig{Backend: "ollama", Model: "qwen4:8b"}) {
		t.Fatalf("coding-fast alias = %+v", got)
	}

	gemma := cfg.ModelSettings("seaslug", "gemma4-31b")
	want := ModelSettings{
		Gemma4Fix:        true,
		ForcePromptCache: true,
		ToolBlacklist:    []string{"shell"},
		StreamOverride:   "always",
		MaxTokensPolicy:  "drop_above",
		MaxTokensLimit:   8192,
		OllamaThinking:   "passthrough",
		ChatTextInjection: ChatTextInjectionConfig{
			Text: "/nothink",
			Mode: "system",
		},
	}
	if !reflect.DeepEqual(gemma, want) {
		t.Fatalf("gemma settings = %+v, want %+v", gemma, want)
	}

	qwen := cfg.ModelSettings("ollama", "qwen4:8b")
	if qwen.OllamaThinking != "off" || qwen.StreamOverride != "passthrough" || qwen.ChatTextInjection.Mode != "last" {
		t.Fatalf("qwen settings = %+v, want thinking off with defaults", qwen)
	}
}

func TestModelSettingsAreExactMatchPerBackend(t *testing.T) {
	path := writeTestConfig(t, `
[backends.a]
type = "openai"
endpoint = "http://a"

[backends.b]
type = "openai"
endpoint = "http://b"

[backends.a.models."gemma4-31b"]
gemma_4_fix = true
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if !cfg.ModelSettings("a", "gemma4-31b").Gemma4Fix {
		t.Fatal("a/gemma4-31b: Gemma4Fix = false, want true")
	}
	for _, tc := range []struct{ backend, model string }{
		{"b", "gemma4-31b"},     // same model, other backend
		{"a", "gemma4-31b-q4"},  // similar name
		{"a", "GEMMA4-31B"},     // case differs
		{"missing", "anything"}, // unknown backend
	} {
		got := cfg.ModelSettings(tc.backend, tc.model)
		if !reflect.DeepEqual(got, DefaultModelSettings()) {
			t.Fatalf("%s/%s settings = %+v, want defaults", tc.backend, tc.model, got)
		}
	}
}

func TestLoadAllowedModels(t *testing.T) {
	cfg, err := Load(writeTestConfig(t, `
[backends.ollama]
type = "ollama"
endpoint = "http://o"
allowed_models = ["gemma4:31b", "hf.co/x/y:Q4_K_M"]
public_endpoint = "http://ai.lemon.com:11434"

[backends.vllm]
type = "openai"
endpoint = "http://v"
`))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := []string{"gemma4:31b", "hf.co/x/y:Q4_K_M"}; !reflect.DeepEqual(cfg.Backends["ollama"].AllowedModels, want) {
		t.Fatalf("AllowedModels = %v, want %v", cfg.Backends["ollama"].AllowedModels, want)
	}
	if got := cfg.Backends["ollama"].PublicEndpoint; got != "http://ai.lemon.com:11434" {
		t.Fatalf("PublicEndpoint = %q", got)
	}
	if cfg.Backends["vllm"].AllowedModels != nil {
		t.Fatalf("AllowedModels when omitted = %v, want nil (all allowed)", cfg.Backends["vllm"].AllowedModels)
	}
}

func TestDefaultModelSettings(t *testing.T) {
	got := DefaultModelSettings()
	if got.StreamOverride != "passthrough" || got.MaxTokensPolicy != "preserve" ||
		got.OllamaThinking != "passthrough" || got.ChatTextInjection.Mode != "last" {
		t.Fatalf("DefaultModelSettings() = %+v", got)
	}
	if got.Gemma4Fix || got.ForcePromptCache || got.ChatTextInjection.Text != "" || len(got.ToolBlacklist) != 0 {
		t.Fatalf("DefaultModelSettings() enables a tweak: %+v", got)
	}
}

func TestLoadAppliesOperationalDefaults(t *testing.T) {
	cfg, err := Load(writeTestConfig(t, minimalBackend))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Host != "0.0.0.0" {
		t.Fatalf("Server.Host = %q, want 0.0.0.0", cfg.Server.Host)
	}
	if cfg.Server.Port != 11434 {
		t.Fatalf("Server.Port = %d, want 11434", cfg.Server.Port)
	}
	if cfg.Backends["main"].Timeout != 300 {
		t.Fatalf("Timeout = %d, want 300", cfg.Backends["main"].Timeout)
	}
	if cfg.Database.Path != "./llm_proxy.db" {
		t.Fatalf("Database.Path = %q, want ./llm_proxy.db", cfg.Database.Path)
	}
	if cfg.Database.MaxRequests != 100 || cfg.Database.CleanupInterval != 5 {
		t.Fatalf("database cleanup defaults = (%d, %d), want (100, 5)", cfg.Database.MaxRequests, cfg.Database.CleanupInterval)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "no backends",
			content: "[server]\nport = 1234\n",
			wantErr: "no backends configured",
		},
		{
			name:    "unknown key",
			content: minimalBackend + "unexpected = true\n",
			wantErr: "unknown keys",
		},
		{
			name:    "invalid backend type",
			content: "[backends.main]\ntype = \"lmstudio\"\nendpoint = \"http://x\"\n",
			wantErr: "backends.main.type",
		},
		{
			name:    "missing endpoint",
			content: "[backends.main]\ntype = \"openai\"\n",
			wantErr: "backends.main.endpoint",
		},
		{
			name:    "empty allowed_models",
			content: minimalBackend + "allowed_models = []\n",
			wantErr: "backends.main.allowed_models: empty list",
		},
		{
			name:    "empty name in allowed_models",
			content: minimalBackend + "allowed_models = [\"a\", \"\"]\n",
			wantErr: "backends.main.allowed_models: empty model name",
		},
		{
			name:    "alias to unknown backend",
			content: minimalBackend + "[aliases]\nhouse = { backend = \"nope\", model = \"m\" }\n",
			wantErr: `aliases.house: unknown backend "nope"`,
		},
		{
			name:    "alias without model",
			content: minimalBackend + "[aliases]\nhouse = { backend = \"main\" }\n",
			wantErr: "aliases.house: model is required",
		},
		{
			name:    "unknown model setting",
			content: minimalBackend + "[backends.main.models.\"m\"]\nmystery = 1\n",
			wantErr: "unknown keys",
		},
		{
			name:    "invalid stream_override",
			content: minimalBackend + "[backends.main.models.\"m\"]\nstream_override = \"sometimes\"\n",
			wantErr: `backends.main.models."m".stream_override`,
		},
		{
			name:    "invalid max_tokens_policy",
			content: minimalBackend + "[backends.main.models.\"m\"]\nmax_tokens_policy = \"clamp\"\n",
			wantErr: `backends.main.models."m".max_tokens_policy`,
		},
		{
			name:    "negative max_tokens_limit",
			content: minimalBackend + "[backends.main.models.\"m\"]\nmax_tokens_limit = -1\n",
			wantErr: `backends.main.models."m".max_tokens_limit`,
		},
		{
			name:    "invalid chat_text_injection mode",
			content: minimalBackend + "[backends.main.models.\"m\".chat_text_injection]\ntext = \"x\"\nmode = \"middle\"\n",
			wantErr: `backends.main.models."m".chat_text_injection.mode`,
		},
		{
			name:    "invalid ollama_thinking",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[backends.o.models.\"m\"]\nollama_thinking = \"false\"\n",
			wantErr: `backends.o.models."m".ollama_thinking`,
		},
		{
			name:    "ollama_thinking on openai backend",
			content: minimalBackend + "[backends.main.models.\"m\"]\nollama_thinking = \"off\"\n",
			wantErr: "only supported on ollama backends",
		},
		{
			name:    "gemma_4_fix on ollama backend",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[backends.o.models.\"m\"]\ngemma_4_fix = true\n",
			wantErr: "gemma_4_fix: only supported on openai backends",
		},
		{
			name:    "force_prompt_cache on ollama backend",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[backends.o.models.\"m\"]\nforce_prompt_cache = true\n",
			wantErr: "force_prompt_cache: only supported on openai backends",
		},
		{
			name:    "extra_body on ollama backend model",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[backends.o.models.\"m\"]\nextra_body = { reasoning_effort = \"low\" }\n",
			wantErr: "extra_body: only supported on openai backends",
		},
		{
			name:    "unknown key on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nmystery = 1\n",
			wantErr: "unknown keys",
		},
		{
			name:    "misplaced extra_body on backend",
			content: minimalBackend + "extra_body = { a = 1 }\n",
			wantErr: "unknown keys",
		},
		{
			name:    "typo extra_bdy on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nextra_bdy = { a = 1 }\n",
			wantErr: "unknown keys",
		},
		{
			name:    "invalid stream_override on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nstream_override = \"sometimes\"\n",
			wantErr: "aliases.ha.stream_override",
		},
		{
			name:    "invalid max_tokens_policy on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nmax_tokens_policy = \"clamp\"\n",
			wantErr: "aliases.ha.max_tokens_policy",
		},
		{
			name:    "negative max_tokens_limit on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nmax_tokens_limit = -5\n",
			wantErr: "aliases.ha.max_tokens_limit",
		},
		{
			name:    "invalid chat_text_injection mode on alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\n[aliases.ha.chat_text_injection]\nmode = \"middle\"\n",
			wantErr: "aliases.ha.chat_text_injection.mode",
		},
		{
			name:    "invalid ollama_thinking on alias",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[aliases.ha]\nbackend = \"o\"\nmodel = \"m\"\nollama_thinking = \"nope\"\n",
			wantErr: "aliases.ha.ollama_thinking",
		},
		{
			name:    "ollama_thinking on openai alias",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nollama_thinking = \"off\"\n",
			wantErr: "aliases.ha.ollama_thinking: only supported on ollama backends",
		},
		{
			name:    "gemma_4_fix on ollama alias",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[aliases.ha]\nbackend = \"o\"\nmodel = \"m\"\ngemma_4_fix = true\n",
			wantErr: "aliases.ha.gemma_4_fix: only supported on openai backends",
		},
		{
			name:    "force_prompt_cache on ollama alias",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[aliases.ha]\nbackend = \"o\"\nmodel = \"m\"\nforce_prompt_cache = true\n",
			wantErr: "aliases.ha.force_prompt_cache: only supported on openai backends",
		},
		{
			name:    "extra_body on ollama alias",
			content: "[backends.o]\ntype = \"ollama\"\nendpoint = \"http://o\"\n[aliases.ha]\nbackend = \"o\"\nmodel = \"m\"\nextra_body = { reasoning_effort = \"low\" }\n",
			wantErr: "aliases.ha.extra_body: only supported on openai backends",
		},
		{
			name:    "non-JSON extra_body float nan",
			content: minimalBackend + "[aliases.ha]\nbackend = \"main\"\nmodel = \"m\"\nextra_body = { temperature = nan }\n",
			wantErr: "aliases.ha.extra_body: invalid JSON value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeTestConfig(t, tt.content))
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadRejectsLegacyConfigWithTranslation(t *testing.T) {
	path := writeTestConfig(t, `
[server]
port = 11434

[backend]
type = "openai"
endpoint = "http://localhost:8008"
timeout = 120
tool_blacklist = ["shell"]

[backend_openai]
force_prompt_cache = true

[request_sanitization]
max_tokens_policy = "drop_above"
max_tokens_limit = 4096

[chat_text_injection]
enabled = true
text = "/nothink"
mode = "system"

[stream_override]
mode = "always"

[gemma_4_fix]
enabled = true
`)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() error = nil, want legacy config error")
	}
	msg := err.Error()
	for _, want := range []string{
		"old single-backend config format",
		migrationDocsURL,
		"[backends.main]",
		`endpoint = "http://localhost:8008"`,
		"timeout = 120",
		`[backends.main.models."YOUR-MODEL-NAME"]`,
		"gemma_4_fix = true",
		"force_prompt_cache = true",
		`tool_blacklist = ["shell"]`,
		`stream_override = "always"`,
		`max_tokens_policy = "drop_above"`,
		"max_tokens_limit = 4096",
		`[backends.main.models."YOUR-MODEL-NAME".chat_text_injection]`,
		`text = "/nothink"`,
		`mode = "system"`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("legacy error missing %q; got:\n%s", want, msg)
		}
	}
}

// The translated snippet must itself load once the placeholder model name
// and the rest of the file are in place.
func TestLegacyTranslationLoads(t *testing.T) {
	legacy := writeTestConfig(t, `
[backend]
type = "openai"
endpoint = "http://localhost:8008"

[chat_text_injection]
enabled = true
text = "/nothink"

[gemma_4_fix]
enabled = true
`)

	translated, err := translateLegacyConfig(legacy)
	if err != nil {
		t.Fatalf("translateLegacyConfig() error = %v", err)
	}
	cfg, err := Load(writeTestConfig(t, translated))
	if err != nil {
		t.Fatalf("Load(translated) error = %v\n%s", err, translated)
	}
	s := cfg.ModelSettings("main", "YOUR-MODEL-NAME")
	if !s.Gemma4Fix || s.ChatTextInjection.Text != "/nothink" {
		t.Fatalf("translated settings = %+v", s)
	}
}

func TestLegacyTranslationWithoutTweaks(t *testing.T) {
	legacy := writeTestConfig(t, `
[backend]
type = "ollama"
endpoint = "http://localhost:11434"

[chat_text_injection]
enabled = false
text = "/nothink"
`)

	translated, err := translateLegacyConfig(legacy)
	if err != nil {
		t.Fatalf("translateLegacyConfig() error = %v", err)
	}
	if strings.Contains(translated, "YOUR-MODEL-NAME") {
		t.Fatalf("translation has a model block with no tweaks to put in it:\n%s", translated)
	}
	if _, err := Load(writeTestConfig(t, translated)); err != nil {
		t.Fatalf("Load(translated) error = %v\n%s", err, translated)
	}
}

func TestLoadAliasOverridesAndEffectiveSettings(t *testing.T) {
	path := writeTestConfig(t, `
[backends.qwen4-trial]
type = "openai"
endpoint = "http://qwen4-trial:8000"

[backends.qwen4-trial.models."qwen4-35b-a3b"]
gemma_4_fix = true
force_prompt_cache = true
tool_blacklist = ["default_tool"]
stream_override = "always"
max_tokens_policy = "drop_above"
max_tokens_limit = 16000
extra_body = { chat_template_kwargs = { enable_thinking = true, keep_me = "yes" }, top_k = 20 }

[backends.qwen4-trial.models."qwen4-35b-a3b".chat_text_injection]
text = "/think"
mode = "system"

[aliases]
coding = { backend = "qwen4-trial", model = "qwen4-35b-a3b" }

[aliases.homeassistant]
backend = "qwen4-trial"
model = "qwen4-35b-a3b"
gemma_4_fix = false
tool_blacklist = ["HassMediaSearchAndPlay"]
max_tokens_policy = "drop_above"
max_tokens_limit = 8000
extra_body = { chat_template_kwargs = { enable_thinking = false }, reasoning_effort = "low" }

[aliases.homeassistant.chat_text_injection]
text = ""

[aliases.clear_tools]
backend = "qwen4-trial"
model = "qwen4-35b-a3b"
tool_blacklist = []

[aliases.subtable_extra]
backend = "qwen4-trial"
model = "qwen4-35b-a3b"

[aliases.subtable_extra.extra_body.chat_template_kwargs]
enable_thinking = false
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	// coding alias has no overrides: inherits all model settings unchanged.
	coding := cfg.EffectiveSettings("qwen4-trial", "qwen4-35b-a3b", "coding")
	wantCoding := ModelSettings{
		Gemma4Fix:        true,
		ForcePromptCache: true,
		ToolBlacklist:    []string{"default_tool"},
		StreamOverride:   "always",
		MaxTokensPolicy:  "drop_above",
		MaxTokensLimit:   16000,
		OllamaThinking:   "passthrough",
		ChatTextInjection: ChatTextInjectionConfig{
			Text: "/think",
			Mode: "system",
		},
		ExtraBody: map[string]any{
			"chat_template_kwargs": map[string]any{
				"enable_thinking": true,
				"keep_me":         "yes",
			},
			"top_k": int64(20),
		},
	}
	if !reflect.DeepEqual(coding, wantCoding) {
		t.Fatalf("coding effective settings =\n%+v\nwant\n%+v", coding, wantCoding)
	}

	// homeassistant alias overrides specified fields (including falsy/empty ones)
	// and deep-merges extra_body on top of model extra_body.
	ha := cfg.EffectiveSettings("qwen4-trial", "qwen4-35b-a3b", "homeassistant")
	wantHA := ModelSettings{
		Gemma4Fix:        false,
		ForcePromptCache: true, // inherited
		ToolBlacklist:    []string{"HassMediaSearchAndPlay"},
		StreamOverride:   "always", // inherited
		MaxTokensPolicy:  "drop_above",
		MaxTokensLimit:   8000,
		OllamaThinking:   "passthrough",
		ChatTextInjection: ChatTextInjectionConfig{
			Text: "",       // explicitly cleared
			Mode: "system", // inherited
		},
		ExtraBody: map[string]any{
			"chat_template_kwargs": map[string]any{
				"enable_thinking": false,
				"keep_me":         "yes",
			},
			"top_k":            int64(20),
			"reasoning_effort": "low",
		},
	}
	if !reflect.DeepEqual(ha, wantHA) {
		t.Fatalf("homeassistant effective settings =\n%+v\nwant\n%+v", ha, wantHA)
	}

	// clear_tools alias explicitly clears the model's tool_blacklist.
	cleared := cfg.EffectiveSettings("qwen4-trial", "qwen4-35b-a3b", "clear_tools")
	if len(cleared.ToolBlacklist) != 0 {
		t.Fatalf("clear_tools ToolBlacklist = %v, want empty", cleared.ToolBlacklist)
	}

	// subtable_extra uses nested TOML subtable syntax for extra_body.
	subtable := cfg.EffectiveSettings("qwen4-trial", "qwen4-35b-a3b", "subtable_extra")
	if got := subtable.ExtraBody["chat_template_kwargs"].(map[string]any)["enable_thinking"]; got != false {
		t.Fatalf("subtable_extra enable_thinking = %v, want false", got)
	}

	// Mutating returned ExtraBody must not mutate stored config.
	ha.ExtraBody["chat_template_kwargs"].(map[string]any)["enable_thinking"] = true
	haAgain := cfg.EffectiveSettings("qwen4-trial", "qwen4-35b-a3b", "homeassistant")
	if got := haAgain.ExtraBody["chat_template_kwargs"].(map[string]any)["enable_thinking"]; got != false {
		t.Fatalf("mutated config ExtraBody: got %v, want false", got)
	}
}

func writeTestConfig(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}
	return path
}
