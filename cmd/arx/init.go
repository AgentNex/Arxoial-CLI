package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type envCheck struct {
	Name        string `json:"name"`
	Required    bool   `json:"required"`
	Set         bool   `json:"set"`
	Configured  bool   `json:"configured"`
	Description string `json:"description"`
}

type toolCheck struct {
	Found bool   `json:"found"`
	Path  string `json:"path"`
}

type initResult struct {
	ConfigDir           string     `json:"config_dir"`
	ConfigFile          string     `json:"config_file"`
	ConfigCreated       bool       `json:"config_created"`
	DatabasePath        string     `json:"database_path"`
	DatabaseInitialized bool       `json:"database_initialized"`
	Environment         []envCheck `json:"environment"`
	Wrangler            toolCheck  `json:"wrangler"`
	Ready               bool       `json:"ready"`
	Warnings            []string   `json:"warnings"`
}

func newInitCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize ~/.arxoial, the SQLite database, and sample config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runInit(cmd.Context(), app)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderInit(cmd.OutOrStdout(), result)
		},
	}
}

func runInit(ctx context.Context, app *App) (initResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := resolvePaths(app)
	if err != nil {
		return initResult{}, err
	}

	created, err := config.EnsureSampleConfig(paths.configPath)
	if err != nil {
		return initResult{}, err
	}

	cfg, err := loadConfig(app, paths)
	if err != nil {
		return initResult{}, err
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return initResult{}, fmt.Errorf("initializing database: %w", err)
	}
	if err := st.Close(); err != nil {
		return initResult{}, fmt.Errorf("closing database: %w", err)
	}

	checks := make([]envCheck, 0, len(config.EnvSpecs()))
	warnings := make([]string, 0)
	for _, spec := range config.EnvSpecs() {
		_, set := cfg.LookupEnv(spec.Name)
		configured := cfg.Configured(spec.Name)
		checks = append(checks, envCheck{
			Name:        spec.Name,
			Required:    spec.Required,
			Set:         set,
			Configured:  configured,
			Description: spec.Description,
		})
		if spec.Required && !configured {
			warnings = append(warnings, fmt.Sprintf("missing required setting %s (%s)", spec.Name, spec.Description))
		}
	}

	wranglerPath, lookErr := app.LookupPath("wrangler")
	wrangler := toolCheck{Found: lookErr == nil && strings.TrimSpace(wranglerPath) != ""}
	if wrangler.Found {
		wrangler.Path = wranglerPath
	} else {
		warnings = append(warnings, "wrangler was not found in PATH; install it before deploying the Phase 5 demo Worker")
	}

	return initResult{
		ConfigDir:           paths.configDir,
		ConfigFile:          paths.configPath,
		ConfigCreated:       created,
		DatabasePath:        cfg.DBPath,
		DatabaseInitialized: true,
		Environment:         checks,
		Wrangler:            wrangler,
		Ready:               len(warnings) == 0,
		Warnings:            warnings,
	}, nil
}

func renderInit(w io.Writer, result initResult) error {
	configState := "existing"
	if result.ConfigCreated {
		configState = "created"
	}
	if _, err := fmt.Fprintln(w, "arxoial initialized"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  config dir : %s\n", result.ConfigDir); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  config     : %s (%s)\n", result.ConfigFile, configState); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  database   : %s (ready)\n", result.DatabasePath); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Environment:"); err != nil {
		return err
	}
	for _, check := range result.Environment {
		state := "missing"
		if check.Configured {
			state = "ok"
		}
		requirement := "optional"
		if check.Required {
			requirement = "required"
		}
		if _, err := fmt.Fprintf(w, "  [%-7s] %-28s %s\n", state, check.Name, requirement); err != nil {
			return err
		}
	}
	if result.Wrangler.Found {
		if _, err := fmt.Fprintf(w, "Wrangler: found (%s)\n", result.Wrangler.Path); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(w, "Wrangler: not found in PATH"); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "Ready: %t\n", result.Ready); err != nil {
		return err
	}
	if len(result.Warnings) > 0 {
		if _, err := fmt.Fprintln(w, "Warnings:"); err != nil {
			return err
		}
		for _, warning := range result.Warnings {
			if _, err := fmt.Fprintf(w, "  - %s\n", warning); err != nil {
				return err
			}
		}
	}
	if result.Ready {
		_, err := fmt.Fprintln(w, "Next: run `arx status`.")
		return err
	}
	_, err := fmt.Fprintln(w, "Next: fill missing settings in the config file or a local .env, then run `arx init` again.")
	return err
}
