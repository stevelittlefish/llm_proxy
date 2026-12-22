package handlers

import "llm_proxy/config"

const (
	streamOverrideAlways = "always"
	streamOverrideNever  = "never"
)

// resolveStream returns the stream flag that should actually be used for the
// request, applying any configured override regardless of what was requested.
func resolveStream(requested bool, s config.ModelSettings) bool {
	switch s.StreamOverride {
	case streamOverrideAlways:
		return true
	case streamOverrideNever:
		return false
	default:
		return requested
	}
}
