package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

var testNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "arx.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("closing store: %v", err)
		}
	})
	return st
}

func newTestRouter(t *testing.T, st *store.Store, baseURL string, mutate func(*Options)) *Router {
	t.Helper()
	opts := Options{
		APIKey:  "test-key",
		BaseURL: baseURL,
		Store:   st,
		Now:     func() time.Time { return testNow },
	}
	if mutate != nil {
		mutate(&opts)
	}
	router, err := NewRouter(opts)
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}
	return router
}

func writeChatCompletion(w http.ResponseWriter, modelName, content string, headers map[string]string) {
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": modelName,
		"choices": []map[string]any{{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	})
}

func successHeaders(remainingTokens, remainingRequests int) map[string]string {
	return map[string]string{
		"x-ratelimit-remaining-tokens":   strconv.Itoa(remainingTokens),
		"x-ratelimit-remaining-requests": strconv.Itoa(remainingRequests),
		"x-ratelimit-reset-tokens":       "7.66s",
	}
}

func TestDefaultBudgetConstants(t *testing.T) {
	t.Parallel()
	if DefaultHeaderTimeout != 3500*time.Millisecond {
		t.Errorf("DefaultHeaderTimeout = %v, want 3.5s", DefaultHeaderTimeout)
	}
	if DefaultTextTimeout != 6*time.Second {
		t.Errorf("DefaultTextTimeout = %v, want 6s", DefaultTextTimeout)
	}
	if DefaultVisionTimeout != 9*time.Second {
		t.Errorf("DefaultVisionTimeout = %v, want 9s", DefaultVisionTimeout)
	}
	if MinRemainingTokens != 2500 {
		t.Errorf("MinRemainingTokens = %d, want 2500", MinRemainingTokens)
	}
	if DefaultMaxChars != 6000 {
		t.Errorf("DefaultMaxChars = %d, want 6000", DefaultMaxChars)
	}
	if DefaultMaxRetryWait != 15*time.Second {
		t.Errorf("DefaultMaxRetryWait = %v, want 15s", DefaultMaxRetryWait)
	}
	if ModelGPT != "openai/gpt-oss-120b" || ModelQwen != "qwen/qwen3.8-27b" {
		t.Errorf("models = %q, %q", ModelGPT, ModelQwen)
	}
}

func TestNewRouterValidation(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	tests := []struct {
		name string
		opts Options
	}{
		{name: "missing api key", opts: Options{Store: st}},
		{name: "missing store", opts: Options{APIKey: "test-key"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewRouter(tt.opts); err == nil {
				t.Fatal("NewRouter() error = nil, want validation error")
			}
		})
	}
}

func TestTruncateForGroq(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		input    string
		maxChars int
		want     string
	}{
		{name: "short unchanged", input: "hello", maxChars: 10, want: "hello"},
		{name: "exact length unchanged", input: "hello", maxChars: 5, want: "hello"},
		{name: "truncates to max", input: "hello world", maxChars: 5, want: "hello"},
		{name: "zero uses default 6000", input: strings.Repeat("a", 6001), maxChars: 0, want: strings.Repeat("a", 6000)},
		{name: "negative uses default 6000", input: strings.Repeat("a", 6001), maxChars: -5, want: strings.Repeat("a", 6000)},
		{name: "unicode runes", input: "ééééé", maxChars: 3, want: "ééé"},
		{name: "empty", input: "", maxChars: 10, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateForGroq(tt.input, tt.maxChars)
			if got != tt.want {
				t.Errorf("TruncateForGroq() = %q (len %d), want %q (len %d)", got, len(got), tt.want, len(tt.want))
			}
		})
	}
}

