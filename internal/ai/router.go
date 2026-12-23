// Package ai implements the Groq dual-model router, circuit breaker, and
// token-budget helpers used by arxoial.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arxoial/arxoial/internal/store"
)

const (
	// ModelGPT is the production text primary model.
	ModelGPT = "openai/gpt-oss-120b"
	// ModelQwen is the vision model and text fallback.
	ModelQwen = "qwen/qwen3.8-27b"

	// DefaultBaseURL is the Groq OpenAI-compatible API base URL.
	DefaultBaseURL = "https://api.groq.com/openai/v1"

	// DefaultHeaderTimeout is the transport response-header timeout.
	DefaultHeaderTimeout = 3500 * time.Millisecond
	// DefaultTextTimeout is the hard total timeout for text requests.
	DefaultTextTimeout = 6 * time.Second
	// DefaultVisionTimeout is the hard total timeout for vision requests.
	DefaultVisionTimeout = 9 * time.Second
	// DefaultMaxRetryWait caps the single retry sleep when both models are throttled.
	DefaultMaxRetryWait = 15 * time.Second
	// MinRemainingTokens is the proactive circuit-breaker token floor.
	MinRemainingTokens = 2500
	// DefaultMaxChars is the default markdown character cap sent to Groq.
	DefaultMaxChars = 6000

	defaultCooldown = 10 * time.Second
	maxResponseBody = 4 << 20
)

// Message is one chat message. Content is a string for text-only messages or
// a []ContentPart for multimodal messages.
type Message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// ContentPart is one part of a multimodal chat message.
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ImageURL holds a vision input URL or data URL.
type ImageURL struct {
	URL string `json:"url"`
}

// ResponseFormat requests structured output from Groq.
type ResponseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *JSONSchema `json:"json_schema,omitempty"`
}

// JSONSchema is the json_schema payload for strict structured outputs.
type JSONSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict,omitempty"`
	Schema json.RawMessage `json:"schema"`
}

// CompletionRequest describes one routed chat completion request.
type CompletionRequest struct {
	Messages            []Message
	HasImages           bool
	ResponseFormat      *ResponseFormat
	MaxCompletionTokens int
	Temperature         *float64
}

// CompletionResult is a successful routed completion.
type CompletionResult struct {
	Content           string `json:"content"`
	Model             string `json:"model"`
	LatencyMS         int64  `json:"latency_ms"`
	RemainingTokens   int    `json:"remaining_tokens"`
	RemainingRequests int    `json:"remaining_requests"`
	ResetAt           string `json:"reset_at,omitempty"`
}

