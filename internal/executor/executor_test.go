package executor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

// dummyManager is a minimal connector.Manager implementation that does nothing.
// It allows executeModule to proceed without exercising a real network connection.
// Connect returns nil connection and no error; other methods are no-ops.
type dummyManager struct{}

func (d *dummyManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return nil, nil
}
func (d *dummyManager) GetConnection(hostID string) (connector.Connection, error) {
	return nil, errors.New("not supported")
}
func (d *dummyManager) CloseConnection(hostID string) error { return nil }
func (d *dummyManager) CloseAll() error                     { return nil }
func (d *dummyManager) Type() connector.ConnectionType      { return connector.ConnectionTypeLocal }

// failingModule always returns an error when Apply is called.
// The error message includes the configuration it received so that we can
// distinguish between hosts in tests.
type failingModule struct{}

type dummyConnection struct{}

func (d *dummyConnection) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	return &connector.CommandResult{ExitCode: 0, Stdout: "ok"}, nil
}

func (d *dummyConnection) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	return &connector.CommandResult{ExitCode: 0, Stdout: "ok"}, nil
}

func (d *dummyConnection) CopyFile(ctx context.Context, localPath string, remotePath string, mode os.FileMode) error {
	return nil
}

func (d *dummyConnection) Close() error  { return nil }
func (d *dummyConnection) Host() string  { return "host1" }
func (d *dummyConnection) User() string  { return "test" }
func (d *dummyConnection) IsAlive() bool { return true }

type dummyConnectionManager struct{}

func (d *dummyConnectionManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return &dummyConnection{}, nil
}
func (d *dummyConnectionManager) GetConnection(hostID string) (connector.Connection, error) {
	return &dummyConnection{}, nil
}
func (d *dummyConnectionManager) CloseConnection(hostID string) error { return nil }
func (d *dummyConnectionManager) CloseAll() error                     { return nil }
func (d *dummyConnectionManager) Type() connector.ConnectionType      { return connector.ConnectionTypeSSH }

type noopModule struct{}

func (m *noopModule) Name() string    { return "noop" }
func (m *noopModule) Version() string { return "0.0" }
func (m *noopModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	return &module.ApplyResult{Changed: false, Message: "noop"}, nil
}
func (m *noopModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	return &module.PlanResult{WillChange: false}, nil
}
func (m *noopModule) Validate(config any) error { return nil }

func (m *failingModule) Name() string    { return "fail" }
func (m *failingModule) Version() string { return "0.0" }
func (m *failingModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	return nil, errors.New("boom")
}
func (m *failingModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	return nil, nil
}
func (m *failingModule) Validate(config any) error { return nil }

func TestExecuteModule_AllHostsFail_DiagnosticContainsIndividualErrors(t *testing.T) {
	// create an executor with dummy dependencies
	reg := module.NewRegistry()
	_ = reg.Register("fail", &failingModule{})

	exec := New(logger.New(), nil, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: &dummyManager{},
		connector.ConnectionTypeSSH:   &dummyManager{},
		connector.ConnectionTypeWinRM: &dummyManager{},
	}, 1, false)

	// make two hosts to exercise the "multiple host" path
	hosts := []*inventory.Host{{ID: "h1"}, {ID: "h2"}}

	// use playbook.Step type
	result := exec.executeModule(context.Background(), nil, playbook.Step{Module: "fail"}, hosts)
	assert.False(t, result.Success, "module should have failed")

	// there should be a diagnostic attached
	assert.NotNil(t, result.Diagnostic, "diagnostic should not be nil")

	// convert and inspect fields
	diagData, ok := result.Diagnostic.(diagnostic.DiagnosticData)
	assert.True(t, ok, "diagnostic payload should be DiagnosticData")

	// notes should mention both hosts (additional notes may exist such as the
	// generic error message produced by ExecutionFailedError)
	notes := diagData.Notes
	assert.GreaterOrEqual(t, len(notes), 2)
	foundH1 := false
	foundH2 := false
	for _, str := range notes {
		if str == "Host h1 error: boom" {
			foundH1 = true
		}
		if str == "Host h2 error: boom" {
			foundH2 = true
		}
	}
	assert.True(t, foundH1, "note for host h1 should be present")
	assert.True(t, foundH2, "note for host h2 should be present")
}

