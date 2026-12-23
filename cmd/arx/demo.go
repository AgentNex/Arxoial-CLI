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

	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/demo"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type demoCreateRequest struct {
	LeadID   int64
	Template string
}

type demoCreateResult struct {
	LeadID      int64  `json:"lead_id"`
	LeadName    string `json:"lead_name"`
	Template    string `json:"template"`
	Slug        string `json:"slug"`
	DemoURL     string `json:"demo_url"`
	Watermarked bool   `json:"watermarked"`
	Status      string `json:"status"`
}

func newDemoCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Create instant Cloudflare Worker demo previews",
	}
	cmd.AddCommand(newDemoCreateCmd(app))
	return cmd
}

func newDemoCreateCmd(app *App) *cobra.Command {
	var req demoCreateRequest
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a live, watermarked demo preview for an audited lead",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runDemoCreate(cmd.Context(), app, req)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderDemoCreate(cmd.OutOrStdout(), result)
		},
	}
	flags := cmd.Flags()
	flags.Int64Var(&req.LeadID, "lead-id", 0, "audited lead id to turn into a demo preview")
	flags.StringVar(&req.Template, "template", "", "template: estimator|direct-order|flagship (default: lead recommendation or estimator)")
	return cmd
}

func runDemoCreate(ctx context.Context, app *App, req demoCreateRequest) (demoCreateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.LeadID <= 0 {
		return demoCreateResult{}, fmt.Errorf("lead-id must be positive, got %d", req.LeadID)
	}
	explicitTemplate := strings.ToLower(strings.TrimSpace(req.Template))
	if explicitTemplate != "" && !demo.ValidTemplate(explicitTemplate) {
		return demoCreateResult{}, fmt.Errorf("template must be estimator, direct-order, or flagship, got %q", req.Template)
	}

	paths, err := resolvePaths(app)
	if err != nil {
		return demoCreateResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return demoCreateResult{}, err
	}

	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return demoCreateResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return demoCreateResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}

	workerURL := strings.TrimSpace(app.DemoWorkerURL)
	if workerURL == "" {
		workerURL = strings.TrimSpace(cfg.Demo.WorkerURL)
	}
	if workerURL == "" {
		return demoCreateResult{}, fmt.Errorf("%s is required for demos; set it in the environment, local .env, or config file", config.EnvDemoWorkerURL)
	}
	if strings.TrimSpace(cfg.Demo.APISecret) == "" {
		return demoCreateResult{}, fmt.Errorf("%s is required for demos; set it in the environment, local .env, or config file", config.EnvDemoAPISecret)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return demoCreateResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	lead, found, err := st.GetLead(ctx, req.LeadID)
	if err != nil {
		return demoCreateResult{}, err
	}
	if !found {
		return demoCreateResult{}, fmt.Errorf("lead %d not found", req.LeadID)
	}
	if lead.Status != store.StatusAudited {
		return demoCreateResult{}, fmt.Errorf("lead %d has status %s; demo create requires %s (run `arx audit` first)", req.LeadID, lead.Status, store.StatusAudited)
	}

	template := explicitTemplate
	if template == "" {
		template = strings.ToLower(strings.TrimSpace(lead.RecommendedTemplate))
		if !demo.ValidTemplate(template) {
			template = demo.TemplateEstimator
		}
	}

	client, err := demo.NewClient(demo.ClientOptions{
		WorkerURL: workerURL,
		APISecret: cfg.Demo.APISecret,
	})
	if err != nil {
		return demoCreateResult{}, err
	}
	created, err := client.CreateDemo(ctx, demo.CreateRequest{
		Template:    template,
		Watermarked: true,
		UPIID:       cfg.UPIID,
		Lead: demo.Lead{
			ID:                  lead.ID,
			Arena:               lead.Arena,
			Niche:               lead.Niche,
			Name:                lead.Name,
			City:                lead.City,
			Phone:               lead.Phone,
			Instagram:           lead.Instagram,
			Website:             lead.Website,
			PainPoint:           lead.PainPoint,
			RecommendedTemplate: lead.RecommendedTemplate,
			RecommendedPriceINR: lead.RecommendedPriceINR,
			WhatsAppHook:        precheckString(lead.PrecheckJSON, "whatsapp_hook"),
		},
	})
	if err != nil {
		return demoCreateResult{}, err
	}

	if err := st.UpdateLeadDemo(ctx, lead.ID, created.URL, store.StatusDemoReady); err != nil {
		return demoCreateResult{}, err
	}

	return demoCreateResult{
		LeadID:      lead.ID,
		LeadName:    lead.Name,
		Template:    template,
		Slug:        created.Slug,
		DemoURL:     created.URL,
		Watermarked: true,
		Status:      string(store.StatusDemoReady),
	}, nil
}

func precheckString(raw, key string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || key == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return ""
	}
	value, ok := fields[key]
	if !ok {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func renderDemoCreate(w io.Writer, result demoCreateResult) error {
	if _, err := fmt.Fprintln(w, "arx demo create"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "lead: %s (id=%d)\n", result.LeadName, result.LeadID); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "template: %s\n", result.Template); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "slug: %s\n", result.Slug); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "demo_url: %s\n", result.DemoURL); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "watermarked: %t\n", result.Watermarked); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "status: %s\n", result.Status)
	return err
}
