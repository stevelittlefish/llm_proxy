package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/database"
	"llm_proxy/models"
)

// routingSpyBackend serves a fixed model list and records what it was sent.
// Its responses carry the upstream model name it was asked for.
type routingSpyBackend struct {
	models      []string
	chatReqs    []models.ChatRequest
	generateReq []models.GenerateRequest
}

func (s *routingSpyBackend) Chat(_ context.Context, req models.ChatRequest) (<-chan models.ChatResponse, *backend.BackendMetadata, error) {
	s.chatReqs = append(s.chatReqs, req)
	ch := make(chan models.ChatResponse, 2)
	ch <- models.ChatResponse{Model: req.Model, CreatedAt: time.Now(), Message: models.Message{Role: "assistant", Content: "hi"}}
	ch <- models.ChatResponse{Model: req.Model, CreatedAt: time.Now(), Done: true, DoneReason: "stop"}
	close(ch)
	return ch, &backend.BackendMetadata{URL: "http://spy"}, nil
}

func (s *routingSpyBackend) Generate(_ context.Context, req models.GenerateRequest) (<-chan models.GenerateResponse, *backend.BackendMetadata, error) {
	s.generateReq = append(s.generateReq, req)
	ch := make(chan models.GenerateResponse, 2)
	ch <- models.GenerateResponse{Model: req.Model, CreatedAt: time.Now(), Response: "hi"}
	ch <- models.GenerateResponse{Model: req.Model, CreatedAt: time.Now(), Done: true, DoneReason: "stop"}
	close(ch)
	return ch, &backend.BackendMetadata{URL: "http://spy"}, nil
}

func (s *routingSpyBackend) ListModels(context.Context) (models.ModelsResponse, error) {
	var resp models.ModelsResponse
	for _, name := range s.models {
		resp.Models = append(resp.Models, models.ModelInfo{Name: name, Model: name})
	}
	return resp, nil
}

func (s *routingSpyBackend) ShowModel(context.Context, string) (models.ShowResponse, error) {
	return models.ShowResponse{}, nil
}

// upstreamModel returns the model the backend was last asked for.
func (s *routingSpyBackend) upstreamModel(endpoint string) string {
	if endpoint == "ollama_generate" {
		if len(s.generateReq) == 0 {
			return ""
		}
		return s.generateReq[len(s.generateReq)-1].Model
	}
	if len(s.chatReqs) == 0 {
		return ""
	}
	return s.chatReqs[len(s.chatReqs)-1].Model
}

func (s *routingSpyBackend) calls() int { return len(s.chatReqs) + len(s.generateReq) }

type routingFixture struct {
	cfg    *config.Config
	db     *database.DB
	router *backend.Router
	first  *routingSpyBackend // backend "first", type openai
	second *routingSpyBackend // backend "second", type ollama
}

func newRoutingFixture(t *testing.T) routingFixture {
	t.Helper()

	db, err := database.New(filepath.Join(t.TempDir(), "llm_proxy.db"))
	if err != nil {
		t.Fatalf("database.New() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	first := &routingSpyBackend{models: []string{"gemma4", "shared"}}
	second := &routingSpyBackend{models: []string{"qwen4:8b", "shared"}}
	aliases := map[string]config.AliasConfig{
		"house": {Backend: "second", Model: "qwen4:8b"},
	}
	router, err := backend.NewRouter([]backend.NamedBackend{
		{Name: "first", Type: "openai", Backend: first},
		{Name: "second", Type: "ollama", Backend: second},
	}, aliases)
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}

	cfg := &config.Config{
		Server: config.ServerConfig{Host: "127.0.0.1", Port: 11434},
		Backends: map[string]*config.BackendConfig{
			"first":  {Type: "openai", Endpoint: "http://first"},
			"second": {Type: "ollama", Endpoint: "http://second"},
		},
		BackendOrder: []string{"first", "second"},
		Aliases:      aliases,
	}
	return routingFixture{cfg: cfg, db: db, router: router, first: first, second: second}
}

// serve sends a request for model to endpoint. num_predict / max_tokens is
// set to 50 so tests can see whether max-token settings applied.
func (f routingFixture) serve(t *testing.T, endpoint, model string, stream bool) *httptest.ResponseRecorder {
	t.Helper()

	var (
		handler http.Handler
		path    string
		body    interface{}
	)
	switch endpoint {
	case "openai_chat":
		handler = NewOpenAIChatCompletionsHandler(f.router, f.db, f.cfg)
		path = "/v1/chat/completions"
		body = map[string]interface{}{
			"model": model, "stream": stream, "max_tokens": 50,
			"messages": []map[string]string{{"role": "user", "content": "hello"}},
		}
	case "ollama_chat":
		handler = NewChatHandler(f.router, f.db, f.cfg)
		path = "/api/chat"
		body = map[string]interface{}{
			"model": model, "stream": stream, "options": map[string]int{"num_predict": 50},
			"messages": []map[string]string{{"role": "user", "content": "hello"}},
		}
	case "ollama_generate":
		handler = NewGenerateHandler(f.router, f.db, f.cfg)
		path = "/api/generate"
		body = map[string]interface{}{
			"model": model, "stream": stream, "options": map[string]int{"num_predict": 50},
			"prompt": "hello",
		}
	default:
		t.Fatalf("unknown endpoint %q", endpoint)
	}

	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(data))))
	return rec
}

