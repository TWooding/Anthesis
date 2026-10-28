package executor

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/condition"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/playbook"
)

func TestSystemFactsToMap_IncludesTagsAsNestedMap(t *testing.T) {
	facts := &SystemFacts{Tags: map[string]string{"env": "prod", "role": "web"}}

	tags, ok := facts.ToMap()["tags"].(map[string]interface{})

	require.True(t, ok, "tags must be a map[string]interface{} so facts.tags.<key> can be traversed")
	assert.Equal(t, map[string]interface{}{"env": "prod", "role": "web"}, tags)
}

func TestSystemFactsToMap_WithoutTagsHasEmptyTagsMap(t *testing.T) {
	tags, ok := (&SystemFacts{}).ToMap()["tags"].(map[string]interface{})

	require.True(t, ok, "a host without tags must still have facts.tags, so a missing key reports the available tags")
	assert.Empty(t, tags)
}

func TestSystemFactsTags_AreUsableInWhenConditions(t *testing.T) {
	vars := map[string]interface{}{
		"facts": (&SystemFacts{Tags: map[string]string{"env": "prod"}}).ToMap(),
	}

	isProd, err := condition.EvaluateWithVariables("facts.tags.env == 'prod'", vars)
	require.NoError(t, err)
	isDev, err := condition.EvaluateWithVariables("facts.tags.env == 'dev'", vars)
	require.NoError(t, err)

	assert.True(t, isProd)
	assert.False(t, isDev)
}

func TestCollectFacts_IncludesHostTags(t *testing.T) {
	host := &inventory.Host{ID: "h1", ConnectorType: "ssh", Tags: map[string]string{"env": "dev"}}

	facts, err := NewFactsCollector(logger.New()).CollectFacts(context.Background(), host, &dummyConnection{})

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, facts.Tags)
}

type refusingManager struct{ dummyManager }

func (m *refusingManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	return nil, errors.New("connection refused")
}

func TestCollectFactsForHosts_TagsStayAvailableWhenConnectionFails(t *testing.T) {
	log := logger.New()
	exec := New(log, inventory.NewMultiInventoryManager(log), module.NewRegistry(), map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &refusingManager{},
	}, 1, false)
	host := &inventory.Host{ID: "h1", Address: "10.0.0.1", ConnectorType: "ssh", Tags: map[string]string{"env": "dev"}}

	_, result := exec.collectFactsForHosts(context.Background(), nil, []*inventory.Host{host})

	require.Equal(t, []string{"h1"}, result.FailedHosts, "the connection must have failed for this test to mean anything")
	registered, ok := exec.variableSubstitutor.GetVariable("host_h1_facts")
	require.True(t, ok)
	tags, ok := registered.(map[string]interface{})["tags"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "dev", tags["env"])
}

func TestPlan_SubstitutesHostTagsFromFacts(t *testing.T) {
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(`---
apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: lab
hosts:
  - hostname: tagged-local
    address: 127.0.0.1
    connector_type: local
    tags:
      env: prod
`), "test"))

	reg := module.NewRegistry()
	capture := &capturingModule{}
	require.NoError(t, reg.Register("capture", capture))
	exec := New(log, invMgr, reg, map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeLocal: connector.NewLocalManager(log),
	}, 1, false)

	pb := &playbook.Playbook{
		Metadata: playbook.Metadata{Name: "tags", Version: "1.0.0"},
		Targets:  []string{"lab"},
		Steps: []playbook.Step{{
			Module: "capture",
			Config: map[string]interface{}{"image": "school-project:{{ facts.tags.env }}"},
		}},
	}

	_, err := exec.Plan(context.Background(), pb)

	require.NoError(t, err)
	require.NotNil(t, capture.plannedConfig)
	assert.Equal(t, "school-project:prod", capture.plannedConfig["image"])
}