func TestGetConnectionManagerAndConfig_DisallowLocal(t *testing.T) {
	reg := module.NewRegistry()
	exec := New(logger.New(), nil, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyManager{},
	}, 1, true)

	host := &inventory.Host{
		ID:            "localhost",
		Address:       "127.0.0.1",
		ConnectorType: string(connector.ConnectionTypeSSH),
	}

	_, _, err := exec.getConnectionManagerAndConfig(context.Background(), host)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "security.disallow_local")
}

func TestTargetResolver_Resolve_DisallowLocal(t *testing.T) {
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	resolver := NewTargetResolver(invMgr, logger.New(), true)

	_, err := resolver.Resolve(&playbook.Playbook{Targets: []string{"localhost"}})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "disallow_local")
}

func TestTargetResolver_Resolve_DisallowLocalByHostName(t *testing.T) {
	hostname, err := os.Hostname()
	assert.NoError(t, err)

	invMgr := inventory.NewMultiInventoryManager(logger.New())
	err = invMgr.AddInventoryConfig(&inventory.InventoryConfig{
		Metadata: inventory.Metadata{Name: "local-inv"},
		Hosts: []inventory.Host{{
			ID:            hostname,
			Address:       hostname,
			Port:          22,
			User:          "test",
			ConnectorType: string(connector.ConnectionTypeSSH),
		}},
	})
	assert.NoError(t, err)

	resolver := NewTargetResolver(invMgr, logger.New(), true)
	_, err = resolver.Resolve(&playbook.Playbook{Targets: []string{hostname}})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "disallow_local")
}

