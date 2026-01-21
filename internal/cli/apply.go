package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/playbook"
)

var applyCmd = &cobra.Command{
	Use:   "apply [playbook]",
	Short: "Apply a playbook to target infrastructure",
	Long: `Apply executes the specified playbook against the target infrastructure.
It will show a plan of what changes will be made before applying them.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runApply(cmd.Context(), args[0])
	},
}

var planOnly bool

func init() {
	rootCmd.AddCommand(applyCmd)
	applyCmd.Flags().BoolVar(&planOnly, "plan", false, "show execution plan without applying changes")
}

func runApply(ctx context.Context, playbookPath string) error {
	log := appContainer.Logger()
	executor := appContainer.Executor()

	log.Info("Loading playbook", "path", playbookPath)

	// Load playbook
	pb, err := playbook.LoadFromFile(playbookPath)
	if err != nil {
		// Check if it's a diagnostic error
		if diag, ok := err.(*diagnostic.Diagnostic); ok {
			log.ErrorDiagnostic(diag)
			return err
		}
		log.Error("Failed to load playbook", "error", err)
		return err
	}

	log.Info("Playbook loaded successfully", "name", pb.Metadata.Name, "version", pb.Metadata.Version, "steps", len(pb.Steps))
	if pb.Metadata.Description != "" {
		log.Info("Description", "text", pb.Metadata.Description)
	}

	// Load any inventories from the same file
	invMgr := appContainer.InventoryManager()
	if err := invMgr.LoadInventoriesFromFile(playbookPath); err != nil {
		log.Warn("Failed to load inventories from playbook file", "error", err)
		// Continue anyway, as inventories might be loaded from config
	}

	if planOnly {
		// Generate and display plan
		plan, err := executor.Plan(ctx, pb)
		if err != nil {
			log.Error("Failed to generate plan", "error", err)
			return err
		}
		// Log each line of the plan
		for _, line := range strings.Split(plan.String(), "\n") {
			if line == "" {
				continue
			}
			log.Info(line)
		}
		return nil
	}

	// Execute playbook
	result, err := executor.Apply(ctx, pb)
	if err != nil {
		log.Error("Playbook execution failed", "error", err, "changed", result.Changed, "failed", result.Failed)
		return err
	}
	log.Info("Playbook applied successfully", "ok", result.OK, "changed", result.Changed, "failed", result.Failed, "duration", result.Duration)

	return nil
}
