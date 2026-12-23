package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func writePingResponse(w http.ResponseWriter, model, content string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-ratelimit-remaining-tokens", "7777")
	w.Header().Set("x-ratelimit-remaining-requests", "123")
	w.Header().Set("x-ratelimit-reset-tokens", "5s")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": model,
		"choices": []map[string]any{{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	})
}

func TestAITestJSON(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}

	var gotModel, gotFormat string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q, want /chat/completions", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer gsk_test" {
			t.Errorf("Authorization = %q, want Bearer gsk_test", got)
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			ResponseFormat struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		gotModel = body.Model
		gotFormat = body.ResponseFormat.Type
		if len(body.Messages) == 0 {
			t.Error("request messages are empty")
		}
		writePingResponse(w, body.Model, `{"ok":true,"message":"pong"}`)
	}))
	defer server.Close()
	tc.app.GroqBaseURL = server.URL

	stdout, stderr, err := tc.run(t, "ai", "test", "--json")
	if err != nil {
		t.Fatalf("ai test --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	var result aiTestResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("ai test --json produced invalid JSON: %v\n%s", err, stdout)
	}
	if !result.OK || result.Message != "pong" {
		t.Errorf("result = %+v, want ok pong", result)
	}
	if result.Model != "openai/gpt-oss-120b" {
		t.Errorf("Model = %q, want openai/gpt-oss-120b", result.Model)
	}
	if result.LatencyMS < 0 {
		t.Errorf("LatencyMS = %d, want >= 0", result.LatencyMS)
	}
	if result.RemainingTokens != 7777 || result.RemainingRequests != 123 {
		t.Errorf("remaining = %d/%d, want 7777/123", result.RemainingTokens, result.RemainingRequests)
	}
	if gotModel != "openai/gpt-oss-120b" {
		t.Errorf("request model = %q, want openai/gpt-oss-120b", gotModel)
	}
	if gotFormat != "json_schema" {
		t.Errorf("response_format.type = %q, want json_schema", gotFormat)
	}
}

func TestAITestHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writePingResponse(w, body.Model, `{"ok":true,"message":"pong"}`)
	}))
	defer server.Close()
	tc.app.GroqBaseURL = server.URL

	stdout, stderr, err := tc.run(t, "ai", "test")
	if err != nil {
		t.Fatalf("ai test error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{"model:", "openai/gpt-oss-120b", "latency_ms:", "remaining_tokens: 7777"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestAITestMissingGroqKey(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	stdout, _, err := tc.run(t, "ai", "test", "--json")
	if err == nil {
		t.Fatal("ai test --json error = nil, want missing GROQ_API_KEY error")
	}
	if !strings.Contains(err.Error(), "GROQ_API_KEY") {
		t.Errorf("error = %v, want mention of GROQ_API_KEY", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on error", stdout)
	}
}

func TestAITestInvalidStructuredReply(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writePingResponse(w, body.Model, "not json at all")
	}))
	defer server.Close()
	tc.app.GroqBaseURL = server.URL

	stdout, _, err := tc.run(t, "ai", "test", "--json")
	if err == nil {
		t.Fatal("ai test --json error = nil, want invalid structured reply error")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on error", stdout)
	}
}
