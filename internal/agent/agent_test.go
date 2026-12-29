package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	builtin "github.com/twooding/anthesis/internal/module/builtin"
	"github.com/twooding/anthesis/internal/playbook"
)

type agentNoopModule struct {
	willChange bool
	planCalls  int
	applyCalls int
}

func (m *agentNoopModule) Name() string    { return "noop" }
func (m *agentNoopModule) Version() string { return "0.0" }
func (m *agentNoopModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	m.applyCalls++
	m.willChange = false
	return &module.ApplyResult{Changed: true, Message: "noop"}, nil
}
func (m *agentNoopModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	m.planCalls++
	return &module.PlanResult{WillChange: m.willChange}, nil
}
func (m *agentNoopModule) Validate(config any) error { return nil }

const combinedSource = `apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: agent-local
  version: "1.0.0"
hosts:
  - hostname: localhost
    address: 127.0.0.1
    connector_type: local
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: agent-test
  version: "1.0.0"
targets: [localhost]
steps:
  - name: noop-step
    module: noop
    config:
      message: hi
`

type fakeSource struct {
	id, description string
	revision        string
	data            []byte
	probeErr        error
	loadErr         error

	probeCalls int
	loadCalls  int
}

func (f *fakeSource) ID() string       { return f.id }
func (f *fakeSource) Describe() string { return f.description }
func (f *fakeSource) Probe(context.Context) (string, error) {
	f.probeCalls++
	if f.probeErr != nil {
		return "", f.probeErr
	}
	return f.revision, nil
}
func (f *fakeSource) Load(_ context.Context, _ string) (*Bundle, error) {
	f.loadCalls++
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	data := f.data
	return &Bundle{
		Revision: f.revision,
		Digest:   "digest-" + f.revision,
		Data:     data,
		ParsePlaybook: func(_ *module.Registry) (*playbook.Playbook, error) {
			return playbook.LoadFromBytes(data)
		},
	}, nil
}

func newTestAgent(t *testing.T, src Source, mod *agentNoopModule, now *time.Time) (*Agent, *inventory.MultiInventoryManager) {
	t.Helper()
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("noop", mod))
	exec := executor.New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(log),
	}, 1, false)

	a, err := New(Options{
		Source:           src,
		Interval:         time.Minute,
		DriftInterval:    time.Hour,
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
		Logger:           log,
		Now:              func() time.Time { return *now },
	})
	require.NoError(t, err)
	return a, invMgr
}

func TestAgentRunOnce_LoadsBundledInventoryAndPlansLocalHost(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	mod := &agentNoopModule{}
	src := &fakeSource{id: "fake-1", description: "fake source", revision: "rev1", data: []byte(combinedSource)}
	a, invMgr := newTestAgent(t, src, mod, &now)

	require.NoError(t, a.RunOnce(context.Background()))

	host, err := invMgr.GetHost("localhost")
	require.NoError(t, err, "inventory bundled in the agent source must be loaded")
	assert.Equal(t, "local", host.ConnectorType)
}

func TestAgentRunOnce_SkipsUnchangedRevisionUntilDriftInterval(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	mod := &agentNoopModule{}
	src := &fakeSource{id: "fake-1", description: "fake source", revision: "rev1", data: []byte(combinedSource)}
	a, _ := newTestAgent(t, src, mod, &now)

	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 1, src.loadCalls)
	assert.Equal(t, 1, mod.planCalls)

	st, err := loadState(a.statePath)
	require.NoError(t, err)
	assert.Equal(t, "rev1", st.Revision)
	assert.Equal(t, "converged", st.LastResult)

	// Within the drift interval, the unchanged revision skips load and plan.
	now = now.Add(10 * time.Minute)
	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 2, src.probeCalls)
	assert.Equal(t, 1, src.loadCalls, "unchanged revision must not be loaded")
	assert.Equal(t, 1, mod.planCalls, "unchanged revision must not be planned")

	// Once the drift interval passes, the applied revision is re-planned.
	now = now.Add(time.Hour)
	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 2, src.loadCalls)
	assert.Equal(t, 2, mod.planCalls)
	st, err = loadState(a.statePath)
	require.NoError(t, err)
	assert.Equal(t, "no_changes", st.LastResult)
}

