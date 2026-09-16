package cli

import (
	"context"
	"time"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/agent"
)

var (
	agentSource   string
	agentInterval time.Duration
)

var agentCmd = &cobra.Command{
	Use:   "agent",
	Short: "Run Anthesis in agent mode (pull)",
	Long: `Starts the Anthesis agent which periodically fetches a playbook from a source
and applies it to the local system. This is useful for "pull-based" configuration management.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAgent(cmd.Context())
	},
}

func init() {
	rootCmd.AddCommand(agentCmd)
	agentCmd.Flags().StringVar(&agentSource, "source", "", "Source URL or file path for the playbook (required)")
	agentCmd.Flags().DurationVar(&agentInterval, "interval", 5*time.Minute, "Polling interval")
	_ = agentCmd.MarkFlagRequired("source")
}

func runAgent(ctx context.Context) error {
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()

	// Non-interactive: the agent runs unattended (service/daemon) and must never prompt
	executor := appContainer.CreateExecutor(false)

	log.Info("Initializing Agent Mode")

	a := agent.New(agentSource, agentInterval, invMgr, executor, log)
	return a.Start(ctx)
}
