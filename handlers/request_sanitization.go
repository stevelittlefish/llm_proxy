package handlers

import (
	"encoding/json"
	"log"

	"llm_proxy/config"
	"llm_proxy/models"
)

const (
	maxTokensPolicyPreserve  = "preserve"
	maxTokensPolicyDrop      = "drop"
	maxTokensPolicyDropAbove = "drop_above"
)

func applyOpenAIChatRequestSanitization(req *models.OpenAIChatRequest, raw map[string]json.RawMessage, s config.ModelSettings, verbose bool) {
	if shouldDropMaxTokens(req.MaxTokens, s) {
		if verbose {
			log.Printf("Dropping max_tokens: %d", req.MaxTokens)
		}
		req.MaxTokens = 0
		delete(raw, "max_tokens")
	}
}

func applyChatRequestSanitization(req *models.ChatRequest, s config.ModelSettings, verbose bool) {
	sanitizeOptionsMaxTokens(req.Options, s, verbose)
	if len(req.Options) == 0 {
		req.Options = nil
	}
}

func applyGenerateRequestSanitization(req *models.GenerateRequest, s config.ModelSettings, verbose bool) {
	sanitizeOptionsMaxTokens(req.Options, s, verbose)
	if len(req.Options) == 0 {
		req.Options = nil
	}
}

func sanitizeOptionsMaxTokens(options map[string]interface{}, s config.ModelSettings, verbose bool) {
	if options == nil {
		return
	}

	value, ok := options["num_predict"]
	if !ok {
		return
	}

	maxTokens, ok := numericOptionValue(value)
	if !ok {
		return
	}

	if shouldDropMaxTokens(maxTokens, s) {
		if verbose {
			log.Printf("Dropping options.num_predict: %d", maxTokens)
		}
		delete(options, "num_predict")
	}
}

func shouldDropMaxTokens(maxTokens int, s config.ModelSettings) bool {
	if maxTokens <= 0 {
		return false
	}

	switch s.MaxTokensPolicy {
	case maxTokensPolicyDrop:
		return true
	case maxTokensPolicyDropAbove:
		return maxTokens > s.MaxTokensLimit
	default:
		return false
	}
}

func numericOptionValue(value interface{}) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	default:
		return 0, false
	}
}
