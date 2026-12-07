package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAI calls the OpenAI Chat Completions API over plain HTTP, with
// strict JSON-schema structured output. OpenAI caches long prompt prefixes
// automatically; cached tokens are reported and priced separately.
type OpenAI struct {
	apiKey  string
	baseURL string
	http    *http.Client
	models  map[Role]string
	effort  map[Role]string
}

// OpenAIConfig selects models and reasoning effort per role.
type OpenAIConfig struct {
	APIKey      string
	BaseURL     string // default https://api.openai.com/v1
	QueenModel  string // default gpt-5
	BeeModel    string // default gpt-5-mini
	QueenEffort string // reasoning_effort for reasoning models (minimal|low|medium|high); empty = model default
	BeeEffort   string
	Timeout     time.Duration // per request; default 5m
}

// NewOpenAI builds the provider. It fails without an API key.
func NewOpenAI(cfg OpenAIConfig) (*OpenAI, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("llm: OPENAI_API_KEY is not set")
	}
	def := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	return &OpenAI{
		apiKey:  cfg.APIKey,
		baseURL: strings.TrimRight(def(cfg.BaseURL, "https://api.openai.com/v1"), "/"),
		http:    &http.Client{Timeout: timeout},
		models: map[Role]string{
			RoleQueen: def(cfg.QueenModel, "gpt-5"),
			RoleBee:   def(cfg.BeeModel, "gpt-5-mini"),
		},
		effort: map[Role]string{RoleQueen: cfg.QueenEffort, RoleBee: cfg.BeeEffort},
	}, nil
}

// Model implements Provider.
func (o *OpenAI) Model(role Role) string { return o.models[role] }

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // a string, or parts with images
}

type contentPart struct {
	Type     string    `json:"type"` // text | image_url
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type chatRequest struct {
	Model               string          `json:"model"`
	Messages            []chatMessage   `json:"messages"`
	MaxCompletionTokens int64           `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	ResponseFormat      *responseFormat `json:"response_format,omitempty"`
}

type responseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *jsonSchema `json:"json_schema,omitempty"`
}

type jsonSchema struct {
	Name   string         `json:"name"`
	Schema map[string]any `json:"schema"`
	Strict bool           `json:"strict"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

type apiError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// maxRetries covers rate limits and transient server errors.
const maxRetries = 3

// Complete implements Provider.
func (o *OpenAI) Complete(ctx context.Context, req Request) (*Response, error) {
	model, ok := o.models[req.Role]
	if !ok {
		return nil, fmt.Errorf("llm: unknown role %q", req.Role)
	}
	body := chatRequest{
		Model:               model,
		MaxCompletionTokens: req.MaxTokens,
		ReasoningEffort:     o.effort[req.Role],
	}
	if req.MaxTokens == 0 {
		body.MaxCompletionTokens = 16000
	}
	// The system prompt goes first and never changes, so OpenAI's automatic
	// prefix caching can reuse it across calls.
	if req.System != "" {
		body.Messages = append(body.Messages, chatMessage{Role: "system", Content: req.System})
	}
	if len(req.Images) == 0 {
		body.Messages = append(body.Messages, chatMessage{Role: "user", Content: req.Prompt})
	} else {
		parts := []contentPart{{Type: "text", Text: req.Prompt}}
		for _, im := range req.Images {
			if im.Label != "" {
				parts = append(parts, contentPart{Type: "text", Text: im.Label})
			}
			parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{
				URL: "data:" + im.MIME + ";base64," + base64.StdEncoding.EncodeToString(im.Data), Detail: "high"}})
		}
		body.Messages = append(body.Messages, chatMessage{Role: "user", Content: parts})
	}
	if req.Schema != nil {
		body.ResponseFormat = &responseFormat{Type: "json_schema", JSONSchema: &jsonSchema{Name: "result", Schema: req.Schema, Strict: true}}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	var raw []byte
	for attempt := 0; ; attempt++ {
		var retryable bool
		raw, retryable, err = o.post(ctx, payload)
		if err == nil || !retryable || attempt == maxRetries {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
	if err != nil {
		return nil, fmt.Errorf("llm: %s: %w", model, err)
	}

	var cr chatResponse
	if err := json.Unmarshal(raw, &cr); err != nil {
		return nil, fmt.Errorf("llm: %s: decode response: %w", model, err)
	}
	cached := cr.Usage.PromptTokensDetails.CachedTokens
	resp := &Response{
		Model:    cr.Model,
		Duration: time.Since(start),
		// prompt_tokens includes cached tokens; bill them at the cached rate only.
		Usage: Usage{InputTokens: cr.Usage.PromptTokens - cached, OutputTokens: cr.Usage.CompletionTokens, CacheReadTokens: cached},
	}
	if resp.Model == "" {
		resp.Model = model
	}
	if len(cr.Choices) == 0 {
		return resp, fmt.Errorf("llm: %s: response has no choices", model)
	}
	ch := cr.Choices[0]
	switch {
	case ch.Message.Refusal != nil && *ch.Message.Refusal != "":
		return resp, ErrRefused
	case ch.FinishReason == "length":
		return resp, ErrTruncated
	case ch.Message.Content == nil:
		return resp, fmt.Errorf("llm: %s: empty response (finish_reason %q)", model, ch.FinishReason)
	}
	resp.Text = *ch.Message.Content
	return resp, nil
}

// post sends one request. It reports whether a failure is worth retrying.
func (o *OpenAI) post(ctx context.Context, payload []byte) ([]byte, bool, error) {
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	hreq.Header.Set("Authorization", "Bearer "+o.apiKey)
	hreq.Header.Set("Content-Type", "application/json")
	res, err := o.http.Do(hreq)
	if err != nil {
		return nil, ctx.Err() == nil, err // network errors are retryable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, true, err
	}
	if res.StatusCode == http.StatusOK {
		return raw, false, nil
	}
	retryable := res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
	var ae apiError
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &ae) == nil && ae.Error.Message != "" {
		msg = ae.Error.Message
		// Out of credit is a 429 too, but retrying will not help.
		if ae.Error.Type == "insufficient_quota" {
			retryable = false
		}
	}
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return nil, retryable, fmt.Errorf("HTTP %d: %s", res.StatusCode, msg)
}