// responseModels returns the model field of every JSON object or SSE chunk
// in a response body.
func responseModels(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
		if line == "" || line == "[DONE]" {
			continue
		}
		var obj struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("response line %q is not JSON: %v", line, err)
		}
		out = append(out, obj.Model)
	}
	return out
}

func lastLogEntry(t *testing.T, db *database.DB) database.LogEntry {
	t.Helper()
	entries, err := db.GetRecentEntries(1, 0)
	if err != nil || len(entries) != 1 {
		t.Fatalf("GetRecentEntries() = %v, %v", entries, err)
	}
	return entries[0]
}

func TestRoutingAliasAcrossEndpoints(t *testing.T) {
	for _, endpoint := range allEndpoints {
		for _, stream := range []bool{false, true} {
			name := endpoint
			if stream {
				name += " stream"
			}
			t.Run(name, func(t *testing.T) {
				f := newRoutingFixture(t)
				// Settings belong to the upstream model on the alias's
				// backend, not to the alias name.
				f.cfg.Backends["second"].Models = map[string]*config.ModelSettings{
					"qwen4:8b": {MaxTokensPolicy: "drop"},
				}

				rec := f.serve(t, endpoint, "house", stream)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
				}
				if f.first.calls() != 0 {
					t.Fatal("alias request reached the wrong backend")
				}
				if got := f.second.upstreamModel(endpoint); got != "qwen4:8b" {
					t.Fatalf("upstream model = %q, want qwen4:8b", got)
				}
				gotModels := responseModels(t, rec.Body.String())
				if len(gotModels) == 0 {
					t.Fatalf("no JSON objects in response: %q", rec.Body.String())
				}
				for _, m := range gotModels {
					if m != "house" {
						t.Fatalf("response model = %q, want the requested alias", m)
					}
				}

				var maxTokensSent bool
				if endpoint == "ollama_generate" {
					_, maxTokensSent = f.second.generateReq[0].Options["num_predict"]
				} else {
					_, maxTokensSent = f.second.chatReqs[0].Options["num_predict"]
				}
				if maxTokensSent {
					t.Fatal("max tokens sent upstream; the upstream model's settings were not applied")
				}

				entry := lastLogEntry(t, f.db)
				if entry.Model != "house" || entry.BackendType != "ollama" || entry.StatusCode != http.StatusOK {
					t.Fatalf("log entry model=%q backend_type=%q status=%d", entry.Model, entry.BackendType, entry.StatusCode)
				}
				if entry.BackendName != "second" || entry.UpstreamModel != "qwen4:8b" {
					t.Fatalf("log entry backend_name=%q upstream_model=%q", entry.BackendName, entry.UpstreamModel)
				}
			})
		}
	}
}

func TestRoutingRealModelNameAcrossEndpoints(t *testing.T) {
	for _, endpoint := range allEndpoints {
		t.Run(endpoint, func(t *testing.T) {
			f := newRoutingFixture(t)

			rec := f.serve(t, endpoint, "qwen4:8b", false)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if got := f.second.upstreamModel(endpoint); got != "qwen4:8b" {
				t.Fatalf("upstream model = %q, want qwen4:8b on second", got)
			}

			// A name both backends serve goes to the first one.
			rec = f.serve(t, endpoint, "shared", false)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if got := f.first.upstreamModel(endpoint); got != "shared" {
				t.Fatalf("shared model went to second backend; want first")
			}
		})
	}
}

