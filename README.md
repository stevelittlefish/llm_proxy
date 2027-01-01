# LLM Proxy

A lightweight, Go-based proxy server that provides an Ollama-compatible API while forwarding requests to various LLM backends (OpenAI-compatible APIs like llama.cpp, or actual Ollama instances). All requests and responses are logged to an SQLite database for debugging and analysis.

The main motivation for creating this was to get the Home Assistant Ollama integration to work with llama.cpp.  I've also always wanted a better way to log requests and responses from other LLM based apps (i.e. Open Web UI).  This proxy has a web interface which shows all of the messages including the full context and the system prompt which is really useful for debugging.

## Features

- **Ollama-Compatible API** - Presents an Ollama API interface, compatible with Home Assistant and other Ollama clients
- **Basic OpenAI-Compatible API** - Provides `/v1/chat/completions` and `/v1/models` frontend endpoints for simple OpenAI-style clients
- **Reasoning Passthrough** - Backend reasoning (`reasoning`/`reasoning_content` from OpenAI-compatible servers such as vLLM, or Ollama `thinking`) is returned as `thinking` on Ollama endpoints and as `reasoning_content` on `/v1/chat/completions`
- **Multiple Backends and Aliases** - Route to any number of OpenAI-compatible (vLLM, llama.cpp, …) or Ollama servers, by real model name or by stable aliases like `house`
- **Streaming Support** - Full support for streaming responses with minimal latency
- **Request/Response Logging** - All interactions logged to SQLite with timestamps, latency, and error tracking
- **Web UI** - Built-in interface for viewing logs, request/response details, and configuration
- **JSON Logs API** - Query logged frontend/backend requests and responses from `/api/logs`
- **Model Metadata Passthrough** - Preserves upstream context-window metadata such as `max_model_len` and `details.context_length`
- **Text Injection** - Automatically inject text into user messages (disabled by default) for example "/nothink" to disable thinking
- **Tool Blacklist** - Filter out specific tools from chat requests before forwarding to the backend
- **Request Sanitization** - Drop problematic maximum-token parameters from incoming requests
- **Docker Support** - Production-ready Docker images with health checks
- **Minimal Dependencies** - Uses Go plus TOML parsing and a pure-Go SQLite driver; no C compiler is required
- **Per-Model & Per-Alias Settings** - Request tweaks can be configured per backend + model and selectively overridden per alias (including arbitrary OpenAI `extra_body` JSON)
- **Highly Configurable** - Fine-tune logging, timeouts, CORS, database cleanup, and more

## Quick Start with Docker

The easiest way to run LLM Proxy is using the pre-built Docker images:

### Using Docker Run

```bash
# 1. Create a config file
curl -O https://raw.githubusercontent.com/stevelittlefish/llm_proxy/master/config.toml.example
mv config.toml.example config.toml
# Edit config.toml to configure your backend

# 2. Create data directory
mkdir -p data

# 3. Run the container
docker run -d \
  --name llm-proxy \
  -p 11434:11434 \
  -v $(pwd)/config.toml:/app/config/config.toml:ro \
  -v $(pwd)/data:/app/data \
  ghcr.io/stevelittlefish/llm_proxy:latest
```

### Using Docker Compose

Create a `docker-compose.yml` file:

```yaml
version: '3.8'

services:
  llm-proxy:
    image: ghcr.io/stevelittlefish/llm_proxy:latest
    container_name: llm-proxy
    restart: unless-stopped
    ports:
      - "11434:11434"
    volumes:
      - ./config.toml:/app/config/config.toml:ro
      - ./data:/app/data
```

Then run:

```bash
# Get the example config
curl -O https://raw.githubusercontent.com/stevelittlefish/llm_proxy/master/config.toml.example
mv config.toml.example config.toml
# Edit config.toml to configure your backend

# Create data directory
mkdir -p data

# Start the service
docker-compose up -d
```

For advanced Docker setup (building from source, custom networks, etc.), see [DOCKER.md](DOCKER.md).