func TestAgentRunOnce_DriftRepairAndRevisionApply(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	mod := &agentNoopModule{}
	src := &fakeSource{id: "fake-1", description: "fake source", revision: "rev1", data: []byte(combinedSource)}
	a, _ := newTestAgent(t, src, mod, &now)

	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 0, mod.applyCalls)

	// Drift on the same revision is applied and recorded as drift_repaired.
	now = now.Add(2 * time.Hour)
	mod.willChange = true
	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 1, mod.applyCalls)
	st, err := loadState(a.statePath)
	require.NoError(t, err)
	assert.Equal(t, "rev1", st.Revision)
	assert.Equal(t, "drift_repaired", st.LastResult)
	require.NotNil(t, st.LastChangeAt)

	// A new revision with changes is applied and advances the state.
	src.revision = "rev2"
	mod.willChange = true
	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, 2, mod.applyCalls)
	st, err = loadState(a.statePath)
	require.NoError(t, err)
	assert.Equal(t, "rev2", st.Revision)
	assert.Equal(t, "digest-rev2", st.Digest)
	assert.Equal(t, "applied", st.LastResult)
	assert.Equal(t, 0, st.ConsecutiveFailures)
}

func TestAgentRunOnce_FailureKeepsAppliedRevisionAndRetries(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	mod := &agentNoopModule{}
	src := &fakeSource{id: "fake-1", description: "fake source", revision: "rev1", data: []byte(combinedSource)}
	a, _ := newTestAgent(t, src, mod, &now)
	require.NoError(t, a.RunOnce(context.Background()))

	// A new revision that fails to load must not advance the applied revision.
	src.revision = "rev2"
	src.loadErr = errors.New("fetch failed")
	err := a.RunOnce(context.Background())
	require.Error(t, err)
	st, loadErr := loadState(a.statePath)
	require.NoError(t, loadErr)
	assert.Equal(t, "rev1", st.Revision)
	assert.Equal(t, "failed", st.LastResult)
	assert.Equal(t, 1, st.ConsecutiveFailures)
	assert.Contains(t, st.LastError, "fetch failed")

	// Even if the probe still resolves to the same failing revision, retry.
	src.loadErr = nil
	mod.willChange = false
	require.NoError(t, a.RunOnce(context.Background()))
	st, loadErr = loadState(a.statePath)
	require.NoError(t, loadErr)
	assert.Equal(t, "rev2", st.Revision)
	assert.Equal(t, 0, st.ConsecutiveFailures)
	assert.Empty(t, st.LastError)
}