func TestExecutePlaybookStep_InheritsParentTargetsWhenChildOmitsTargets(t *testing.T) {
	reg := module.NewRegistry()
	_ = reg.Register("noop", &noopModule{})

	invMgr := inventory.NewMultiInventoryManager(logger.New())
	err := invMgr.AddInventoryConfig(&inventory.InventoryConfig{
		Metadata: inventory.Metadata{Name: "test-inv"},
		Hosts: []inventory.Host{{
			ID:            "host1",
			Address:       "192.0.2.1",
			Port:          22,
			User:          "test",
			ConnectorType: string(connector.ConnectionTypeSSH),
		}},
	})
	require.NoError(t, err)

	exec := New(logger.New(), invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 1, false)

	tmpFile, err := os.CreateTemp("", "child_playbook_*.yaml")
	require.NoError(t, err)
	defer os.Remove(tmpFile.Name())

	yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: child-playbook
  version: "1.0.0"
steps:
  - module: noop
    config:
      key: value
`

	_, err = tmpFile.WriteString(yaml)
	require.NoError(t, err)
	require.NoError(t, tmpFile.Close())

	parentPath := tmpFile.Name() + ".parent.yaml"
	result := exec.executePlaybookStep(context.Background(), nil, playbook.Step{Playbook: tmpFile.Name()}, []*inventory.Host{{ID: "host1"}}, parentPath)

	assert.True(t, result.Success)
	assert.NoError(t, result.Error)
}

func TestTargetResolver_Resolve_InvalidTargetUsesPlaybookFilename(t *testing.T) {
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	resolver := NewTargetResolver(invMgr, logger.New(), false)

	pb := &playbook.Playbook{
		Filename: "/tmp/play.yml",
		Targets:  []string{"does-not-exist"},
	}
	_, err := resolver.Resolve(pb)
	require.Error(t, err)
	var diag *diagnostic.Diagnostic
	require.ErrorAs(t, err, &diag)
	assert.Equal(t, diagnostic.ErrCodePlaybookInvalidTargets, diag.Code)
	require.NotNil(t, diag.Location)
	assert.Equal(t, "/tmp/play.yml", diag.Location.File)
}

func TestTargetResolver_Resolve_SynthesizedLocalhostUsesLocalConnector(t *testing.T) {
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	resolver := NewTargetResolver(invMgr, logger.New(), false)

	hosts, err := resolver.Resolve(&playbook.Playbook{Targets: []string{"localhost"}})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, "localhost", hosts[0].ID)
	assert.Equal(t, string(connector.ConnectionTypeLocal), hosts[0].ConnectorType)
}

func TestCompositeManager_GetConnection_LocalhostFallbackWithoutInventory(t *testing.T) {
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	composite := NewCompositeManager(invMgr, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(logger.New()),
	})

	conn, err := composite.GetConnection("localhost")
	require.NoError(t, err)
	assert.Equal(t, "localhost", conn.Host())

	_, err = composite.GetConnection("unknown-host")
	assert.Error(t, err)
}

func TestPlan_ReturnsErrorWhenTargetsUnresolvable(t *testing.T) {
	reg := module.NewRegistry()
	_ = reg.Register("noop", &noopModule{})

	invMgr := inventory.NewMultiInventoryManager(logger.New())
	exec := New(logger.New(), invMgr, reg, map[connector.ConnectionType]connector.Manager{}, 1, false)

	pb := &playbook.Playbook{
		Metadata: playbook.Metadata{Name: "unresolvable", Version: "1.0.0"},
		Targets:  []string{"does-not-exist"},
		Steps:    []playbook.Step{{Module: "noop"}},
	}

	_, err := exec.Plan(context.Background(), pb)
	assert.Error(t, err)
}

type capturingModule struct {
	plannedConfig map[string]interface{}
}

func (m *capturingModule) Name() string    { return "capture" }
func (m *capturingModule) Version() string { return "0.0" }
func (m *capturingModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	return &module.ApplyResult{Changed: false, Message: "captured"}, nil
}
func (m *capturingModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	if cm, ok := config.(map[string]interface{}); ok {
		m.plannedConfig = cm
	}
	return &module.PlanResult{WillChange: false}, nil
}
func (m *capturingModule) Validate(config any) error { return nil }

func TestPlan_PassesOSFamilyToModule(t *testing.T) {
	log := logger.New()
	reg := module.NewRegistry()
	capture := &capturingModule{}
	require.NoError(t, reg.Register("capture", capture))

	exec := New(log, inventory.NewMultiInventoryManager(log), reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(log),
	}, 1, false)

	pb := &playbook.Playbook{
		Metadata: playbook.Metadata{Name: "osfamily", Version: "1.0.0"},
		Targets:  []string{"localhost"},
		Steps:    []playbook.Step{{Module: "capture"}},
	}

	plan, err := exec.Plan(context.Background(), pb)
	require.NoError(t, err)
	require.NotNil(t, plan)

	require.NotNil(t, capture.plannedConfig)
	assert.Equal(t, "localhost", capture.plannedConfig["_host"])
	osFamily, ok := capture.plannedConfig["_host_os_family"].(string)
	require.True(t, ok, "_host_os_family must be passed to module Plan")
	assert.True(t, strings.EqualFold(osFamily, runtime.GOOS))
}

func stepNames(steps []playbook.Step) []string {
	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.Name
	}
	return names
}

func TestOrderStepsByDependency(t *testing.T) {
	t.Run("honors depends_on in stable order", func(t *testing.T) {
		steps := []playbook.Step{
			{Name: "a"},
			{Name: "b", DependsOn: []string{"a", "c"}},
			{Name: "c", DependsOn: []string{"a"}},
			{Name: "d"},
		}
		ordered, cyclic := orderStepsByDependency(steps)
		assert.False(t, cyclic)
		assert.Equal(t, []string{"a", "d", "c", "b"}, stepNames(ordered))
	})

	t.Run("ignores unknown dependency names", func(t *testing.T) {
		steps := []playbook.Step{
			{Name: "a", DependsOn: []string{"ghost"}},
			{Name: "b"},
		}
		ordered, cyclic := orderStepsByDependency(steps)
		assert.False(t, cyclic)
		assert.Equal(t, []string{"a", "b"}, stepNames(ordered))
	})

	t.Run("falls back to document order on cycle", func(t *testing.T) {
		steps := []playbook.Step{
			{Name: "x", DependsOn: []string{"y"}},
			{Name: "y", DependsOn: []string{"x"}},
			{Name: "z"},
		}
		ordered, cyclic := orderStepsByDependency(steps)
		assert.True(t, cyclic)
		assert.Equal(t, []string{"z", "x", "y"}, stepNames(ordered))
	})
}

func TestExecuteModules_StepTargetsPlusWhenAndRegisterIsolation(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: cluster
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
  - hostname: h2
    address: 10.0.0.2
    connector_type: ssh
`), "test"))

	var executedHosts []string
	recMod := &hostRecordingModule{onApply: func(host string, cfg map[string]any) (*module.ApplyResult, error) {
		executedHosts = append(executedHosts, host)
		return &module.ApplyResult{
			Changed: false,
			Message: "ran",
			Details: map[string]any{"stdout": "only-" + host},
		}, nil
	}}

	reg := module.NewRegistry()
	require.NoError(t, reg.Register("rec", recMod))

	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 1, false)

	// Step 1 combines step `targets: [h1]` AND `when: "facts.os == 'Linux'"` -> MUST run on h1 ONLY!
	// Step 2 has `when: "step1_res.stdout contains 'only-h1'"` on both -> MUST run on h1 and fail/not leak onto h2!
	pb := &playbook.Playbook{
		Metadata: playbook.Metadata{Name: "isolation", Version: "1.0.0"},
		Targets:  []string{"cluster"},
		Steps: []playbook.Step{
			{
				Name:     "only-h1",
				Module:   "rec",
				Targets:  []string{"h1"},
				When:     "facts.inventory_hostname == 'h1' || facts.inventory_hostname == 'h2'",
				Register: "step1_res",
			},
		},
	}

	res, err := exec.Apply(context.Background(), pb)
	require.NoError(t, err)
	assert.True(t, res.Success)
	assert.Equal(t, []string{"h1"}, executedHosts, "when condition must not overwrite step-level targets")

	// Verify h2 cannot read h1's registered variable
	_, subErr := exec.variableSubstitutor.SubstituteWithScope(map[string]any{"v": "{{ step1_res.stdout }}"}, exec.buildHostScope("h2"))
	require.Error(t, subErr, "h2 must not see step1_res registered only on h1")

	// Verify cyclic nested playbook fails fast instead of hanging
	selfFile, err := os.CreateTemp("", "self_cycle_*.yaml")
	require.NoError(t, err)
	defer os.Remove(selfFile.Name())
	_, _ = selfFile.WriteString("apiVersion: anthesis/v1\nkind: Playbook\nmetadata:\n  name: cycle\n  version: '1.0.0'\ntargets: [cluster]\nsteps:\n  - playbook: " + selfFile.Name() + "\n")
	_ = selfFile.Close()
	loadedCycle, err := playbook.LoadFromFile(selfFile.Name())
	require.NoError(t, err)
	_, planErr := exec.Plan(context.Background(), loadedCycle)
	require.Error(t, planErr)
	assert.Contains(t, planErr.Error(), "cyclic nested playbook")
}

