# AGENTS.md

## Project Overview

`llm_proxy` is a Go proxy server that exposes Ollama-compatible endpoints and forwards requests to named backends, each either OpenAI-compatible or Ollama. `backend.Router` picks the backend per request: aliases first, then the first backend (in config order) currently serving the exact model name, otherwise a 404. It also exposes basic OpenAI-compatible frontend endpoints for simple clients.

The server logs requests and responses to SQLite and serves a small web UI for browsing logs. The repository also includes a dependency-free terminal chat client in `cmd/chatclient`.

## Important Commands

- Run all tests:
  ```bash
  CGO_ENABLED=0 go test ./...
  ```
- Run the proxy from source:
  ```bash
  ./run.sh
  ```
- Run the chat client from source:
  ```bash
  ./client.sh
  ```
- Run the chat client against OpenAI-compatible frontend endpoints:
  ```bash
  ./client.sh --openai
  ```
- Build the proxy binary:
  ```bash
  CGO_ENABLED=0 go build -o llm_proxy .
  ```

If the Go build cache is not writable in a sandbox, set it explicitly:

```bash
GOCACHE=/tmp/llm_proxy_go_build CGO_ENABLED=0 go test ./...
```

## Repository Layout

- `main.go` wires config, database, backend selection, HTTP routes, middleware, and shutdown.
- `config/` loads and validates `config.toml`. `config/legacy.go` is the only code that knows the old single-backend format: it detects it and builds the migration hint shown at startup.
- `backend/` contains the backend interface, the OpenAI/Ollama backend implementations, and `router.go`, which resolves model names to backends and merges model lists (cached for 10s, refreshed in the background).
- `handlers/` contains the Ollama frontend handlers, OpenAI frontend handlers, web UI handlers, templates, and static assets.
- `handlers/chat_features.go`, `request_sanitization.go`, and `stream_override.go` contain shared request-mutation behavior used across frontend endpoints. They take a `config.ModelSettings`, looked up per request by `handlers/model_settings.go`.
- `backend/gemma4_fix.go` contains the optional, self-contained Gemma 4/vLLM streaming-corruption mitigation.
- `models/` contains shared request and response structs.
- `database/` owns SQLite initialization and log queries.
- `middleware/` contains CORS and verbose request logging middleware.
- `cmd/chatclient/` contains the stdlib-only terminal chat client.
- `run.sh` and `client.sh` are convenience wrappers for local manual testing.
- `docs/` contains the JSON logs API reference and design notes for the Gemma 4 mitigation.

## Streaming Architecture

- `backend.Backend.Chat`/`Generate` always return a `<-chan` of response chunks terminated by one item with `Done: true`, regardless of whether the upstream backend itself streamed. A reply that fails part way ends with one item with `Err` set instead. Frontend handlers (`handlers/chat.go`, `handlers/generate.go`, `handlers/openai_frontend.go`) just range over the channel.
- The *backend-facing* stream flag (does the proxy ask the upstream API for SSE) and the *client-facing* response format (does the proxy send the client SSE/NDJSON chunks or one JSON blob) are deliberately decoupled — `stream_override` only ever changes the former. **The client must always get back the format it originally requested**, regardless of the `stream_override` setting, because clients are coded against the format they asked for (e.g. an OpenAI SDK client that sent `stream:true` will error like "Stream ended without finish_reason" if it gets a plain JSON body instead).
- All three handlers capture `clientWantsStream := req.Stream` *before* calling `resolveStream`, then use `clientWantsStream` (not the overridden value) to decide what to send the client, while the overridden value goes to `backend.Chat`/`Generate`:
  - `handlers/openai_frontend.go`: `clientWantsStream` picks `streamResponse` (SSE) vs `writeResponse` (single JSON); both already aggregate/forward whatever the channel yields, so they work no matter how many chunks the backend actually produced.
  - `handlers/chat.go` / `handlers/generate.go`: the response-writing loop always builds a `combined` aggregate alongside writing, then only flushes per-chunk if `clientWantsStream`; if not, it sends the aggregate once at the end. This reshapes N backend chunks into 1 client response, or 1 backend chunk into a valid 1-chunk client stream, as needed.
