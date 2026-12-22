package config

// Detection of the pre-multi-backend config format, and a best-effort
// translation printed in the startup error. This file is the only place
// that knows about the old format: nothing else reads it.

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

const migrationDocsURL = "https://github.com/stevelittlefish/llm_proxy#migrating-from-the-single-backend-config"

// legacySections are top-level tables that only exist in the old format.
var legacySections = map[string]bool{
	"backend":              true,
	"backend_openai":       true,
	"request_sanitization": true,
	"chat_text_injection":  true,
	"stream_override":      true,
	"ollama_overrides":     true,
	"gemma_4_fix":          true,
}

func isLegacyConfig(metadata toml.MetaData) bool {
	for _, key := range metadata.Undecoded() {
		if len(key) > 0 && legacySections[key[0]] {
			return true
		}
	}
	return false
}

func legacyConfigError(path string) error {
	msg := fmt.Sprintf("%s uses the old single-backend config format, which is no longer supported.\n"+
		"See %s\n", path, migrationDocsURL)

	translated, err := translateLegacyConfig(path)
	if err != nil {
		return fmt.Errorf("%s(could not build a suggested translation: %v)", msg, err)
	}
	return fmt.Errorf("%s\nSuggested replacement for the [backend] and tweak sections "+
		"(keep [server] and [database] as they are):\n\n%s", msg, translated)
}

type legacyConfig struct {
	Backend struct {
		Type          string   `toml:"type"`
		Endpoint      string   `toml:"endpoint"`
		Timeout       int      `toml:"timeout"`
		ToolBlacklist []string `toml:"tool_blacklist"`
	} `toml:"backend"`
	BackendOpenAI struct {
		ForcePromptCache bool `toml:"force_prompt_cache"`
	} `toml:"backend_openai"`
	RequestSanitization struct {
		MaxTokensPolicy string `toml:"max_tokens_policy"`
		MaxTokensLimit  int    `toml:"max_tokens_limit"`
	} `toml:"request_sanitization"`
	ChatTextInjection struct {
		Enabled bool   `toml:"enabled"`
		Text    string `toml:"text"`
		Mode    string `toml:"mode"`
	} `toml:"chat_text_injection"`
	StreamOverride struct {
		Mode string `toml:"mode"`
	} `toml:"stream_override"`
	OllamaOverrides struct {
		Thinking string `toml:"thinking"`
	} `toml:"ollama_overrides"`
	Gemma4Fix struct {
		Enabled bool `toml:"enabled"`
	} `toml:"gemma_4_fix"`
}

// translateLegacyConfig renders the old [backend] and global tweak sections
// in the new format. The old tweaks were global, so they become a settings
// block for a placeholder model name the user has to fill in.
func translateLegacyConfig(path string) (string, error) {
	var old legacyConfig
	if _, err := toml.DecodeFile(path, &old); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("[backends.main]\n")
	fmt.Fprintf(&b, "type = %q\n", old.Backend.Type)
	fmt.Fprintf(&b, "endpoint = %q\n", old.Backend.Endpoint)
	if old.Backend.Timeout != 0 {
		fmt.Fprintf(&b, "timeout = %d\n", old.Backend.Timeout)
	}

	var settings []string
	add := func(format string, args ...interface{}) {
		settings = append(settings, fmt.Sprintf(format, args...))
	}
	if old.Gemma4Fix.Enabled {
		add("gemma_4_fix = true")
	}
	if old.BackendOpenAI.ForcePromptCache {
		add("force_prompt_cache = true")
	}
	if len(old.Backend.ToolBlacklist) > 0 {
		quoted := make([]string, len(old.Backend.ToolBlacklist))
		for i, name := range old.Backend.ToolBlacklist {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		add("tool_blacklist = [%s]", strings.Join(quoted, ", "))
	}
	if m := old.StreamOverride.Mode; m != "" && m != "passthrough" {
		add("stream_override = %q", m)
	}
	if p := old.RequestSanitization.MaxTokensPolicy; p != "" && p != "preserve" {
		add("max_tokens_policy = %q", p)
		if p == "drop_above" {
			add("max_tokens_limit = %d", old.RequestSanitization.MaxTokensLimit)
		}
	}
	if t := old.OllamaOverrides.Thinking; t != "" && t != "passthrough" {
		add("ollama_thinking = %q", t)
	}

	injection := old.ChatTextInjection.Enabled && old.ChatTextInjection.Text != ""
	if len(settings) == 0 && !injection {
		return b.String(), nil
	}

	b.WriteString("\n# Settings are now per model. Replace the name below with the exact\n")
	b.WriteString("# model name your backend reports, and repeat the block for each model.\n")
	b.WriteString("[backends.main.models.\"YOUR-MODEL-NAME\"]\n")
	for _, line := range settings {
		b.WriteString(line + "\n")
	}
	if injection {
		b.WriteString("\n[backends.main.models.\"YOUR-MODEL-NAME\".chat_text_injection]\n")
		fmt.Fprintf(&b, "text = %q\n", old.ChatTextInjection.Text)
		if old.ChatTextInjection.Mode != "" {
			fmt.Fprintf(&b, "mode = %q\n", old.ChatTextInjection.Mode)
		}
	}
	return b.String(), nil
}