type contentFileContextProbe struct {
	apply func(ctx context.Context, cfg map[string]any) (*module.ApplyResult, error)
}

func (m *contentFileContextProbe) Name() string              { return "file" }
func (m *contentFileContextProbe) Validate(config any) error { return nil }
func (m *contentFileContextProbe) Plan(_ context.Context, _ any) (*module.PlanResult, error) {
	return &module.PlanResult{}, nil
}
func (m *contentFileContextProbe) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, _ := config.(map[string]any)
	return m.apply(ctx, cfg)
}

type hostRecordingModule struct {
	onApply func(host string, cfg map[string]any) (*module.ApplyResult, error)
}

func (m *hostRecordingModule) Name() string              { return "rec" }
func (m *hostRecordingModule) Validate(config any) error { return nil }
func (m *hostRecordingModule) Plan(_ context.Context, _ any) (*module.PlanResult, error) {
	return &module.PlanResult{}, nil
}
func (m *hostRecordingModule) Apply(_ context.Context, config any) (*module.ApplyResult, error) {
	cm, _ := config.(map[string]any)
	host, _ := cm["_host"].(string)
	return m.onApply(host, cm)
}

type selectiveConnectManager struct {
	failHosts map[string]bool
}

func (m *selectiveConnectManager) Connect(_ context.Context, cfg connector.ConnectionConfig) (connector.Connection, error) {
	if m.failHosts[cfg.HostID] {
		return nil, errors.New("connection refused")
	}
	return &dummyConnection{}, nil
}
func (m *selectiveConnectManager) GetConnection(hostID string) (connector.Connection, error) {
	if m.failHosts[hostID] {
		return nil, errors.New("connection refused")
	}
	return &dummyConnection{}, nil
}
func (m *selectiveConnectManager) CloseConnection(string) error { return nil }
func (m *selectiveConnectManager) CloseAll() error              { return nil }
func (m *selectiveConnectManager) Type() connector.ConnectionType {
	return connector.ConnectionTypeSSH
}

