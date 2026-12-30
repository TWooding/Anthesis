package cli

import (
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/config"
	"github.com/twooding/anthesis/internal/web"
)

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Start the web UI server",
	Long:  `Start the web server for management and monitoring of Anthesis.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runWeb(cmd)
	},
}

var webHost string
var webPort string
var dbPath string

func init() {
	rootCmd.AddCommand(webCmd)

	// Host (flag > ANTHESIS_WEB_HOST env var > 127.0.0.1)
	webCmd.Flags().StringVar(&webHost, "host", "127.0.0.1", "address to bind the web server to (default: ANTHESIS_WEB_HOST or 127.0.0.1)")
	// Port (flag > ANTHESIS_WEB_PORT env var > 8080)
	webCmd.Flags().StringVarP(&webPort, "port", "p", "8080", "port to run the web server on (default: ANTHESIS_WEB_PORT or 8080)")
	// Database path (empty = ANTHESIS_DB env var or ~/.anthesis/anthesis.db)
	webCmd.Flags().StringVarP(&dbPath, "db", "d", "", "path to the SQLite database file (default: ~/.anthesis/anthesis.db)")
}

// resolveWebHost returns the web server bind address by precedence: an
// explicitly set --host flag, the ANTHESIS_WEB_HOST env var, then the flag's
// default value.
func resolveWebHost(flagValue string, flagSet bool) string {
	if !flagSet {
		if v := os.Getenv("ANTHESIS_WEB_HOST"); v != "" {
			return v
		}
	}
	return flagValue
}

// resolveWebPort returns the web server port by precedence: an explicitly set
// --port flag, the ANTHESIS_WEB_PORT env var, then the flag's default value.
func resolveWebPort(flagValue string, flagSet bool) string {
	if !flagSet {
		if v := os.Getenv("ANTHESIS_WEB_PORT"); v != "" {
			return v
		}
	}
	return flagValue
}

func runWeb(cmd *cobra.Command) error {
	ctx := cmd.Context()
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()
	cfg := appContainer.Config()

	// Create non-interactive executor for web
	exec, err := appContainer.CreateExecutor(false)
	if err != nil {
		return err
	}
	// Resolve the database path by precedence: --db flag, ANTHESIS_DB env var,
	// then the standard location (~/.anthesis/anthesis.db).
	if dbPath == "" {
		if v := os.Getenv("ANTHESIS_DB"); v != "" {
			dbPath = v
		} else {
			p, err := config.DefaultDBPath()
			if err != nil {
				return fmt.Errorf("failed to determine default database path: %w", err)
			}
			dbPath = p
		}
	}
	host := resolveWebHost(webHost, cmd.Flags().Changed("host"))
	port := resolveWebPort(webPort, cmd.Flags().Changed("port"))

	server, err := web.NewServer(log, host, port, dbPath, invMgr, exec, cfg)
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
