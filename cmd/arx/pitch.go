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
	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/pitch"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type pitchRequest struct {
	LeadID  int64
	Channel string
	DryRun  bool
	Open    bool
}

type pitchResult = pitch.Result

func newPitchCmd(app *App) *cobra.Command {
	var req pitchRequest
	cmd := &cobra.Command{
		Use:   "pitch",
		Short: "Write and deliver a zero-call UPI pitch for a demo-ready lead",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runPitch(cmd.Context(), app, req)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderPitch(cmd.OutOrStdout(), result)
		},
	}
	flags := cmd.Flags()
	flags.Int64Var(&req.LeadID, "lead-id", 0, "demo-ready lead id to pitch")
	flags.StringVar(&req.Channel, "channel", "", "channel: whatsapp|ig|email")
	flags.BoolVar(&req.DryRun, "dry-run", false, "generate the pitch without sending, logging, or changing the lead")
	flags.BoolVar(&req.Open, "open", false, "open the deep link in Termux when termux-open-url is available (ignored with --dry-run or --json)")
	return cmd
}

func runPitch(ctx context.Context, app *App, req pitchRequest) (pitchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.LeadID <= 0 {
		return pitchResult{}, fmt.Errorf("lead-id must be positive, got %d", req.LeadID)
	}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "" {
		return pitchResult{}, errors.New("channel is required: whatsapp, ig, or email")
	}
	if !pitch.ValidChannel(channel) {
		return pitchResult{}, fmt.Errorf("channel must be whatsapp, ig, or email, got %q", req.Channel)
	}

	paths, err := resolvePaths(app)
	if err != nil {
		return pitchResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return pitchResult{}, err
	}
	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return pitchResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return pitchResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}
	if strings.TrimSpace(cfg.Groq.APIKey) == "" {
		return pitchResult{}, fmt.Errorf("%s is required for pitches; set it in the environment, local .env, or config file", config.EnvGroqAPIKey)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return pitchResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	lead, found, err := st.GetLead(ctx, req.LeadID)
	if err != nil {
		return pitchResult{}, err
	}
	if !found {
		return pitchResult{}, fmt.Errorf("lead %d not found", req.LeadID)
	}

	router, err := ai.NewRouter(ai.Options{
		APIKey:  cfg.Groq.APIKey,
		BaseURL: app.GroqBaseURL,
		Store:   st,
		Now:     app.Now,
	})
	if err != nil {
		return pitchResult{}, err
	}
	generator, err := pitch.NewGenerator(pitch.Options{
		Router:       router,
		Store:        st,
		Now:          app.Now,
		LookupPath:   app.LookupPath,
		BrevoBaseURL: app.BrevoBaseURL,
		BrevoAPIKey:  cfg.Brevo.APIKey,
		SenderEmail:  cfg.Brevo.SenderEmail,
		SenderName:   cfg.Brevo.SenderName,
	})
	if err != nil {
		return pitchResult{}, err
	}
	return generator.Run(ctx, pitch.Request{
		Lead:    lead,
		Channel: channel,
		DryRun:  req.DryRun,
		JSON:    app.JSON,
		Open:    req.Open,
	})
}

func renderPitch(w io.Writer, result pitchResult) error {
	if _, err := fmt.Fprintln(w, "arx pitch"); err != nil {
		return err
	}
	rows := []struct {
		label string
		value string
	}{
		{"lead", fmt.Sprintf("%s (id=%d)", result.LeadName, result.LeadID)},
		{"channel", result.Channel},
		{"subject", result.Subject},
		{"price", fmt.Sprintf("%d", result.PriceINR)},
		{"lock", fmt.Sprintf("%d", result.LockAmountINR)},
		{"balance", fmt.Sprintf("%d", result.BalanceINR)},
		{"deep_link", result.DeepLink},
		{"clipboard_copied", fmt.Sprintf("%t", result.ClipboardCopied)},
		{"opened", fmt.Sprintf("%t", result.Opened)},
		{"email_sent", fmt.Sprintf("%t", result.EmailSent)},
		{"status", result.Status},
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(w, "%s: %s\n", row.label, row.value); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "pitch:"); err != nil {
		return err
	}
	for _, line := range strings.Split(result.Pitch, "\n") {
		if _, err := fmt.Fprintf(w, "  %s\n", line); err != nil {
			return err
		}
	}
	return nil
}
