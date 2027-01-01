package handlers

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/database"
)

const (
	sseRole  = `data: {"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n"
	sseHi    = `data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}` + "\n\n"
	sseStop  = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	sseDone  = "data: [DONE]\n\n"
	ssePing  = ": ping\n\n"
	sseTool  = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"bash","arguments":"{\"command\":\"rm"}}]},"finish_reason":null}]}` + "\n\n"
	sseError = `data: {"error":{"message":"out of memory"}}` + "\n\n"
)

// proxyTo runs the whole proxy, over real HTTP, in front of a fake backend
// whose silence limit is one second.
func proxyTo(t *testing.T, backendType string, gemma4Fix bool, serve http.HandlerFunc) (url string, db *database.DB) {
	t.Helper()
	upstream := httptest.NewServer(serve)
	t.Cleanup(upstream.Close)

	db, err := database.New(filepath.Join(t.TempDir(), "llm_proxy.db"))
	if err != nil {
		t.Fatalf("database.New() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := newTestConfig(backendType)
	testSettings(cfg).Gemma4Fix = gemma4Fix
	var b backend.Backend = backend.NewOpenAIBackend(upstream.URL, 1)
	if backendType == config.BackendTypeOllama {
		b = backend.NewOllamaBackend(upstream.URL, 1)
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", NewOpenAIChatCompletionsHandler(routeTo(b), db, cfg))
	mux.Handle("/api/chat", NewChatHandler(routeTo(b), db, cfg))
	mux.Handle("/api/generate", NewGenerateHandler(routeTo(b), db, cfg))
	proxy := httptest.NewServer(mux)
	t.Cleanup(proxy.Close)
	return proxy.URL, db
}

func ask(t *testing.T, url string, stream bool) (status int, body string) {
	t.Helper()
	req := fmt.Sprintf(`{"model":%q,"stream":%v,"prompt":"hey","messages":[{"role":"user","content":"hey"}]}`, testModelName, stream)
	resp, err := http.Post(url, "application/json", strings.NewReader(req))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading reply: %v", err)
	}
	return resp.StatusCode, string(data)
}

// send writes each part as its own flushed piece of the reply.
func send(parts ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, p := range parts {
			_, _ = io.WriteString(w, p)
			w.(http.Flusher).Flush()
		}
	}
}

// loggedError waits for the log entry, which is written after the reply.
func loggedError(t *testing.T, db *database.DB) string {
	t.Helper()
	for range 100 {
		entries, err := db.GetEntries(database.LogFilter{Limit: 1, ErrorsOnly: true})
		if err != nil {
			t.Fatalf("GetEntries() error = %v", err)
		}
		if len(entries) > 0 {
			return entries[0].Error
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the failure was not logged as an error")
	return ""
}

func TestUnfinishedStreamIsAnError(t *testing.T) {
	t.Parallel()
	const cutOff = "backend stream ended before the reply was finished"
	silent := func(w http.ResponseWriter, r *http.Request) {
		send(sseRole, ssePing)(w, r)
		<-r.Context().Done()
	}
	dropped := func(w http.ResponseWriter, r *http.Request) {
		send(sseRole, sseHi)(w, r)
		panic(http.ErrAbortHandler) // breaks the connection mid-stream
	}
	for _, tt := range []struct {
		name  string
		serve http.HandlerFunc
		want  string
	}{
		{"pings then closes", send(sseRole, ssePing, ssePing), cutOff},
		{"closes mid-text", send(sseRole, sseHi), cutOff},
		{"closes mid tool call", send(sseRole, sseTool), cutOff},
		{"connection drops", dropped, cutOff},
		{"goes silent", silent, "nothing received for 1s"},
		{"reports an error", send(sseRole, sseError, sseDone), "out of memory"},
	} {
		for _, gemma4Fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/gemma4_fix=%v", tt.name, gemma4Fix), func(t *testing.T) {
				t.Parallel()
				url, db := proxyTo(t, config.BackendTypeOpenAI, gemma4Fix, tt.serve)
				_, body := ask(t, url+"/v1/chat/completions", true)
				if !strings.Contains(body, `data: {"error":{"message":`) || !strings.Contains(body, tt.want) {
					t.Errorf("reply has no error event saying %q:\n%s", tt.want, body)
				}
				for _, bad := range []string{"finish_reason", "[DONE]", "tool_calls"} {
					if strings.Contains(body, bad) {
						t.Errorf("unfinished reply contains %q:\n%s", bad, body)
					}
				}
				if got := loggedError(t, db); !strings.Contains(got, tt.want) {
					t.Errorf("logged error = %q, want %q", got, tt.want)
				}
			})
		}
	}
}