// AttemptError records one failed model attempt inside a RouterError.
type AttemptError struct {
	Model             string `json:"model"`
	StatusCode        int    `json:"status_code,omitempty"`
	Reason            string `json:"reason"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

// RouterError is the structured error returned when routing cannot complete.
type RouterError struct {
	Code     string         `json:"code"`
	Message  string         `json:"message"`
	Attempts []AttemptError `json:"attempts,omitempty"`
}

// Error implements error.
func (e *RouterError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if len(e.Attempts) == 0 {
		return fmt.Sprintf("groq router: %s: %s", e.Code, e.Message)
	}
	parts := make([]string, 0, len(e.Attempts))
	for _, attempt := range e.Attempts {
		parts = append(parts, fmt.Sprintf("%s: %s", attempt.Model, attempt.Reason))
	}
	return fmt.Sprintf("groq router: %s: %s (%s)", e.Code, e.Message, strings.Join(parts, "; "))
}

// Options configures a Router. Zero-valued timeouts use the defaults.
type Options struct {
	APIKey             string
	BaseURL            string
	Store              *store.Store
	HTTPClient         *http.Client
	Now                func() time.Time
	Sleep              func(context.Context, time.Duration) error
	HeaderTimeout      time.Duration
	TextTimeout        time.Duration
	VisionTimeout      time.Duration
	MaxRetryWait       time.Duration
	MinRemainingTokens int
}

// Router routes chat completions between the two allowed Groq models with a
// proactive SQLite circuit breaker and concurrency of one.
type Router struct {
	apiKey            string
	baseURL           string
	store             *store.Store
	client            *http.Client
	now               func() time.Time
	sleep             func(context.Context, time.Duration) error
	headerTimeout     time.Duration
	textTimeout       time.Duration
	visionTimeout     time.Duration
	maxRetryWait      time.Duration
	minRemainingToken int
	sem               chan struct{}
}

// NewRouter validates options and builds a Router.
func NewRouter(opts Options) (*Router, error) {
	apiKey := strings.TrimSpace(opts.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("groq api key is required")
	}
	if opts.Store == nil {
		return nil, fmt.Errorf("store is required for model cooldown persistence")
	}

	baseURL := strings.TrimSpace(opts.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	headerTimeout := opts.HeaderTimeout
	if headerTimeout <= 0 {
		headerTimeout = DefaultHeaderTimeout
	}
	textTimeout := opts.TextTimeout
	if textTimeout <= 0 {
		textTimeout = DefaultTextTimeout
	}
	visionTimeout := opts.VisionTimeout
	if visionTimeout <= 0 {
		visionTimeout = DefaultVisionTimeout
	}
	maxRetryWait := opts.MaxRetryWait
	if maxRetryWait <= 0 {
		maxRetryWait = DefaultMaxRetryWait
	}
	minRemaining := opts.MinRemainingTokens
	if minRemaining <= 0 {
		minRemaining = MinRemainingTokens
	}

	client := opts.HTTPClient
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ResponseHeaderTimeout = headerTimeout
		client = &http.Client{Transport: transport}
	}

	now := opts.Now
	if now == nil {
		now = time.Now
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = sleepContext
	}

	return &Router{
		apiKey:            apiKey,
		baseURL:           baseURL,
		store:             opts.Store,
		client:            client,
		now:               now,
		sleep:             sleep,
		headerTimeout:     headerTimeout,
		textTimeout:       textTimeout,
		visionTimeout:     visionTimeout,
		maxRetryWait:      maxRetryWait,
		minRemainingToken: minRemaining,
		sem:               make(chan struct{}, 1),
	}, nil
}

// TruncateForGroq caps markdown to maxChars runes. A non-positive maxChars
// uses DefaultMaxChars (6000, about 1,500 tokens).
func TruncateForGroq(markdown string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = DefaultMaxChars
	}
	if utf8.RuneCountInString(markdown) <= maxChars {
		return markdown
	}
	runes := []rune(markdown)
	return string(runes[:maxChars])
}

type chatRequest struct {
	Model               string          `json:"model"`
	Messages            []Message       `json:"messages"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	ResponseFormat      *ResponseFormat `json:"response_format,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	ReasoningFormat     string          `json:"reasoning_format,omitempty"`
	IncludeReasoning    *bool           `json:"include_reasoning,omitempty"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

type rateLimitInfo struct {
	remainingTokens   int
	remainingRequests int
	hasTokens         bool
	hasRequests       bool
	resetAfter        time.Duration
	hasResetAfter     bool
	retryAfter        time.Duration
	hasRetryAfter     bool
}

func buildChatRequest(model string, req CompletionRequest) chatRequest {
	out := chatRequest{
		Model:               model,
		Messages:            req.Messages,
		MaxCompletionTokens: req.MaxCompletionTokens,
		Temperature:         req.Temperature,
		ResponseFormat:      req.ResponseFormat,
	}
	if model == ModelGPT {
		out.ReasoningEffort = "low"
		include := false
		out.IncludeReasoning = &include
	} else {
		out.ReasoningEffort = "none"
		out.ReasoningFormat = "hidden"
	}
	return out
}

// Complete routes one request to the allowed Groq models. Images route only to
// qwen; text prefers gpt-oss with qwen fallback.
func (r *Router) Complete(ctx context.Context, req CompletionRequest) (CompletionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(req.Messages) == 0 {
		return CompletionResult{}, &RouterError{Code: "invalid_request", Message: "at least one message is required"}
	}

	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return CompletionResult{}, &RouterError{Code: "cancelled", Message: ctx.Err().Error()}
	}

	candidates := []string{ModelGPT, ModelQwen}
	if req.HasImages {
		candidates = []string{ModelQwen}
	}

	now := r.now()
	available, err := r.availableModels(ctx, candidates, now)
	if err != nil {
		return CompletionResult{}, &RouterError{Code: "state_error", Message: err.Error()}
	}

	attempts := make([]AttemptError, 0, 3)

	if len(available) == 0 {
		wait, err := r.shortestRetryWait(ctx, candidates, now)
		if err != nil {
			return CompletionResult{}, &RouterError{Code: "state_error", Message: err.Error()}
		}
		if err := r.sleepBeforeRetry(ctx, wait); err != nil {
			return CompletionResult{}, &RouterError{Code: "cancelled", Message: err.Error()}
		}
		now = r.now()
		retryModel, err := r.retryModel(ctx, candidates, now)
		if err != nil {
			return CompletionResult{}, &RouterError{Code: "state_error", Message: err.Error()}
		}
		result, attempt, fatal := r.attempt(ctx, retryModel, req)
		if fatal != nil {
			fatal.Attempts = append(attempts, fatal.Attempts...)
			return CompletionResult{}, fatal
		}
		if attempt == nil {
			return result, nil
		}
		attempts = append(attempts, *attempt)
		return CompletionResult{}, &RouterError{
			Code:     "models_throttled",
			Message:  "all allowed groq models remained throttled after one final retry",
			Attempts: attempts,
		}
	}

	for _, model := range available {
		result, attempt, fatal := r.attempt(ctx, model, req)
		if fatal != nil {
			fatal.Attempts = append(attempts, fatal.Attempts...)
			return CompletionResult{}, fatal
		}
		if attempt == nil {
			return result, nil
		}
		attempts = append(attempts, *attempt)
	}

	// Both models failed (or the only candidate failed). Sleep the shortest
	// cooldown, capped at DefaultMaxRetryWait, for one final retry.
	now = r.now()
	wait, err := r.shortestRetryWait(ctx, candidates, now)
	if err != nil {
		return CompletionResult{}, &RouterError{Code: "state_error", Message: err.Error()}
	}
	if err := r.sleepBeforeRetry(ctx, wait); err != nil {
		return CompletionResult{}, &RouterError{Code: "cancelled", Message: err.Error()}
	}
	now = r.now()
	retryModel, err := r.retryModel(ctx, candidates, now)
	if err != nil {
		return CompletionResult{}, &RouterError{Code: "state_error", Message: err.Error()}
	}
	result, attempt, fatal := r.attempt(ctx, retryModel, req)
	if fatal != nil {
		fatal.Attempts = append(attempts, fatal.Attempts...)
		return CompletionResult{}, fatal
	}
	if attempt == nil {
		return result, nil
	}
	attempts = append(attempts, *attempt)
	return CompletionResult{}, &RouterError{
		Code:     "all_models_throttled",
		Message:  "all allowed groq models failed or remained throttled",
		Attempts: attempts,
	}
}

