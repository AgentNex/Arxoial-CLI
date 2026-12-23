package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

const minRemainingTokensForRouting = 2500

type pipelineCounts struct {
	Hunted     int `json:"HUNTED"`
	Prechecked int `json:"PRECHECKED"`
	Audited    int `json:"AUDITED"`
	DemoReady  int `json:"DEMO_READY"`
	Pitched    int `json:"PITCHED"`
	UPILock    int `json:"UPI_LOCK"`
	Closed     int `json:"CLOSED"`
	Skipped    int `json:"SKIPPED"`
}

type pipelineSummary struct {
	Total  int            `json:"total"`
	Counts pipelineCounts `json:"counts"`
}

type contextDevStatus struct {
	MonthKey         string `json:"month_key"`
	CreditCap        int    `json:"credit_cap"`
	CreditsUsed      int    `json:"credits_used"`
	CreditsRemaining int    `json:"credits_remaining"`
}

type groqCooldownStatus struct {
	ModelID           string `json:"model_id"`
	RemainingTokens   int    `json:"remaining_tokens"`
	RemainingRequests int    `json:"remaining_requests"`
	ResetAt           string `json:"reset_at"`
	LastError         string `json:"last_error"`
	UpdatedAt         string `json:"updated_at"`
	CoolingDown       bool   `json:"cooling_down"`
}

type statusResult struct {
	DatabasePath  string               `json:"database_path"`
	Pipeline      pipelineSummary      `json:"pipeline"`
	ContextDev    contextDevStatus     `json:"context_dev"`
	GroqCooldowns []groqCooldownStatus `json:"groq_cooldowns"`
}

func newStatusCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show pipeline counts, Context.dev credit usage, and Groq cooldowns",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runStatus(cmd.Context(), app)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderStatus(cmd.OutOrStdout(), result)
		},
	}
}

func runStatus(ctx context.Context, app *App) (statusResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := resolvePaths(app)
	if err != nil {
		return statusResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return statusResult{}, err
	}

	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return statusResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return statusResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return statusResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	now := app.Now().UTC()
	monthKey := store.MonthKey(now)

	statusCounts, err := st.CountLeadsByStatus(ctx)
	if err != nil {
		return statusResult{}, err
	}
	creditsUsed, err := st.CreditsUsed(ctx, store.ProviderContextDev, monthKey)
	if err != nil {
		return statusResult{}, err
	}
	cooldowns, err := st.ListModelCooldowns(ctx)
	if err != nil {
		return statusResult{}, err
	}

	counts := newPipelineCounts(statusCounts)
	remaining := cfg.ContextDev.MonthlyCreditCap - creditsUsed
	if remaining < 0 {
		remaining = 0
	}

	cooldownStatuses := make([]groqCooldownStatus, 0, len(cooldowns))
	for _, cooldown := range cooldowns {
		cooldownStatuses = append(cooldownStatuses, groqCooldownStatus{
			ModelID:           cooldown.ModelID,
			RemainingTokens:   cooldown.RemainingTokens,
			RemainingRequests: cooldown.RemainingRequests,
			ResetAt:           cooldown.ResetAt,
			LastError:         cooldown.LastError,
			UpdatedAt:         cooldown.UpdatedAt,
			CoolingDown:       isCoolingDown(cooldown, now),
		})
	}

	return statusResult{
		DatabasePath: cfg.DBPath,
		Pipeline: pipelineSummary{
			Total:  counts.total(),
			Counts: counts,
		},
		ContextDev: contextDevStatus{
			MonthKey:         monthKey,
			CreditCap:        cfg.ContextDev.MonthlyCreditCap,
			CreditsUsed:      creditsUsed,
			CreditsRemaining: remaining,
		},
		GroqCooldowns: cooldownStatuses,
	}, nil
}

func newPipelineCounts(counts map[store.Status]int) pipelineCounts {
	return pipelineCounts{
		Hunted:     counts[store.StatusHunted],
		Prechecked: counts[store.StatusPrechecked],
		Audited:    counts[store.StatusAudited],
		DemoReady:  counts[store.StatusDemoReady],
		Pitched:    counts[store.StatusPitched],
		UPILock:    counts[store.StatusUPILock],
		Closed:     counts[store.StatusClosed],
		Skipped:    counts[store.StatusSkipped],
	}
}

func (c pipelineCounts) total() int {
	return c.Hunted + c.Prechecked + c.Audited + c.DemoReady + c.Pitched + c.UPILock + c.Closed + c.Skipped
}

func isCoolingDown(cooldown store.ModelCooldown, now time.Time) bool {
	if cooldown.RemainingTokens < minRemainingTokensForRouting {
		return true
	}
	if cooldown.ResetAt == "" {
		return false
	}
	resetAt, err := time.Parse(time.RFC3339Nano, cooldown.ResetAt)
	if err != nil {
		return false
	}
	return resetAt.After(now)
}

func renderStatus(w io.Writer, result statusResult) error {
	if _, err := fmt.Fprintln(w, "arxoial status"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Database: %s\n", result.DatabasePath); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Pipeline: %d lead(s)\n", result.Pipeline.Total); err != nil {
		return err
	}
	rows := []struct {
		name  string
		count int
	}{
		{string(store.StatusHunted), result.Pipeline.Counts.Hunted},
		{string(store.StatusPrechecked), result.Pipeline.Counts.Prechecked},
		{string(store.StatusAudited), result.Pipeline.Counts.Audited},
		{string(store.StatusDemoReady), result.Pipeline.Counts.DemoReady},
		{string(store.StatusPitched), result.Pipeline.Counts.Pitched},
		{string(store.StatusUPILock), result.Pipeline.Counts.UPILock},
		{string(store.StatusClosed), result.Pipeline.Counts.Closed},
		{string(store.StatusSkipped), result.Pipeline.Counts.Skipped},
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(w, "  %-10s %d\n", row.name, row.count); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "Context.dev (%s): %d/%d credits used, %d remaining\n",
		result.ContextDev.MonthKey,
		result.ContextDev.CreditsUsed,
		result.ContextDev.CreditCap,
		result.ContextDev.CreditsRemaining,
	); err != nil {
		return err
	}
	if len(result.GroqCooldowns) == 0 {
		_, err := fmt.Fprintln(w, "Groq cooldowns: none")
		return err
	}
	if _, err := fmt.Fprintln(w, "Groq cooldowns:"); err != nil {
		return err
	}
	for _, cooldown := range result.GroqCooldowns {
		if _, err := fmt.Fprintf(w, "  %s: cooling_down=%t remaining_tokens=%d remaining_requests=%d reset_at=%s last_error=%q\n",
			cooldown.ModelID,
			cooldown.CoolingDown,
			cooldown.RemainingTokens,
			cooldown.RemainingRequests,
			cooldown.ResetAt,
			cooldown.LastError,
		); err != nil {
			return err
		}
	}
	return nil
}
