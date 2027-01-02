package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"llm_proxy/database"
)

func TestOpenAIChatCompletionsHandlerStreamingFinalDeltaIsEmpty(t *testing.T) {
	db, err := database.New(filepath.Join(t.TempDir(), "llm_proxy.db"))
	if err != nil {
		t.Fatalf("database.New() error = %v", err)
	}
	defer db.Close()

	handler := NewOpenAIChatCompletionsHandler(routeTo(fakeChatBackend{}), db, newTestConfig("ollama"))
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	type choice struct {
		Delta        map[string]json.RawMessage `json:"delta"`
		FinishReason string                     `json:"finish_reason"`
	}
	foundFinal := false
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []choice `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatalf("failed to decode SSE chunk %q: %v", data, err)
		}
		for _, c := range chunk.Choices {
			if c.FinishReason != "stop" {
				continue
			}
			foundFinal = true
			if len(c.Delta) != 0 {
				t.Fatalf("final delta = %v, want empty object; chunk = %s", c.Delta, data)
			}
		}
	}
	if !foundFinal {
		t.Fatalf("no final stop chunk in response: %s", rec.Body.String())
	}
}
