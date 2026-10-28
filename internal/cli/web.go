package cli

import (
	"context"
	"errors"
	"net/http"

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
	exec, err := appContainer.CreateExecutor(false)
	if err != nil {
		return err
	}

	log.Info("Starting Anthesis Web UI", "port", webPort, "db", dbPath)

	server, err := web.NewServer(log, webPort, dbPath, invMgr, exec, cfg)
	if err != nil {
		return err
	}

	// Run the server, propagating a startup failure, and shut down when the
	// command context is cancelled.
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Start()
	}()

	select {
	case err := <-serverErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Info("Shutting down web server")
		if err := server.Stop(); err != nil {
			log.Error("Error stopping web server", "error", err)
		}
		return nil
	}
}