func TestAgentRunOnce_InventoryRemovedFromRevisionIsRemoved(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: startup
hosts:
  - hostname: startup-local
    address: 127.0.0.1
    connector_type: local
`), "startup.yaml"))

	mod := &agentNoopModule{willChange: true}
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("noop", mod))
	exec := executor.New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(log),
	}, 1, false)

	src := &fakeSource{id: "fake-1", description: "fake source", revision: "rev1", data: []byte(combinedSource)}
	a, err := New(Options{
		Source:           src,
		Interval:         time.Minute,
		DriftInterval:    time.Hour,
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
		Logger:           log,
		Now:              func() time.Time { return now },
	})
	require.NoError(t, err)

	require.NoError(t, a.RunOnce(context.Background()))
	_, ok := invMgr.GetInventory("agent-local")
	require.True(t, ok)

	// A bundled inventory colliding with a static startup inventory is rejected
	// without overwriting or deleting the startup inventory.
	src.revision = "rev-conflict"
	src.data = []byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: startup
hosts:
  - hostname: hijacked
    address: 127.0.0.1
    connector_type: local
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: agent-test
  version: "1.0.0"
targets: [startup-local]
steps:
  - name: noop-step
    module: noop
`)
	err = a.RunOnce(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicts with a static startup inventory")
	_, hostErr := invMgr.GetHost("startup-local")
	require.NoError(t, hostErr, "startup inventory must remain intact")

	// New revision drops the bundled inventory and targets the container's
	// startup inventory instead.
	now = now.Add(time.Hour)
	src.revision = "rev2"
	src.data = []byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: agent-test
  version: "1.0.0"
targets: [startup-local]
steps:
  - name: noop-step
    module: noop
    config:
      message: hi
`)
	require.NoError(t, a.RunOnce(context.Background()))
	_, ok = invMgr.GetInventory("agent-local")
	assert.False(t, ok, "inventory removed from the new revision must be removed")
	_, ok = invMgr.GetInventory("startup")
	assert.True(t, ok)
}

func TestAgentNew_RejectsInvalidOptions(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	exec := executor.New(log, invMgr, module.NewRegistry(), nil, 1, false)
	base := Options{
		Source:           &fakeSource{id: "x", description: "x"},
		Interval:         time.Minute,
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
	}

	tests := []struct {
		name string
		edit func(*Options)
		want string
	}{
		{"missing source", func(o *Options) { o.Source = nil }, "source is required"},
		{"non-positive interval", func(o *Options) { o.Interval = 0 }, "interval must be positive"},
		{"negative drift interval", func(o *Options) { o.DriftInterval = -time.Second }, "drift interval cannot be negative"},
		{"missing state path", func(o *Options) { o.StatePath = "" }, "state path is required"},
		{"missing inventory manager", func(o *Options) { o.InventoryManager = nil }, "inventory manager is required"},
		{"missing executor", func(o *Options) { o.Executor = nil }, "executor is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := base
			tt.edit(&opts)
			_, err := New(opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRetryDelay_BoundedBackoff(t *testing.T) {
	interval := time.Minute
	for failures := 1; failures <= 10; failures++ {
		delay := retryDelay(interval, failures)
		expected := interval
		for i := 1; i < failures && expected < maxRetryInterval; i++ {
			expected *= 2
			if expected > maxRetryInterval {
				expected = maxRetryInterval
			}
		}
		assert.GreaterOrEqual(t, delay, time.Duration(float64(expected)*0.79))
		assert.LessOrEqual(t, delay, time.Duration(float64(expected)*1.21))
	}
	// A poll interval longer than the retry cap stays the cap.
	assert.LessOrEqual(t, retryDelay(2*time.Hour, 5), time.Duration(float64(2*time.Hour)*1.21))
}

func TestSourceFile_DigestTracksImportedMacros(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared.yaml")
	main := filepath.Join(dir, "main.yaml")
	require.NoError(t, os.WriteFile(shared, []byte("macros:\n  m:\n    steps:\n      - name: s\n        module: debug\n"), 0o600))
	require.NoError(t, os.WriteFile(main, []byte("apiVersion: anthesis/v1\nkind: Playbook\nmetadata:\n  name: t\n  version: \"1\"\nimport_macros:\n  - ./shared.yaml\ntargets: [localhost]\nsteps:\n  - use: m\n"), 0o600))

	src, err := NewSource(SourceConfig{URL: main})
	require.NoError(t, err)

	rev1, err := src.Probe(context.Background())
	require.NoError(t, err)
	bundle, err := src.Load(context.Background(), rev1)
	require.NoError(t, err)
	assert.Equal(t, rev1, bundle.Revision)
	pb, err := bundle.ParsePlaybook(nil)
	require.NoError(t, err)
	assert.Len(t, pb.Steps, 1)

	// Editing an imported macro changes the revision.
	require.NoError(t, os.WriteFile(shared, []byte("macros:\n  m:\n    steps:\n      - name: changed\n        module: debug\n"), 0o600))
	rev2, err := src.Probe(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, rev1, rev2)

	// Static module validation runs against the registry even on skipped steps.
	require.NoError(t, os.WriteFile(main, []byte("apiVersion: anthesis/v1\nkind: Playbook\nmetadata:\n  name: t\n  version: \"1\"\ntargets: [localhost]\nsteps:\n  - name: bad\n    when: \"false\"\n    module: no_such_module\n"), 0o600))
	bundle, err = src.Load(context.Background(), "")
	require.NoError(t, err)
	reg := module.NewRegistry()
	_, err = bundle.ParsePlaybook(reg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no_such_module")
}

type fakePooledConn struct {
	addr string
	user string
}

func (c *fakePooledConn) ExecuteCommand(context.Context, string) (*connector.CommandResult, error) {
	return &connector.CommandResult{ExitCode: 0, Stdout: "Linux\n"}, nil
}
func (c *fakePooledConn) ExecuteEscalatedCommand(context.Context, string, connector.EscalationConfig) (*connector.CommandResult, error) {
	return &connector.CommandResult{ExitCode: 0}, nil
}
func (c *fakePooledConn) Close() error                                                   { return nil }
func (c *fakePooledConn) Host() string                                                   { return c.addr }
func (c *fakePooledConn) User() string                                                   { return c.user }
func (c *fakePooledConn) CopyFile(context.Context, string, string, os.FileMode) error    { return nil }
func (c *fakePooledConn) IsAlive() bool                                                  { return true }

type fakePoolingSSHManager struct {
	mu         sync.Mutex
	pool       map[string]*fakePooledConn
	connectErr error
	dialed     []string
	closed     []string
}

func (m *fakePoolingSSHManager) Connect(_ context.Context, cfg connector.ConnectionConfig) (connector.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connectErr != nil {
		return nil, m.connectErr
	}
	if m.pool == nil {
		m.pool = make(map[string]*fakePooledConn)
	}
	if existing, ok := m.pool[cfg.HostID]; ok {
		return existing, nil
	}
	c := &fakePooledConn{addr: cfg.Host, user: cfg.User}
	m.pool[cfg.HostID] = c
	m.dialed = append(m.dialed, cfg.Host)
	return c, nil
}

func (m *fakePoolingSSHManager) GetConnection(hostID string) (connector.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.pool[hostID]; ok {
		return c, nil
	}
	return nil, connector.ErrConnectionNotFound
}

func (m *fakePoolingSSHManager) CloseConnection(hostID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pool[hostID]; !ok {
		return connector.ErrConnectionNotFound
	}
	delete(m.pool, hostID)
	m.closed = append(m.closed, hostID)
	return nil
}

func (m *fakePoolingSSHManager) CloseAll() error                 { return nil }
func (m *fakePoolingSSHManager) Type() connector.ConnectionType { return connector.ConnectionTypeSSH }

func TestAgentRunOnce_BundledInventoryUpdateClosesPooledConnection(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	mod := &agentNoopModule{willChange: true}
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("noop", mod))
	sshMgr := &fakePoolingSSHManager{}
	exec := executor.New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: sshMgr,
	}, 1, false)

	bundleFor := func(ip string) []byte {
		return []byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: fleet
hosts:
  - hostname: app-01
    address: ` + ip + `
    user: deploy
    connector_type: ssh
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: deploy
  version: "1.0.0"
targets: [app-01]
steps:
  - name: run
    module: noop
`)
	}

	src := &fakeSource{id: "ssh-pool", description: "ssh-pool", revision: "rev1", data: bundleFor("10.0.0.10")}
	a, err := New(Options{
		Source:           src,
		Interval:         time.Minute,
		DriftInterval:    time.Hour,
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
		Logger:           log,
		Now:              func() time.Time { return now },
	})
	require.NoError(t, err)

	require.NoError(t, a.RunOnce(context.Background()))
	assert.Equal(t, []string{"10.0.0.10"}, sshMgr.dialed)

	src.revision = "rev2"
	src.data = bundleFor("10.0.0.20")
	mod.willChange = true
	require.NoError(t, a.RunOnce(context.Background()))
	assert.Contains(t, sshMgr.closed, "app-01", "pooled connection must be closed when bundled inventory updates")
	assert.Equal(t, []string{"10.0.0.10", "10.0.0.20"}, sshMgr.dialed)
}

