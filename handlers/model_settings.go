package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/models"
)

// ModelRouter resolves the model name a client asked for to the backend and
// upstream model that should serve it. *backend.Router implements it.
type ModelRouter interface {
	Resolve(ctx context.Context, model string) (backend.Target, error)
}

// ModelSource lists and describes models. *backend.Router and every
// backend.Backend implement it.
type ModelSource interface {
	ListModels(ctx context.Context) (models.ModelsResponse, error)
	ShowModel(ctx context.Context, model string) (models.ShowResponse, error)
}

// targetSettings returns the effective settings for a routed request
// (per-model settings overlaid with any per-alias overrides).
func targetSettings(cfg *config.Config, t backend.Target) config.ModelSettings {
	return cfg.EffectiveSettings(t.BackendName, t.Model, t.Alias)
}

// proxyOptions extracts the settings the backend itself has to act on.
func proxyOptions(s config.ModelSettings) models.ProxyOptions {
	return models.ProxyOptions{
		ForcePromptCache: s.ForcePromptCache,
		Gemma4Fix:        s.Gemma4Fix,
		ExtraBody:        s.ExtraBody,
	}
}

// routeErrorStatus maps a Resolve error to an HTTP status.
func routeErrorStatus(err error) int {
	var notFound *backend.ModelNotFoundError
	if errors.As(err, &notFound) {
		return http.StatusNotFound
	}
	return http.StatusBadGateway
}

func logRoute(verbose bool, requested string, t backend.Target) {
	if !verbose {
		return
	}
	if t.Alias != "" {
		log.Printf("[VERBOSE] Routing alias %q to backend %q model %q", requested, t.BackendName, t.Model)
		return
	}
	log.Printf("[VERBOSE] Routing model %q to backend %q", requested, t.BackendName)
}

// writeOllamaError writes an error in Ollama's {"error": "..."} shape.
func writeOllamaError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// writeOpenAIError writes an error in the OpenAI API's error shape.
func writeOpenAIError(w http.ResponseWriter, status int, message string) {
	body := map[string]interface{}{
		"message": message,
		"type":    "invalid_request_error",
		"param":   "model",
		"code":    nil,
	}
	if status == http.StatusNotFound {
		body["code"] = "model_not_found"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"error": body})
}
