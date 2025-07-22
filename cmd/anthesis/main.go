package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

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
			log.WithError(err).Error("Application failed")
			os.Exit(1)
		}
	case sig := <-interruptChan:
		// Handle interrupt
		log.Info(fmt.Sprintf("Received %s signal, initiating graceful shutdown...", sig.String()))

		// Cancel context to signal shutdown
		cancel()

		// Give pending operations up to 5 seconds to complete
		select {
		case <-execDone:
			log.Info("Graceful shutdown completed")
		case <-time.After(5 * time.Second):
			log.Info("Graceful shutdown timed out, forcing exit")
		}

		// Exit with special code for interrupt
		os.Exit(130)
	}
}
