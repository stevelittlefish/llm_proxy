package config

import (
	"fmt"

	"github.com/BurntSushi/toml"
)

// Backend types.
const (
	BackendTypeOpenAI = "openai"
	BackendTypeOllama = "ollama"
)

// Config represents the application configuration
type Config struct {
	Server   ServerConfig              `toml:"server"`
	Database DatabaseConfig            `toml:"database"`
	Backends map[string]*BackendConfig `toml:"backends"`
	Aliases  map[string]AliasConfig    `toml:"aliases"`

	// BackendOrder lists backend names in the order they appear in the
	// config file. It decides which backend wins when several serve the
	// same model name.
	BackendOrder []string `toml:"-"`
}

// ServerConfig holds the server settings
type ServerConfig struct {
	Host            string `toml:"host"`
	Port            int    `toml:"port"`
	EnableCORS      bool   `toml:"enable_cors"`
	LogMessages     bool   `toml:"log_messages"`
	LogRawRequests  bool   `toml:"log_raw_requests"`
	LogRawResponses bool   `toml:"log_raw_responses"`
	Verbose         bool   `toml:"verbose"`
}

// DatabaseConfig holds the database settings
type DatabaseConfig struct {
	Path            string `toml:"path"`
	MaxRequests     int    `toml:"max_requests"`     // Maximum number of requests to keep (0 = unlimited)
	CleanupInterval int    `toml:"cleanup_interval"` // Cleanup interval in minutes (0 = disabled)
}

// BackendConfig describes one named upstream server.
type BackendConfig struct {
	Type     string `toml:"type"` // "openai" or "ollama"
	Endpoint string `toml:"endpoint"`
	Timeout  int    `toml:"timeout"` // in seconds

	// PublicEndpoint is how clients outside the proxy reach this backend
	// directly, when Endpoint isn't reachable from elsewhere (e.g. a Docker
	// service name). Display only, on the models page. Defaults to Endpoint.
	PublicEndpoint string `toml:"public_endpoint"`

	// AllowedModels, if set, limits which of this backend's models are
	// listed and routable by name. Aliases may still point at any model.
	// Unset means every model the backend serves is allowed.
	AllowedModels []string `toml:"allowed_models"`

	// Models holds per-model settings, keyed by the exact model name the
	// backend reports.
	Models map[string]*ModelSettings `toml:"models"`
}

// AliasConfig points a stable alias name at one backend and model.
type AliasConfig struct {
	Backend string `toml:"backend"`
	Model   string `toml:"model"`
}

// ModelSettings holds the request tweaks applied when a request is routed to
// one specific backend and model. A model with no settings gets the zero
// value after defaults, which changes nothing.
type ModelSettings struct {
	// Gemma4Fix enables the Gemma 4 + vLLM streaming-corruption mitigation.
	// OpenAI backends only. See docs/ for background.
	Gemma4Fix bool `toml:"gemma_4_fix"`
	// ForcePromptCache sends cache_prompt=true. OpenAI backends only.
	ForcePromptCache bool `toml:"force_prompt_cache"`
	// ToolBlacklist lists tool names stripped from chat requests.
	ToolBlacklist []string `toml:"tool_blacklist"`
	// StreamOverride controls whether the proxy asks the backend to stream:
	// "passthrough", "always" or "never". Clients always get the format they
	// asked for.
	StreamOverride string `toml:"stream_override"`
	// MaxTokensPolicy is "preserve", "drop" or "drop_above".
	MaxTokensPolicy string `toml:"max_tokens_policy"`
	// MaxTokensLimit is used when MaxTokensPolicy is "drop_above".
	MaxTokensLimit int `toml:"max_tokens_limit"`
	// OllamaThinking forces Ollama's think flag: "passthrough", "off" or
	// "on". Ollama backends only.
	OllamaThinking string `toml:"ollama_thinking"`
	// ChatTextInjection appends text to a chat message. Disabled when Text
	// is empty.
	ChatTextInjection ChatTextInjectionConfig `toml:"chat_text_injection"`
}

// ChatTextInjectionConfig holds the chat text injection settings
type ChatTextInjectionConfig struct {
	Text string `toml:"text"` // Text to inject; empty disables injection
	Mode string `toml:"mode"` // "first", "last", or "system" - which message to inject into
}

// DefaultModelSettings returns the settings used for a model that has no
// settings block.
func DefaultModelSettings() ModelSettings {
	var s ModelSettings
	s.applyDefaults()
	return s
}

func (s *ModelSettings) applyDefaults() {
	if s.StreamOverride == "" {
		s.StreamOverride = "passthrough"
	}
	if s.MaxTokensPolicy == "" {
		s.MaxTokensPolicy = "preserve"
	}
	if s.OllamaThinking == "" {
		s.OllamaThinking = "passthrough"
	}
	if s.ChatTextInjection.Mode == "" {
		s.ChatTextInjection.Mode = "last"
	}
}

// ModelSettings returns the settings for a model on a backend, or the
// defaults if none are configured.
func (c *Config) ModelSettings(backend, model string) ModelSettings {
	if b, ok := c.Backends[backend]; ok && b != nil {
		if s, ok := b.Models[model]; ok && s != nil {
			return *s
		}
	}
	return DefaultModelSettings()
}

