package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	// "github.com/twooding/anthesis/internal/playbook" // Removed unused import
)

var planCmd = &cobra.Command{
	Use:   "plan [playbook]",
	Short: "Generate an execution plan for a playbook",
	Long: `Plan generates an execution plan for a playbook without applying changes.
It connects to target hosts to determine the current state and calculates
the changes required to reach the desired state defined in the playbook.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPlan(cmd.Context(), args[0])
	},
}

func init() {
	rootCmd.AddCommand(planCmd)
}

func runPlan(ctx context.Context, playbookPath string) error {
	log := appContainer.Logger()
	executor := appContainer.Executor()

	log.Info("Loading playbook for planning", "path", playbookPath)

	// Load playbook with context
	pb, err := loadPlaybookWithContext(playbookPath)
	if err != nil {
		log.Error("Failed to load playbook", "error", err)
		return err
	}

	log.Info("Playbook loaded", "name", pb.Metadata.Name)

	// Generate plan
	plan, err := executor.Plan(ctx, pb)
	if err != nil {
		log.Error("Failed to generate plan", "error", err)
		return err
	}

	// Output plan to stdout strictly
	fmt.Println(plan.String())

	return nil
}