func TestRouter_Complete_TextPrimaryAndHeaderPersistence(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)

	var (
		gotAuth             string
		gotModel            string
		gotReasoningEffort  string
		gotReasoningFormat  string
		gotIncludeReasoning *bool
		gotResponseFormat   map[string]any
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model            string         `json:"model"`
			ReasoningEffort  string         `json:"reasoning_effort"`
			ReasoningFormat  string         `json:"reasoning_format"`
			IncludeReasoning *bool          `json:"include_reasoning"`
			ResponseFormat   map[string]any `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		gotModel = body.Model
		gotReasoningEffort = body.ReasoningEffort
		gotReasoningFormat = body.ReasoningFormat
		gotIncludeReasoning = body.IncludeReasoning
		gotResponseFormat = body.ResponseFormat
		writeChatCompletion(w, ModelGPT, `{"ok":true}`, successHeaders(7900, 14000))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	schema := json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`)
	for attempt := 0; attempt < 2; attempt++ {
		result, err := router.Complete(context.Background(), CompletionRequest{
			Messages: []Message{{Role: "user", Content: "say ok"}},
			ResponseFormat: &ResponseFormat{
				Type:       "json_schema",
				JSONSchema: &JSONSchema{Name: "ping", Strict: true, Schema: schema},
			},
		})
		if err != nil {
			t.Fatalf("Complete() attempt %d error = %v", attempt, err)
		}
		if result.Content != `{"ok":true}` {
			t.Errorf("Content = %q, want json", result.Content)
		}
		if result.Model != ModelGPT {
			t.Errorf("Model = %q, want %q", result.Model, ModelGPT)
		}
		if result.RemainingTokens != 7900 || result.RemainingRequests != 14000 {
			t.Errorf("RemainingTokens/Requests = %d/%d, want 7900/14000", result.RemainingTokens, result.RemainingRequests)
		}
		if result.LatencyMS < 0 {
			t.Errorf("LatencyMS = %d, want >= 0", result.LatencyMS)
		}
	}

	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", gotAuth)
	}
	if gotModel != ModelGPT {
		t.Errorf("request model = %q, want %q", gotModel, ModelGPT)
	}
	if gotReasoningEffort != "low" {
		t.Errorf("reasoning_effort = %q, want low", gotReasoningEffort)
	}
	if gotReasoningFormat != "" {
		t.Errorf("reasoning_format = %q, want empty for gpt-oss", gotReasoningFormat)
	}
	if gotIncludeReasoning == nil || *gotIncludeReasoning {
		t.Errorf("include_reasoning = %v, want false", gotIncludeReasoning)
	}
	if gotResponseFormat["type"] != "json_schema" {
		t.Errorf("response_format.type = %v, want json_schema", gotResponseFormat["type"])
	}

	cooldown, found, err := st.GetModelCooldown(context.Background(), ModelGPT)
	if err != nil {
		t.Fatalf("GetModelCooldown() error = %v", err)
	}
	if !found {
		t.Fatal("gpt-oss cooldown row not persisted")
	}
	if cooldown.RemainingTokens != 7900 || cooldown.RemainingRequests != 14000 {
		t.Errorf("persisted remaining = %d/%d, want 7900/14000", cooldown.RemainingTokens, cooldown.RemainingRequests)
	}
	if cooldown.ResetAt != "" {
		t.Errorf("ResetAt = %q, want empty after healthy success", cooldown.ResetAt)
	}
	if cooldown.LastError != "" {
		t.Errorf("LastError = %q, want empty", cooldown.LastError)
	}
}

