package handlers

import (
	"llm_proxy/config"
	"llm_proxy/models"
)

// Stand-ins until the multi-backend router exists: every request goes to the
// first backend in the config, so settings are looked up against that
// backend.

// requestSettings returns the per-model settings for a request.
func requestSettings(cfg *config.Config, model string) config.ModelSettings {
	if len(cfg.BackendOrder) == 0 {
		return config.DefaultModelSettings()
	}
	return cfg.ModelSettings(cfg.BackendOrder[0], model)
}

// primaryBackendType returns the type of the backend requests are sent to.
func primaryBackendType(cfg *config.Config) string {
	if len(cfg.BackendOrder) == 0 {
		return ""
	}
	if b := cfg.Backends[cfg.BackendOrder[0]]; b != nil {
		return b.Type
	}
	return ""
}

// proxyOptions extracts the settings the backend itself has to act on.
func proxyOptions(s config.ModelSettings) models.ProxyOptions {
	return models.ProxyOptions{
		ForcePromptCache: s.ForcePromptCache,
		Gemma4Fix:        s.Gemma4Fix,
	}
}
