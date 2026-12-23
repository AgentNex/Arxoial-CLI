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

	"github.com/arxoial/arxoial/internal/hunter"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type huntRequest struct {
	Arena     int
	City      string
	Niche     string
	Limit     int
	LimitSet  bool
	Source    string
	ExportMap string
}

type huntResult struct {
	Arena            int          `json:"arena"`
	Source           string       `json:"source"`
	City             string       `json:"city"`
	Niche            string       `json:"niche"`
	Limit            int          `json:"limit"`
	Count            int          `json:"count"`
	Deduplicated     int          `json:"deduplicated"`
	CreditsUsed      int          `json:"credits_used"`
	CreditsRemaining int          `json:"credits_remaining,omitempty"`
	CreditCap        int          `json:"credit_cap,omitempty"`
	BBox             *[4]float64  `json:"bbox,omitempty"`
	MapFile          string       `json:"map_file,omitempty"`
	Leads            []store.Lead `json:"leads"`
}

func newHuntCmd(app *App) *cobra.Command {
	var req huntRequest
	cmd := &cobra.Command{
		Use:   "hunt",
		Short: "Hunt Indian leads with MapTiler+Overpass (geo) or Context.dev Search (web)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			req.LimitSet = cmd.Flags().Changed("limit")
			result, err := runHunt(cmd.Context(), app, req)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderHunt(cmd.OutOrStdout(), result)
		},
	}

	flags := cmd.Flags()
	flags.IntVar(&req.Arena, "arena", 0, "target arena (1|2|3|4)")
	flags.StringVar(&req.City, "city", "", `city or neighbourhood query (e.g. "Assagao, Goa")`)
	flags.StringVar(&req.Niche, "niche", "", `lead niche (e.g. "tattoo", "D2C bakery")`)
	flags.IntVar(&req.Limit, "limit", 0, "maximum number of leads to save (default 25, max 100 for web)")
	flags.StringVar(&req.Source, "source", "", "lead source: geo or web (default: geo for arenas 1-2, web for arenas 3-4)")
	flags.StringVar(&req.ExportMap, "export-map", "", "write a standalone MapLibre GL JS HTML map to this file")
	return cmd
}

func runHunt(ctx context.Context, app *App, req huntRequest) (huntResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if req.Arena == 0 {
		return huntResult{}, errors.New("arena is required (1|2|3|4)")
	}
	if req.Arena < 1 || req.Arena > 4 {
		return huntResult{}, fmt.Errorf("arena must be between 1 and 4, got %d", req.Arena)
	}
	city := strings.TrimSpace(req.City)
	if city == "" {
		return huntResult{}, errors.New("city is required")
	}
	niche := strings.TrimSpace(req.Niche)
	if niche == "" {
		return huntResult{}, errors.New("niche is required")
	}
	limit := req.Limit
	if req.LimitSet && limit <= 0 {
		return huntResult{}, fmt.Errorf("limit must be greater than 0, got %d", limit)
	}
	if limit == 0 {
		limit = hunter.DefaultLimit
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		if req.Arena <= 2 {
			source = "geo"
		} else {
			source = "web"
		}
	}
	if source != "geo" && source != "web" {
		return huntResult{}, fmt.Errorf(`source must be "geo" or "web", got %q`, req.Source)
	}
	if source == "web" && limit > hunter.MaxWebLimit {
		return huntResult{}, fmt.Errorf("limit must be between 1 and %d for web hunts, got %d", hunter.MaxWebLimit, limit)
	}
	exportMap := strings.TrimSpace(req.ExportMap)

	paths, err := resolvePaths(app)
	if err != nil {
		return huntResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return huntResult{}, err
	}

	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return huntResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return huntResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return huntResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	var result hunter.Result
	switch source {
	case "geo":
		if strings.TrimSpace(cfg.MapTiler.APIKey) == "" {
			return huntResult{}, errors.New("MAPTILER_API_KEY is required for geo hunts; set it in .env or ~/.arxoial/config.yaml")
		}
		overpassURL := app.OverpassURL
		if overpassURL == "" {
			if value, ok := app.LookupEnv("ARX_OVERPASS_URL"); ok {
				overpassURL = strings.TrimSpace(value)
			}
		}
		gh, err := hunter.NewGeoHunter(hunter.GeoOptions{
			APIKey:      cfg.MapTiler.APIKey,
			BaseURL:     app.MapTilerBaseURL,
			OverpassURL: overpassURL,
			Store:       st,
		})
		if err != nil {
			return huntResult{}, err
		}
		result, err = gh.Hunt(ctx, hunter.GeoRequest{
			Arena: req.Arena,
			City:  city,
			Niche: niche,
			Limit: limit,
		})
		if err != nil {
			return huntResult{}, err
		}
	case "web":
		if strings.TrimSpace(cfg.ContextDev.APIKey) == "" {
			return huntResult{}, errors.New("CONTEXT_DEV_API_KEY is required for web hunts; set it in .env or ~/.arxoial/config.yaml")
		}
		creditCap := cfg.ContextDev.MonthlyCreditCap
		wh, err := hunter.NewWebHunter(hunter.WebOptions{
			APIKey:           cfg.ContextDev.APIKey,
			BaseURL:          app.ContextDevBaseURL,
			Store:            st,
			Now:              app.Now,
			MonthlyCreditCap: &creditCap,
		})
		if err != nil {
			return huntResult{}, err
		}
		result, err = wh.Hunt(ctx, hunter.WebRequest{
			Arena: req.Arena,
			City:  city,
			Niche: niche,
			Limit: limit,
		})
		if err != nil {
			return huntResult{}, err
		}
	}

	out := huntResult{
		Arena:            result.Arena,
		Source:           result.Source,
		City:             result.City,
		Niche:            result.Niche,
		Limit:            result.Limit,
		Count:            result.Count,
		Deduplicated:     result.Deduplicated,
		CreditsUsed:      result.CreditsUsed,
		CreditsRemaining: result.CreditsRemaining,
		CreditCap:        result.CreditCap,
		Leads:            result.Leads,
	}
	if result.BBox != nil {
		arr := result.BBox.Array()
		out.BBox = &arr
	}
	if exportMap != "" {
		if err := hunter.WriteMapFile(exportMap, result.Leads, cfg.MapTiler.APIKey); err != nil {
			return huntResult{}, err
		}
		out.MapFile = exportMap
	}
	return out, nil
}

