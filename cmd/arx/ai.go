package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type aiTestResult struct {
	OK                bool   `json:"ok"`
	Message           string `json:"message"`
	Model             string `json:"model"`
	LatencyMS         int64  `json:"latency_ms"`
	RemainingTokens   int    `json:"remaining_tokens"`
	RemainingRequests int    `json:"remaining_requests"`
}

func newAICmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ai",
		Short: "Groq dual-model router diagnostics",
	}
	cmd.AddCommand(newAITestCmd(app))
	return cmd
}

func newAITestCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "test",
		Short: "Send a tiny structured JSON ping through the Groq router",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runAITest(cmd.Context(), app)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderAITest(cmd.OutOrStdout(), result)
		},
	}
}

func runAITest(ctx context.Context, app *App) (aiTestResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := resolvePaths(app)
	if err != nil {
		return aiTestResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return aiTestResult{}, err
	}
	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return aiTestResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return aiTestResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}
	apiKey := strings.TrimSpace(cfg.Groq.APIKey)
	if apiKey == "" {
		return aiTestResult{}, fmt.Errorf("%s is not configured; set it in the environment, local .env, or config file", config.EnvGroqAPIKey)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return aiTestResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	router, err := ai.NewRouter(ai.Options{
		APIKey:  apiKey,
		BaseURL: app.GroqBaseURL,
		Store:   st,
	})
	if err != nil {
		return aiTestResult{}, err
	}

	schema := json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"},"message":{"type":"string"}},"required":["ok","message"],"additionalProperties":false}`)
	result, err := router.Complete(ctx, ai.CompletionRequest{
		MaxCompletionTokens: 128,
		Messages: []ai.Message{
			{Role: "system", Content: "You are a connectivity probe. Reply with JSON only."},
			{Role: "user", Content: `Return a tiny JSON object with ok=true and message="pong".`},
		},
		ResponseFormat: &ai.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &ai.JSONSchema{
				Name:   "arx_ping",
				Strict: true,
				Schema: schema,
			},
		},
	})
	if err != nil {
		return aiTestResult{}, err
	}

	var reply struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(result.Content), &reply); err != nil {
		return aiTestResult{}, fmt.Errorf("groq router returned invalid structured ping: %w", err)
	}
	return aiTestResult{
		OK:                reply.OK,
		Message:           reply.Message,
		Model:             result.Model,
		LatencyMS:         result.LatencyMS,
		RemainingTokens:   result.RemainingTokens,
		RemainingRequests: result.RemainingRequests,
	}, nil
}

func renderAITest(w io.Writer, result aiTestResult) error {
	if _, err := fmt.Fprintln(w, "arx ai test"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  model: %s\n", result.Model); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  latency_ms: %d\n", result.LatencyMS); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  remaining_tokens: %d\n", result.RemainingTokens); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  remaining_requests: %d\n", result.RemainingRequests); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  ok: %t\n", result.OK); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "  message: %s\n", result.Message)
	return err
}