## Use Case

This proxy is designed to sit between Home Assistant (or any Ollama client) and llama.cpp (or other backends), allowing you to:
- Use Home Assistant's Ollama integration with llama.cpp for faster responses
- Log all LLM interactions for debugging and analysis
- Switch between different backends without reconfiguring clients
- Map model names between different systems

## Installation

### Download Pre-built Binaries

The easiest way to get started is to download a pre-built binary from the [releases page](https://github.com/stevelittlefish/llm_proxy/releases).

1. Download the Linux x86_64 archive: `llm_proxy_VERSION_linux_amd64.tar.gz`

**Note:** Pre-built binaries are currently only available for Linux x86_64. macOS, Windows, and ARM64 users should [build from source](#build-from-source) or use Docker.

2. Extract the archive:
   ```bash
   tar -xzf llm_proxy_VERSION_linux_amd64.tar.gz
   cd llm_proxy_VERSION_linux_amd64
   ```

3. Edit `config.toml` to configure your backend

4. Run the proxy:
   ```bash
   ./llm_proxy
   ```

### Build from Source

If you prefer to build from source:

#### Prerequisites

- Go 1.25 or later

#### Quickstart

Clone the repository and then do:

```bash
git clone https://github.com/stevelittlefish/llm_proxy
cd llm_proxy
cp config.toml.example config.toml
# Edit the file to change settings
go run .
```

Or use the included helper script:

```bash
./run.sh
```

#### Build Binary

```bash
git clone https://github.com/stevelittlefish/llm_proxy
cd llm_proxy
go mod download
CGO_ENABLED=0 go build -o llm_proxy
```

### Docker Installation

See [DOCKER.md](DOCKER.md) for Docker and Docker Compose installation instructions.

## Configuration

Create a `config.toml` file based on `config.toml.example`. The config is read once at startup: edit it and restart the proxy to apply changes.

```toml
[server]
host = "0.0.0.0"
port = 11434

[database]
path = "./data/llm_proxy.db"

# One section per upstream server, in priority order.
[backends.seaslug]
type = "openai"
endpoint = "http://seaslug:8008"
timeout = 300

[backends.ollama]
type = "ollama"
endpoint = "http://ollama-box:11434"

# Stable names for clients, each pointing at one backend and model.
[aliases]
house = { backend = "seaslug", model = "gemma4-31b" }
coding-fast = { backend = "ollama", model = "qwen4:8b" }

# Per-model request tweaks, matched by exact model name.
[backends.seaslug.models."gemma4-31b"]
gemma_4_fix = true
max_tokens_policy = "drop_above"
max_tokens_limit = 8192

[backends.seaslug.models."gemma4-31b".chat_text_injection]
text = "/nothink"
mode = "last"

[backends.ollama.models."qwen4:8b"]
ollama_thinking = "off"
```

### How Routing Works

Every request names a model. The proxy decides where it goes like this:

1. **Alias:** if the name is in `[aliases]`, the request goes to that alias's backend, with the alias's model name sent upstream. Aliases take priority over real model names.
2. **Real model name:** otherwise the proxy looks for a backend currently serving that exact name (and allowing it, if the backend has `allowed_models`), checking backends in config order, and the first match wins.
3. **Anything else** gets a `404` (`{"error": "..."}` on Ollama endpoints, an OpenAI-style `model_not_found` error on `/v1/chat/completions`). There is no fallback to some other model.

Responses always carry the model name the client asked for. The request log records the requested name, the backend type and the backend URL.

The proxy learns which models each backend serves by asking it (`/v1/models` or `/api/tags`), so starting or stopping models on a server needs no proxy restart. The lists are cached for 10 seconds and refreshed in the background, and refetched straight away when a request names a model that isn't in them. A backend that can't be reached simply contributes no models: connecting gives up after 5 seconds, separately from the backend's `timeout`.

`/v1/models` and `/api/tags` list the aliases first (only those whose target model is currently being served), then every model currently served by any backend, minus models left out of a backend's `allowed_models`.

Per-model settings are looked up for the backend and upstream model a request was routed to, so settings for `qwen4:8b` apply whether a client asks for `qwen4:8b` or for an alias pointing at it. If the request arrived via an alias that defines overrides, those alias overrides are layered on top of the model's settings (alias wins).

### Configuration Options

#### Server
- `host`: IP address to bind to (default: `0.0.0.0`)
- `port`: Port to listen on (default: `11434` - Ollama's default port)
- `enable_cors`: Enable CORS middleware (default: `false`) - this will allow any web page to directly access the server via javascript
- `log_messages`: Log message content in human-readable format to stdout (default: `false`)
- `log_raw_requests`: Log raw JSON request payloads (pretty-printed) to stdout (default: `false`)
- `log_raw_responses`: Log raw JSON response payloads (pretty-printed) to stdout (default: `false`)
- `verbose`: Enable verbose logging for debugging - logs filtered blacklisted tools, text injection operations, and all HTTP requests/responses with status codes (default: `false`)

**Logging Options:**
- All three logging options are independent and can be enabled together
- `log_messages` provides human-readable summaries (e.g., "Model: llama2, Prompt: Why is the sky blue?")
- `log_raw_requests` shows the exact JSON payloads received by the proxy
- `log_raw_responses` shows the complete JSON responses (including all streaming chunks)
- All logs go to stdout and can be redirected to files if needed
- Note: These are stdout logs only; database logging is always enabled regardless of these settings

#### Backends
Each `[backends.<name>]` section describes one upstream server. The name is yours to choose.

- `type`: `"openai"` for any OpenAI-compatible server (vLLM, llama.cpp, …) or `"ollama"` for an Ollama instance
- `endpoint`: URL of the backend service
  - For llama.cpp: typically `http://localhost:8080`
  - For Ollama: typically `http://localhost:11434`
- `timeout`: How many seconds the backend may send nothing before the proxy gives up on it (default: `300`). It is not a limit on the whole request: a reply may take any length of time while data or keep-alive pings keep arriving. Raise it for a backend that says nothing while it reads a long prompt
- `public_endpoint`: Optional address clients elsewhere on the network use to reach this backend directly, shown on the `/models` page. Set it when `endpoint` only works from the proxy, such as a Docker service name. Defaults to `endpoint`.
- `allowed_models`: Optional list of exact model names this backend may list and serve by name. When set, every other model on the backend is hidden from `/v1/models` and `/api/tags`, and requesting it by name gets a `404`. Aliases are not restricted by it, and can point at any model the backend serves. Omit it to allow everything; an empty list is rejected.

```toml
[backends.ollama]
type = "ollama"
endpoint = "http://localhost:11434"
# Only advertise these two of the dozens of models on this Ollama box.
allowed_models = ["gemma4:31b", "qwen4:8b"]
```

Backends are listed in priority order: when several backends serve the same model name, the first one in the file wins.

#### Aliases
Each entry in `[aliases]` maps a stable name to exactly one backend and model. Simple aliases can use inline tables under `[aliases]`, and aliases that need their own request tweaks can use a `[aliases.<name>]` table:

```toml
[aliases]
house = { backend = "seaslug", model = "gemma4-31b" }
coding = { backend = "qwen4-trial", model = "qwen4-35b-a3b" }

[aliases.homeassistant]
backend = "qwen4-trial"
model = "qwen4-35b-a3b"
tool_blacklist = ["HassMediaSearchAndPlay"]
max_tokens_policy = "drop_above"
max_tokens_limit = 8000
extra_body = { chat_template_kwargs = { enable_thinking = false } }
```

- `backend`: Name of a `[backends.<name>]` section (required)
- `model`: Model name to request from that backend (required)
- **Optional overrides**: Any key from [Per-Model Settings](#per-model-settings) (`extra_body`, `tool_blacklist`, `max_tokens_policy`, `max_tokens_limit`, `stream_override`, `gemma_4_fix`, `force_prompt_cache`, `ollama_thinking`, and `[aliases.<name>.chat_text_injection]`) may be set on an alias.
  - **Precedence**: Alias settings override the target model's settings; omitted keys inherit from the target model. Explicitly setting a falsy or empty value on an alias (such as `gemma_4_fix = false`, `tool_blacklist = []`, or `chat_text_injection = { text = "" }`) overrides an inherited model setting. `tool_blacklist` replaces the model's list, while `extra_body` deep-merges onto any model-level `extra_body` (with alias keys winning on conflict).
  - **Validation**: Alias overrides are validated at startup against the target backend's `type`, and unknown keys are rejected.

Clients use the alias as their model name, so swapping the model behind it—or giving one client (like Home Assistant) different reasoning/tool rules on a shared model—is a config-only change.

#### Database
- `path`: Path to SQLite database file (default: `./data/llm_proxy.db`)
- `max_requests`: Maximum number of requests to keep in the database (default: `100`). Older requests are automatically deleted during cleanup.
- `cleanup_interval`: How often (in minutes) to run the cleanup task (default: `5`). Set to `0` to disable automatic cleanup.

**Database Cleanup:**
- The cleanup task runs automatically in the background based on the `cleanup_interval`
- When triggered, it removes the oldest requests, keeping only the most recent `max_requests` entries
- The first cleanup runs immediately on startup, then repeats at the configured interval
- Set `max_requests` to `0` or `cleanup_interval` to `0` to disable automatic cleanup
- All request/response data is permanently deleted when cleaned up

#### Per-Model Settings
Request tweaks are configured per backend and model, under `[backends.<backend>.models."<model>"]`. The model name must match the name the backend reports **exactly**; quote it, since model names often contain `:`, `/` or `.`. A model without a settings block gets no tweaks, and every key is optional.

| Key | Default | Applies to |
| --- | --- | --- |
| `gemma_4_fix` | `false` | OpenAI backends only |
| `force_prompt_cache` | `false` | OpenAI backends only |
| `tool_blacklist` | `[]` | Chat endpoints |
| `stream_override` | `"passthrough"` | All endpoints |
| `max_tokens_policy` | `"preserve"` | All endpoints |
| `max_tokens_limit` | `0` | All endpoints |
| `ollama_thinking` | `"passthrough"` | Ollama backends only; chat endpoints |
| `chat_text_injection.text` | `""` (disabled) | Chat endpoints |
| `chat_text_injection.mode` | `"last"` | Chat endpoints |
| `extra_body` | `{}` (none) | OpenAI backends only; chat endpoints |

Settings that a backend type can't honour (for example `gemma_4_fix` or `extra_body` on an Ollama backend) are rejected at startup rather than silently ignored. All of these keys can also be overridden per alias under `[aliases.<name>]`.

##### Tool Blacklist
- `tool_blacklist`: List of tool names to filter out from chat requests
- **Only applies to chat endpoints** (`/api/chat` and `/v1/chat/completions`; tools are not used in `/api/generate`)
- Tools are matched by their function name and removed before the request is forwarded, so the LLM never sees them
- Filtering happens after text injection but before backend forwarding
- With `verbose = true`, a log message is printed for each filtered tool: `Filtering out blacklisted tool: <name>`

##### Force Prompt Cache
- `force_prompt_cache`: When `true`, adds `cache_prompt: true` to OpenAI API requests for this model, on both `/api/chat` and `/api/generate`
- Only allowed on OpenAI backends

##### Max Tokens Policy
- `max_tokens_policy`: How to handle incoming maximum-token parameters
  - `"preserve"`: Keep incoming values unchanged
  - `"drop_above"`: Drop the parameter only when it is greater than `max_tokens_limit`
  - `"drop"`: Always drop it and let the backend choose
- `max_tokens_limit`: Threshold used when `max_tokens_policy = "drop_above"`
- Applies to OpenAI-compatible `max_tokens` on `/v1/chat/completions` and Ollama-compatible `options.num_predict` on `/api/chat` and `/api/generate`
- Runs after raw request logging, so `log_raw_requests = true` still shows the original client payload

##### Chat Text Injection
- `chat_text_injection.text`: Text to inject (e.g. `"/nothink"`); injection is disabled when this is empty
- `chat_text_injection.mode`: Where to inject it
  - `"first"`: Appended to the first message with `role == "user"`
  - `"last"`: Appended to the last message with `role == "user"` (typically the current user input)
  - `"system"`: Appended to the existing system message, or added as a new system message at the start
- **Only applies to chat endpoints** (`/api/chat` and `/v1/chat/completions`, not `/api/generate`)
- Skipped if the text is already present; otherwise added with a preceding space: `"hello"` becomes `"hello /nothink"`
- Happens after raw request logging but before the backend call

##### Stream Override
- `stream_override`: Force the streaming behavior of the proxy's call to the backend, ignoring what the client asked for
  - `"passthrough"`: Ask the backend for whatever the client requested
  - `"always"`: Always ask the backend to stream
  - `"never"`: Always ask the backend for a single non-streamed response
- Applies to `/api/chat`, `/api/generate`, and `/v1/chat/completions`
- Only changes how the proxy talks to the backend. The client always gets the format it originally requested: a client that asked to stream still gets an SSE/NDJSON stream (the proxy reshapes one backend response into a single chunk if needed), and a client that asked for a single response still gets exactly one JSON object (the proxy aggregates backend chunks if needed)
- Useful when a backend behaves better one way (e.g. avoiding timeouts on long generations by always streaming, or avoiding a broken streaming mode)

##### Ollama Thinking
- `ollama_thinking`: Force the Ollama-native `think` flag on outbound `/api/chat` requests
  - `"passthrough"`: Do not change `think`; preserve a client-supplied value if present
  - `"off"`: Force `think: false` to disable model reasoning
  - `"on"`: Force `think: true`
- Applies only to chat endpoints (`/api/chat` and `/v1/chat/completions`), and only allowed on Ollama backends
- Useful for OpenAI-compatible clients that cannot toggle Ollama thinking through `/v1/chat/completions`

##### Extra Body
- `extra_body`: Arbitrary nested TOML table merged as JSON into outgoing OpenAI `/v1/chat/completions` payloads after request translation
- Applies to chat requests arriving on both `/api/chat` (Ollama) and `/v1/chat/completions` (OpenAI), and only allowed on OpenAI backends
- Performs a recursive JSON-object deep-merge: nested objects merge key-by-key, while conflicting scalars, arrays, or type mismatches are **overwritten** by `extra_body` so proxy/alias settings always take precedence over client-supplied values
- Useful for backend-specific reasoning toggles such as `extra_body = { chat_template_kwargs = { enable_thinking = false } }` (vLLM / Qwen) or `extra_body = { reasoning_effort = "low" }`

##### Gemma 4 Fix
- `gemma_4_fix`: Enable the Gemma 4 streaming-corruption mitigation for this model
- Self-contained, removable mitigation for two known bugs in vLLM's `gemma4` tool-call and reasoning parsers, relevant when the backend is vLLM serving Gemma 4 with `--tool-call-parser gemma4 --reasoning-parser gemma4`
- Detects when vLLM's tool-call parser leaks raw control-token tool-call syntax into the response `content` field instead of producing a structured `tool_calls` delta, and transparently retries (or sends a short internal follow-up turn if real content already streamed to the client) so the client never sees the corrupted text
- Also strips leaked `<|channel>thought ... <channel|>` reasoning-channel wrapper tokens from streamed content
- Applies only to the streaming chat path (`/api/chat` and `/v1/chat/completions`); does not affect `/api/generate`
- Only allowed on OpenAI backends

### Migrating from the Single-Backend Config

Older versions used a single `[backend]` section plus global tweak sections (`[backend_openai]`, `[request_sanitization]`, `[chat_text_injection]`, `[stream_override]`, `[ollama_overrides]`, `[gemma_4_fix]`). That format is no longer supported: the proxy refuses to start with it and prints a suggested translation of your config.

To migrate by hand:

1. Rename `[backend]` to `[backends.main]` (any name works) and keep `type`, `endpoint` and `timeout`.
2. The tweaks are now per model. Create a `[backends.main.models."<model>"]` block for each model that needs them, using the exact model name your backend reports.
3. Move the old settings into that block:

| Old | New (inside the model block) |
| --- | --- |
| `backend.tool_blacklist` | `tool_blacklist` |
| `backend_openai.force_prompt_cache` | `force_prompt_cache` |
| `request_sanitization.max_tokens_policy` | `max_tokens_policy` |
| `request_sanitization.max_tokens_limit` | `max_tokens_limit` |
| `stream_override.mode` | `stream_override` |
| `ollama_overrides.thinking` | `ollama_thinking` |
| `gemma_4_fix.enabled` | `gemma_4_fix` |
| `chat_text_injection.text` / `.mode` | `[...models."<model>".chat_text_injection]` `text` / `mode` (`enabled` is gone: set `text` to enable) |

4. `[server]` and `[database]` are unchanged.

**Model names now matter.** Previously the proxy forwarded whatever model name the client sent, and some backends (such as llama.cpp's server) ignore it. Now a name must be an alias or a model the backend actually reports, or the request gets a `404`. If your clients send a name your backend doesn't report, add an alias with that name:

```toml
[aliases]
"what-my-client-sends" = { backend = "main", model = "the-name-the-backend-reports" }
```

## Usage

### Start the Server

```bash
./llm_proxy -config config.toml
```

Or use the default config file location:

```bash
./llm_proxy
```

When running from source, the helper script does the same thing with `go run`:

```bash
./run.sh
```

### Test with curl

#### Generate Endpoint (Streaming)
```bash
curl -X POST http://localhost:11434/api/generate \
  -H "Content-Type: application/json" \
  -d '{
    "model": "llama2",
    "prompt": "Why is the sky blue?",
    "stream": true
  }'
```

#### Chat Endpoint (Streaming)
```bash
curl -X POST http://localhost:11434/api/chat \
  -H "Content-Type: application/json" \
  -d '{
    "model": "llama2",
    "messages": [
      {"role": "user", "content": "Hello, how are you?"}
    ],
    "stream": true
  }'
```

#### List Models
```bash
curl http://localhost:11434/api/tags
```

### Chat Client

A small dependency-free terminal chat client is included for quick manual testing:

```bash
go run ./cmd/chatclient -config config.toml
```

Or use the helper script:

```bash
./client.sh
```

By default it connects to the proxy using the Ollama-compatible API. To use the OpenAI-compatible API instead:

```bash
go run ./cmd/chatclient -config config.toml --openai
```

With the helper script:

```bash
./client.sh --openai
```

To test a vision-capable backend through the OpenAI-compatible API, send an image file as the first user message:

```bash
./client.sh --openai --image images/example.png
```

The client reads the server host and port from the same config file as the proxy. It auto-selects the first model returned by the proxy, or you can choose one explicitly:

```bash
go run ./cmd/chatclient -config config.toml --model llama2
```

The client also accepts `--url` if you want to bypass config-based connection discovery.

Inside the client, use `/clear` to reset chat history, `/model NAME` to switch models, and `/quit` to exit.

### Configure Home Assistant

In Home Assistant, configure the Ollama integration to point to your proxy:

```yaml
# configuration.yaml
conversation:
  llm:
    provider: ollama
    base_url: "http://your-proxy-ip:11434"
    model: "llama2"
```

## API Endpoints

### Ollama-Compatible Endpoints

The proxy implements the following Ollama API endpoints:

- `POST /api/generate` - Text completion
- `POST /api/chat` - Chat completion
- `GET /api/tags` - List available models
- `POST /api/show` - Show model information

Model listing and show responses preserve upstream metadata where available, including context length fields used by OpenAI- and Ollama-compatible clients.
If an OpenAI-compatible backend does not provide a usable `/v1/models` response, model listing falls back to a single model named `default` so clients that require discovery can still connect.

### OpenAI-Compatible Endpoints

The proxy implements the following basic OpenAI API endpoints:

- `POST /v1/chat/completions` - Chat completion
- `GET /v1/models` - List available models

### Web UI Endpoints

- `GET /` - Home page with configuration overview
- `GET /models` - Table of every alias and every model on every backend, including models hidden by `allowed_models` and backends that are down. Click a row for how to connect through the proxy and directly, and a "Copy for agent" button that copies those details as plain text
- `GET /logs` - Paginated list of all requests/responses
- `GET /logs/details?id=<id>` - Detailed view of a specific request
- `GET /logs/download?id=<id>` - Download one complete log entry as Markdown for debugging
- `GET /api/logs` - JSON list of logged requests; supports filters such as `limit`, `offset`, `model`, `endpoint`, `backend_type`, `backend_name`, `upstream_model`, `status`, `errors_only`, `since`, `until`, `q`, `order`, and `bodies`
- `GET /api/logs/{id}` - JSON detail for one logged request, always including frontend/backend request and response bodies
- `GET /api/logs?id=<id>` - Query-parameter form of the same JSON detail endpoint
- `GET /health` - Health check endpoint (returns "OK")

The web interface provides an easy way to browse logs, inspect request/response details, and monitor the proxy's configuration without needing direct database access. The JSON logs API exposes the same stored request data for debugging tools; see [docs/logs-api.md](docs/logs-api.md) for the full API reference.

## Backend Types

### OpenAI Backend

Use `"type": "openai"` to connect to OpenAI-compatible APIs like llama.cpp:

- Translates Ollama requests to OpenAI format
- Converts streaming SSE responses to Ollama's newline-delimited JSON
- Maps parameters (temperature, max_tokens, etc.)
- Sends `/api/generate` to the backend's `/v1/completions` as **raw text completion**: the prompt is not wrapped in the model's chat template, so the model continues the text rather than answering it. This differs from real Ollama, which applies the template unless the request sets `"raw": true`. Chat endpoints are unaffected. (Known difference, deliberately left as is.)

Example llama.cpp command:
```bash
./server -m model.gguf --port 8080 --host 0.0.0.0
```

### Ollama Backend

Use `"type": "ollama"` to wrap an existing Ollama instance:

- Simple pass-through with logging
- Useful for debugging and monitoring Ollama usage
- No translation required

Example Ollama configuration:
```toml
[backends.ollama]
type = "ollama"
endpoint = "http://localhost:11435"
```

## Architecture

```
┌─────────────────┐
│ Home Assistant  │
│  (Ollama API)   │
└────────┬────────┘
         │
         v
┌─────────────────┐
│   LLM Proxy     │
│ - Logging       │
│ - Translation   │
└────────┬────────┘
         │
    ┌────┴────┐
    v         v
┌────────┐  ┌────────┐
│ llama  │  │ Ollama │
│  .cpp  │  │        │
└────────┘  └────────┘
```

## Project Structure

```
llm_proxy/
├── main.go                 # Entry point and server setup
├── cmd/
│   └── chatclient/         # Dependency-free terminal chat client
├── config/
│   ├── config.go           # Configuration loading and validation
│   └── legacy.go           # Old-format detection and migration hint
├── backend/
│   ├── backend.go          # Backend interface
│   ├── openai.go           # OpenAI backend implementation
│   ├── router.go           # Alias and model-name routing across backends
│   ├── gemma4_fix.go       # Optional Gemma 4/vLLM stream mitigation
│   └── ollama.go           # Ollama backend implementation
├── handlers/
│   ├── generate.go         # /api/generate handler
│   ├── chat.go             # /api/chat handler
│   ├── models.go           # /api/tags and /api/show handlers
│   ├── openai_frontend.go  # /v1/chat/completions and /v1/models handlers
│   ├── chat_features.go    # Shared chat injection and tool filtering
│   ├── request_sanitization.go # Maximum-token request policies
│   ├── stream_override.go  # Backend streaming override
│   ├── model_settings.go   # Per-model settings lookup
│   ├── home_data.go        # Home page configuration summary
│   ├── models_page.go      # /models page: all models and how to connect
│   ├── logs_api.go         # /api/logs JSON handlers
│   ├── web.go              # Web UI handlers
│   ├── static/             # Embedded static assets
│   └── templates/          # HTML templates for web UI
│       ├── home.html       # Configuration overview
│       ├── models.html     # Models table
│       ├── logs.html       # Request logs list
│       └── details.html    # Request details view
├── models/
│   └── types.go            # Request/response types
├── database/
│   ├── sqlite.go           # SQLite connection and initialization
│   └── queries.go          # Database queries
├── middleware/
│   ├── cors.go             # CORS middleware
│   └── logging.go          # Verbose request logging middleware
├── run.sh                  # Run the proxy from source
├── client.sh               # Run the chat client from source
├── Dockerfile              # Docker build configuration
├── docker-compose.yml      # Docker compose setup
├── docker-compose.override.yml.example # Local ports and volumes
├── config.toml.example     # Example configuration
├── docs/                   # Logs API and Gemma 4 mitigation notes
└── README.md               # This file
```

## Performance

Streaming responses are normally forwarded with minimal latency. The proxy retains response data for SQLite logging, aggregates chunks when a non-streaming client response is required, and may briefly hold suspicious content when the optional Gemma 4 mitigation is enabled.

## Docker Deployment

See [DOCKER.md](DOCKER.md) for detailed Docker and Docker Compose instructions.

## Releases

This project uses automated builds via GitHub Actions and GoReleaser. When you push a tag starting with `v`, it builds the configured release artifacts and creates a GitHub release.

### Creating a Release

Use the included `make_release.sh` script to create and push a release:

```bash
./make_release.sh v1.0.0 "Initial release"
```

The script will:
1. Validate the version format (must start with `v`)
2. Check for uncommitted changes and warn if found
3. Verify you're on the `master` branch
4. Check that the tag doesn't already exist
5. Show a summary and ask for confirmation
6. Create an annotated tag with your message
7. Push the tag to GitHub

Pass `-y` before the version to skip the confirmation, for example from a script. With `-y`, uncommitted changes or a branch other than `master` stop the release instead of prompting. The script only pushes the tag, so push `master` as well.

GitHub Actions will then automatically:
1. Build a Linux x86_64 binary
2. Build and publish Docker images
3. Create release archives with config files and documentation
4. Generate checksums
5. Create a GitHub release with all artifacts

**Manual Release (alternative)**:
```bash
git tag -a v1.0.0 -m "Release v1.0.0"
git push origin v1.0.0
```

### Release Artifacts

Each release includes:
- A pre-built Linux x86_64 binary
- `config.toml` (ready to edit)
- Documentation (README.md, LICENCE.md, DOCKER.md)
- Data directory with README
- SHA256 checksums for verification

## Contributing

I didn't write that much of the code, my good friend Claude did through the Cline plugin in Visual Studio Code.  It cost me $12.78 in tokens and took around half a day.  Not bad! (EDIT: more like $25 now!)

Contributions are welcome! Please feel free to submit issues and pull requests to the repository.

## Note: 2026-06-19

Wow things have moved so quickly with AI!

I built this in Jan 2026 when I hadn't really used proper AI coding tools before.  I was running Cline with local models, and swapped it over to Claude to build this.  At work I was using a little bit of Copilot but that was it.

Now it's June and I don't write code myself at work any more and rely heavily on Claude Code.  I did the latest batch of updates to this project using Codex and it was so quick and easy.

Fingers crossed, in 6 months time I still have a job and my work hasn't been completely automated!
