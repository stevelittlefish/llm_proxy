package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrIncompleteReply means the backend's reply stopped before it said it was
// finished. It must reach the client as an error: reported as a normal "stop",
// a dead backend looks like a model that chose to say nothing.
var ErrIncompleteReply = errors.New("backend stream ended before the reply was finished")

// incompleteReply adds what went wrong, when that is known.
func incompleteReply(cause error) error {
	if cause == nil {
		return ErrIncompleteReply
	}
	return fmt.Errorf("%w: %w", ErrIncompleteReply, cause)
}

// backendError returns the error a backend reported in the body of a 200
// response or in one of its stream events, or nil if data isn't one. It takes
// {"error":{"message":"..."}}, {"error":"..."} and vLLM's older
// {"object":"error","message":"..."}.
func backendError(data []byte) error {
	var body struct {
		Object  string          `json:"object"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &body) != nil {
		return nil
	}
	if body.Object == "error" {
		return fmt.Errorf("backend error: %s", body.Message)
	}
	if len(body.Error) == 0 || string(body.Error) == "null" {
		return nil
	}
	var detail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body.Error, &detail) == nil && detail.Message != "" {
		return fmt.Errorf("backend error: %s", detail.Message)
	}
	var text string
	if json.Unmarshal(body.Error, &text) == nil && text != "" {
		return fmt.Errorf("backend error: %s", text)
	}
	return fmt.Errorf("backend error: %s", body.Error)
}

// isKeepAlive reports whether an SSE line is a comment, which servers send as
// a ping while they have nothing else to say.
func isKeepAlive(line string) bool { return strings.HasPrefix(line, ":") }

// noChoices is the error for a 200 response with no reply in it.
func noChoices(body []byte) error {
	if err := backendError(body); err != nil {
		return err
	}
	return errors.New("backend response contained no reply")
}