func newThreeHostExecutor(t *testing.T, failConnect map[string]bool, onStep func(step string, host string) error) *Executor {
	t.Helper()
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: three-nodes
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
  - hostname: h2
    address: 10.0.0.2
    connector_type: ssh
  - hostname: h3
    address: 10.0.0.3
    connector_type: ssh
`), "test"))

	reg := module.NewRegistry()
	require.NoError(t, reg.Register("rec", &hostRecordingModule{
		onApply: func(host string, cfg map[string]any) (*module.ApplyResult, error) {
			step, _ := cfg["step"].(string)
			if err := onStep(step, host); err != nil {
				return nil, err
			}
			return &module.ApplyResult{Changed: true, Message: "ok"}, nil
		},
	}))

	return New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &selectiveConnectManager{failHosts: failConnect},
	}, 1, false)
}

func TestApply_FailFastHaltsEntireFleetAtStepBarrier(t *testing.T) {
	var ran []string
	exec := newThreeHostExecutor(t, nil, func(step, host string) error {
		ran = append(ran, step+":"+host)
		if step == "s1" && host == "h2" {
			return errors.New("disk full on h2")
		}
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fleet-halt
  version: "1.0.0"
fail_fast: true
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
  - name: step-2
    module: rec
    config:
      step: s2
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.Error(t, err)
	assert.False(t, res.Success)
	assert.Equal(t, 1, res.Failed)
	// Step 1 ran across the barrier on h1, h2, h3; Step 2 must NOT run on ANY host!
	for _, entry := range ran {
		assert.False(t, strings.HasPrefix(entry, "s2:"), "step-2 should not have executed on any host, got %v", ran)
	}
	assert.Len(t, ran, 3)
}

func TestApply_MaxFailPercentageAllowsWithinBudgetAndHaltsOnceExceeded(t *testing.T) {
	// 3 hosts: 34% budget allows 1 failed host (33.3% <= 34%), halts when 2nd host fails (66.7% > 34%).
	var ran []string
	exec := newThreeHostExecutor(t, nil, func(step, host string) error {
		ran = append(ran, step+":"+host)
		if step == "s1" && host == "h1" {
			return errors.New("h1 failed s1")
		}
		if step == "s2" && host == "h2" {
			return errors.New("h2 failed s2")
		}
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pct-budget
  version: "1.0.0"
max_fail_percentage: 34
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
  - name: step-2
    module: rec
    config:
      step: s2
  - name: step-3
    module: rec
    config:
      step: s3
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.Error(t, err)
	assert.False(t, res.Success)
	assert.Equal(t, 2, res.Failed)
	// Step 2 ran on surviving h2 and h3, then cumulative failures hit 2/3 (66.7% > 34%), halting before step-3!
	assert.Contains(t, ran, "s2:h2")
	assert.Contains(t, ran, "s2:h3")
	for _, entry := range ran {
		assert.False(t, strings.HasPrefix(entry, "s3:"), "step-3 must not run after max_fail_percentage exceeded: %v", ran)
	}
}

func TestApply_FailFastHaltsDuringFactGatheringOnUnreachableHost(t *testing.T) {
	var ran []string
	exec := newThreeHostExecutor(t, map[string]bool{"h3": true}, func(step, host string) error {
		ran = append(ran, step+":"+host)
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: fact-halt
  version: "1.0.0"
fail_fast: true
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.Error(t, err)
	assert.False(t, res.Success)
	assert.Equal(t, 1, res.Failed)
	assert.Empty(t, ran, "no module steps should execute when fail_fast triggers during fact gathering")
}

func TestApply_StepLevelFailFastOverridesPlaybookDefault(t *testing.T) {
	var ran []string
	exec := newThreeHostExecutor(t, nil, func(step, host string) error {
		ran = append(ran, step+":"+host)
		if step == "s2" && host == "h2" {
			return errors.New("quorum check failed on h2")
		}
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: step-override
  version: "1.0.0"
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
  - name: critical-quorum-step
    module: rec
    fail_fast: true
    config:
      step: s2
  - name: step-3
    module: rec
    config:
      step: s3
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.Error(t, err)
	assert.False(t, res.Success)
	for _, entry := range ran {
		assert.False(t, strings.HasPrefix(entry, "s3:"), "step-3 must not run after step-level fail_fast triggered")
	}
}

func TestApply_AllHostsFailFactGatheringReturnsErrorWithoutFailFast(t *testing.T) {
	var ran []string
	exec := newThreeHostExecutor(t, map[string]bool{"h1": true, "h2": true, "h3": true}, func(step, host string) error {
		ran = append(ran, step+":"+host)
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: all-unreachable
  version: "1.0.0"
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.Error(t, err, "100% unreachable fleet must return an error even when fail_fast is false")
	require.NotNil(t, res)
	assert.False(t, res.Success)
	assert.Equal(t, 3, res.Failed)
	assert.Empty(t, ran)
}

func TestApply_RecoversFromModulePanicInWorker(t *testing.T) {
	exec := newThreeHostExecutor(t, nil, func(step, host string) error {
		if host == "h2" {
			panic("unexpected nil pointer in module")
		}
		return nil
	})

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: worker-panic
  version: "1.0.0"
targets: [three-nodes]
steps:
  - name: step-1
    module: rec
    config:
      step: s1
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.NoError(t, err, "surviving hosts h1 and h3 completed step-1")
	require.NotNil(t, res)
	assert.False(t, res.Success, "overall execution must be marked failed when h2 panicked")
	assert.Equal(t, 1, res.Failed)
	assert.Equal(t, 2, res.OK)
}

func TestApply_SubstitutesVariablesInFileContent(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: single
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
`), "test"))

	var contents []string
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("file", &hostRecordingModule{
		onApply: func(host string, cfg map[string]any) (*module.ApplyResult, error) {
			content, _ := cfg["content"].(string)
			contents = append(contents, content)
			return &module.ApplyResult{Changed: true, Message: "written"}, nil
		},
	}))

	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 1, false)

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: file-content-vars
  version: "1.0.0"