func renderHunt(w io.Writer, result huntResult) error {
	if _, err := fmt.Fprintf(w, "arx hunt (%s)\n", result.Source); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "arena: %d\n", result.Arena); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "city: %s\n", result.City); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "niche: %s\n", result.Niche); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "leads: %d\n", result.Count); err != nil {
		return err
	}
	if result.Deduplicated > 0 {
		if _, err := fmt.Fprintf(w, "deduplicated: %d\n", result.Deduplicated); err != nil {
			return err
		}
	}
	if result.Source == "web" {
		if _, err := fmt.Fprintf(w, "credits: %d used, %d remaining (cap %d)\n",
			result.CreditsUsed, result.CreditsRemaining, result.CreditCap); err != nil {
			return err
		}
	}
	if result.MapFile != "" {
		if _, err := fmt.Fprintf(w, "map: %s\n", result.MapFile); err != nil {
			return err
		}
	}
	for i, lead := range result.Leads {
		if _, err := fmt.Fprintf(w, "[%d] %s\n", i+1, lead.Name); err != nil {
			return err
		}
		if lead.Phone != "" {
			if _, err := fmt.Fprintf(w, "  phone: %s\n", lead.Phone); err != nil {
				return err
			}
		}
		if lead.Instagram != "" {
			if _, err := fmt.Fprintf(w, "  instagram: %s\n", lead.Instagram); err != nil {
				return err
			}
		}
		if lead.Email != "" {
			if _, err := fmt.Fprintf(w, "  email: %s\n", lead.Email); err != nil {
				return err
			}
		}
		if lead.Website != "" {
			if _, err := fmt.Fprintf(w, "  website: %s\n", lead.Website); err != nil {
				return err
			}
		}
		if flags := summarizePrecheckFlags(lead.PrecheckJSON); flags != "" {
			if _, err := fmt.Fprintf(w, "  precheck: %s\n", flags); err != nil {
				return err
			}
		}
	}
	return nil
}

func summarizePrecheckFlags(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var flags map[string]any
	if err := json.Unmarshal([]byte(raw), &flags); err != nil {
		return ""
	}
	keys := []string{"website_missing", "contact_priority", "has_phone", "has_instagram", "has_whatsapp"}
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value, ok := flags[key]
		if !ok {
			continue
		}
		flag, ok := value.(bool)
		if !ok {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s: %t", key, flag))
	}
	return strings.Join(parts, ", ")
}