// Load reads and parses the configuration file
func Load(path string) (*Config, error) {
	var config Config

	metadata, err := toml.DecodeFile(path, &config)
	if err != nil {
		return nil, fmt.Errorf("failed to read/parse config file: %w", err)
	}

	if isLegacyConfig(metadata) {
		return nil, legacyConfigError(path)
	}

	// Fail on unknown keys
	if len(metadata.Undecoded()) > 0 {
		return nil, fmt.Errorf("unknown keys in config file: %v", metadata.Undecoded())
	}

	config.BackendOrder = backendOrder(metadata)

	// An explicitly empty allowed_models would hide every model, which is
	// almost certainly a mistake: removing the key is how to allow all.
	for _, name := range config.BackendOrder {
		if b := config.Backends[name]; b != nil && metadata.IsDefined("backends", name, "allowed_models") && len(b.AllowedModels) == 0 {
			return nil, fmt.Errorf("backends.%s.allowed_models: empty list (remove the key to allow every model)", name)
		}
	}

	if err := config.validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()

	return &config, nil
}

// backendOrder returns backend names in the order they first appear in the
// file. TOML tables decode into an unordered map, so the order comes from
// the decoder metadata instead.
func backendOrder(metadata toml.MetaData) []string {
	var order []string
	seen := make(map[string]bool)
	for _, key := range metadata.Keys() {
		if len(key) < 2 || key[0] != "backends" || seen[key[1]] {
			continue
		}
		seen[key[1]] = true
		order = append(order, key[1])
	}
	return order
}

func (c *Config) validate() error {
	if len(c.Backends) == 0 {
		return fmt.Errorf("no backends configured: add at least one [backends.<name>] section")
	}

	for _, name := range c.BackendOrder {
		b := c.Backends[name]
		if b == nil {
			return fmt.Errorf("backends.%s: empty backend section", name)
		}
		if b.Type != BackendTypeOpenAI && b.Type != BackendTypeOllama {
			return fmt.Errorf("backends.%s.type: invalid value %q (must be 'openai' or 'ollama')", name, b.Type)
		}
		if b.Endpoint == "" {
			return fmt.Errorf("backends.%s.endpoint: required", name)
		}
		for _, m := range b.AllowedModels {
			if m == "" {
				return fmt.Errorf("backends.%s.allowed_models: empty model name", name)
			}
		}
		if b.Timeout < 0 {
			return fmt.Errorf("backends.%s.timeout: %d (must be 0 or greater)", name, b.Timeout)
		}
		for model, s := range b.Models {
			if s == nil {
				continue
			}
			if err := s.validate(b.Type); err != nil {
				return fmt.Errorf("backends.%s.models.%q.%w", name, model, err)
			}
		}
	}

	for alias, target := range c.Aliases {
		if target.Backend == "" {
			return fmt.Errorf("aliases.%s: backend is required", alias)
		}
		if _, ok := c.Backends[target.Backend]; !ok {
			return fmt.Errorf("aliases.%s: unknown backend %q", alias, target.Backend)
		}
		if target.Model == "" {
			return fmt.Errorf("aliases.%s: model is required", alias)
		}
	}

	return nil
}

// validate checks one model's settings. Errors start with the key name so
// the caller can prefix them with the model's path.
func (s *ModelSettings) validate(backendType string) error {
	if !oneOf(s.StreamOverride, "", "passthrough", "always", "never") {
		return fmt.Errorf("stream_override: invalid value %q (must be 'passthrough', 'always', or 'never')", s.StreamOverride)
	}
	if !oneOf(s.MaxTokensPolicy, "", "preserve", "drop", "drop_above") {
		return fmt.Errorf("max_tokens_policy: invalid value %q (must be 'preserve', 'drop', or 'drop_above')", s.MaxTokensPolicy)
	}
	if s.MaxTokensLimit < 0 {
		return fmt.Errorf("max_tokens_limit: %d (must be 0 or greater)", s.MaxTokensLimit)
	}
	if !oneOf(s.OllamaThinking, "", "passthrough", "off", "on") {
		return fmt.Errorf("ollama_thinking: invalid value %q (must be 'passthrough', 'off', or 'on')", s.OllamaThinking)
	}
	if !oneOf(s.ChatTextInjection.Mode, "", "first", "last", "system") {
		return fmt.Errorf("chat_text_injection.mode: invalid value %q (must be 'first', 'last', or 'system')", s.ChatTextInjection.Mode)
	}

	// Reject settings the backend type can't honour, rather than silently
	// ignoring them.
	if backendType == BackendTypeOllama {
		if s.Gemma4Fix {
			return fmt.Errorf("gemma_4_fix: only supported on openai backends")
		}
		if s.ForcePromptCache {
			return fmt.Errorf("force_prompt_cache: only supported on openai backends")
		}
	}
	if backendType == BackendTypeOpenAI && s.OllamaThinking != "" && s.OllamaThinking != "passthrough" {
		return fmt.Errorf("ollama_thinking: only supported on ollama backends")
	}
	return nil
}

func (c *Config) applyDefaults() {
	if c.Server.Host == "" {
		c.Server.Host = "0.0.0.0"
	}
	if c.Server.Port == 0 {
		c.Server.Port = 11434
	}
	if c.Database.Path == "" {
		c.Database.Path = "./llm_proxy.db"
	}
	if c.Database.MaxRequests == 0 {
		c.Database.MaxRequests = 100
	}
	if c.Database.CleanupInterval == 0 {
		c.Database.CleanupInterval = 5
	}
	for _, b := range c.Backends {
		if b.Timeout == 0 {
			b.Timeout = 300
		}
		for _, s := range b.Models {
			if s != nil {
				s.applyDefaults()
			}
		}
	}
}

func oneOf(value string, allowed ...string) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}