func (r *Router) availableModels(ctx context.Context, candidates []string, now time.Time) ([]string, error) {
	out := make([]string, 0, len(candidates))
	for _, model := range candidates {
		throttled, err := r.isThrottled(ctx, model, now)
		if err != nil {
			return nil, err
		}
		if !throttled {
			out = append(out, model)
		}
	}
	return out, nil
}

func (r *Router) retryModel(ctx context.Context, candidates []string, now time.Time) (string, error) {
	available, err := r.availableModels(ctx, candidates, now)
	if err != nil {
		return "", err
	}
	if len(available) > 0 {
		return available[0], nil
	}
	return candidates[0], nil
}

func (r *Router) isThrottled(ctx context.Context, model string, now time.Time) (bool, error) {
	cooldown, found, err := r.store.GetModelCooldown(ctx, model)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	if cooldown.RemainingTokens < r.minRemainingToken {
		return true, nil
	}
	if cooldown.ResetAt != "" {
		resetAt, parseErr := time.Parse(time.RFC3339Nano, cooldown.ResetAt)
		if parseErr == nil && resetAt.After(now.UTC()) {
			return true, nil
		}
	}
	return false, nil
}

func (r *Router) shortestRetryWait(ctx context.Context, candidates []string, now time.Time) (time.Duration, error) {
	var shortest time.Duration
	for _, model := range candidates {
		cooldown, found, err := r.store.GetModelCooldown(ctx, model)
		if err != nil {
			return 0, err
		}
		if !found || cooldown.ResetAt == "" {
			continue
		}
		resetAt, parseErr := time.Parse(time.RFC3339Nano, cooldown.ResetAt)
		if parseErr != nil {
			continue
		}
		wait := resetAt.Sub(now.UTC())
		if wait <= 0 {
			continue
		}
		if shortest == 0 || wait < shortest {
			shortest = wait
		}
	}
	if shortest > r.maxRetryWait {
		shortest = r.maxRetryWait
	}
	return shortest, nil
}

