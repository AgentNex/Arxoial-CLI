package main

import (
	"context"

	"github.com/spf13/cobra"
)

// NewRootCmd builds a fresh arx command tree. Each call returns an independent
// tree so tests never inherit Cobra flag state from a previous execution.
func NewRootCmd(app *App) *cobra.Command {
	if app == nil {
		app = NewApp()
	}
	app.ensureDefaults()

	root := &cobra.Command{
		Use:           "arx",
		Short:         "Zero-cost lead hunting, site audits, instant demos, and async UPI pitches",
		Long:          "arxoial (arx) is a Termux-native CLI for finding Indian prospects, auditing their web presence, generating instant demos, and closing with async UPI pitches.",
		Version:       currentVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	root.PersistentFlags().BoolVar(&app.JSON, "json", false, "emit deterministic JSON to stdout")

	root.AddCommand(newInitCmd(app))
	root.AddCommand(newStatusCmd(app))
	root.AddCommand(newAICmd(app))
	root.AddCommand(newHuntCmd(app))
	root.AddCommand(newAuditCmd(app))
	root.AddCommand(newDemoCmd(app))
	root.AddCommand(newPitchCmd(app))
	root.AddCommand(newLeadCmd(app))
	return root
}

// Execute runs the CLI with the supplied arguments.
func Execute(ctx context.Context, app *App, args []string) error {
	root := NewRootCmd(app)
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}
