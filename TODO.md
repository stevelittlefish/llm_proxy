# TODO: Multiple backends, aliases and per-model settings

## Why

Every client on the network (LemonChat, Home Assistant, coding agents,
Pi, Slot VC, Musical Wallpaper Factory, ad hoc apps…) currently has a
model name and server hardcoded. Swapping a model on any box means
editing dozens of places.

Goal: every client points at the proxy once, and from then on model
swaps are a `config.toml` edit plus a proxy restart.

## Decisions

- **Config is read at startup only.** Restart to apply changes. No file
  watching or live reload, so half-edited config is never picked up.
- **Several named backends**, each with its own `type` and `endpoint`.
  Only two types: `openai` (vLLM, llama.cpp, Gufo, anything speaking the
  OpenAI API) and `ollama`. Mixed types are normal.
- **Aliases** (e.g. `house`, `coding-big`, `coding-fast`) each point at
  exactly **one** backend and model. No fallback targets.
- **Real model names pass through.** A request for a name that isn't an
  alias goes to whichever backend is currently serving that exact name.
  If several backends serve it, the first one in config order wins. If
  none serve it, the request fails. No fallback, ever, for real names.
- **The proxy finds live models by asking the backends**, because models
  get swapped on a box without the proxy config changing. Fetch every
  backend's model list in parallel with a short connect timeout, cache it
  for a few seconds, and refetch once on a cache miss before giving up.
- **Model lists** (`/v1/models`, `/api/tags`): aliases first, then every
  real model currently online across all backends. Hide an alias whose
  target isn't currently being served. Backends that are down just
  contribute nothing; they don't fail the whole list.
- **Responses echo the model name the client asked for** (alias or real).
  The proxy's own logs record the alias, the backend and the upstream
  model.
- **Request tweaks are per backend + model**, matched by exact model name:
  `gemma_4_fix`, `force_prompt_cache`, `tool_blacklist`,
  `chat_text_injection`, `stream_override`, max-tokens sanitization and
  the Ollama thinking override. A model with no settings block gets no
  tweaks. The global tweak sections go away.
- **The old config format is not supported.** At startup, detect the old
  sections (`[backend]`, `[backend_openai]`, the global tweak sections),
  refuse to start, and point at a migration section in the README. If
  it's cheap, also print a suggested new-format config translated from
  the old one. Keep that in one isolated function; no compatibility
  layer anywhere else.

## Proposed config shape (a first draft, expect changes)

```toml
[server]
host = "0.0.0.0"
port = 11434

[database]
path = "./data/llm_proxy.db"

# Backends, in priority order for real-name lookups.
[backends.seaslug]
type = "openai"
endpoint = "http://seaslug:8008"
timeout = 300

[backends.strix]
type = "openai"
endpoint = "http://strix:8080"

[backends.ollama]
type = "ollama"
endpoint = "http://ollama-box:11434"

# Aliases: one target each.
[aliases]
house       = { backend = "seaslug", model = "qwen4-32b" }
coding-big  = { backend = "strix",   model = "some-moe-coder" }
coding-fast = { backend = "ollama",  model = "qwen4:8b" }

# Per-model settings live under their backend. Exact name match.
# Nesting it this way leaves room for later inheritance:
# global defaults -> [backends.x] -> [backends.x.models."y"].
[backends.seaslug.models."gemma4-31b"]
gemma_4_fix = true
force_prompt_cache = true
tool_blacklist = []
stream_override = "passthrough"      # passthrough | always | never
max_tokens_policy = "preserve"       # preserve | drop | drop_above
max_tokens_limit = 0

[backends.seaslug.models."gemma4-31b".chat_text_injection]
text = "/nothink"
mode = "last"                        # first | last | system

[backends.ollama.models."qwen4:8b"]
ollama_thinking = "off"              # passthrough | off | on
```

## Checklist

### Config (`config/`)
- [x] New `Config` shape: `[backends.<name>]`, `[aliases]`,
      `[backends.<name>.models."<model>"]`. Keep the strict rejection of
      unknown keys.
- [x] Validate: at least one backend, valid types, aliases reference
      existing backends, enum values inside model settings are valid.
- [x] Preserve backend order from the file (TOML maps are unordered, so
      read the key order from the decoder metadata).
- [x] Detect the old format and fail with a helpful message and a README
      link (and optionally a printed translation).
- [x] Tests: loading the new format, defaults, invalid values, unknown
      alias backend, old-format detection.

### Routing (`backend/`)
- [x] A router (`backend/router.go`) that owns the named backends.
      Handlers call `Resolve` and then talk to the returned backend.
- [x] Resolution: alias → (backend, model); otherwise look the real name
      up in the live model lists (first backend in config order); else
      return a "model not found" error.
- [x] Live model list cache: parallel fetch, short connect timeout
      (separate from the long generation timeout), TTL of a few seconds,
      refetch once on a miss. Stale lists are served while a background
      refresh runs, so a switched-off box doesn't stall requests.
- [x] Rewrite the outbound model to the upstream name; rewrite the
      response chunks back to the name the client asked for.
- [x] `ListModels`: live aliases first, then the merged real models.
- [x] `ShowModel`: resolve, then delegate to the target backend using
      the upstream name.

### Per-model settings (`handlers/`, `backend/`)
- [x] Look up the settings for (backend, model) and apply them instead
      of the global config, across `/v1/chat/completions`, `/api/chat`
      and `/api/generate`.
- [x] Use the router's resolved (backend, upstream model) for that
      lookup, so settings follow the upstream model whether it was asked
      for by name or through an alias.
- [x] `gemma_4_fix` and `force_prompt_cache` become per-request options
      rather than `OpenAIBackend` constructor arguments.
- [x] Spy-backend parity tests across the three endpoints showing a
      setting applies only to its model.

### Logging and UI
- [ ] Store the backend name and the upstream model alongside the
      requested model (add columns with a migration that tolerates
      existing databases).
- [ ] Show them in `/logs`, `/logs/details` and `/api/logs`.
- [x] Home page: list the backends, aliases and per-model settings.
- [ ] Home page: show which aliases and models are currently live.

### Docs
- [x] Rewrite `config.toml.example` in the new format.
- [x] README: the new configuration section, and a "Migrating from the
      single-backend config" section that the startup error links to.
- [x] Update `AGENTS.md` and `DOCKER.md` to match.
- [x] Once routing works, drop the "work in progress" note in README
      and AGENTS.md, and the startup warning in `main.go`.
- [x] README: explain how routing works, and that model names must now
      match what a backend reports (or be an alias).

## Wishlist (not now)

- `/api/generate` on OpenAI-type backends is always raw completion
  (`/v1/completions`, no chat template), whereas Ollama templates the
  prompt unless `raw: true`. Documented in the README; left as is unless
  a client turns out to need Ollama's behaviour.

- Inheritance for settings: global defaults → per backend → per model.
- Pattern or prefix matching for per-model settings (e.g. any `gemma4*`).
- Fallback targets for aliases.
- A custom response field or endpoint exposing the real upstream model
  for internal tooling.
- A way to target a specific backend when several serve the same model
  name (e.g. `strix/qwen4`).
