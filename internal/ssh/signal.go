package ssh

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// SignalHandler closes all SSH connections when an interrupt signal is received
type SignalHandler struct {
	connManager *ConnectionManager
	signalChan  chan os.Signal
}

// NewSignalHandler creates a new signal handler
func NewSignalHandler(cm *ConnectionManager) *SignalHandler {
	return &SignalHandler{
		connManager: cm,
		signalChan:  make(chan os.Signal, 1),
	}
}

// Start registers interrupt signals and closes connections on receipt
func (sh *SignalHandler) Start() {
	signal.Notify(sh.signalChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-sh.signalChan
		sh.connManager.logger.Info("Forcefully closing all SSH connections")
		if err := sh.connManager.CloseAll(); err != nil {
			sh.connManager.logger.Error("Error closing connections", "error", err)
		}
		fmt.Fprintln(os.Stderr, "Execution interrupted. All SSH connections have been closed.")
		os.Exit(130) // Standard interrupt exit code
	}()
}
