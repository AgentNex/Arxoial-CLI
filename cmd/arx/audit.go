package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/auditor"
	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type auditRequest struct {
	LeadID     int64
	MaxCredits int
	MinScore   int
}

type auditResult = auditor.AuditSummary

func newAuditCmd(app *App) *cobra.Command {
	var req auditRequest
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Run 0-credit HTTP pre-checks, then scrape and leak-score active sites with Context.dev + Groq",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runAudit(cmd.Context(), app, req)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderAudit(cmd.OutOrStdout(), result)
		},
	}

	flags := cmd.Flags()
	flags.Int64Var(&req.LeadID, "lead-id", 0, "audit only this lead id (HUNTED or PRECHECKED)")
	flags.IntVar(&req.MaxCredits, "max-credits", auditor.DefaultMaxCredits, "maximum Context.dev scrape credits to spend in this run")
	flags.IntVar(&req.MinScore, "min-score", auditor.DefaultMinScore, "minimum leak score for a lead to count as qualified (0-100)")
	return cmd
}

func runAudit(ctx context.Context, app *App, req auditRequest) (auditResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.LeadID < 0 {
		return auditResult{}, fmt.Errorf("lead-id must be non-negative, got %d", req.LeadID)
	}
	if req.MaxCredits < 0 {
		return auditResult{}, fmt.Errorf("max-credits must be non-negative, got %d", req.MaxCredits)
	}
	if req.MinScore < 0 || req.MinScore > 100 {
		return auditResult{}, fmt.Errorf("min-score must be between 0 and 100, got %d", req.MinScore)
	}

	paths, err := resolvePaths(app)
	if err != nil {
		return auditResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return auditResult{}, err
	}

	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return auditResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return auditResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}

	if strings.TrimSpace(cfg.ContextDev.APIKey) == "" {
		return auditResult{}, fmt.Errorf("%s is required for audits; set it in the environment, local .env, or config file", config.EnvContextDevAPIKey)
	}
	if strings.TrimSpace(cfg.Groq.APIKey) == "" {
		return auditResult{}, fmt.Errorf("%s is required for audits; set it in the environment, local .env, or config file", config.EnvGroqAPIKey)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return auditResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	router, err := ai.NewRouter(ai.Options{
		APIKey:  cfg.Groq.APIKey,
		BaseURL: app.GroqBaseURL,
		Store:   st,
		Now:     app.Now,
	})
	if err != nil {
		return auditResult{}, err
	}

	creditCap := cfg.ContextDev.MonthlyCreditCap
	a, err := auditor.NewAuditor(auditor.AuditOptions{
		ContextDevAPIKey:  cfg.ContextDev.APIKey,
		ContextDevBaseURL: app.ContextDevBaseURL,
		Store:             st,
		Router:            router,
		Now:               app.Now,
		MonthlyCreditCap:  &creditCap,
		Precheck: auditor.PrecheckOptions{
			Now: app.Now,
		},
	})
	if err != nil {
		return auditResult{}, err
	}

	return a.Run(ctx, auditor.AuditRequest{
		LeadID:     req.LeadID,
		MaxCredits: req.MaxCredits,
		MinScore:   req.MinScore,
	})
}

func renderAudit(w io.Writer, result auditResult) error {
	if _, err := fmt.Fprintln(w, "arx audit"); err != nil {
		return err
	}
	rows := []struct {
		label string
		value int
	}{
		{"prechecked", result.Prechecked},
		{"high_opportunity", result.HighOpportunity},
		{"eligible", result.Eligible},
		{"audited", result.Audited},
		{"skipped_budget", result.SkippedBudget},
		{"qualified", result.Qualified},
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(w, "%s: %d\n", row.label, row.value); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "credits: %d used, %d remaining (cap %d)\n",
		result.CreditsUsed, result.CreditsRemaining, result.CreditCap); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "max_credits: %d\n", result.MaxCredits); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "min_score: %d\n", result.MinScore); err != nil {
		return err
	}
	for i, lead := range result.Leads {
		if _, err := fmt.Fprintf(w, "[%d] %s (id=%d) score=%d qualified=%t\n",
			i+1, lead.Name, lead.ID, lead.LeakScore, lead.Qualified); err != nil {
			return err
		}
		if lead.PainPoint != "" {
			if _, err := fmt.Fprintf(w, "  pain_point: %s\n", lead.PainPoint); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "  template: %s\n", lead.RecommendedTemplate); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  price_inr: %d\n", lead.RecommendedPriceINR); err != nil {
			return err
		}
		if lead.WhatsAppHook != "" {
			if _, err := fmt.Fprintf(w, "  whatsapp_hook: %s\n", lead.WhatsAppHook); err != nil {
				return err
			}
		}
		if lead.Website != "" {
			if _, err := fmt.Fprintf(w, "  website: %s\n", lead.Website); err != nil {
				return err
			}
		}
	}
	return nil
}
