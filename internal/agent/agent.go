package agent

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/playbook"
)

// maxAgentSourceBytes caps remote playbook/inventory bundle downloads (10 MiB).
const maxAgentSourceBytes = 10 << 20

// httpClient bounds a single fetch so an unresponsive source cannot stall the agent loop.
var httpClient = &http.Client{Timeout: 30 * time.Second}
// Agent runs Anthesis in pull mode
type Agent struct {
	source   string
	isLocal  bool
	interval time.Duration
	invMgr   *inventory.MultiInventoryManager
	executor *executor.Executor
	logger   logger.Logger
}

// New creates a new Agent
func New(source string, interval time.Duration, invMgr *inventory.MultiInventoryManager, executor *executor.Executor, logger logger.Logger) *Agent {
	_, statErr := os.Stat(source)
	return &Agent{
		source:   source,
		isLocal:  statErr == nil,
		interval: interval,
		invMgr:   invMgr,
		executor: executor,
		logger:   logger,
	}
}

// Start starts the agent loop
func (a *Agent) Start(ctx context.Context) error {
	if a.interval <= 0 {
		return fmt.Errorf("agent interval must be positive, got %v", a.interval)
	}

	a.logger.Info("Starting Anthesis Agent", "source", a.source, "interval", a.interval)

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
	a.logger.Debug("Checking for updates", "source", a.source)

	data, err := a.fetchSource(ctx)
	if err != nil {
		return err
	}

	// Load Inventory documents bundled in the source so the source controls targeting too
	if err := a.invMgr.LoadInventoriesFromBytes(data, a.source); err != nil {
		if diag, ok := diagnostic.As(err); ok {
			a.logger.ErrorDiagnostic(diag)
		}
		return diagnostic.SystemError("failed to load inventories from source", err)
	}

	var pb *playbook.Playbook
	if a.isLocal {
		// Load via the file path so relative import_macros resolve against the source location
		pb, err = playbook.LoadFromFile(a.source)
	} else {
		pb, err = playbook.LoadFromBytes(data)
	}
	if err != nil {
		if diag, ok := diagnostic.As(err); ok {
			a.logger.ErrorDiagnostic(diag)
		}
		return diagnostic.SystemError("failed to load playbook", err)
	}

	plan, err := a.executor.Plan(ctx, pb)
	if err != nil {
		return diagnostic.SystemError("failed to plan", err)
	}

	hasChanges := false
	for _, mod := range plan.Modules {
		for hostID, hostPlan := range mod.HostPlans {
			if hostPlan.Error != nil {
				return diagnostic.SystemError(
					fmt.Sprintf("plan failed for host %s on step %s", hostID, mod.Name),
					hostPlan.Error,
				)
			}
			if hostPlan.WillChange {
				hasChanges = true
			}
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
	if !result.Success || result.Failed > 0 {
		return diagnostic.SystemError(
			fmt.Sprintf("apply failed on %d host(s) (ok=%d, changed=%d, failed=%d)", result.Failed, result.OK, result.Changed, result.Failed),
			nil,
		)
	}

	a.logger.Info("Apply completed", "changed", result.Changed, "failed", result.Failed)
	return nil
}

func isLoopbackHost(host string) bool {
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (a *Agent) fetchSource(ctx context.Context) ([]byte, error) {
	if a.isLocal {
		return os.ReadFile(a.source)
	}

	parsedURL, err := url.Parse(a.source)
	if err != nil {
		return nil, diagnostic.SystemError("invalid source URL", err)
	}
	scheme := strings.ToLower(parsedURL.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopbackHost(parsedURL.Host)) {
		return nil, diagnostic.SystemError(
			fmt.Sprintf("refusing insecure remote HTTP source %q: use https:// (plain http:// is only allowed for loopback hosts)", a.source),
			nil,
		)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.source, nil)
	if err != nil {
		return nil, diagnostic.SystemError("failed to create source request", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, diagnostic.SystemError("failed to fetch source", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, diagnostic.SystemError(fmt.Sprintf("bad status fetching source: %s", resp.Status), nil)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAgentSourceBytes+1))
	if err != nil {
		return nil, diagnostic.SystemError("failed to read source body", err)
	}
	if int64(len(data)) > maxAgentSourceBytes {
		return nil, diagnostic.SystemError(
			fmt.Sprintf("remote source exceeds maximum size of %d bytes", maxAgentSourceBytes),
			nil,
		)
	}
	return data, nil
}