func TestRouter_Complete_LowTokensSuccessPersistsResetAt(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			headers := map[string]string{
				"x-ratelimit-remaining-tokens":   "1000",
				"x-ratelimit-remaining-requests": "10",
				"x-ratelimit-reset-tokens":       "8s",
			}
			writeChatCompletion(w, ModelGPT, "gpt", headers)
			return
		}
		writeChatCompletion(w, ModelQwen, "qwen", successHeaders(7000, 100))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	result, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if result.Model != ModelGPT {
		t.Fatalf("Model = %q, want gpt on first call", result.Model)
	}
	cooldown, found, err := st.GetModelCooldown(context.Background(), ModelGPT)
	if err != nil || !found {
		t.Fatalf("GetModelCooldown() = %+v, %t, %v", cooldown, found, err)
	}
	wantReset := testNow.Add(8 * time.Second).UTC().Format(time.RFC3339Nano)
	if cooldown.ResetAt != wantReset {
		t.Errorf("ResetAt = %q, want %q", cooldown.ResetAt, wantReset)
	}
	if cooldown.RemainingTokens != 1000 {
		t.Errorf("RemainingTokens = %d, want 1000", cooldown.RemainingTokens)
	}

	// The low-token row must proactively route the next call to qwen.
	result, err = router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi again"}},
	})
	if err != nil {
		t.Fatalf("second Complete() error = %v", err)
	}
	if result.Model != ModelQwen {
		t.Errorf("second Model = %q, want qwen via proactive breaker", result.Model)
	}
}