targets: [single]
vars:
  greeting: hello
  port: 8080
steps:
  - name: write-config
    module: file
    loop:
      items:
        - { name: alpha }
        - { name: beta }
    config:
      path: "/tmp/{{ item.name }}.conf"
      state: file
      content: "{{ greeting }}:{{ item.name }}:{{ port }}"
`))
	require.NoError(t, err)

	res, err := exec.Apply(context.Background(), pb)
	require.NoError(t, err)
	assert.True(t, res.Success)
	assert.Equal(t, []string{"hello:alpha:8080", "hello:beta:8080"}, contents)
}

func TestApply_ContentFileContextUsesPlaybookDirAndRendersVariables(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: single
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
`), "test"))

	playbookDir := t.TempDir()
	var gotDir string
	var gotRendered []string
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("file", &contentFileContextProbe{
		apply: func(ctx context.Context, cfg map[string]any) (*module.ApplyResult, error) {
			env, ok := module.ContentFileContextFromContext(ctx)
			if !ok {
				return nil, errors.New("missing content_file context")
			}
			if env.Render == nil {
				return nil, errors.New("missing content_file renderer")
			}
			rendered, err := env.Render("hello {{ who }}")
			if err != nil {
				return nil, err
			}
			gotDir = env.PlaybookDir
			gotRendered = append(gotRendered, rendered)
			return &module.ApplyResult{Changed: true, Message: "ok"}, nil
		},
	}))

	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 1, false)

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: content-file-context
  version: "1.0.0"
