package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

// maxRetryInterval caps the failure backoff when it is longer than the poll
// interval.
const maxRetryInterval = 30 * time.Minute

// Options configures an Agent.
type Options struct {
	Source           Source
	Interval         time.Duration
	DriftInterval    time.Duration // 0 uses Interval
	StatePath        string
	InventoryManager *inventory.MultiInventoryManager
	Executor         *executor.Executor
	Logger           logger.Logger
	Now              func() time.Time // defaults to time.Now
}

// Agent runs Anthesis in pull mode: it watches one source revision, applies it
// when it changes, and periodically repairs drift from the last applied revision.
type Agent struct {
	source        Source
	interval      time.Duration
	driftInterval time.Duration
	statePath     string
	invMgr        *inventory.MultiInventoryManager
	executor      *executor.Executor
	logger        logger.Logger
	now           func() time.Time

	// staticInventories records startup inventories so bundled ones cannot
	// overwrite or delete them.
	staticInventories map[string]struct{}
	// bundleInventories tracks inventories loaded from the previous bundle so
	// inventories removed from a new revision are removed from the manager.
	bundleInventories []string
}

// New validates opts and creates an Agent.
func New(opts Options) (*Agent, error) {
	if opts.Source == nil {
		return nil, errors.New("agent source is required")
	}
	if opts.Interval <= 0 {
		return nil, fmt.Errorf("agent interval must be positive, got %v", opts.Interval)
	}
	if opts.DriftInterval < 0 {
		return nil, fmt.Errorf("drift interval cannot be negative, got %v", opts.DriftInterval)
	}
	if opts.StatePath == "" {
		return nil, errors.New("agent state path is required")
	}
	if opts.InventoryManager == nil {
		return nil, errors.New("inventory manager is required")
	}
	if opts.Executor == nil {
		return nil, errors.New("executor is required")
	}
	if opts.Logger == nil {
		opts.Logger = logger.New()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	drift := opts.DriftInterval
	if drift == 0 {
		drift = opts.Interval
	}
	staticInvs := make(map[string]struct{})
	for _, name := range opts.InventoryManager.ListInventories() {
		staticInvs[name] = struct{}{}
	}
	return &Agent{
		source:            opts.Source,
		interval:          opts.Interval,
		driftInterval:     drift,
		statePath:         opts.StatePath,
		invMgr:            opts.InventoryManager,
		executor:          opts.Executor,
		logger:            opts.Logger,
		now:               opts.Now,
		staticInventories: staticInvs,
	}, nil
}

// Start runs the agent loop until ctx is cancelled. The first cycle runs
// immediately; failures back off exponentially up to maxRetryInterval.
func (a *Agent) Start(ctx context.Context) error {
	a.logger.Info("Starting Anthesis Agent",
		"source", a.source.Describe(),
		"interval", a.interval,
		"drift_interval", a.driftInterval,
		"state_file", a.statePath,
	)

	failures := 0
	if st, err := loadState(a.statePath); err == nil && st.SourceID == a.source.ID() {
		failures = st.ConsecutiveFailures
	}

	delay := time.Duration(0)
	for {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				a.logger.Info("Agent stopping")
				return nil
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			a.logger.Info("Agent stopping")
			return nil
		}

		err := a.RunOnce(ctx)
		if ctx.Err() != nil {
			a.logger.Info("Agent stopping")
			return nil
		}
		if err != nil {
			failures++
			a.logger.Error("Agent run failed", "consecutive_failures", failures, "error", err)
			delay = retryDelay(a.interval, failures)
		} else {
			failures = 0
			delay = a.interval
		}
	}
}

// RunOnce performs one probe/reconcile cycle and persists the outcome.
func (a *Agent) RunOnce(ctx context.Context) error {
	now := a.now().UTC()
	st, err := loadState(a.statePath)
	if err != nil {
		a.logger.Warn("Ignoring unreadable agent state; reconciling from scratch", "state_file", a.statePath, "error", err)
		st = State{}
	}
	if st.SourceID != a.source.ID() {
		st = State{}
	}
	st.SourceID = a.source.ID()
	st.Source = a.source.Describe()

	applyStarted, err := a.reconcile(ctx, &st, now)
	if err != nil && !applyStarted && ctx.Err() != nil {
		return ctx.Err()
	}
	st.LastCheckAt = &now
	if err != nil {
		st.ConsecutiveFailures++
		st.LastResult = "failed"
		st.LastError = err.Error()
		if saveErr := saveState(a.statePath, st); saveErr != nil {
			a.logger.Error("Failed to write agent state", "error", saveErr)
		}
		return err
	}

	st.ConsecutiveFailures = 0
	st.LastError = ""
	if saveErr := saveState(a.statePath, st); saveErr != nil {
		return fmt.Errorf("write agent state: %w", saveErr)
	}
	return nil
}

