package handlers

import (
	"log"
	"strings"

	"llm_proxy/config"
	"llm_proxy/models"
)

const (
	ollamaThinkingOff = "off"
	ollamaThinkingOn  = "on"
)

func applyChatFeatures(req *models.ChatRequest, s config.ModelSettings, verbose bool) {
	if s.ChatTextInjection.Text != "" {
		applyChatTextInjection(req, s.ChatTextInjection, verbose)
	}
	if len(s.ToolBlacklist) > 0 {
		filterChatTools(req, s.ToolBlacklist, verbose)
	}
	applyOllamaThinkingOverride(req, s.OllamaThinking, verbose)
}

// applyOllamaThinkingOverride forces the Ollama-native "think" flag when configured.
// "passthrough" leaves whatever the client sent. Only affects the Ollama backend;
// the OpenAI backend builds its own request and never forwards think.
func applyOllamaThinkingOverride(req *models.ChatRequest, mode string, verbose bool) {
	switch mode {
	case ollamaThinkingOff:
		v := false
		req.Think = &v
	case ollamaThinkingOn:
		v := true
		req.Think = &v
	default:
		return
	}
	if verbose {
		log.Printf("[VERBOSE] Ollama thinking override: think=%v", *req.Think)
	}
}

func filterChatTools(req *models.ChatRequest, toolBlacklist []string, verbose bool) {
	if len(req.Tools) == 0 {
		return
	}

	blacklist := make(map[string]bool)
	for _, toolName := range toolBlacklist {
		blacklist[toolName] = true
	}

	var filteredTools []interface{}
	for _, tool := range req.Tools {
		toolMap, ok := tool.(map[string]interface{})
		if !ok {
			filteredTools = append(filteredTools, tool)
			continue
		}

		var toolName string
		if funcField, ok := toolMap["function"].(map[string]interface{}); ok {
			if name, ok := funcField["name"].(string); ok {
				toolName = name
			}
		}

		if toolName == "" || !blacklist[toolName] {
			filteredTools = append(filteredTools, tool)
			continue
		}

		if verbose {
			log.Printf("[VERBOSE] Filtering out blacklisted tool: %s", toolName)
		}
	}

	req.Tools = filteredTools
}

func applyChatTextInjection(req *models.ChatRequest, injection config.ChatTextInjectionConfig, verbose bool) {
	injectionText := injection.Text
	mode := injection.Mode

	if mode == "system" {
		systemIndex := -1
		for i, msg := range req.Messages {
			if msg.Role == "system" {
				systemIndex = i
				break
			}
		}

		if systemIndex != -1 {
			if strings.Contains(req.Messages[systemIndex].Content, injectionText) {
				return
			}
			if verbose {
				log.Printf("[VERBOSE] Injecting text into existing system message: %q", injectionText)
			}
			req.Messages[systemIndex].SetContent(req.Messages[systemIndex].Content + " " + injectionText)
			return
		}

		if verbose {
			log.Printf("[VERBOSE] Creating new system message with injected text: %q", injectionText)
		}
		systemMsg := models.Message{
			Role:    "system",
			Content: injectionText,
		}
		req.Messages = append([]models.Message{systemMsg}, req.Messages...)
		return
	}

	targetIndex := -1
	if mode == "first" {
		for i, msg := range req.Messages {
			if msg.Role == "user" {
				targetIndex = i
				break
			}
		}
	} else {
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				targetIndex = i
				break
			}
		}
	}

	if targetIndex == -1 {
		return
	}
	if strings.Contains(req.Messages[targetIndex].Content, injectionText) {
		return
	}

	if verbose {
		log.Printf("[VERBOSE] Injecting text into %s user message (index %d): %q", mode, targetIndex, injectionText)
	}
	req.Messages[targetIndex].SetContent(req.Messages[targetIndex].Content + " " + injectionText)
}

func cloneMessages(messages []models.Message) []models.Message {
	cloned := make([]models.Message, len(messages))
	copy(cloned, messages)
	return cloned
}

func lastMessageContent(messages []models.Message) string {
	if len(messages) == 0 {
		return "unknown"
	}
	return messages[len(messages)-1].Content
}