// Every endpoint and both backend types report an unfinished reply, in the
// endpoint's own format.
func TestUnfinishedReplyOnEveryEndpoint(t *testing.T) {
	t.Parallel()
	ollama := `{"message":{"role":"assistant","content":"hi"},"response":"hi","done":false}` + "\n"
	for _, b := range []struct {
		kind  string
		serve http.HandlerFunc
	}{
		{config.BackendTypeOpenAI, send(sseRole, sseHi)},
		{config.BackendTypeOllama, send(ollama)},
	} {
		for _, path := range []string{"/v1/chat/completions", "/api/chat", "/api/generate"} {
			for _, stream := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s%s/stream=%v", b.kind, path, stream), func(t *testing.T) {
					t.Parallel()
					url, db := proxyTo(t, b.kind, false, b.serve)
					status, body := ask(t, url+path, stream)
					want := http.StatusOK // already sent by the time a stream fails
					if !stream {
						want = http.StatusBadGateway
					}
					if status != want {
						t.Errorf("status = %d, want %d", status, want)
					}
					if !strings.Contains(body, `"error":`) || strings.Contains(body, `"done":true`) || strings.Contains(body, "finish_reason") {
						t.Errorf("reply is not a plain error:\n%s", body)
					}
					if loggedError(t, db) == "" {
						t.Error("no error text in the log")
					}
				})
			}
		}
	}
}

func TestFinishedStreamStillFinishes(t *testing.T) {
	t.Parallel()
	for name, serve := range map[string]http.HandlerFunc{
		"finish_reason and DONE": send(sseRole, sseHi, sseStop, sseDone),
		"finish_reason only":     send(sseRole, sseHi, sseStop),
		"DONE only":              send(sseRole, sseHi, sseDone),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url, _ := proxyTo(t, config.BackendTypeOpenAI, false, serve)
			_, body := ask(t, url+"/v1/chat/completions", true)
			if !strings.Contains(body, `"finish_reason":"stop"`) || !strings.HasSuffix(body, sseDone) || strings.Contains(body, `"error"`) {
				t.Errorf("finished reply came out wrong:\n%s", body)
			}
		})
	}
}

// A backend that keeps pinging may take longer than the limit, and its pings
// reach the client as they arrive.
func TestPingsKeepASlowReplyAlive(t *testing.T) {
	t.Parallel()
	for _, gemma4Fix := range []bool{false, true} {
		t.Run(fmt.Sprintf("gemma4_fix=%v", gemma4Fix), func(t *testing.T) {
			t.Parallel()
			url, _ := proxyTo(t, config.BackendTypeOpenAI, gemma4Fix, func(w http.ResponseWriter, r *http.Request) {
				send(sseRole)(w, r)
				for range 6 {
					time.Sleep(300 * time.Millisecond)
					send(ssePing)(w, r)
				}
				send(sseHi, sseStop, sseDone)(w, r)
			})
			start := time.Now()
			resp, err := http.Post(url+"/v1/chat/completions", "application/json",
				strings.NewReader(`{"model":"`+testModelName+`","stream":true,"messages":[{"role":"user","content":"hey"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if waited := time.Since(start); waited > time.Second {
				t.Errorf("headers took %s, want them with the first ping", waited)
			}
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			if strings.Count(body, ssePing) != 6 || !strings.Contains(body, `"content":"hi"`) || !strings.HasSuffix(body, sseDone) {
				t.Errorf("slow reply came out wrong:\n%s", body)
			}
		})
	}
}

func TestBackendSilentBeforeHeaders(t *testing.T) {
	t.Parallel()
	url, db := proxyTo(t, config.BackendTypeOpenAI, false, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // so the server notices the hang-up
		<-r.Context().Done()
	})
	status, body := ask(t, url+"/v1/chat/completions", true)
	if status != http.StatusInternalServerError || !strings.Contains(body, "nothing received for 1s") {
		t.Errorf("got %d %q, want a 500 saying the backend was silent", status, body)
	}
	if got := loggedError(t, db); !strings.Contains(got, "nothing received for 1s") {
		t.Errorf("logged error = %q", got)
	}
}

func TestClientHangUpIsLogged(t *testing.T) {
	t.Parallel()
	url, db := proxyTo(t, config.BackendTypeOpenAI, false, func(w http.ResponseWriter, r *http.Request) {
		send(sseRole, sseHi)(w, r)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", url+"/v1/chat/completions",
		strings.NewReader(`{"model":"`+testModelName+`","stream":true,"messages":[{"role":"user","content":"hey"}]}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	resp.Body.Close()
	if got := loggedError(t, db); got != errClientGone.Error() {
		t.Errorf("logged error = %q, want %q", got, errClientGone)
	}
}
