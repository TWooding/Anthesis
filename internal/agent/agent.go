package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/playbook"
)

// Agent runs Anthesis in pulling mode
type Agent struct {
	sourceURL string
	interval  time.Duration
	executor  *executor.Executor
	logger    logger.Logger
}

// New creates a new Agent
func New(sourceURL string, interval time.Duration, executor *executor.Executor, logger logger.Logger) *Agent {
	return &Agent{
		sourceURL: sourceURL,
		interval:  interval,
		executor:  executor,
		logger:    logger,
	}
}

// Start starts the agent loop
func (a *Agent) Start(ctx context.Context) error {
	a.logger.Info("Starting Anthesis Agent", "source", a.sourceURL, "interval", a.interval)

	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()

	// Initial run
	if err := a.runOnce(ctx); err != nil {
		a.logger.Error("Agent run failed", "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			a.logger.Info("Agent stopping")
			return nil
		case <-ticker.C:
			if err := a.runOnce(ctx); err != nil {
				a.logger.Error("Agent run failed", "error", err)
			}
		}
	}
}

func (a *Agent) runOnce(ctx context.Context) error {
	a.logger.Debug("Checking for updates", "source", a.sourceURL)

	// Create temp file
	tmpFile, err := os.CreateTemp("", "anthesis-agent-*.yaml")
	if err != nil {
		return diagnostic.SystemError("failed to create temp file", err)
	}
	defer os.Remove(tmpFile.Name())

	// Download or copy file
	if err := a.fetchPlaybook(a.sourceURL, tmpFile); err != nil {
		return err
	}
	tmpFile.Close()

	// Load playbook
	pb, err := playbook.LoadFromFile(tmpFile.Name())
	if err != nil {
		if diag, ok := diagnostic.As(err); ok {
			a.logger.ErrorDiagnostic(diag)
		}
		return diagnostic.SystemError("failed to load playbook", err)
	}

	// Calculate Plan first (to see if changes are needed)
	// Optimization: In a real agent, we might check hashes or versions before even planning.
	// For now, we plan every time.
	plan, err := a.executor.Plan(ctx, pb)
	if err != nil {
		return diagnostic.SystemError("failed to plan", err)
	}

	hasChanges := false
	for _, mod := range plan.Modules {
		for _, hostPlan := range mod.HostPlans {
			if hostPlan.WillChange {
				hasChanges = true
				break
			}
		}
		if hasChanges {
			break
		}
	}

	if !hasChanges {
		a.logger.Info("No changes required", "playbook", pb.Metadata.Name)
		return nil
	}

	a.logger.Info("Applying changes", "playbook", pb.Metadata.Name)
	result, err := a.executor.Apply(ctx, pb)
	if err != nil {
		return diagnostic.SystemError("apply failed", err)
	}

	a.logger.Info("Apply completed", "changed", result.Changed, "failed", result.Failed)
	return nil
}

func (a *Agent) fetchPlaybook(source string, dst io.Writer) error {
	// Handle local file
	if _, err := os.Stat(source); err == nil {
		srcFile, err := os.Open(source)
		if err != nil {
			return err
		}
		defer srcFile.Close()
		_, err = io.Copy(dst, srcFile)
		return err
	}

	// Handle HTTP
	resp, err := http.Get(source)
	if err != nil {
		return diagnostic.SystemError("failed to fetch url", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return diagnostic.SystemError(fmt.Sprintf("bad status: %s", resp.Status), nil)
	}

	_, err = io.Copy(dst, resp.Body)
	return err
}
