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
	planCmd.Flags().BoolVar(&becomeFlag, "become", false, "escalate privilege by default for steps without an explicit 'as' declaration")
	planCmd.Flags().StringVar(&becomeUser, "become-user", "", "default target user for steps without an explicit 'as' declaration (requires sudo rights)")
}

func runPlan(ctx context.Context, playbookPath string) error {
	log := appContainer.Logger()
	executor := appContainer.Executor()
	executor.SetDefaultEscalation(becomeUser, becomeFlag)

	log.Info("Loading playbook for planning", "path", playbookPath)

	// Load playbook with context
	pb, err := loadPlaybook(playbookPath, log)
	if err != nil {
		return err
	}

	log.Info("Playbook loaded", "name", pb.Metadata.Name)

	// Generate plan
	plan, err := executor.Plan(ctx, pb)
	if err != nil {
		log.Error("Failed to generate plan", "error", err)
		return err
	}

	var planFailures int
	var firstPlanErr error
	for _, mod := range plan.Modules {
		for hostID, hp := range mod.HostPlans {
			if hp.Error != nil {
				planFailures++
				if firstPlanErr == nil {
					firstPlanErr = fmt.Errorf("step '%s' on host '%s': %w", mod.Name, hostID, hp.Error)
				}
			}
		}
	}
	if planFailures > 0 {
		return fmt.Errorf("execution plan failed with %d host error(s): %w", planFailures, firstPlanErr)
	}

	// Only emit the plan to stdout once planning has fully succeeded.
	fmt.Println(plan.Render(verbose))

	return nil
}
