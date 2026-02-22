package cli

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/web"
)

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Start the web UI server",
	Long:  `Start the web server for management and monitoring of Anthesis.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runWeb(cmd.Context())
	},
}

var webPort string
var dbPath string

func init() {
	rootCmd.AddCommand(webCmd)

	webCmd.Flags().StringVarP(&webPort, "port", "p", "8080", "port to run the web server on")
	// Database path
	webCmd.Flags().StringVarP(&dbPath, "db", "d", "anthesis.db", "path to the SQLite database file.")
}

func runWeb(ctx context.Context) error {
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()
	cfg := appContainer.Config()

	// Create non-interactive executor for web
	exec := appContainer.CreateExecutor(false)

	log.Info("Starting Anthesis Web UI", "port", webPort, "db", dbPath)

	server := web.NewServer(log, webPort, dbPath, invMgr, exec, cfg)

	// Start server in a goroutine
	go func() {
		if err := server.Start(); err != nil {
			log.Error("Failed to start web server", "error", err)
		}
	}()

	// Wait for context cancellation
	<-ctx.Done()
	log.Info("Shutting down web server")

	if err := server.Stop(); err != nil {
		log.Error("Error stopping web server", "error", err)
	}

	return nil
}
