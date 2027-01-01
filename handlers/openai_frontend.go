package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"llm_proxy/backend"
	"llm_proxy/config"
	"llm_proxy/database"
	"llm_proxy/models"
)

// OpenAIChatCompletionsHandler handles OpenAI-compatible /v1/chat/completions requests.
type OpenAIChatCompletionsHandler struct {
	router ModelRouter
	db     *database.DB
	config *config.Config
}

// NewOpenAIChatCompletionsHandler creates a new OpenAI-compatible chat handler.
func NewOpenAIChatCompletionsHandler(router ModelRouter, db *database.DB, config *config.Config) *OpenAIChatCompletionsHandler {
	return &OpenAIChatCompletionsHandler{
		router: router,
		db:     db,
		config: config,
	}
}

// ServeHTTP implements the http.Handler interface.
func (h *OpenAIChatCompletionsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	startTime := time.Now()

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Printf("OpenAI chat request: failed to read request body: %v", err)
		h.logInvalidRequest(startTime, "", fmt.Sprintf("failed to read request body: %v", err))
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	var req models.OpenAIChatRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Printf("OpenAI chat request: invalid request body: %v\nBody: %s", err, string(bodyBytes))
		h.logInvalidRequest(startTime, string(bodyBytes), fmt.Sprintf("invalid request body: %v", err))
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	var rawReq map[string]json.RawMessage
	if err := json.Unmarshal(bodyBytes, &rawReq); err != nil || rawReq == nil {
		log.Printf("OpenAI chat request: invalid request body: %v\nBody: %s", err, string(bodyBytes))
		h.logInvalidRequest(startTime, string(bodyBytes), fmt.Sprintf("invalid request body: %v", err))
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if h.config.Server.LogRawRequests {
		reqJSON, err := json.MarshalIndent(req, "", "  ")
		if err == nil {
			log.Printf("=== Raw OpenAI Chat Request ===\n%s\n================================", string(reqJSON))
		}
	}

	target, err := h.router.Resolve(r.Context(), req.Model)
	if err != nil {
		log.Printf("OpenAI chat request: %v", err)
		status := routeErrorStatus(err)
		h.logRequest(startTime, req.Model, target, req.Stream, cloneMessages(req.Messages), "", status, err.Error(), string(bodyBytes), "", "", "", "", lastMessageContent(req.Messages))
		writeOpenAIError(w, status, err.Error())
		return
	}
	logRoute(h.config.Server.Verbose, req.Model, target)

	settings := targetSettings(h.config, target)
	applyOpenAIChatRequestSanitization(&req, rawReq, settings, h.config.Server.Verbose)
	clientWantsStream := req.Stream
	req.Stream = resolveStream(clientWantsStream, settings)

	chatReq := models.ChatRequest{
		Model:     target.Model,
		Messages:  req.Messages,
		Stream:    req.Stream,
		Tools:     req.Tools,
		Think:     openAIRawThink(rawReq),
		OpenAIRaw: rawReq,
		Proxy:     proxyOptions(settings),
	}
	if req.MaxTokens > 0 {
		chatReq.Options = map[string]interface{}{
			"num_predict": float64(req.MaxTokens),
		}
	}

	originalLastMessage := lastMessageContent(chatReq.Messages)
	originalMessages := cloneMessages(chatReq.Messages)

	applyChatFeatures(&chatReq, settings, h.config.Server.Verbose)
	syncOpenAIRawChatRequest(&chatReq)

	if h.config.Server.LogMessages {
		log.Printf("=== OpenAI Chat Request ===")
		log.Printf("Model: %s", chatReq.Model)
		log.Printf("Messages:")
		for i, msg := range chatReq.Messages {
			log.Printf("  [%d] %s: %s", i, msg.Role, msg.Content)
		}
		log.Printf("===========================")
	}

	respChan, backendMeta, err := target.Backend.Chat(r.Context(), chatReq)
	if err != nil {
		log.Printf("Backend error: %v", err)
		h.logRequest(startTime, req.Model, target, clientWantsStream, originalMessages, "", http.StatusInternalServerError, err.Error(), string(bodyBytes), "", backendMeta.RawRequest, backendMeta.RawResponse, backendMeta.URL, originalLastMessage)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if clientWantsStream {
		h.streamResponse(r.Context(), w, req.Model, target, respChan, startTime, chatReq, string(bodyBytes), backendMeta, originalMessages, originalLastMessage)
		return
	}

	h.writeResponse(r.Context(), w, req.Model, target, respChan, startTime, chatReq, string(bodyBytes), backendMeta, originalMessages, originalLastMessage)
}

// streamResponse writes the response to the client as an SSE stream. It is
// driven entirely by what arrives on respChan, so it works whether or not
// the backend call itself streamed (stream_override can force the backend
// call to be non-streaming while the client still gets a stream).
func (h *OpenAIChatCompletionsHandler) streamResponse(ctx context.Context, w http.ResponseWriter, model string, target backend.Target, respChan <-chan models.ChatResponse, startTime time.Time, req models.ChatRequest, frontendReq string, backendMeta *backend.BackendMetadata, originalMessages []models.Message, originalLastMessage string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, _ := w.(http.Flusher)
	created := time.Now().Unix()
	var fullResponse string
	var frontendResp strings.Builder
	finishReason := "stop"
	done := false
	var backendErr error
	var usage *models.OpenAIUsage

	for resp := range respChan {
		if resp.KeepAlive {
			// Pass pings on, so the client can tell slow from dead.
			writeKeepAlive(w, &frontendResp)
			if flusher != nil {
				flusher.Flush()
			}
			continue
		}
		if resp.Err != nil {
			backendErr = resp.Err
			break
		}

		// A non-streaming backend call (e.g. forced by stream_override)
		// delivers the full content and Done:true in the same chunk, so
		// content must be flushed before checking Done, not skipped by it.
		content := resp.Message.Content
		thinking := resp.Message.Thinking
		toolCalls := normalizeOpenAIToolCalls(resp.Message.ToolCalls, true)
		if content != "" || thinking != "" || len(toolCalls) > 0 {
			fullResponse += content
			chunk := models.OpenAIChatResponse{
				ID:      fmt.Sprintf("chatcmpl-%d", startTime.UnixNano()),
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []models.OpenAIChatChoice{
					{
						Index: 0,
						Delta: &models.Message{
							Role:      "assistant",
							Content:   content,
							Thinking:  thinking,
							ToolCalls: toolCalls,
						},
					},
				},
			}
			data, err := json.Marshal(chunk)
			if err != nil {
				log.Printf("Failed to marshal OpenAI stream chunk: %v", err)
			} else {
				writeSSE(w, &frontendResp, string(data))
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

		if resp.Done {
			done = true
			if resp.DoneReason != "" {
				finishReason = resp.DoneReason
			}
			usage = resp.Usage
			break
		}
	}

	replyErr := replyError(ctx, done, backendErr)
	if replyErr != nil {
		// No finish_reason and no [DONE]: the client must not take this for a
		// finished reply.
		log.Printf("OpenAI chat stream failed (model=%q, backend=%q): %v", model, target.BackendName, replyErr)
		if data, err := json.Marshal(openAIBackendError(replyErr)); err == nil {
			writeSSE(w, &frontendResp, string(data))
		}
	} else {
		finishStream(w, &frontendResp, model, startTime, created, finishReason, usage)
	}
	if flusher != nil {
		flusher.Flush()
	}

	if h.config.Server.LogMessages {
		log.Printf("=== OpenAI Chat Response Complete ===")
		log.Printf("Full Response: %s", fullResponse)
		log.Printf("=====================================")
	}
	if h.config.Server.LogRawResponses {
		log.Printf("=== Raw OpenAI Chat Response ===\n%s\n================================", frontendResp.String())
	}

	h.logRequest(startTime, model, target, true, originalMessages, fullResponse, http.StatusOK, errText(replyErr), frontendReq, strings.TrimRight(frontendResp.String(), "\n"), backendMeta.RawRequest, backendMeta.RawResponse, backendMeta.URL, originalLastMessage)
}

// finishStream writes the end of a reply the backend finished: the
// finish_reason, the usage and [DONE].
func finishStream(w io.Writer, capture *strings.Builder, model string, startTime time.Time, created int64, finishReason string, usage *models.OpenAIUsage) {
	write := func(choices []models.OpenAIChatChoice, usage *models.OpenAIUsage) {
		data, err := json.Marshal(models.OpenAIChatResponse{
			ID:      fmt.Sprintf("chatcmpl-%d", startTime.UnixNano()),
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: choices,
			Usage:   usage,
		})
		if err == nil {
			writeSSE(w, capture, string(data))
		}
	}
	write([]models.OpenAIChatChoice{{Index: 0, Delta: &models.Message{}, FinishReason: finishReason}}, nil)
	if usage != nil {
		write([]models.OpenAIChatChoice{}, usage)
	}
	writeSSE(w, capture, "[DONE]")
}

// writeResponse aggregates whatever arrives on respChan into a single JSON
// response. It works whether or not the backend call itself streamed
// (stream_override can force the backend call to stream while the client
// still gets one combined response).
func (h *OpenAIChatCompletionsHandler) writeResponse(ctx context.Context, w http.ResponseWriter, model string, target backend.Target, respChan <-chan models.ChatResponse, startTime time.Time, req models.ChatRequest, frontendReq string, backendMeta *backend.BackendMetadata, originalMessages []models.Message, originalLastMessage string) {
	var fullResponse string
	var fullThinking strings.Builder
	var toolCalls []interface{}
	finishReason := "stop"
	done := false
	var backendErr error
	var usage *models.OpenAIUsage
	for resp := range respChan {
		if resp.Err != nil {
			backendErr = resp.Err
			break
		}
		done = done || resp.Done
		fullResponse += resp.Message.Content
		fullThinking.WriteString(resp.Message.Thinking)
		if len(resp.Message.ToolCalls) > 0 {
			toolCalls = normalizeOpenAIToolCalls(resp.Message.ToolCalls, false)
		}
		if resp.DoneReason != "" {
			finishReason = resp.DoneReason
		}
		if resp.Usage != nil {
			usage = resp.Usage
		}
	}

	if replyErr := replyError(ctx, done, backendErr); replyErr != nil {
		log.Printf("OpenAI chat request failed (model=%q, backend=%q): %v", model, target.BackendName, replyErr)
		body, _ := json.Marshal(openAIBackendError(replyErr))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(body)
		h.logRequest(startTime, model, target, false, originalMessages, fullResponse, http.StatusBadGateway, replyErr.Error(), frontendReq, string(body), backendMeta.RawRequest, backendMeta.RawResponse, backendMeta.URL, originalLastMessage)
		return
	}

	response := models.OpenAIChatResponse{
		ID:      fmt.Sprintf("chatcmpl-%d", startTime.UnixNano()),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   model,
		Choices: []models.OpenAIChatChoice{
			{
				Index: 0,
				Message: &models.Message{
					Role:      "assistant",
					Content:   fullResponse,
					Thinking:  fullThinking.String(),
					ToolCalls: toolCalls,
				},
				FinishReason: finishReason,
			},
		},
		Usage: usage,
	}

	w.Header().Set("Content-Type", "application/json")
	var frontendResp strings.Builder
	if err := json.NewEncoder(io.MultiWriter(w, &frontendResp)).Encode(response); err != nil {
		log.Printf("Failed to encode OpenAI response: %v", err)
		return
	}

	if h.config.Server.LogMessages {
		log.Printf("=== OpenAI Chat Response Complete ===")
		log.Printf("Full Response: %s", fullResponse)
		log.Printf("=====================================")
	}
	if h.config.Server.LogRawResponses {
		log.Printf("=== Raw OpenAI Chat Response ===\n%s\n================================", frontendResp.String())
	}

	h.logRequest(startTime, model, target, false, originalMessages, fullResponse, http.StatusOK, "", frontendReq, strings.TrimRight(frontendResp.String(), "\n"), backendMeta.RawRequest, backendMeta.RawResponse, backendMeta.URL, originalLastMessage)
}

func writeSSE(w io.Writer, capture *strings.Builder, data string) {
	line := fmt.Sprintf("data: %s\n\n", data)
	fmt.Fprint(w, line)
	capture.WriteString(line)
}

// writeKeepAlive writes an SSE comment, which clients ignore as data.
func writeKeepAlive(w io.Writer, capture *strings.Builder) {
	const line = ": ping\n\n"
	fmt.Fprint(w, line)
	capture.WriteString(line)
}

func openAIRawThink(raw map[string]json.RawMessage) *bool {
	if raw == nil {
		return nil
	}
	data, ok := raw["think"]
	if !ok {
		return nil
	}
	var think bool
	if err := json.Unmarshal(data, &think); err != nil {
		return nil
	}
	return &think
}

func syncOpenAIRawChatRequest(req *models.ChatRequest) {
	if req.OpenAIRaw == nil {
		return
	}

	setRawJSON(req.OpenAIRaw, "model", req.Model)
	setRawJSON(req.OpenAIRaw, "messages", req.Messages)
	if req.Stream {
		setRawJSON(req.OpenAIRaw, "stream", req.Stream)
	} else if _, ok := req.OpenAIRaw["stream"]; ok {
		setRawJSON(req.OpenAIRaw, "stream", req.Stream)
	}
	if !req.Stream {
		// stream_options is only valid when stream=true; carrying it over
		// after forcing stream off (e.g. via stream_override) gets the
		// request rejected by OpenAI-compatible backends.
		delete(req.OpenAIRaw, "stream_options")
	}
	if len(req.Tools) > 0 {
		setRawJSON(req.OpenAIRaw, "tools", req.Tools)
	} else {
		delete(req.OpenAIRaw, "tools")
	}
	if req.Options != nil {
		if maxTokens, ok := req.Options["num_predict"].(float64); ok {
			setRawJSON(req.OpenAIRaw, "max_tokens", int(maxTokens))
		}
	}
}

func setRawJSON(raw map[string]json.RawMessage, key string, value interface{}) {
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	raw[key] = data
}

func normalizeOpenAIToolCalls(toolCalls []interface{}, includeIndex bool) []interface{} {
	if len(toolCalls) == 0 {
		return nil
	}

	normalized := make([]interface{}, len(toolCalls))
	for i, tc := range toolCalls {
		tcMap, ok := tc.(map[string]interface{})
		if !ok {
			normalized[i] = tc
			continue
		}

		out := make(map[string]interface{}, len(tcMap)+2)
		for k, v := range tcMap {
			if k != "function" && k != "type" && k != "index" {
				out[k] = v
			}
		}
		out["type"] = "function"
		if includeIndex {
			out["index"] = i
			if idx, ok := tcMap["index"]; ok {
				out["index"] = idx
			}
		}

		if fnMap, ok := tcMap["function"].(map[string]interface{}); ok {
			fnOut := make(map[string]interface{}, len(fnMap))
			for k, v := range fnMap {
				if k != "arguments" {
					fnOut[k] = v
				}
			}

			args := "{}"
			if rawArgs, ok := fnMap["arguments"]; ok {
				switch typedArgs := rawArgs.(type) {
				case string:
					args = typedArgs
				case json.RawMessage:
					args = string(typedArgs) // exactly what the model wrote
				default:
					if data, err := json.Marshal(typedArgs); err == nil {
						args = string(data)
					}
				}
			}
			fnOut["arguments"] = args
			out["function"] = fnOut
		} else {
			out["function"] = tcMap["function"]
		}

		normalized[i] = out
	}

	return normalized
}

func (h *OpenAIChatCompletionsHandler) logRequest(startTime time.Time, model string, target backend.Target, stream bool, originalMessages []models.Message, response string, statusCode int, errMsg string, frontendReq string, frontendResp string, backendReq string, backendResp string, backendURL string, originalLastMessage string) {
	var prompt strings.Builder
	for _, msg := range originalMessages {
		prompt.WriteString(msg.Role)
		prompt.WriteString(": ")
		prompt.WriteString(msg.Content)
		prompt.WriteString("\n")
	}
	promptText := prompt.String()
	if summary := marshalLogMessagesSummary(frontendReq); summary != "" {
		promptText = summary
	}
	lastMessage := originalLastMessage
	if summary := lastMessageSummaryFromRaw(frontendReq); summary != "" {
		lastMessage = summary
	}

	entry := database.LogEntry{
		Timestamp:     startTime,
		Endpoint:      "/v1/chat/completions",
		Method:        "POST",
		Model:         model,
		Prompt:        promptText,
		Response:      response,
		StatusCode:    statusCode,
		LatencyMs:     time.Since(startTime).Milliseconds(),
		Stream:        stream,
		BackendType:   target.BackendType,
		BackendName:   target.BackendName,
		UpstreamModel: target.Model,
		Error:         errMsg,
		FrontendURL: fmt.Sprintf("http://%s:%d/v1/chat/completions",
			h.config.Server.Host,
			h.config.Server.Port,
		),
		BackendURL:       backendURL,
		FrontendRequest:  frontendReq,
		FrontendResponse: frontendResp,
		BackendRequest:   backendReq,
		BackendResponse:  backendResp,
		LastMessage:      lastMessage,
	}

	if err := h.db.Log(entry); err != nil {
		log.Printf("Failed to log OpenAI request: %v", err)
	}
}

// logInvalidRequest persists a request that was rejected before it could be parsed
// into a ChatRequest (unreadable body or malformed JSON), so it's still visible in
// the request log instead of vanishing silently.
func (h *OpenAIChatCompletionsHandler) logInvalidRequest(startTime time.Time, frontendReq string, errMsg string) {
	entry := database.LogEntry{
		Timestamp:  startTime,
		Endpoint:   "/v1/chat/completions",
		Method:     "POST",
		StatusCode: http.StatusBadRequest,
		LatencyMs:  time.Since(startTime).Milliseconds(),
		Error:      errMsg,
		FrontendURL: fmt.Sprintf("http://%s:%d/v1/chat/completions",
			h.config.Server.Host,
			h.config.Server.Port,
		),
		FrontendRequest: frontendReq,
	}

	if err := h.db.Log(entry); err != nil {
		log.Printf("Failed to log invalid OpenAI request: %v", err)
	}
}

// OpenAIModelsHandler handles OpenAI-compatible /v1/models requests.
type OpenAIModelsHandler struct {
	backend ModelSource
}

// NewOpenAIModelsHandler creates a new OpenAI-compatible models handler.
func NewOpenAIModelsHandler(backend ModelSource) *OpenAIModelsHandler {
	return &OpenAIModelsHandler{backend: backend}
}

// ServeHTTP implements the http.Handler interface.
func (h *OpenAIModelsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	modelsResp, err := h.backend.ListModels(r.Context())
	if err != nil {
		log.Printf("Failed to list models: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type openAIModel struct {
		ID            string                 `json:"id"`
		Object        string                 `json:"object"`
		Created       int64                  `json:"created"`
		OwnedBy       string                 `json:"owned_by"`
		MaxModelLen   int                    `json:"max_model_len,omitempty"`
		ContextLength int                    `json:"context_length,omitempty"`
		TopProvider   map[string]interface{} `json:"top_provider,omitempty"`
		Root          string                 `json:"root,omitempty"`
		Parent        interface{}            `json:"parent,omitempty"`
	}
	response := struct {
		Object string        `json:"object"`
		Data   []openAIModel `json:"data"`
	}{
		Object: "list",
	}

	for _, model := range modelsResp.Models {
		name := model.Name
		if name == "" {
			name = model.Model
		}
		object := "model"
		created := model.ModifiedAt.Unix()
		ownedBy := "llm_proxy"
		maxModelLen := model.ContextLength
		contextLength := model.ContextLength
		var topProvider map[string]interface{}
		var root string
		var parent interface{}
		if model.OpenAI != nil {
			if model.OpenAI.Object != "" {
				object = model.OpenAI.Object
			}
			if model.OpenAI.Created > 0 {
				created = model.OpenAI.Created
			}
			if model.OpenAI.OwnedBy != "" {
				ownedBy = model.OpenAI.OwnedBy
			}
			if model.OpenAI.MaxModelLen > 0 {
				maxModelLen = model.OpenAI.MaxModelLen
			}
			if model.OpenAI.ContextLength > 0 {
				contextLength = model.OpenAI.ContextLength
			}
			topProvider = model.OpenAI.TopProvider
			root = model.OpenAI.Root
			parent = model.OpenAI.Parent
		}
		response.Data = append(response.Data, openAIModel{
			ID:            name,
			Object:        object,
			Created:       created,
			OwnedBy:       ownedBy,
			MaxModelLen:   maxModelLen,
			ContextLength: contextLength,
			TopProvider:   topProvider,
			Root:          root,
			Parent:        parent,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Printf("Failed to encode OpenAI models response: %v", err)
	}
}
