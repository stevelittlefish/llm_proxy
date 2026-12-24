package handlers

import (
	"reflect"
	"testing"

	"llm_proxy/config"
	"llm_proxy/models"
)

var allEndpoints = []string{"openai_chat", "ollama_chat", "ollama_generate"}

func forwardedProxyOptions(endpoint string, backend *sanitizationSpyBackend) models.ProxyOptions {
	if endpoint == "ollama_generate" {
		return backend.lastGenerateReq.Proxy
	}
	return backend.lastChatReq.Proxy
}

func TestModelSettingsReachBackendAsProxyOptions(t *testing.T) {
	for _, endpoint := range allEndpoints {
		t.Run(endpoint, func(t *testing.T) {
			backend, db, cfg := newSanitizationTest(t)
			testSettings(cfg).ForcePromptCache = true
			testSettings(cfg).Gemma4Fix = true
			testSettings(cfg).ExtraBody = map[string]any{
				"chat_template_kwargs": map[string]any{"enable_thinking": false},
			}

			rec := serveSanitizationRequest(t, endpoint, backend, db, cfg, 10)
			if rec.Code != 200 {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			want := models.ProxyOptions{
				ForcePromptCache: true,
				Gemma4Fix:        true,
				ExtraBody: map[string]any{
					"chat_template_kwargs": map[string]any{"enable_thinking": false},
				},
			}
			if got := forwardedProxyOptions(endpoint, backend); !reflect.DeepEqual(got, want) {
				t.Fatalf("Proxy = %+v, want %+v", got, want)
			}
		})
	}
}

// Settings belong to one exact model name; a request for any other model
// gets none of them.
func TestModelSettingsDoNotApplyToOtherModels(t *testing.T) {
	for _, endpoint := range allEndpoints {
		t.Run(endpoint, func(t *testing.T) {
			backend, db, cfg := newSanitizationTest(t)
			settings := testSettings(cfg)
			settings.MaxTokensPolicy = "drop"
			settings.ForcePromptCache = true
			settings.Gemma4Fix = true
			b := cfg.Backends["test"]
			b.Models = map[string]*config.ModelSettings{"other-model": settings}

			rec := serveSanitizationRequest(t, endpoint, backend, db, cfg, 10)
			if rec.Code != 200 {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			assertNumPredict(t, forwardedOptions(endpoint, backend), 10)
			if got := forwardedProxyOptions(endpoint, backend); !reflect.DeepEqual(got, models.ProxyOptions{}) {
				t.Fatalf("Proxy = %+v, want none", got)
			}
		})
	}
}