- **Never report an unfinished reply as finished.** `Done: true` may only be sent if the backend said it was done (a `finish_reason`, `[DONE]`, Ollama's `done:true`, or a complete JSON body). Handlers turn anything else into an error in the client's format (`handlers/reply_error.go`), with no `finish_reason` or `[DONE]`, and put it in the log's `error` column. `handlers/incomplete_reply_test.go` checks this over real HTTP.
- Keep-alive pings (SSE comments) from an OpenAI backend become `KeepAlive` chunks, and `/v1/chat/completions` passes them on. The Ollama endpoints drop them, as their format has no equivalent.
- **A model's own output must come back to it unchanged.** Backends reuse their prompt cache only if the next prompt repeats what was generated, so replayed `reasoning_content`/`reasoning` is forwarded to OpenAI backends under the name the client used, and tool-call arguments keep the model's own text and key order. `handlers/replay_test.go` checks both directions.
- A backend's `timeout` limits silence, not the whole request (`backend/httpclient.go`).
- When adding new stream-related behavior, never let `stream_override` change `clientWantsStream` — only the value passed to the backend call.

## Routing

- Chat/generate handlers take a `ModelRouter` (implemented by `*backend.Router`) and call `Resolve` before touching the request. The returned `backend.Target` gives the backend to call, its name and type, and the upstream model.
- Settings are looked up with `targetSettings(cfg, target)` (`cfg.EffectiveSettings(t.BackendName, t.Model, t.Alias)`), which starts from the resolved backend + upstream model's `ModelSettings` and overlays any per-alias overrides defined on `cfg.Aliases[t.Alias]`.
- Handlers set the outbound model to `target.Model`, but responses and the `model` log column always use the name the client asked for. Where the request went is logged in the `backend_name` and `upstream_model` columns (empty if it never resolved). `/api/chat` and `/api/generate` overwrite `resp.Model` per chunk; the OpenAI handler already writes the requested name.
- Resolve failures return 404 in the endpoint's own error format (`writeOllamaError` / `writeOpenAIError`) and are logged to SQLite.
- A backend's optional `allowed_models` (`NamedBackend.Allowed`) limits which models are listed and routable by name; aliases bypass it by design. The router keeps the full live lists and filters at lookup/listing time, so alias visibility still works for non-allowed targets.
- Model list/show handlers take a `ModelSource`, which both `*backend.Router` and any `backend.Backend` satisfy.
- In handler tests, wrap a spy backend with `routeTo(spy)` (`handlers/testconfig_test.go`). For end-to-end routing tests with a real `backend.Router`, see `handlers/routing_test.go`.

## Adding a Config Option

Request tweaks are per backend + model: they live on `config.ModelSettings` (`[backends.<name>.models."<model>"]`), not as global sections. To add one:
1. Add the field to `ModelSettings` and `ModelSettingsOverride` (plus `applyTo`) in `config/config.go` with matching `toml:"..."` tags.
2. If it's an enum-like string, validate allowed values in `ModelSettings.validate` and `ModelSettingsOverride.validate`, and set its default in `ModelSettings.applyDefaults`. If only one backend type can honour it, reject it on the other type in both `validate` methods.
3. If the backend itself has to act on it (rather than a handler mutating the request), add it to `models.ProxyOptions` and copy it across in `proxyOptions` in `handlers/model_settings.go`.
4. Mirror it in `config.toml.example` with a comment listing allowed values, show it in `describeSettings` and `describeOverrides` (`handlers/home_data.go`), and add a row to the migration table in `README.md` if it replaces an old global option.
5. Document it in `README.md` under "Per-Model Settings" (`config.toml` itself is gitignored — local/example only).
6. Add `config_test.go` cases for: explicit value loads, default-when-omitted, and rejection of an invalid value.
7. If it changes request handling, add a handler-level parity test across the three endpoints (`openai_chat`, `ollama_chat`, `ollama_generate`) using a spy backend — see `handlers/request_sanitization_test.go`, `handlers/stream_override_test.go` or `handlers/model_settings_test.go`. Use `newTestConfig` and `testSettings` from `handlers/testconfig_test.go`.

Server-wide options (`[server]`, `[database]`) follow the same steps on their own structs, without the per-model parts.

## Development Notes

- Keep the chat client dependency-free. It should remain trivial to run with `go run ./cmd/chatclient`.
- The SQLite driver is `modernc.org/sqlite`, a pure-Go driver. Do not reintroduce `github.com/mattn/go-sqlite3` or CGO requirements unless explicitly requested.
- Use `database/sql` and the existing `database.DB` wrapper for database work.
- Preserve the two frontend API surfaces:
  - Ollama-compatible: `/api/generate`, `/api/chat`, `/api/tags`, `/api/show`
  - OpenAI-compatible: `/v1/chat/completions`, `/v1/models`
- Preserve the web/API utility routes: `/`, `/models`, `/logs`, `/logs/details`, `/logs/download`, `/api/logs`, `/api/logs/{id}`, and `/health`.
- OpenAI backend support lives in `backend/openai.go`; OpenAI-compatible frontend support lives in `handlers/openai_frontend.go`.
- Text injection and tool blacklist behavior apply to both chat frontend endpoints: `/api/chat` and `/v1/chat/completions`.
- Per-model settings are matched by exact backend + model name; a model without a settings block gets `config.DefaultModelSettings()`. Aliases may override any `ModelSettings` field (via `ModelSettingsOverride` embedded in `AliasConfig`); alias overrides replace scalar/list fields and deep-merge `extra_body` on top of model settings.
- `extra_body` is OpenAI-backend chat-only (`/v1/chat/completions`, from both `/api/chat` and `/v1/chat/completions`), reaches `OpenAIBackend` via `ChatRequest.Proxy.ExtraBody`, and is deep-merged into the outgoing JSON payload after translation (overwriting conflicting client fields).
- Request sanitization and stream override behavior must remain consistent across `/api/generate`, `/api/chat`, and `/v1/chat/completions`.
- The `ollama_thinking` model setting affects chat requests only, is materialized only by the Ollama backend, and is rejected on OpenAI backends.
- The `gemma_4_fix` model setting affects OpenAI-backend chat processing only and reaches the backend via `ChatRequest.Proxy`; keep the mitigation isolated and update both design documents in `docs/` if its behavior changes.
- Config parsing intentionally rejects unknown TOML keys.
- `config.toml` and `data/` are local runtime files and are ignored by git. Keep changes in `config.toml.example` when documenting default config shape.

## Testing Guidance

- Run `CGO_ENABLED=0 go test ./...` before finishing code changes.
- Add focused tests when changing request translation, handler response formats, or database behavior.
- Existing useful test areas:
  - `backend/convert_test.go` for tool-call conversion to OpenAI format.
  - `database/sqlite_test.go` for SQLite round trips and upgrading older databases.
  - `handlers/openai_frontend_test.go` for OpenAI-compatible frontend behavior.
  - `handlers/llmlog_test.go` for log formatting.
  - `handlers/request_sanitization_test.go` and `handlers/stream_override_test.go` for the spy-backend, cross-endpoint parity test pattern used for request-mutation features.
  - `handlers/chat_features_test.go` and `handlers/ollama_thinking_override_test.go` for shared chat mutations and Ollama thinking behavior.
  - `handlers/model_settings_test.go` for per-model settings only applying to their own model.
  - `backend/router_test.go` for alias/real-name resolution, ordering, caching and model list merging.
  - `handlers/routing_test.go` for routing across all three endpoints, alias echo and 404s.
  - `handlers/alias_overrides_test.go` and `backend/openai_extra_body_test.go` for per-alias overrides, `extra_body` deep-merge/precedence, and OpenAI → Ollama reasoning mapping.
  - `config/config_test.go` for config loading, validation and legacy-format detection.
  - `backend/gemma4_fix_test.go` for the optional Gemma 4 stream mitigation.
  - `handlers/logs_api_test.go` and `handlers/web_test.go` for JSON and HTML log routes.

## Commit Guidance

- When an AI agent creates a commit, add a `Co-authored-by` trailer naming the model currently running. Do not use a fixed model name inherited from an earlier session. Use the form `Co-authored-by: <current model name> <noreply@openai.com>` (for example, `Co-authored-by: GPT-5 <noreply@openai.com>`).

## Documentation Guidance

- Keep `README.md`, `DOCKER.md`, and `AGENTS.md` aligned with `config.toml.example`, `go.mod`, Docker files, scripts, and exposed routes.
- If endpoints are added or changed, update both the API endpoint list and the project structure section in `README.md`.
- If release targets change, update the README release section and check `.goreleaser.yml` / `.github/workflows/release.yml`.
