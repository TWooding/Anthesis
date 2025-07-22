package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/twooding/anthesis/internal/cli"
	"github.com/twooding/anthesis/internal/logger"
)

func main() {
	// Initialize logger
	log := logger.New()

	// Create cancellable context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle interrupt signals
	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		<-sigChan
		log.Info("Received interrupt signal, shutting down gracefully...")
		cancel()
	}()

	// Execute CLI
	if err := cli.Execute(ctx); err != nil {
		log.WithError(err).Fatal("Application failed")
		os.Exit(1)
	}
}
