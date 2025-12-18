package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

var (
	cfgFile           string
	verbose           bool
	inventoriesFile   string
	log               logger.Logger
	multiInventoryMgr *inventory.MultiInventoryManager
	versionFlag       bool
)

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "anthesis",
	Short: "Next-generation infrastructure automation tool",
	Long: `Anthesis is a modern infrastructure automation tool built with Go,
designed to improve upon traditional configuration management approaches
with better performance, developer experience, and cloud-native architecture.`,
	Run: func(cmd *cobra.Command, args []string) {
		if versionFlag {
			fmt.Println("Anthesis v1.0.0 -- next-generation infrastructure automation")
			return
		}
		cmd.Usage()
	},
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Get log level from config, default to info
		logLevel := viper.GetString("log_level")
		if logLevel == "" {
			logLevel = "info"
		}

		// Override with verbose flag if set
		if verbose {
			logLevel = "debug"
		}

		// Initialize logger
		log = logger.NewWithLevel(logLevel)

		// Initialize inventory manager
		multiInventoryMgr = inventory.NewMultiInventoryManager(log)

		// Load inventories if file is specified
		if inventoriesFile != "" {
			if err := multiInventoryMgr.LoadInventoriesFromFile(inventoriesFile); err != nil {
				log.Warn("Failed to load inventories file", "file", inventoriesFile, "error", err)
			} else {
				inventoryNames := multiInventoryMgr.ListInventories()
				log.Debug("Loaded inventories", "count", len(inventoryNames), "inventories", inventoryNames)
			}
		}
	},
}

// Execute adds all child commands to the root command and sets flags appropriately.
func Execute(ctx context.Context) error {
	return rootCmd.ExecuteContext(ctx)
}

func init() {
	cobra.OnInitialize(initConfig)

	// Global flags
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.anthesis.yaml)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")
	rootCmd.PersistentFlags().StringVar(&inventoriesFile, "inventories", "", "inventories file containing multiple inventory configurations")

	// Version flag
	rootCmd.Flags().BoolVarP(&versionFlag, "version", "V", false, "Print version information")

	// Bind flags to viper
	viper.BindPFlag("verbose", rootCmd.PersistentFlags().Lookup("verbose"))
	viper.BindPFlag("inventories", rootCmd.PersistentFlags().Lookup("inventories"))
}

// initConfig reads in config file and ENV variables if set
func initConfig() {
	if cfgFile != "" {
		// Use config file from the flag
		viper.SetConfigFile(cfgFile)
	} else {
		// Search config in home directory with name ".anthesis" (without extension)
		viper.AddConfigPath("$HOME")
		viper.AddConfigPath(".")
		viper.SetConfigType("yaml")
		viper.SetConfigName(".anthesis")
	}

	viper.AutomaticEnv() // read in environment variables that match

	// If a config file is found, read it in
	if err := viper.ReadInConfig(); err == nil {
		fmt.Println("Using config file:", viper.ConfigFileUsed())
	}
}