func TestRouter_Complete_VisionRoutesDirectlyToQwen(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var (
		models       []string
		gotEffort    string
		gotFormat    string
		gotRawBody   string
		requestCount atomic.Int32
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		var raw json.RawMessage
		dec := json.NewDecoder(r.Body)
		var body struct {
			Model           string          `json:"model"`
			ReasoningEffort string          `json:"reasoning_effort"`
			ReasoningFormat string          `json:"reasoning_format"`
			Messages        json.RawMessage `json:"messages"`
		}
		if err := dec.Decode(&body); err != nil {
			t.Errorf("decoding request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = raw
		models = append(models, body.Model)
		gotEffort = body.ReasoningEffort
		gotFormat = body.ReasoningFormat
		gotRawBody = string(body.Messages)
		writeChatCompletion(w, ModelQwen, "vision ok", successHeaders(6000, 90))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	result, err := router.Complete(context.Background(), CompletionRequest{
		HasImages: true,
		Messages: []Message{{
			Role: "user",
			Content: []ContentPart{
				{Type: "text", Text: "describe"},
				{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/jpeg;base64,AAAA"}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if result.Model != ModelQwen || result.Content != "vision ok" {
		t.Errorf("result = %+v, want qwen vision ok", result)
	}
	if requestCount.Load() != 1 {
		t.Errorf("request count = %d, want 1", requestCount.Load())
	}
	if len(models) != 1 || models[0] != ModelQwen {
		t.Errorf("models = %v, want [%s]", models, ModelQwen)
	}
	if gotEffort != "none" {
		t.Errorf("reasoning_effort = %q, want none", gotEffort)
	}
	if gotFormat != "hidden" {
		t.Errorf("reasoning_format = %q, want hidden", gotFormat)
	}
	if !strings.Contains(gotRawBody, "image_url") || !strings.Contains(gotRawBody, "data:image/jpeg;base64,AAAA") {
		t.Errorf("messages missing image payload: %s", gotRawBody)
	}
}

func TestRouter_Complete_ProactiveCircuitBreaker(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		cooldown store.ModelCooldown
	}{
		{
			name: "future reset_at",
			cooldown: store.ModelCooldown{
				ModelID:           ModelGPT,
				RemainingTokens:   7000,
				RemainingRequests: 1000,
				ResetAt:           testNow.Add(time.Minute).Format(time.RFC3339Nano),
			},
		},
		{
			name: "remaining tokens below threshold",
			cooldown: store.ModelCooldown{
				ModelID:           ModelGPT,
				RemainingTokens:   2499,
				RemainingRequests: 1000,
				ResetAt:           testNow.Add(-time.Minute).Format(time.RFC3339Nano),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.UpsertModelCooldown(context.Background(), tt.cooldown); err != nil {
				t.Fatalf("UpsertModelCooldown() error = %v", err)
			}
			var gptCalls, qwenCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model string `json:"model"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Model == ModelGPT {
					gptCalls.Add(1)
					writeChatCompletion(w, ModelGPT, "gpt", successHeaders(7000, 100))
					return
				}
				qwenCalls.Add(1)
				writeChatCompletion(w, ModelQwen, "qwen", successHeaders(7000, 100))
			}))
			defer server.Close()

			router := newTestRouter(t, st, server.URL, nil)
			result, err := router.Complete(context.Background(), CompletionRequest{
				Messages: []Message{{Role: "user", Content: "hi"}},
			})
			if err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if result.Model != ModelQwen {
				t.Errorf("Model = %q, want qwen", result.Model)
			}
			if gptCalls.Load() != 0 {
				t.Errorf("gpt calls = %d, want 0 (0ms proactive route)", gptCalls.Load())
			}
			if qwenCalls.Load() != 1 {
				t.Errorf("qwen calls = %d, want 1", qwenCalls.Load())
			}
		})
	}
}

func TestRouter_Complete_HeaderTimeoutFailover(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var gptCalls, qwenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			gptCalls.Add(1)
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				return
			}
		}
		qwenCalls.Add(1)
		writeChatCompletion(w, ModelQwen, "fallback ok", successHeaders(7000, 100))
	}))
	defer server.Close()

	// No timeout override: exercise the real 3.5s ResponseHeaderTimeout default.
	router := newTestRouter(t, st, server.URL, nil)
	start := time.Now()
	result, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if result.Model != ModelQwen || result.Content != "fallback ok" {
		t.Errorf("result = %+v, want qwen fallback", result)
	}
	if gptCalls.Load() != 1 || qwenCalls.Load() != 1 {
		t.Errorf("calls gpt/qwen = %d/%d, want 1/1", gptCalls.Load(), qwenCalls.Load())
	}
	if elapsed < 3*time.Second {
		t.Errorf("elapsed = %v, want >= ~3.5s header timeout", elapsed)
	}
	cooldown, found, err := st.GetModelCooldown(context.Background(), ModelGPT)
	if err != nil || !found {
		t.Fatalf("gpt cooldown = %+v, found=%t, err=%v", cooldown, found, err)
	}
	if cooldown.LastError == "" {
		t.Error("gpt LastError = empty, want timeout reason")
	}
}

func TestRouter_Complete_TotalTimeoutFailover(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var gptCalls, qwenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			gptCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			return
		}
		qwenCalls.Add(1)
		writeChatCompletion(w, ModelQwen, "total timeout fallback", successHeaders(7000, 100))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, func(opts *Options) {
		opts.HeaderTimeout = 100 * time.Millisecond
		opts.TextTimeout = 150 * time.Millisecond
	})
	start := time.Now()
	result, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if result.Model != ModelQwen || result.Content != "total timeout fallback" {
		t.Errorf("result = %+v, want qwen fallback", result)
	}
	if gptCalls.Load() != 1 || qwenCalls.Load() != 1 {
		t.Errorf("calls gpt/qwen = %d/%d, want 1/1", gptCalls.Load(), qwenCalls.Load())
	}
	if elapsed < 140*time.Millisecond || elapsed > 2*time.Second {
		t.Errorf("elapsed = %v, want around 150ms total timeout", elapsed)
	}
}

func TestRouter_Complete_429RetryAfterCircuitBreaker(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var gptCalls, qwenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			gptCalls.Add(1)
			w.Header().Set("retry-after", "7")
			w.Header().Set("x-ratelimit-remaining-tokens", "100")
			w.Header().Set("x-ratelimit-remaining-requests", "10")
			w.Header().Set("x-ratelimit-reset-tokens", "7s")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited","type":"requests"}}`))
			return
		}
		qwenCalls.Add(1)
		writeChatCompletion(w, ModelQwen, "qwen after 429", successHeaders(7900, 14000))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	first, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("first Complete() error = %v", err)
	}
	if first.Model != ModelQwen || first.Content != "qwen after 429" {
		t.Errorf("first result = %+v, want qwen fallback", first)
	}
	if gptCalls.Load() != 1 || qwenCalls.Load() != 1 {
		t.Errorf("first calls gpt/qwen = %d/%d, want 1/1", gptCalls.Load(), qwenCalls.Load())
	}

	cooldown, found, err := st.GetModelCooldown(context.Background(), ModelGPT)
	if err != nil || !found {
		t.Fatalf("gpt cooldown = %+v, found=%t, err=%v", cooldown, found, err)
	}
	wantReset := testNow.Add(7 * time.Second).UTC().Format(time.RFC3339Nano)
	if cooldown.ResetAt != wantReset {
		t.Errorf("ResetAt = %q, want %q", cooldown.ResetAt, wantReset)
	}
	if cooldown.RemainingTokens != 100 || cooldown.RemainingRequests != 10 {
		t.Errorf("persisted remaining = %d/%d, want 100/10", cooldown.RemainingTokens, cooldown.RemainingRequests)
	}
	if !strings.Contains(cooldown.LastError, "429") {
		t.Errorf("LastError = %q, want mention of 429", cooldown.LastError)
	}

	second, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi again"}},
	})
	if err != nil {
		t.Fatalf("second Complete() error = %v", err)
	}
	if second.Model != ModelQwen {
		t.Errorf("second Model = %q, want qwen", second.Model)
	}
	if gptCalls.Load() != 1 {
		t.Errorf("gpt calls after second Complete = %d, want still 1 (proactive breaker)", gptCalls.Load())
	}
	if qwenCalls.Load() != 2 {
		t.Errorf("qwen calls = %d, want 2", qwenCalls.Load())
	}
}

func TestRouter_Complete_BothThrottledSleepsShortestRetry(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	current := testNow
	for _, cooldown := range []store.ModelCooldown{
		{ModelID: ModelGPT, RemainingTokens: 100, RemainingRequests: 10, ResetAt: testNow.Add(5 * time.Second).Format(time.RFC3339Nano)},
		{ModelID: ModelQwen, RemainingTokens: 7000, RemainingRequests: 100, ResetAt: testNow.Add(2 * time.Second).Format(time.RFC3339Nano)},
	} {
		if err := st.UpsertModelCooldown(context.Background(), cooldown); err != nil {
			t.Fatalf("UpsertModelCooldown() error = %v", err)
		}
	}
	var (
		sleeps   []time.Duration
		gotModel atomic.Value
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel.Store(body.Model)
		writeChatCompletion(w, body.Model, "after sleep", successHeaders(7000, 100))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, func(opts *Options) {
		opts.Now = func() time.Time { return current }
		opts.Sleep = func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			current = current.Add(d)
			return ctx.Err()
		}
	})
	result, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Errorf("sleeps = %v, want [2s] shortest retry-after", sleeps)
	}
	if result.Model != ModelQwen {
		t.Errorf("Model = %q, want qwen after shortest cooldown expired", result.Model)
	}
	if got := gotModel.Load(); got != ModelQwen {
		t.Errorf("request model = %v, want qwen", got)
	}
}

func TestRouter_Complete_BothModelsFailReturnsStructuredError(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	current := testNow
	var (
		gptCalls, qwenCalls atomic.Int32
		sleeps              []time.Duration
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			gptCalls.Add(1)
		} else {
			qwenCalls.Add(1)
		}
		w.Header().Set("retry-after", "2")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"all throttled"}}`))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, func(opts *Options) {
		opts.Now = func() time.Time { return current }
		opts.Sleep = func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			current = current.Add(d)
			return ctx.Err()
		}
	})
	_, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("Complete() error = nil, want structured error")
	}
	var routerErr *RouterError
	if !errors.As(err, &routerErr) {
		t.Fatalf("error type = %T, want *RouterError", err)
	}
	if routerErr.Code == "" || len(routerErr.Attempts) == 0 {
		t.Errorf("structured error = %+v, want code and attempts", routerErr)
	}
	if len(sleeps) != 1 || sleeps[0] != 2*time.Second {
		t.Errorf("sleeps = %v, want [2s] one final retry wait", sleeps)
	}
	if gptCalls.Load() != 2 || qwenCalls.Load() != 1 {
		t.Errorf("calls gpt/qwen = %d/%d, want 2/1 (primary, alternate, final retry)", gptCalls.Load(), qwenCalls.Load())
	}
}

func TestRouter_Complete_BothThrottledCapsSleepAt15s(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	current := testNow
	for _, cooldown := range []store.ModelCooldown{
		{ModelID: ModelGPT, RemainingTokens: 100, RemainingRequests: 10, ResetAt: testNow.Add(40 * time.Second).Format(time.RFC3339Nano)},
		{ModelID: ModelQwen, RemainingTokens: 100, RemainingRequests: 10, ResetAt: testNow.Add(30 * time.Second).Format(time.RFC3339Nano)},
	} {
		if err := st.UpsertModelCooldown(context.Background(), cooldown); err != nil {
			t.Fatalf("UpsertModelCooldown() error = %v", err)
		}
	}
	var sleeps []time.Duration
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, func(opts *Options) {
		opts.Now = func() time.Time { return current }
		opts.Sleep = func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			current = current.Add(d)
			return ctx.Err()
		}
	})
	_, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	var routerErr *RouterError
	if !errors.As(err, &routerErr) {
		t.Fatalf("error = %v (%T), want *RouterError", err, err)
	}
	if len(sleeps) != 1 || sleeps[0] != 15*time.Second {
		t.Errorf("sleeps = %v, want [15s] capped", sleeps)
	}
}

func TestRouter_Complete_MalformedJSONFailover(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var gptCalls, qwenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelGPT {
			gptCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{not valid json`))
			return
		}
		qwenCalls.Add(1)
		writeChatCompletion(w, ModelQwen, "qwen valid", successHeaders(7000, 100))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	result, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if result.Model != ModelQwen || result.Content != "qwen valid" {
		t.Errorf("result = %+v, want qwen valid", result)
	}
	if gptCalls.Load() != 1 || qwenCalls.Load() != 1 {
		t.Errorf("calls gpt/qwen = %d/%d, want 1/1", gptCalls.Load(), qwenCalls.Load())
	}
	cooldown, found, err := st.GetModelCooldown(context.Background(), ModelGPT)
	if err != nil || !found {
		t.Fatalf("gpt cooldown = %+v, found=%t, err=%v", cooldown, found, err)
	}
	if !strings.Contains(strings.ToLower(cooldown.LastError), "malformed") {
		t.Errorf("LastError = %q, want malformed response reason", cooldown.LastError)
	}
}

