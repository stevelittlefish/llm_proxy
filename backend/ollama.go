package backend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"llm_proxy/models"
)

// OllamaBackend implements the Backend interface for Ollama
type OllamaBackend struct {
	endpoint string
	client   *http.Client
}

// NewOllamaBackend creates a new Ollama backend
func NewOllamaBackend(endpoint string, timeout int) *OllamaBackend {
	return &OllamaBackend{
		endpoint: endpoint,
		client:   newHTTPClient(timeout),
	}
}

// Generate handles text generation requests by forwarding to Ollama
func (o *OllamaBackend) Generate(ctx context.Context, req models.GenerateRequest) (<-chan models.GenerateResponse, *BackendMetadata, error) {
	respChan := make(chan models.GenerateResponse, 10)
	metadata := &BackendMetadata{}

	data, err := json.Marshal(req)
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Store raw backend request
	metadata.RawRequest = string(data)
	metadata.URL = o.endpoint + "/api/generate"

	httpReq, err := http.NewRequestWithContext(ctx, "POST", metadata.URL, bytes.NewReader(data))
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := o.client.Do(httpReq)
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("request failed: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		metadata.RawResponse = string(body)
		close(respChan)
		return respChan, metadata, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	// Handle streaming response
	go func() {
		defer resp.Body.Close()
		defer close(respChan)

		var rawResponse strings.Builder
		scanner := bufio.NewScanner(resp.Body)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			rawResponse.WriteString(line)
			rawResponse.WriteString("\n")

			if err := backendError(scanner.Bytes()); err != nil {
				metadata.RawResponse = rawResponse.String()
				respChan <- models.GenerateResponse{Err: err}
				return
			}

			var genResp models.GenerateResponse
			if err := json.Unmarshal(scanner.Bytes(), &genResp); err != nil {
				// Log error but continue
				continue
			}

			select {
			case respChan <- genResp:
			case <-ctx.Done():
				metadata.RawResponse = rawResponse.String()
				return
			}

			if genResp.Done {
				metadata.RawResponse = rawResponse.String()
				return
			}
		}
		// The stream ended without a done:true line.
		metadata.RawResponse = rawResponse.String()
		respChan <- models.GenerateResponse{Err: incompleteReply(scanner.Err())}
	}()

	return respChan, metadata, nil
}

