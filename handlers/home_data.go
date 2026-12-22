package handlers

import (
	"fmt"
	"sort"
	"strings"

	"llm_proxy/config"
)

// HomeBackend is one backend as shown on the home page.
type HomeBackend struct {
	Name     string
	Type     string
	Endpoint string
	Timeout  int
	// AllowedModels is nil when every model is allowed.
	AllowedModels []string
	Models        []HomeModel
}

// HomeModel is one model's settings, summarised for display.
type HomeModel struct {
	Name     string
	Settings []string // e.g. "gemma_4_fix", "stream_override: always"
}

// HomeAlias is one alias as shown on the home page.
type HomeAlias struct {
	Name    string
	Backend string
	Model   string
}

// NewHomeData builds the template data for the home page from the config.
func NewHomeData(cfg *config.Config) map[string]interface{} {
	backends := make([]HomeBackend, 0, len(cfg.BackendOrder))
	for _, name := range cfg.BackendOrder {
		b := cfg.Backends[name]
		hb := HomeBackend{Name: name, Type: b.Type, Endpoint: b.Endpoint, Timeout: b.Timeout, AllowedModels: b.AllowedModels}
		for _, model := range sortedKeys(b.Models) {
			hb.Models = append(hb.Models, HomeModel{Name: model, Settings: describeSettings(*b.Models[model])})
		}
		backends = append(backends, hb)
	}

	aliases := make([]HomeAlias, 0, len(cfg.Aliases))
	for _, name := range sortedKeys(cfg.Aliases) {
		a := cfg.Aliases[name]
		aliases = append(aliases, HomeAlias{Name: name, Backend: a.Backend, Model: a.Model})
	}

	return map[string]interface{}{
		"Backends":            backends,
		"Aliases":             aliases,
		"ServerHost":          cfg.Server.Host,
		"ServerPort":          cfg.Server.Port,
		"DatabasePath":        cfg.Database.Path,
		"EnableCORS":          cfg.Server.EnableCORS,
		"LogMessages":         cfg.Server.LogMessages,
		"LogRawRequests":      cfg.Server.LogRawRequests,
		"LogRawResponses":     cfg.Server.LogRawResponses,
		"Verbose":             cfg.Server.Verbose,
		"DatabaseMaxRequests": cfg.Database.MaxRequests,
		"DatabaseCleanupMins": cfg.Database.CleanupInterval,
	}
}

// describeSettings lists the settings that differ from the defaults.
func describeSettings(s config.ModelSettings) []string {
	var out []string
	if s.Gemma4Fix {
		out = append(out, "gemma_4_fix")
	}
	if s.ForcePromptCache {
		out = append(out, "force_prompt_cache")
	}
	if len(s.ToolBlacklist) > 0 {
		out = append(out, "tool_blacklist: "+strings.Join(s.ToolBlacklist, ", "))
	}
	if s.StreamOverride != "" && s.StreamOverride != "passthrough" {
		out = append(out, "stream_override: "+s.StreamOverride)
	}
	switch s.MaxTokensPolicy {
	case "drop":
		out = append(out, "max_tokens_policy: drop")
	case "drop_above":
		out = append(out, fmt.Sprintf("max_tokens_policy: drop_above %d", s.MaxTokensLimit))
	}
	if s.OllamaThinking != "" && s.OllamaThinking != "passthrough" {
		out = append(out, "ollama_thinking: "+s.OllamaThinking)
	}
	if s.ChatTextInjection.Text != "" {
		out = append(out, fmt.Sprintf("chat_text_injection (%s): %s", s.ChatTextInjection.Mode, s.ChatTextInjection.Text))
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
