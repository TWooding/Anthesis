package ssh

import (
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

var (
	// Global signal handler
	globalSignalHandler     *SignalHandler
	globalSignalHandlerOnce sync.Once
)

// SignalHandler manages signal handling for SSH connections
type SignalHandler struct {
	connManager *ConnectionManager
	signalChan  chan os.Signal
	done        chan struct{}
	mutex       sync.Mutex
	enabled     bool
}

// NewSignalHandler creates a new signal handler
func NewSignalHandler(cm *ConnectionManager) *SignalHandler {
	return &SignalHandler{
		connManager: cm,
		signalChan:  make(chan os.Signal, 1),
		done:        make(chan struct{}),
		enabled:     false,
	}
}

// GetGlobalSignalHandler returns the global signal handler instance
func GetGlobalSignalHandler(cm *ConnectionManager) *SignalHandler {
	globalSignalHandlerOnce.Do(func() {
		globalSignalHandler = NewSignalHandler(cm)
	})
	return globalSignalHandler
}

// Start starts the signal handler
func (sh *SignalHandler) Start() {
	sh.mutex.Lock()
	defer sh.mutex.Unlock()

	if sh.enabled {
		return
	}

	// Register for interrupt signals
	signal.Notify(sh.signalChan, os.Interrupt, syscall.SIGTERM)
	sh.enabled = true

	// Start handling signals
	go sh.handleSignals()
}

// Stop stops the signal handler
func (sh *SignalHandler) Stop() {
	sh.mutex.Lock()
	defer sh.mutex.Unlock()

	if !sh.enabled {
		return
	}

	signal.Stop(sh.signalChan)
	close(sh.done)
	sh.enabled = false
}

// handleSignals processes incoming signals
func (sh *SignalHandler) handleSignals() {
	for {
		select {
		case sig := <-sh.signalChan:
			sh.connManager.logger.Debug("Received signal, cleaning up connections", "signal", sig.String())

			// Clean up all SSH connections without waiting
			sh.connManager.logger.Info("Forcefully closing all SSH connections")
			if err := sh.connManager.CloseAll(); err != nil {
				sh.connManager.logger.Error("Error closing connections", "error", err)
			}

			// Re-raise the signal for the default Go signal handler
			sh.connManager.logger.Info("Connections closed, exiting")
			signal.Stop(sh.signalChan)

			// Exit with non-zero status code
			fmt.Fprintln(os.Stderr, "Execution interrupted. All SSH connections have been closed.")
			os.Exit(130) // Standard interrupt exit code

		case <-sh.done:
			return
		}
	}
}
