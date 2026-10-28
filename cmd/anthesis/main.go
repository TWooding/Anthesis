package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/twooding/anthesis/internal/cli"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/ssh"
)

func main() {
	// Initialize logger
	log := logger.New()

	// Create cancellable context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle interrupt signals
	interruptChan := make(chan os.Signal, 1)
	signal.Notify(interruptChan, syscall.SIGINT, syscall.SIGTERM)

	// Create execution channel
	execDone := make(chan struct{})

	// Start CLI execution in a goroutine
	var err error
	go func() {
		defer close(execDone)
		err = cli.Execute(ctx)
	}()

	// Wait for completion or interruption
	select {
	case <-execDone:
		// Normal completion
		if err != nil {
			log.Error("Application failed", "error", err)
			os.Exit(1)
		}
	case sig := <-interruptChan:
		// Handle interrupt
		log.Debug("Received signal, initiating graceful shutdown", "signal", sig.String())

		// Cancel context to signal shutdown
		cancel()

		// Give pending operations up to 10 seconds to complete
		select {
		case <-execDone:
			log.Info("Graceful shutdown completed")
		case <-time.After(10 * time.Second):
			log.Info("Graceful shutdown timed out")
		}

		// Close all SSH connections pooled by every live manager before
		// exiting. Best effort: bounded by a short deadline so a hung
		// connection cannot block process shutdown.
		closeDone := make(chan struct{})
		go func() {
			defer close(closeDone)
			if closeErr := ssh.CloseAllRegistered(); closeErr != nil {
				log.Error("Failed to close SSH connections during shutdown", "error", closeErr)
			}
		}()
		select {
		case <-closeDone:
		case <-time.After(5 * time.Second):
			log.Info("Timed out closing SSH connections during shutdown")
		}

		// Exit with special code for interrupt
		os.Exit(130)
	}
}
