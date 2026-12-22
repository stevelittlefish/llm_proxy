# TODO: Multi-Backend & Role-Based Alias Routing

## Goal

Turn `llm_proxy` into a single central LLM gateway for the local network so every client (Raspberry Pi signs, coding agents across machines, song generators, Home Assistant, Open WebUI, etc.) points to one permanent endpoint and requests **role-based aliases** (e.g. `general`, `coding`, `fast`) instead of specific model names or backend ports.

When swapping models or taking a server down (e.g. stopping Gemma 4 on `seaslug` to test Qwen 4, or shifting traffic to `ai3`), updating one `config.toml` and restarting `llm_proxy` should keep every device on the network working with zero client reconfiguration.

## Constraints & Non-Goals

- **No live config reloading / file watching:** Config is loaded once at startup. Editing `config.toml` and restarting the service/container is the expected and desired workflow.
- **Backward compatibility:** Existing single-`[backend]` `config.toml` files must keep working unchanged.
- **Offline-first & pure Go:** Keep `CGO_ENABLED=0` and zero external/cloud dependencies.

---

## Proposed `config.toml` Shape

```toml
# Named backends (replaces single [backend] when routing to multiple servers)
[backends.seaslug]
type = "openai"
endpoint = "http://seaslug.ai:8008"
timeout = 300
force_prompt_cache = false
gemma_4_fix = true

[backends.ai3]
type = "openai"
endpoint = "http://ai3.lemon.com:8080"
timeout = 300
force_prompt_cache = true
gemma_4_fix = false

# Role-based model aliases with ordered fallback targets
[aliases.general]
targets = [
  { backend = "seaslug", model = "gemma4-31b" },
  { backend = "ai3" }, # omit model to auto-use the backend's active model
]

[aliases.coding]
targets = [
  { backend = "ai3" },
  { backend = "seaslug", model = "gemma4-31b" },
]

[aliases.fast]
targets = [
  { backend = "seaslug", model = "gemma4-31b" },
  { backend = "ai3" },
]
```

*(Exact TOML key names can be refined during implementation while keeping strict unknown-key rejection in `config.Load`.)*

---

## Implementation Checklist

### 1. Configuration & Validation (`config/config.go`, `config/config_test.go`)
- [ ] Add `[backends.<name>]` map supporting `type`, `endpoint`, `timeout`, and per-backend overrides (`force_prompt_cache`, `gemma_4_fix`, `tool_blacklist`, `chat_text_injection`, `request_sanitization`, `stream_override`, `ollama_overrides`), inheriting top-level defaults when unset.
- [ ] Add `[aliases.<name>]` map with an ordered `targets` list (`backend`, optional `model`).
- [ ] Keep legacy single `[backend]` mode working when `[backends]` / `[aliases]` are not defined; reject invalid combinations (e.g. alias referencing an unknown backend, empty `targets`, invalid backend type).
- [ ] Add config option for unknown incoming model names (e.g. `routing.unknown_model_policy = "error" | "default_alias"` + `routing.default_alias`).
- [ ] Add config option for whether `/v1/models` and `/api/tags` list aliases only or also raw upstream models (default: aliases only when `[aliases]` is configured).
- [ ] Add unit tests in `config/config_test.go` covering legacy single-backend config, multi-backend + aliases config, defaults, and invalid-config rejection.

### 2. Multi-Backend Router & Failover (`backend/`)
- [ ] Add a router implementation (e.g. `backend/router.go`) that wraps the named `backend.Backend` instances.
- [ ] Resolve incoming `req.Model` via `[aliases]` and rewrite the outbound model name to the chosen target's `model`:
  - If `target.model` is set, use it.
  - If `target.model` is omitted, discover the backend's currently loaded model (from `/v1/models` or `/api/tags`, cached briefly or refreshed on failure).
  - Ensure `req.OpenAIRaw["model"]` is also rewritten for `/v1/chat/completions` passthrough requests.
- [ ] Implement ordered failover across `targets`:
  - Fail over on connection errors (refused, unreachable, DNS), connect timeouts, HTTP 5xx, or 404 model-not-found *before* any response chunks have been streamed to the client.
  - Use a short dial/connect timeout (separate from full generation timeout) so failover to a healthy backup server is fast when the primary is shut down.
  - Do not retry mid-stream once bytes have been sent to the client.
- [ ] Return the client's requested alias name in response payloads where appropriate so strict clients don't reject mismatched model names.
- [ ] Implement `ListModels` and `ShowModel` on the router:
  - Advertise all configured aliases on both `/v1/models` and `/api/tags`.
  - Pull metadata (`max_model_len` / `context_length`) from the first healthy target for each alias; if all targets for an alias are temporarily down, still return a minimal entry rather than failing the whole `/v1/models` call.

### 3. Handler Parity, Per-Backend Mutations & Logging (`handlers/`, `database/`, `main.go`)
- [ ] Ensure per-backend request mutations (`tool_blacklist`, `chat_text_injection`, `request_sanitization`, `stream_override`, `ollama_overrides`, `gemma_4_fix`) are applied using the **resolved target backend's** effective config—not just global config—across all three endpoints (`/v1/chat/completions`, `/api/chat`, `/api/generate`).
- [ ] Record the resolved backend name, upstream model, and failover status in stdout logs and SQLite logs (and show them in `/logs`, `/logs/details`, and `/api/logs`) so it's clear which server handled each request.
- [ ] Update the Web UI home page (`/`) in `main.go` and `handlers/templates/home.html` to display the configured backends and alias routing table when multi-backend mode is active.

### 4. Tests & Documentation
- [ ] Add `backend/router_test.go` covering alias rewriting, auto-model discovery, ordered failover (primary down → backup succeeds), all-targets-down error handling, and `/v1/models` + `/api/tags` + `/api/show` synthesis.
- [ ] Add cross-endpoint spy-backend parity tests (`openai_chat`, `ollama_chat`, `ollama_generate`) verifying alias routing and per-backend feature overrides.
- [ ] Run `CGO_ENABLED=0 go test ./...` and verify all existing and new tests pass.
- [ ] Update `config.toml.example`, `README.md`, and `AGENTS.md` to document the multi-backend and alias configuration.

---

## Open Decisions to Confirm Before Coding

1. **Unknown model names:** If a client asks for a model name not in `[aliases]`, should the proxy return an error (400/404) or fall back to a configured `default` alias?
2. **Response model field:** Should `/v1/chat/completions` and `/api/chat` echo back the requested alias (e.g. `"general"`) or the actual upstream model name (e.g. `"gemma4-31b"`)? (Echoing the alias is safest for clients that validate it, while logging the real upstream model in SQLite.)
3. **Model discovery exposure:** Should `/v1/models` and `/api/tags` show *only* configured aliases by default, or optionally include direct upstream model names too?
