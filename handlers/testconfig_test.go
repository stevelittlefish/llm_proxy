package handlers

import "llm_proxy/config"

const testModelName = "test-model"

// newTestConfig returns a config with one backend named "test" that has a
// settings block for testModelName. Tests tweak those settings through
// testSettings.
func newTestConfig(backendType string) *config.Config {
	settings := config.DefaultModelSettings()
	return &config.Config{
		Server: config.ServerConfig{Host: "127.0.0.1", Port: 11434},
		Backends: map[string]*config.BackendConfig{
			"test": {
				Type:     backendType,
				Endpoint: "http://backend.test",
				Models:   map[string]*config.ModelSettings{testModelName: &settings},
			},
		},
		BackendOrder: []string{"test"},
	}
}

// testSettings returns the mutable settings for testModelName.
func testSettings(cfg *config.Config) *config.ModelSettings {
	return cfg.Backends["test"].Models[testModelName]
}
