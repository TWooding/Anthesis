package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/twooding/anthesis/internal/executor"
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
	applyCmd.Flags().StringVar(&inventoriesFile, "inventory", "", "specify inventory file to use")
}

func runApply(ctx context.Context, playbookPath string) error {
	log.Info("Loading playbook", "path", playbookPath)

	// Load playbook
	pb, err := playbook.LoadFromFile(playbookPath)
	if err != nil {
		log.Error("Failed to load playbook", "error", err)
		return err
	}

	log.Info("Playbook loaded successfully", "name", pb.Metadata.Name, "version", pb.Metadata.Version, "steps", len(pb.Steps))
	if pb.Metadata.Description != "" {
		log.Info("Description", "text", pb.Metadata.Description)
	}

	// Create executor with inventory manager
	maxParallel := viper.GetInt("max_parallel")
	if maxParallel <= 0 {
		maxParallel = 10 // default
	}

	// Get SSH config
	sshTimeout := viper.GetDuration("connection.ssh.timeout") * time.Second
	if sshTimeout <= 0 {
		sshTimeout = 30 * time.Second
	}
	sshKeepAlive := viper.GetBool("connection.ssh.keep_alive")
	keepAliveDuration := 300 * time.Second // default 5 minutes
	if !sshKeepAlive {
		keepAliveDuration = 0
	}

	exec := executor.NewWithConfig(log, multiInventoryMgr, maxParallel, sshTimeout, keepAliveDuration)

	if planOnly {
		// Generate and display plan
		plan, err := exec.Plan(ctx, pb)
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
	result, err := exec.Apply(ctx, pb)
	if err != nil {
		log.Error("Playbook execution failed", "error", err, "changed", result.Changed, "failed", result.Failed)
		return err
	}
	log.Info("Playbook applied successfully", "changed", result.Changed, "failed", result.Failed, "duration", result.Duration)

	return nil

}