func TestRoutingUnknownModelAcrossEndpoints(t *testing.T) {
	for _, endpoint := range allEndpoints {
		t.Run(endpoint, func(t *testing.T) {
			f := newRoutingFixture(t)

			rec := f.serve(t, endpoint, "gemma4-31b", true)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
			}
			if f.first.calls()+f.second.calls() != 0 {
				t.Fatal("unknown model reached a backend")
			}

			if endpoint == "openai_chat" {
				var body struct {
					Error struct {
						Message string `json:"message"`
						Code    string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("body %q: %v", rec.Body.String(), err)
				}
				if body.Error.Code != "model_not_found" || !strings.Contains(body.Error.Message, "gemma4-31b") {
					t.Fatalf("error = %+v", body.Error)
				}
			} else {
				var body struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("body %q: %v", rec.Body.String(), err)
				}
				if !strings.Contains(body.Error, "gemma4-31b") {
					t.Fatalf("error = %q", body.Error)
				}
			}

			entry := lastLogEntry(t, f.db)
			if entry.Model != "gemma4-31b" || entry.StatusCode != http.StatusNotFound || entry.Error == "" {
				t.Fatalf("log entry model=%q status=%d error=%q", entry.Model, entry.StatusCode, entry.Error)
			}
			if entry.BackendName != "" || entry.UpstreamModel != "" {
				t.Fatalf("unrouted request logged backend_name=%q upstream_model=%q", entry.BackendName, entry.UpstreamModel)
			}
		})
	}
}

func TestRoutingModelListsAndShow(t *testing.T) {
	f := newRoutingFixture(t)

	rec := httptest.NewRecorder()
	NewOpenAIModelsHandler(f.router).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	var openAI struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &openAI); err != nil {
		t.Fatalf("/v1/models body %q: %v", rec.Body.String(), err)
	}
	var ids []string
	for _, m := range openAI.Data {
		ids = append(ids, m.ID)
	}
	if want := "house,gemma4,shared,qwen4:8b"; strings.Join(ids, ",") != want {
		t.Fatalf("/v1/models ids = %v, want %s", ids, want)
	}

	rec = httptest.NewRecorder()
	NewModelsHandler(f.router).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tags", nil))
	if !strings.Contains(rec.Body.String(), `"name":"house"`) {
		t.Fatalf("/api/tags missing alias: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	NewShowHandler(f.router).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/show", strings.NewReader(`{"model":"nope"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/show unknown model status = %d, want 404", rec.Code)
	}
}

func TestRoutedBackendAndModelShownInLogs(t *testing.T) {
	f := newRoutingFixture(t)
	f.serve(t, "ollama_chat", "house", false)  // entry 1: alias
	f.serve(t, "ollama_chat", "gemma4", false) // entry 2: real name

	get := func(handler http.HandlerFunc, path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	web := NewWebHandler(f.db, nil)
	api := NewLogsAPIHandler(f.db).ServeHTTP

	for _, tt := range []struct {
		handler http.HandlerFunc
		path    string
		want    []string
	}{
		{web.IndexHandler, "/logs", []string{"→ qwen4:8b on second<", "→ first<"}},
		{web.DetailsHandler, "/logs/details?id=1", []string{"Upstream Model", ">qwen4:8b<", ">second<"}},
		{web.DownloadHandler, "/logs/download?id=1", []string{"| Upstream model | qwen4:8b |", "| Backend | second |"}},
		{api, "/api/logs/1", []string{`"backend_name":"second"`, `"upstream_model":"qwen4:8b"`}},
		{api, "/api/logs?backend_name=second", []string{`"total":1`, `"model":"house"`}},
		{api, "/api/logs?upstream_model=gemma4", []string{`"total":1`, `"backend_name":"first"`}},
	} {
		body := get(tt.handler, tt.path)
		for _, want := range tt.want {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s missing %q", tt.path, want)
			}
		}
	}
}
