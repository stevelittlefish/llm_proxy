package handlers

import (
	"context"

	"llm_proxy/backend"
	"llm_proxy/config"
)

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

// testRouter sends every model name to one backend named "test", as if
// that backend served everything.
type testRouter struct {
	backend backend.Backend
}

func (r testRouter) Resolve(_ context.Context, model string) (backend.Target, error) {
	return backend.Target{Backend: r.backend, BackendName: "test", BackendType: "test", Model: model}, nil
}

// routeTo returns a router that sends every request to b.
func routeTo(b backend.Backend) ModelRouter {
	return testRouter{backend: b}
}
