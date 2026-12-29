package executor

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

func TestNewDateTimeFactsFormatsUTC(t *testing.T) {
	input := time.Date(2026, 12, 29, 15, 45, 12, 0, time.FixedZone("CET", 3600))

	got := newDateTimeFacts(input)

	assert.Equal(t, DateTimeFacts{
		ISO8601:           "2026-12-29T14:45:12Z",
		ISO8601BasicShort: "20261229T144512",
		Epoch:             input.UTC().Unix(),
		Date:              "2026-12-29",
		Time:              "14:45:12",
	}, got)
}

func TestSystemFactsToMapIncludesDateTime(t *testing.T) {
	input := time.Date(2026, 12, 29, 15, 45, 12, 0, time.FixedZone("CET", 3600))
	facts := &SystemFacts{
		DateTime: newDateTimeFacts(input),
	}

	dateTime, ok := facts.ToMap()["date_time"].(map[string]any)
	require.True(t, ok, "date_time must be a nested map so facts.date_time.<field> can be traversed")
	assert.Equal(t, "2026-12-29T14:45:12Z", dateTime["iso8601"])
	assert.Equal(t, "20261229T144512", dateTime["iso8601_basic_short"])
	assert.Equal(t, input.UTC().Unix(), dateTime["epoch"])
	assert.Equal(t, "2026-12-29", dateTime["date"])
	assert.Equal(t, "14:45:12", dateTime["time"])

	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterVariable("facts", facts.ToMap())
	res, err := vs.Substitute(map[string]any{
		"backup": "data-{{ facts.date_time.iso8601_basic_short }}.tar.gz",
	})
	require.NoError(t, err)
	assert.Equal(t, "data-20261229T144512.tar.gz", res["backup"])
}

func TestCollectFactsIncludesDateTime(t *testing.T) {
	before := time.Now().UTC().Add(-time.Second)
	facts, err := NewFactsCollector(logger.New()).CollectFacts(context.Background(), &inventory.Host{
		ID:            "localhost",
		ConnectorType: string(connector.ConnectionTypeLocal),
	}, &dummyConnection{})
	after := time.Now().UTC().Add(time.Second)

	require.NoError(t, err)
	parsed, err := time.Parse(time.RFC3339, facts.DateTime.ISO8601)
	require.NoError(t, err)
	assert.False(t, parsed.Before(before), "iso8601 must not be before fact collection")
	assert.False(t, parsed.After(after), "iso8601 must not be after fact collection")
	assert.Equal(t, parsed.Unix(), facts.DateTime.Epoch)
	assert.Equal(t, parsed.Format("20060102T150405"), facts.DateTime.ISO8601BasicShort)
	assert.Equal(t, parsed.Format("2006-01-02"), facts.DateTime.Date)
	assert.Equal(t, parsed.Format("15:04:05"), facts.DateTime.Time)
}

func TestCollectFactsForHosts_DateTimeAvailableWhenConnectionFails(t *testing.T) {
	log := logger.New()
	exec := New(log, inventory.NewMultiInventoryManager(log), module.NewRegistry(), map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &refusingManager{},
	}, 1, false)
	host := &inventory.Host{ID: "h1", Address: "10.0.0.1", ConnectorType: "ssh"}

	_, result := exec.collectFactsForHosts(context.Background(), nil, []*inventory.Host{host})
	require.Equal(t, []string{"h1"}, result.FailedHosts)

	registered, ok := exec.variableSubstitutor.GetVariable("host_h1_facts")
	require.True(t, ok)
	factsMap, ok := registered.(map[string]any)
	require.True(t, ok)
	dateTime, ok := factsMap["date_time"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, dateTime["iso8601"])
	assert.NotEmpty(t, dateTime["iso8601_basic_short"])
	assert.Greater(t, dateTime["epoch"], int64(0))
}
