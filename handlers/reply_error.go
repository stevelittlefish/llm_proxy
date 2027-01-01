package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"llm_proxy/backend"
)

// errClientGone is logged when the client hung up before its reply was done.
var errClientGone = errors.New("client disconnected before the reply was finished")

// replyError says why a reply wasn't finished, or nil if it was. done is
// whether the backend's final chunk arrived; err is what stopped it, if known.
func replyError(ctx context.Context, done bool, err error) error {
	switch {
	case done:
		return nil
	case ctx.Err() != nil:
		return errClientGone
	case err != nil:
		return err
	}
	return backend.ErrIncompleteReply
}

// errText is err's message, or "" for nil, as the log's error column wants it.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// openAIBackendError is the OpenAI error body for a backend that failed. The
// same object is sent as a stream event and as a whole response.
func openAIBackendError(err error) map[string]any {
	return map[string]any{"error": map[string]any{
		"message": err.Error(),
		"type":    "server_error",
	}}
}

// ollamaStreamError is the line Ollama itself writes when a stream fails.
func ollamaStreamError(err error) string {
	return fmt.Sprintf(`{"error":%s}`, mustJSON(err.Error()))
}

func mustJSON(s string) []byte {
	data, _ := json.Marshal(s) // a string always marshals
	return data
}
