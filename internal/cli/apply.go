package cli

import (
	"context"
	"fmt"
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
	log.Info(fmt.Sprintf("Loading playbook: %s", playbookPath))

	// Load playbook
	pb, err := playbook.LoadFromFile(playbookPath)
	if err != nil {
		log.Error(fmt.Sprintf("Failed to load playbook. %v", err))
		return err
	}

	log.Info("Playbook loaded successfully")
	log.Info("----------------------------")
	log.Info(fmt.Sprintf("Name:    %s", pb.Metadata.Name))
	log.Info(fmt.Sprintf("Version: %s", pb.Metadata.Version))
	log.Info(fmt.Sprintf("Modules: %d", len(pb.Steps)))
	if pb.Metadata.Description != "" {
		log.Info(fmt.Sprintf("Desc:    %s", pb.Metadata.Description))
	}
	log.Info("----------------------------")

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
			log.Error(fmt.Sprintf("Failed to generate plan: %v", err))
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
		log.Error(fmt.Sprintf("Playbook execution failed: %v - Changed: %d, Failed: %d", err, result.Changed, result.Failed))
		return err
	} else {
		log.Info(fmt.Sprintf("Playbook applied successfully - Changed: %d, Failed: %d", result.Changed, result.Failed))
		log.Info(fmt.Sprintf("Duration: %s", result.Duration))
	}

	return nil

}