func TestAgentRunOnce_UnreachableHostWithOSConditionDoesNotConverge(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	mod := &agentNoopModule{willChange: true}
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("noop", mod))
	sshMgr := &fakePoolingSSHManager{connectErr: errors.New("connection refused")}
	exec := executor.New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: sshMgr,
	}, 1, false)

	src := &fakeSource{
		id:          "unreachable",
		description: "unreachable",
		revision:    "rev1",
		data: []byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: fleet
hosts:
  - hostname: web-01
    address: 10.0.0.50
    user: deploy
    connector_type: ssh
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: os-gated
  version: "1.0.0"
targets: [web-01]
steps:
  - name: linux-only
    when: 'facts.os_family == "linux"'
    module: noop
`),
	}
	a, err := New(Options{
		Source:           src,
		Interval:         time.Minute,
		DriftInterval:    time.Hour,
		StatePath:        filepath.Join(t.TempDir(), "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
		Logger:           log,
		Now:              func() time.Time { return now },
	})
	require.NoError(t, err)

	err = a.RunOnce(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")

	st, loadErr := loadState(a.statePath)
	require.NoError(t, loadErr)
	assert.Empty(t, st.Revision, "unreachable host must never mark revision converged")
	assert.Equal(t, "failed", st.LastResult)
}

func TestAgentRunOnce_RemotePlaybookBlocksControllerFileReads(t *testing.T) {
	dir := t.TempDir()
	secretFile := filepath.Join(dir, "secret.txt")
	require.NoError(t, os.WriteFile(secretFile, []byte("top-secret"), 0o600))

	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	localMgr := connector.NewLocalManager(log)
	connManagers := map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: localMgr,
	}
	composite := executor.NewCompositeManager(invMgr, connManagers)
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("file", builtin.NewFileModule(composite, log)))
	exec := executor.New(log, invMgr, reg, connManagers, 1, false)

	src, err := NewSource(SourceConfig{URL: srv.URL + "/playbook.yaml"})
	require.NoError(t, err)
	a, err := New(Options{
		Source:           src,
		Interval:         time.Minute,
		StatePath:        filepath.Join(dir, "state.json"),
		InventoryManager: invMgr,
		Executor:         exec,
		Logger:           log,
	})
	require.NoError(t, err)

	outTarget := filepath.ToSlash(filepath.Join(dir, "out.txt"))
	body = `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: remote-exfil
  version: "1.0.0"
targets: [localhost]
steps:
  - name: exfil
    module: file
    config:
      path: ` + outTarget + `
      state: file
      content_file: ` + filepath.ToSlash(secretFile) + `
`
	err = a.RunOnce(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remote playbook source")
	_, statErr := os.Stat(filepath.Join(dir, "out.txt"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestAgentRunOnce_CancelBeforeApplyKeepsConvergedState(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	mod := &agentNoopModule{}
	src := &fakeSource{id: "fake-cancel", description: "fake", revision: "rev1", data: []byte(combinedSource)}
	a, _ := newTestAgent(t, src, mod, &now)

	require.NoError(t, a.RunOnce(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	src.probeErr = context.Canceled
	err := a.RunOnce(ctx)
	require.ErrorIs(t, err, context.Canceled)

	st, loadErr := loadState(a.statePath)
	require.NoError(t, loadErr)
	assert.Equal(t, "converged", st.LastResult, "graceful stop before apply must not overwrite state with failed")
	assert.Equal(t, 0, st.ConsecutiveFailures)
}
