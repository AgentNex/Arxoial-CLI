package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/arxoial/arxoial/internal/store"
	"github.com/spf13/cobra"
)

type leadUpdateRequest struct {
	LeadID int64
	Status string
}

type leadUpdateResult struct {
	LeadID         int64  `json:"lead_id"`
	LeadName       string `json:"lead_name"`
	PreviousStatus string `json:"previous_status"`
	Status         string `json:"status"`
}

func newLeadCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lead",
		Short: "Manage individual leads",
	}
	cmd.AddCommand(newLeadUpdateCmd(app))
	return cmd
}

func newLeadUpdateCmd(app *App) *cobra.Command {
	var req leadUpdateRequest
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update a lead's pipeline status (UPI_LOCK, CLOSED, or SKIPPED)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := runLeadUpdate(cmd.Context(), app, req)
			if err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return renderLeadUpdate(cmd.OutOrStdout(), result)
		},
	}
	flags := cmd.Flags()
	flags.Int64Var(&req.LeadID, "lead-id", 0, "lead id to update")
	flags.StringVar(&req.Status, "status", "", "new status: UPI_LOCK|CLOSED|SKIPPED")
	return cmd
}

func runLeadUpdate(ctx context.Context, app *App, req leadUpdateRequest) (leadUpdateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.LeadID <= 0 {
		return leadUpdateResult{}, fmt.Errorf("lead-id must be positive, got %d", req.LeadID)
	}
	status, err := parseManualLeadStatus(req.Status)
	if err != nil {
		return leadUpdateResult{}, err
	}

	paths, err := resolvePaths(app)
	if err != nil {
		return leadUpdateResult{}, err
	}
	cfg, err := loadConfig(app, paths)
	if err != nil {
		return leadUpdateResult{}, err
	}
	if cfg.DBPath != ":memory:" {
		if _, err := os.Stat(cfg.DBPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return leadUpdateResult{}, fmt.Errorf("database not initialized at %s; run `arx init`", cfg.DBPath)
			}
			return leadUpdateResult{}, fmt.Errorf("checking database %s: %w", cfg.DBPath, err)
		}
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return leadUpdateResult{}, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = st.Close() }()

	lead, found, err := st.GetLead(ctx, req.LeadID)
	if err != nil {
		return leadUpdateResult{}, err
	}
	if !found {
		return leadUpdateResult{}, fmt.Errorf("lead %d not found", req.LeadID)
	}
	previous := lead.Status
	if err := st.UpdateLeadStatus(ctx, lead.ID, status); err != nil {
		return leadUpdateResult{}, err
	}
	return leadUpdateResult{
		LeadID:         lead.ID,
		LeadName:       lead.Name,
		PreviousStatus: string(previous),
		Status:         string(status),
	}, nil
}

func parseManualLeadStatus(raw string) (store.Status, error) {
	status := store.Status(raw)
	switch status {
	case store.StatusUPILock, store.StatusClosed, store.StatusSkipped:
		return status, nil
	default:
		return "", fmt.Errorf("status must be UPI_LOCK, CLOSED, or SKIPPED, got %q", raw)
	}
}

func renderLeadUpdate(w io.Writer, result leadUpdateResult) error {
	if _, err := fmt.Fprintln(w, "arx lead update"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "lead: %s (id=%d)\n", result.LeadName, result.LeadID); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "status: %s -> %s\n", result.PreviousStatus, result.Status)
	return err
}