func (a *Agent) reconcile(ctx context.Context, st *State, now time.Time) (bool, error) {
	revision, err := a.source.Probe(ctx)
	if err != nil {
		return false, fmt.Errorf("probe source: %w", err)
	}

	sameRevision := st.Revision != "" && revision == st.Revision
	driftDue := st.ConvergedAt == nil || now.Sub(*st.ConvergedAt) >= a.driftInterval
	retrying := st.ConsecutiveFailures > 0

	if sameRevision && !driftDue && !retrying {
		st.LastResult = "up_to_date"
		a.logger.Debug("Source unchanged; skipping reconcile",
			"source", a.source.Describe(), "revision", shortRevision(revision))
		return false, nil
	}

	bundle, err := a.source.Load(ctx, revision)
	if err != nil {
		return false, fmt.Errorf("load source: %w", err)
	}
	if bundle == nil {
		return false, errors.New("load source: empty bundle")
	}

	newRevision := bundle.Revision
	if newRevision == "" {
		newRevision = revision
	}
	revisionChanged := st.Revision == "" || newRevision != st.Revision

	pb, err := bundle.ParsePlaybook(a.executor.Registry())
	if err != nil {
		return false, fmt.Errorf("parse playbook at %s: %w", shortRevision(newRevision), err)
	}

	if err := a.applyBundleInventories(bundle); err != nil {
		return false, fmt.Errorf("load inventories at %s: %w", shortRevision(newRevision), err)
	}

	plan, err := a.executor.Plan(ctx, pb)
	if err != nil {
		return false, fmt.Errorf("plan playbook %q: %w", pb.Metadata.Name, err)
	}

	hasChanges := false
	for _, mod := range plan.Modules {
		for hostID, hostPlan := range mod.HostPlans {
			if hostPlan.Error != nil {
				return false, fmt.Errorf("plan failed for host %s on step %s: %w", hostID, mod.Name, hostPlan.Error)
			}
			if hostPlan.WillChange {
				hasChanges = true
			}
		}
	}

	if !hasChanges {
		st.Revision = newRevision
		st.Digest = bundle.Digest
		st.ConvergedAt = &now
		if revisionChanged {
			st.LastResult = "converged"
		} else {
			st.LastResult = "no_changes"
		}
		a.logger.Info("No changes required",
			"playbook", pb.Metadata.Name, "revision", shortRevision(newRevision),
			"revision_changed", revisionChanged)
		return false, nil
	}

	if revisionChanged {
		a.logger.Info("Applying revision",
			"playbook", pb.Metadata.Name, "revision", shortRevision(newRevision))
	} else {
		a.logger.Info("Applying drift correction",
			"playbook", pb.Metadata.Name, "revision", shortRevision(newRevision))
	}

	result, err := a.executor.Apply(ctx, pb)
	if err != nil {
		return true, fmt.Errorf("apply failed: %w", err)
	}
	if result == nil || !result.Success || result.Failed > 0 {
		failed := 0
		ok := 0
		if result != nil {
			failed = result.Failed
			ok = result.OK
		}
		return true, fmt.Errorf("apply failed on %d host(s) (ok=%d)", failed, ok)
	}

	st.Revision = newRevision
	st.Digest = bundle.Digest
	st.ConvergedAt = &now
	st.LastChangeAt = &now
	if revisionChanged {
		st.LastResult = "applied"
	} else {
		st.LastResult = "drift_repaired"
	}
	a.logger.Info("Apply completed",
		"revision", shortRevision(newRevision), "changed", result.Changed, "failed", result.Failed)
	return true, nil
}

// applyBundleInventories replaces the inventories contributed by the previous
// bundle with those bundled in the new one and drops pooled host connections
// that came from those inventories.
func (a *Agent) applyBundleInventories(bundle *Bundle) error {
	configs, err := inventory.ParseInventoryConfigs(bundle.Data, a.source.Describe())
	if err != nil {
		return err
	}
	for _, cfg := range configs {
		if _, exists := a.staticInventories[cfg.Metadata.Name]; exists {
			return fmt.Errorf("bundled inventory %q conflicts with a static startup inventory of the same name", cfg.Metadata.Name)
		}
	}
	if len(configs) == 0 && len(a.bundleInventories) == 0 {
		return nil
	}

	affectedHosts := make(map[string]struct{})
	for _, invName := range a.bundleInventories {
		if inv, ok := a.invMgr.GetInventory(invName); ok {
			for _, h := range inv.GetAllHosts() {
				affectedHosts[h.ID] = struct{}{}
			}
		}
	}

	if err := a.invMgr.ReplaceInventories(a.bundleInventories, configs); err != nil {
		return err
	}

	names := make([]string, 0, len(configs))
	for _, cfg := range configs {
		names = append(names, cfg.Metadata.Name)
		if inv, ok := a.invMgr.GetInventory(cfg.Metadata.Name); ok {
			for _, h := range inv.GetAllHosts() {
				affectedHosts[h.ID] = struct{}{}
			}
		}
	}
	a.bundleInventories = names

	for _, h := range a.invMgr.GetAllHosts() {
		for _, hop := range h.SSHJump {
			hopHost := strings.TrimSpace(hop.Host)
			for id := range affectedHosts {
				if strings.EqualFold(hopHost, id) {
					affectedHosts[h.ID] = struct{}{}
					break
				}
			}
		}
	}
	for id := range affectedHosts {
		_ = a.executor.CloseConnection(id)
	}
	return nil
}

// retryDelay backs off exponentially from the poll interval, capped at
// max(interval, maxRetryInterval), with ±20% jitter.
func retryDelay(interval time.Duration, failures int) time.Duration {
	if failures < 1 {
		return interval
	}
	maxDelay := max(interval, maxRetryInterval)
	delay := interval
	for i := 1; i < failures && delay < maxDelay; i++ {
		if delay > maxDelay/2 {
			delay = maxDelay
			break
		}
		delay *= 2
	}
	jitter := 0.8 + rand.Float64()*0.4
	return time.Duration(float64(delay) * jitter)
}
