// Package llm is the engine's thin provider interface: any LLM behind one
// call shape, a strong model for the queen and a cheap model for bees,
// structured JSON output, and token cost accounting.
package llm

import (
	"context"
	"errors"
	"time"
)

// Role picks which model serves a request.
type Role string

const (
	RoleQueen Role = "queen"
	RoleBee   Role = "bee"
)

var (
	// ErrRefused means the model declined the request (stop_reason "refusal").
	ErrRefused = errors.New("llm: request refused by model")
	// ErrTruncated means the response hit max_tokens before finishing.
	ErrTruncated = errors.New("llm: response truncated at max_tokens")
)

// Request is one model call.
type Request struct {
	Role      Role
	System    string         // stable instructions; cached by providers that support it
	Prompt    string         // per-call content
	Schema    map[string]any // JSON schema for structured output; nil for free text
	MaxTokens int64
	// Images go with the prompt, in order (vision models only).
	Images []Image
}

// Image is a picture sent with a prompt.
type Image struct {
	MIME  string // image/png or image/jpeg
	Data  []byte
	Label string // said in the prompt just before the image, e.g. "The design:"
}

// Usage counts tokens for cost tracking.
type Usage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
}

// Response is the model's answer.
type Response struct {
	Text     string
	Model    string // model that actually served the call (may differ after a fallback)
	Usage    Usage
	Duration time.Duration
}

// Provider is implemented by each LLM backend.
type Provider interface {
	Complete(ctx context.Context, req Request) (*Response, error)
	// Model returns the configured model for a role.
	Model(role Role) string
}