func TestRouter_Complete_NonRetryableClientError(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var qwenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == ModelQwen {
			qwenCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	_, err := router.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	var routerErr *RouterError
	if !errors.As(err, &routerErr) {
		t.Fatalf("error = %v (%T), want *RouterError", err, err)
	}
	if routerErr.Code != "client_error" {
		t.Errorf("Code = %q, want client_error", routerErr.Code)
	}
	if qwenCalls.Load() != 0 {
		t.Errorf("qwen calls = %d, want 0 (no failover on 401)", qwenCalls.Load())
	}
	if _, found, err := st.GetModelCooldown(context.Background(), ModelGPT); err != nil || found {
		t.Errorf("gpt cooldown found=%t err=%v, want no cooldown on 401", found, err)
	}
}

func TestRouter_Complete_ConcurrencyOne(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var current, maxConcurrent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := current.Add(1)
		for {
			old := maxConcurrent.Load()
			if n <= old || maxConcurrent.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		current.Add(-1)
		writeChatCompletion(w, ModelGPT, "ok", successHeaders(7900, 14000))
	}))
	defer server.Close()

	router := newTestRouter(t, st, server.URL, nil)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := router.Complete(context.Background(), CompletionRequest{
				Messages: []Message{{Role: "user", Content: "hi"}},
			})
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
	}
	if maxConcurrent.Load() != 1 {
		t.Errorf("max concurrent requests = %d, want 1", maxConcurrent.Load())
	}
}
