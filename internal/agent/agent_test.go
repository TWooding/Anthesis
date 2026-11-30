package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

type agentNoopModule struct{}

func (m *agentNoopModule) Name() string    { return "noop" }
func (m *agentNoopModule) Version() string { return "0.0" }
func (m *agentNoopModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	return &module.ApplyResult{Changed: false, Message: "noop"}, nil
}
func (m *agentNoopModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	return &module.PlanResult{WillChange: false}, nil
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

func TestAgentRunOnce_LoadsBundledInventoryAndPlansLocalHost(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)

	reg := module.NewRegistry()
	require.NoError(t, reg.Register("noop", &agentNoopModule{}))

	exec := executor.New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(log),
	}, 1, false)

	src := filepath.Join(t.TempDir(), "source.yaml")
	require.NoError(t, os.WriteFile(src, []byte(combinedSource), 0o644))

	a := New(src, time.Minute, invMgr, exec, log)
	require.NoError(t, a.runOnce(context.Background()))

	host, err := invMgr.GetHost("localhost")
	require.NoError(t, err, "inventory bundled in the agent source must be loaded")
	assert.Equal(t, "local", host.ConnectorType)
}

func TestAgentStart_RejectsNonPositiveInterval(t *testing.T) {
	a := New("whatever.yaml", 0, inventory.NewMultiInventoryManager(logger.New()), nil, logger.New())
	err := a.Start(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "interval must be positive")
}

func TestAgentFetchSource_RejectsPlainRemoteHTTP(t *testing.T) {
	log := logger.New()
	a := New("http://example.com/playbook.yaml", time.Minute, inventory.NewMultiInventoryManager(log), nil, log)

	_, err := a.fetchSource(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing insecure remote HTTP source")
}
