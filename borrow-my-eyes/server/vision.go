package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultResponseBudget = 64 * 1024
)

// LiveProvider calls a fixed, server-configured HTTPS Chat Completions endpoint.
// Model identity, thinking toggle, output budgets and timeout are configuration
// values; no model-specific parameter is inferred from the model name.
type LiveProvider struct {
	ChatURL         string
	Model           string
	APIKey          string
	Client          *http.Client
	SystemPrompt    string
	EnableThinking  *bool
	Temperature     float64
	MaxTokens       int
	StoryMaxTokens  int
	UpstreamTimeout time.Duration
}

func NewLiveProvider(cfg Config) (*LiveProvider, error) {
	u, err := url.Parse(cfg.ChatURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, errUpstreamURL
	}
	if strings.TrimSpace(cfg.Model) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errUpstreamConfig
	}
	timeout := cfg.UpstreamTimeout
	if timeout <= 0 {
		timeout = UpstreamTimeout
	}
	temperature := cfg.Temperature
	if temperature <= 0 {
		temperature = defaultTemperature
	}
	maxTokens := cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	storyTokens := cfg.StoryMaxTokens
	if storyTokens <= 0 {
		storyTokens = defaultStoryMaxTokens
	}
	if storyTokens < maxTokens {
		storyTokens = maxTokens
	}
	return &LiveProvider{
		ChatURL:         cfg.ChatURL,
		Model:           cfg.Model,
		APIKey:          cfg.APIKey,
		SystemPrompt:    SystemPromptV1,
		EnableThinking:  cloneBoolPtr(cfg.EnableThinking),
		Temperature:     temperature,
		MaxTokens:       maxTokens,
		StoryMaxTokens:  storyTokens,
		UpstreamTimeout: timeout,
		Client: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxIdleConns:        4,
				MaxIdleConnsPerHost: 2,
				IdleConnTimeout:     60 * time.Second,
			},
		},
	}, nil
}

var (
	errUpstreamURL    = fmt.Errorf("EYES_CHAT_URL must be an absolute https URL")
	errUpstreamConfig = fmt.Errorf("EYES_MODEL and EYES_API_KEY are required")
)

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
}

// liveDecisionError classifies upstream errors without exposing the API key,
// user images or raw model output in error messages.
type liveDecisionError struct {
	code    string
	message string
	cause   error
}

func (e *liveDecisionError) Error() string { return e.message }
func (e *liveDecisionError) Unwrap() error { return e.cause }

var (
	errUpstreamTruncated = errors.New("upstream output truncated")
	errUpstreamThinking  = errors.New("upstream returned thinking text instead of decision")
)

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (p *LiveProvider) maxOutputTokens(task string) int {
	if isStoryTask(task) {
		return p.StoryMaxTokens
	}
	return p.MaxTokens
}

func (p *LiveProvider) buildRequestBody(pc PromptContext, in TurnInput) (map[string]any, error) {
	userContent := make([]any, 0, 2)
	userContent = append(userContent, map[string]string{
		"type": "text",
		"text": FormatPrompt(pc),
	})
	if len(in.Image) > 0 && in.Kind != KindText {
		userContent = append(userContent, map[string]any{
			"type": "image_url",
			"image_url": map[string]string{
				"url":    "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(in.Image),
				"detail": "low",
			},
		})
	}
	maxTokens := p.maxOutputTokens(pc.Task)
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	temperature := p.Temperature
	if temperature <= 0 {
		temperature = defaultTemperature
	}
	body := map[string]any{
		"model":           p.Model,
		"temperature":     temperature,
		"max_tokens":      maxTokens,
		"response_format": map[string]string{"type": "json_object"},
		"messages": []any{
			map[string]string{"role": "system", "content": p.SystemPrompt},
			map[string]any{"role": "user", "content": userContent},
		},
	}
	// Only send model-specific parameters when explicitly configured.
	if p.EnableThinking != nil {
		body["enable_thinking"] = *p.EnableThinking
	}
	return body, nil
}

func (p *LiveProvider) Decide(ctx context.Context, pc PromptContext, in TurnInput) (*Decision, error) {
	body, err := p.buildRequestBody(pc, in)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, &liveDecisionError{code: "encode_error", message: "upstream request could not be encoded", cause: errBadDecision}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.ChatURL, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &upstreamStatusError{status: resp.StatusCode}
	}
	limited := io.LimitReader(resp.Body, defaultResponseBudget+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(data) > defaultResponseBudget {
		return nil, &liveDecisionError{code: "response_too_large", message: "upstream response too large", cause: errBadDecision}
	}
	var cr chatResponse
	if err := json.Unmarshal(data, &cr); err != nil || len(cr.Choices) == 0 {
		return nil, &liveDecisionError{code: "invalid_json", message: "upstream response invalid", cause: errBadDecision}
	}
	choice := cr.Choices[0]
	content := strings.TrimSpace(choice.Message.Content)
	if choice.FinishReason == "length" {
		return nil, &liveDecisionError{code: "truncated", message: "upstream output truncated", cause: errUpstreamTruncated}
	}
	if content == "" && strings.TrimSpace(choice.Message.ReasoningContent) != "" {
		return nil, &liveDecisionError{code: "thinking_only", message: "upstream returned thinking without decision", cause: errUpstreamThinking}
	}
	d, err := ValidateDecisionForPrompt([]byte(content), pc)
	if err != nil {
		return nil, &liveDecisionError{code: "invalid_decision", message: "model returned invalid decision", cause: err}
	}
	return d, nil
}

type upstreamStatusError struct{ status int }

func (e *upstreamStatusError) Error() string { return fmt.Sprintf("upstream status %d", e.status) }
