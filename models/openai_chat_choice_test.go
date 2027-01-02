package models

import (
	"encoding/json"
	"testing"
)

func TestOpenAIChatChoiceMarshalDeltaOmitsEmptyFields(t *testing.T) {
	tests := []struct {
		name   string
		choice OpenAIChatChoice
		want   string
	}{
		{
			name:   "empty final delta",
			choice: OpenAIChatChoice{Delta: &Message{}, FinishReason: "stop"},
			want:   `{"delta":{},"index":0,"finish_reason":"stop"}`,
		},
		{
			name:   "reasoning only",
			choice: OpenAIChatChoice{Delta: &Message{Thinking: "think"}},
			want:   `{"delta":{"reasoning_content":"think"},"index":0}`,
		},
		{
			name:   "content",
			choice: OpenAIChatChoice{Delta: &Message{Role: "assistant", Content: "hello"}},
			want:   `{"delta":{"role":"assistant","content":"hello"},"index":0}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(tt.choice)
			if err != nil {
				t.Fatalf("Marshal() error = %v", err)
			}
			if string(data) != tt.want {
				t.Fatalf("json = %s, want %s", data, tt.want)
			}
		})
	}
}

func TestOpenAIChatChoiceMarshalMessageKeepsRequiredFields(t *testing.T) {
	choice := OpenAIChatChoice{
		Message:      &Message{Role: "assistant"},
		FinishReason: "stop",
	}
	data, err := json.Marshal(choice)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	want := `{"message":{"role":"assistant","content":""},"index":0,"finish_reason":"stop"}`
	if string(data) != want {
		t.Fatalf("json = %s, want %s", data, want)
	}
}