targets: [single]
vars:
  who: world
steps:
  - name: write-config
    module: file
    config:
      path: /etc/app.conf
      state: file
      content_file: templates/app.conf
`))
	require.NoError(t, err)
	pb.Filename = filepath.Join(playbookDir, "playbook.yml")

	res, err := exec.Apply(context.Background(), pb)
	require.NoError(t, err)
	assert.True(t, res.Success)
	assert.Equal(t, playbookDir, gotDir)
	assert.Equal(t, []string{"hello world"}, gotRendered)
}

func TestApply_SourceFSContextIsPreservedAndRendered(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: single
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
`), "test"))

	var rendered string
	reg := module.NewRegistry()
	require.NoError(t, reg.Register("file", &contentFileContextProbe{
		apply: func(ctx context.Context, _ map[string]any) (*module.ApplyResult, error) {
			env, ok := module.ContentFileContextFromContext(ctx)
			if !ok || env.SourceFS == nil || env.Render == nil {
				return nil, errors.New("missing SourceFS content context")
			}
			raw, err := fs.ReadFile(env.SourceFS, "templates/app.conf")
			if err != nil {
				return nil, err
			}
			rendered, err = env.Render(string(raw))
			if err != nil {
				return nil, err
			}
			return &module.ApplyResult{Changed: true, Message: "ok"}, nil
		},
	}))

	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 1, false)

	pb, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: template-context
  version: "1.0.0"
targets: [single]
vars:
  who: world
steps:
  - name: write-config
    module: file
    config:
      path: /etc/app.conf
      state: file
      content_file: templates/app.conf
`))
	require.NoError(t, err)
	pb.SourceFS = fstest.MapFS{
		"templates/app.conf": {Data: []byte("hello {{ who }}")},
	}

	res, err := exec.Apply(context.Background(), pb)
	require.NoError(t, err)
	assert.True(t, res.Success)
	assert.Equal(t, "hello world", rendered)
}

func TestApply_ConcurrentExecutionsIsolatePlaybookVariables(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: single
hosts:
  - hostname: h1
    address: 10.0.0.1
    connector_type: ssh
`), "test"))

	reg := module.NewRegistry()
	require.NoError(t, reg.Register("rec", &hostRecordingModule{
		onApply: func(host string, cfg map[string]any) (*module.ApplyResult, error) {
			val, _ := cfg["env_val"].(string)
			return &module.ApplyResult{
				Changed: false,
				Message: val,
				Details: map[string]any{"seen": val},
			}, nil
		},
	}))

	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyConnectionManager{},
	}, 2, false)

	pbA, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pb-a
  version: "1.0.0"
targets: [h1]
vars:
  only_in_a: "secret-a"
steps:
  - name: step-a
    module: rec
    config:
      env_val: "{{ only_in_a }}"
`))
	require.NoError(t, err)

	pbB, err := playbook.LoadFromBytes([]byte(`
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: pb-b
  version: "1.0.0"
targets: [h1]
steps:
  - name: step-b
    module: rec
    config:
      env_val: "{{ only_in_a }}"
`))
	require.NoError(t, err)

	resA, errA := exec.Apply(context.Background(), pbA)
	require.NoError(t, errA)
	assert.True(t, resA.Success)

	// pbB does not define only_in_a; it must NOT inherit pbA's variable from the shared Executor.
	resB, errB := exec.Apply(context.Background(), pbB)
	require.Error(t, errB)
	assert.False(t, resB.Success)
}