func (r *Router) sleepBeforeRetry(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		return ctx.Err()
	}
	return r.sleep(ctx, wait)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Router) attempt(ctx context.Context, model string, req CompletionRequest) (CompletionResult, *AttemptError, *RouterError) {
	start := time.Now()
	timeout := r.textTimeout
	if req.HasImages {
		timeout = r.visionTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	payload, err := json.Marshal(buildChatRequest(model, req))
	if err != nil {
		return CompletionResult{}, nil, &RouterError{Code: "invalid_request", Message: fmt.Sprintf("encoding request: %v", err)}
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, r.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return CompletionResult{}, nil, &RouterError{Code: "invalid_request", Message: fmt.Sprintf("building request: %v", err)}
	}
	httpReq.Header.Set("Authorization", "Bearer "+r.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return CompletionResult{}, nil, &RouterError{Code: "cancelled", Message: ctx.Err().Error()}
		}
		reason := fmt.Sprintf("request failed: %v", err)
		if timeoutErr := reqCtx.Err(); timeoutErr != nil {
			reason = fmt.Sprintf("timeout: %v", err)
		}
		if persistErr := r.persistFailure(ctx, model, rateLimitInfo{}, reason, r.now()); persistErr != nil {
			return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
		}
		return CompletionResult{}, &AttemptError{Model: model, Reason: reason}, nil
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	now := r.now()
	info := parseRateLimitHeaders(resp.Header, now)
	if readErr != nil {
		if ctx.Err() != nil {
			return CompletionResult{}, nil, &RouterError{Code: "cancelled", Message: ctx.Err().Error()}
		}
		reason := fmt.Sprintf("reading response: %v", readErr)
		if reqCtx.Err() != nil {
			reason = fmt.Sprintf("timeout reading response: %v", readErr)
		}
		if persistErr := r.persistFailure(ctx, model, info, reason, now); persistErr != nil {
			return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
		}
		return CompletionResult{}, &AttemptError{Model: model, StatusCode: resp.StatusCode, Reason: reason}, nil
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var parsed chatResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			reason := fmt.Sprintf("malformed json response: %v", err)
			if persistErr := r.persistFailure(ctx, model, info, reason, now); persistErr != nil {
				return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
			}
			return CompletionResult{}, &AttemptError{Model: model, StatusCode: resp.StatusCode, Reason: reason}, nil
		}
		if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
			reason := "malformed json response: missing choices or empty content"
			if persistErr := r.persistFailure(ctx, model, info, reason, now); persistErr != nil {
				return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
			}
			return CompletionResult{}, &AttemptError{Model: model, StatusCode: resp.StatusCode, Reason: reason}, nil
		}
		resetAt, persistErr := r.persistSuccess(ctx, model, info, now)
		if persistErr != nil {
			return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
		}
		answeredModel := strings.TrimSpace(parsed.Model)
		if answeredModel == "" {
			answeredModel = model
		}
		return CompletionResult{
			Content:           parsed.Choices[0].Message.Content,
			Model:             answeredModel,
			LatencyMS:         time.Since(start).Milliseconds(),
			RemainingTokens:   info.remainingTokens,
			RemainingRequests: info.remainingRequests,
			ResetAt:           resetAt,
		}, nil, nil
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		reason := fmt.Sprintf("http %d", resp.StatusCode)
		if snippet := bodySnippet(body); snippet != "" {
			reason = fmt.Sprintf("http %d: %s", resp.StatusCode, snippet)
		}
		if persistErr := r.persistFailure(ctx, model, info, reason, now); persistErr != nil {
			return CompletionResult{}, nil, &RouterError{Code: "state_error", Message: persistErr.Error()}
		}
		retrySeconds := int(math.Ceil(info.retryAfter.Seconds()))
		return CompletionResult{}, &AttemptError{
			Model:             model,
			StatusCode:        resp.StatusCode,
			Reason:            reason,
			RetryAfterSeconds: retrySeconds,
		}, nil
	}

	reason := fmt.Sprintf("http %d", resp.StatusCode)
	if snippet := bodySnippet(body); snippet != "" {
		reason = fmt.Sprintf("http %d: %s", resp.StatusCode, snippet)
	}
	return CompletionResult{}, nil, &RouterError{Code: "client_error", Message: reason}
}

