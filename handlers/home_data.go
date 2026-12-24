package handlers

import (
	"encoding/json"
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
	Name      string
	Backend   string
	Model     string
	Overrides []string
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
		aliases = append(aliases, HomeAlias{
			Name:      name,
			Backend:   a.Backend,
			Model:     a.Model,
			Overrides: describeOverrides(a.ModelSettingsOverride),
		})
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
	if len(s.ExtraBody) > 0 {
		if data, err := json.Marshal(s.ExtraBody); err == nil {
			out = append(out, "extra_body: "+string(data))
		}
	}
	return out
}

// describeOverrides lists the settings explicitly overridden on an alias.
func describeOverrides(o config.ModelSettingsOverride) []string {
	var out []string
	if o.Gemma4Fix != nil {
		if *o.Gemma4Fix {
			out = append(out, "gemma_4_fix")
		} else {
			out = append(out, "gemma_4_fix: false")
		}
	}
	if o.ForcePromptCache != nil {
		if *o.ForcePromptCache {
			out = append(out, "force_prompt_cache")
		} else {
			out = append(out, "force_prompt_cache: false")
		}
	}
	if o.ToolBlacklist != nil {
		if len(*o.ToolBlacklist) == 0 {
			out = append(out, "tool_blacklist: []")
		} else {
			out = append(out, "tool_blacklist: "+strings.Join(*o.ToolBlacklist, ", "))
		}
	}
	if o.StreamOverride != nil {
		out = append(out, "stream_override: "+*o.StreamOverride)
	}
	limitShown := false
	if o.MaxTokensPolicy != nil {
		if *o.MaxTokensPolicy == "drop_above" && o.MaxTokensLimit != nil {
			out = append(out, fmt.Sprintf("max_tokens_policy: drop_above %d", *o.MaxTokensLimit))
			limitShown = true
		} else {
			out = append(out, "max_tokens_policy: "+*o.MaxTokensPolicy)
		}
	}
	if o.MaxTokensLimit != nil && !limitShown {
		out = append(out, fmt.Sprintf("max_tokens_limit: %d", *o.MaxTokensLimit))
	}
	if o.OllamaThinking != nil {
		out = append(out, "ollama_thinking: "+*o.OllamaThinking)
	}
	if o.ChatTextInjection != nil {
		switch {
		case o.ChatTextInjection.Text != nil && *o.ChatTextInjection.Text == "":
			out = append(out, "chat_text_injection: disabled")
		case o.ChatTextInjection.Text != nil && o.ChatTextInjection.Mode != nil:
			out = append(out, fmt.Sprintf("chat_text_injection (%s): %s", *o.ChatTextInjection.Mode, *o.ChatTextInjection.Text))
		case o.ChatTextInjection.Text != nil:
			out = append(out, "chat_text_injection: "+*o.ChatTextInjection.Text)
		case o.ChatTextInjection.Mode != nil:
			out = append(out, "chat_text_injection.mode: "+*o.ChatTextInjection.Mode)
		}
	}
	if len(o.ExtraBody) > 0 {
		if data, err := json.Marshal(o.ExtraBody); err == nil {
			out = append(out, "extra_body: "+string(data))
		}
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
