package models

import (
	"encoding/json"
	"strings"
	"testing"
)

// A backend's cached_tokens must survive the proxy's decode and re-encode, or
// clients see 0% caching when the backend is caching fine.
func TestOpenAIUsageKeepsCachedTokens(t *testing.T) {
	in := `{"prompt_tokens":299013,"completion_tokens":896,"total_tokens":299909,"prompt_tokens_details":{"cached_tokens":292011}}`
	var u OpenAIUsage
	if err := json.Unmarshal([]byte(in), &u); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"prompt_tokens_details":{"cached_tokens":292011}`) {
		t.Fatalf("cached tokens lost: %s", out)
	}

	// Without the details, the field stays out of the response.
	out, _ = json.Marshal(OpenAIUsage{PromptTokens: 1})
	if strings.Contains(string(out), "prompt_tokens_details") {
		t.Fatalf("empty details sent: %s", out)
	}
}
