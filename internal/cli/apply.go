package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

var (
	becomeFlag bool
	becomeUser string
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

func init() {
	rootCmd.AddCommand(applyCmd)
	applyCmd.Flags().BoolVar(&becomeFlag, "become", false, "escalate privilege by default for steps without an explicit 'as' declaration")
	applyCmd.Flags().StringVar(&becomeUser, "become-user", "", "default target user for steps without an explicit 'as' declaration (requires sudo rights)")
}

func runApply(ctx context.Context, playbookPath string) error {
	log := appContainer.Logger()
	executor := appContainer.Executor()
	executor.SetDefaultEscalation(becomeUser, becomeFlag)

	log.Info("Loading playbook", "path", playbookPath)

	// Load playbook with context (including any bundled inventories)
	pb, err := loadPlaybook(playbookPath, log)
	if err != nil {
		return err
	}

	log.Info("Playbook loaded successfully", "name", pb.Metadata.Name, "version", pb.Metadata.Version, "steps", len(pb.Steps))
	if pb.Metadata.Description != "" {
		log.Info("Description", "text", pb.Metadata.Description)
	}

	// Execute playbook
	result, err := executor.Apply(ctx, pb)
	if err != nil {
		log.Error("Playbook execution failed", "error", err, "changed", result.Changed, "failed", result.Failed)
		return err
	}
	if !result.Success || result.Failed > 0 {
		applyErr := fmt.Errorf("playbook '%s' failed on %d host(s) (ok=%d, changed=%d, failed=%d)", pb.Metadata.Name, result.Failed, result.OK, result.Changed, result.Failed)
		log.Error("Playbook execution failed", "ok", result.OK, "changed", result.Changed, "failed", result.Failed, "duration", result.Duration)
		return applyErr
	}
	log.Info("Playbook applied successfully", "ok", result.OK, "changed", result.Changed, "failed", result.Failed, "duration", result.Duration)

	return nil
}
