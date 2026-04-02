package executor

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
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
	result := exec.executeModule(context.Background(), playbook.Step{Module: "fail"}, hosts)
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

	_, _, err := exec.getConnectionManagerAndConfig(host)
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
