package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/container"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/version"
)

// CLI flags
var (
	cfgFile         string
	verbose         bool
	inventoriesFile string
	versionFlag     bool
)

// Global container instance
var appContainer *container.Container

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "anthesis",
	Short: "Next-generation infrastructure automation tool",
	Long: `Anthesis is a modern infrastructure automation tool built with Go,
designed to improve upon traditional configuration management approaches
with better performance, developer experience, and reliability.`,
	// Errors are logged once by main after Execute returns.
	SilenceErrors: true,
	Run: func(cmd *cobra.Command, args []string) {
		if versionFlag {
			fmt.Printf("Anthesis %s -- next-generation infrastructure automation\n", version.Get())
			return
		}
		_ = cmd.Usage()
	},
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// Past flag/argument validation, runtime errors should not dump usage.
		cmd.Root().SilenceUsage = true

		// --version only prints version information: skip the full container
		// initialization (config load/validation, inventory loading, module
		// registration) and any config-file side effects it may cause.
		if versionFlag {
			return nil
		}

		// Initialize the container with configuration
		appContainer = container.New()
		if err := appContainer.Initialize(cfgFile, verbose, inventoriesFile); err != nil {
			return diagnostic.SystemError("failed to initialize application", err)
		}

		// Use the logger from the container
		log := appContainer.Logger()

		// Log config file if used
		if cfgUsed := appContainer.Config().ConfigFileUsed(); cfgUsed != "" {
			log.Info("Using config file", "path", cfgUsed)
		}

		return nil
	},
}

// Execute adds all child commands to the root command and sets flags appropriately.
func Execute(ctx context.Context) error {
	return rootCmd.ExecuteContext(ctx)
}

func init() {
	// Global flags
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is ~/.anthesis/anthesis.yaml)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")
	rootCmd.PersistentFlags().StringVarP(&inventoriesFile, "inventories", "i", "", "inventories file containing multiple inventory configurations")

	// Version flag
	rootCmd.Flags().BoolVarP(&versionFlag, "version", "V", false, "Print version information")
}