// Chat handles chat completion requests by forwarding to Ollama
func (o *OllamaBackend) Chat(ctx context.Context, req models.ChatRequest) (<-chan models.ChatResponse, *BackendMetadata, error) {
	respChan := make(chan models.ChatResponse, 10)
	metadata := &BackendMetadata{}

	req.Messages = normalizeToolCallArgumentsToObjects(req.Messages)

	data, err := json.Marshal(req)
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Store raw backend request
	metadata.RawRequest = string(data)
	metadata.URL = o.endpoint + "/api/chat"

	httpReq, err := http.NewRequestWithContext(ctx, "POST", metadata.URL, bytes.NewReader(data))
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := o.client.Do(httpReq)
	if err != nil {
		close(respChan)
		return respChan, metadata, fmt.Errorf("request failed: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		metadata.RawResponse = string(body)
		close(respChan)
		return respChan, metadata, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	// Handle streaming response
	go func() {
		defer resp.Body.Close()
		defer close(respChan)

		var rawResponse strings.Builder
		scanner := bufio.NewScanner(resp.Body)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 1024*1024)
		for scanner.Scan() {
			// Log raw response from Ollama for debugging
			rawBytes := scanner.Bytes()
			rawResponse.WriteString(string(rawBytes))
			rawResponse.WriteString("\n")

			if err := backendError(rawBytes); err != nil {
				metadata.RawResponse = rawResponse.String()
				respChan <- models.ChatResponse{Err: err}
				return
			}

			var chatResp models.ChatResponse
			if err := json.Unmarshal(rawBytes, &chatResp); err != nil {
				// Log error but continue
				continue
			}

			// Always ensure role is set to "assistant" if empty
			// This fixes Ollama's behavior of not including role in streaming chunks
			if chatResp.Message.Role == "" {
				chatResp.Message.Role = "assistant"
			}

			// Add load_duration to final response if missing
			// Ollama doesn't include this in streaming mode, so we add a placeholder
			if chatResp.Done && chatResp.LoadDuration == 0 {
				chatResp.LoadDuration = 1
			}

			select {
			case respChan <- chatResp:
			case <-ctx.Done():
				metadata.RawResponse = rawResponse.String()
				return
			}

			if chatResp.Done {
				metadata.RawResponse = rawResponse.String()
				return
			}
		}
		// The stream ended without a done:true line.
		metadata.RawResponse = rawResponse.String()
		respChan <- models.ChatResponse{Err: incompleteReply(scanner.Err())}
	}()

	return respChan, metadata, nil
}

// normalizeToolCallArgumentsToObjects returns messages with every
// tool_calls[].function.arguments JSON string parsed into the object form
// expected by Ollama's native /api/chat endpoint. Invalid JSON strings and
// values already in object form are left unchanged.
func normalizeToolCallArgumentsToObjects(messages []models.Message) []models.Message {
	out := make([]models.Message, len(messages))
	for i, msg := range messages {
		out[i] = msg
		out[i].Reasoning, out[i].ReasoningContent = "", "" // not Ollama's fields
		if len(msg.ToolCalls) == 0 {
			continue
		}
		out[i].ToolCalls = convertToolCallArgsToObjects(msg.ToolCalls)
	}
	return out
}

func convertToolCallArgsToObjects(toolCalls []interface{}) []interface{} {
	converted := make([]interface{}, len(toolCalls))
	for i, tc := range toolCalls {
		converted[i] = tc

		tcMap, ok := tc.(map[string]interface{})
		if !ok {
			continue
		}
		fnMap, ok := tcMap["function"].(map[string]interface{})
		if !ok {
			continue
		}
		argStr, ok := fnMap["arguments"].(string)
		if !ok {
			continue
		}

		var argsObj interface{}
		if err := json.Unmarshal([]byte(argStr), &argsObj); err != nil {
			continue
		}

		newFn := make(map[string]interface{}, len(fnMap))
		for k, v := range fnMap {
			newFn[k] = v
		}
		newFn["arguments"] = argsObj

		newTc := make(map[string]interface{}, len(tcMap))
		for k, v := range tcMap {
			newTc[k] = v
		}
		newTc["function"] = newFn

		converted[i] = newTc
	}
	return converted
}

// ListModels returns available models from Ollama
func (o *OllamaBackend) ListModels(ctx context.Context) (models.ModelsResponse, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "GET", o.endpoint+"/api/tags", nil)
	if err != nil {
		return models.ModelsResponse{}, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := o.client.Do(httpReq)
	if err != nil {
		return models.ModelsResponse{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return models.ModelsResponse{}, fmt.Errorf("unexpected status code: %d, body: %s", resp.StatusCode, string(body))
	}

	var modelsResp models.ModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&modelsResp); err != nil {
		return models.ModelsResponse{}, fmt.Errorf("failed to decode response: %w", err)
	}

	for i := range modelsResp.Models {
		if modelsResp.Models[i].ContextLength == 0 {
			modelsResp.Models[i].ContextLength = modelsResp.Models[i].Details.ContextLength
		}
		if modelsResp.Models[i].Name == "" {
			modelsResp.Models[i].Name = modelsResp.Models[i].Model
		}
		if modelsResp.Models[i].Model == "" {
			modelsResp.Models[i].Model = modelsResp.Models[i].Name
		}
	}

	return modelsResp, nil
}

func (o *OllamaBackend) ShowModel(ctx context.Context, model string) (models.ShowResponse, error) {
	data, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return models.ShowResponse{}, fmt.Errorf("failed to marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", o.endpoint+"/api/show", bytes.NewReader(data))
	if err != nil {
		return models.ShowResponse{}, fmt.Errorf("failed to create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := o.client.Do(httpReq)
	if err != nil {
		return models.ShowResponse{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return models.ShowResponse{}, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return models.ShowResponse{}, fmt.Errorf("unexpected status code: %d, body: %s", resp.StatusCode, string(body))
	}

	var showResp models.ShowResponse
	if err := json.Unmarshal(body, &showResp); err != nil {
		return models.ShowResponse{}, fmt.Errorf("failed to decode response: %w", err)
	}
	return showResp, nil
}