func parseRateLimitHeaders(header http.Header, now time.Time) rateLimitInfo {
	var info rateLimitInfo
	if raw := strings.TrimSpace(header.Get("x-ratelimit-remaining-tokens")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil {
			if value < 0 {
				value = 0
			}
			info.remainingTokens = value
			info.hasTokens = true
		}
	}
	if raw := strings.TrimSpace(header.Get("x-ratelimit-remaining-requests")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil {
			if value < 0 {
				value = 0
			}
			info.remainingRequests = value
			info.hasRequests = true
		}
	}
	if raw := strings.TrimSpace(header.Get("x-ratelimit-reset-tokens")); raw != "" {
		if duration, err := time.ParseDuration(raw); err == nil && duration > 0 {
			info.resetAfter = duration
			info.hasResetAfter = true
		}
	}
	if raw := strings.TrimSpace(header.Get("retry-after")); raw != "" {
		if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
			if seconds < 0 {
				seconds = 0
			}
			info.retryAfter = time.Duration(seconds * float64(time.Second))
			info.hasRetryAfter = true
		} else if when, err := http.ParseTime(raw); err == nil {
			wait := when.Sub(now)
			if wait < 0 {
				wait = 0
			}
			info.retryAfter = wait
			info.hasRetryAfter = true
		}
	}
	return info
}

func (r *Router) persistSuccess(ctx context.Context, model string, info rateLimitInfo, now time.Time) (string, error) {
	if !info.hasTokens && !info.hasRequests {
		return "", nil
	}
	resetAt := ""
	var resetTime time.Time
	if info.hasTokens && info.remainingTokens < r.minRemainingToken {
		wait := defaultCooldown
		if info.hasRetryAfter && info.retryAfter > 0 {
			wait = info.retryAfter
		} else if info.hasResetAfter && info.resetAfter > 0 {
			wait = info.resetAfter
		}
		resetTime = now.UTC().Add(wait)
		resetAt = resetTime.Format(time.RFC3339Nano)
	}
	err := r.store.UpsertModelCooldown(ctx, store.ModelCooldown{
		ModelID:           model,
		RemainingTokens:   info.remainingTokens,
		RemainingRequests: info.remainingRequests,
		ResetAt:           resetAt,
		LastError:         "",
	})
	if err != nil {
		return "", err
	}
	return resetAt, nil
}

func (r *Router) persistFailure(ctx context.Context, model string, info rateLimitInfo, reason string, now time.Time) error {
	wait := defaultCooldown
	if info.hasRetryAfter && info.retryAfter > 0 {
		wait = info.retryAfter
	} else if info.hasResetAfter && info.resetAfter > 0 {
		wait = info.resetAfter
	}
	resetAt := now.UTC().Add(wait).Format(time.RFC3339Nano)
	return r.store.UpsertModelCooldown(ctx, store.ModelCooldown{
		ModelID:           model,
		RemainingTokens:   info.remainingTokens,
		RemainingRequests: info.remainingRequests,
		ResetAt:           resetAt,
		LastError:         reason,
	})
}

func bodySnippet(body []byte) string {
	const maxSnippet = 200
	text := strings.TrimSpace(string(body))
	if len(text) > maxSnippet {
		text = text[:maxSnippet]
	}
	return text
}
