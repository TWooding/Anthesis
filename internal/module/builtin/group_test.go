package builtin

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestGroupApply_NewGroupGetsMembers(t *testing.T) {
	// Regression: creating a group skipped member sync, so the next plan
	// reported "Set group members" for a change apply never made.
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "getent group", result: &connector.CommandResult{ExitCode: 2}},
	}}}
	m := NewGroupModule(&fakeManager{conn: conn}, logger.New())
	config := map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"name":            "devs",
		"members":         []any{"alice"},
	}

	plan, err := m.Plan(context.Background(), config)
	require.NoError(t, err)
	assert.Equal(t, []string{"Create group devs", "Set group members to [alice] for group devs"}, plan.Changes)

	res, err := m.Apply(context.Background(), config)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, []string{"groupadd 'devs'", "gpasswd -M 'alice' 'devs'"}, conn.escalatedCommands)
}

func TestGroupApply_MatchingMembersIsNoop(t *testing.T) {
	// Overwrite mode must not rerun gpasswd when membership already matches,
	// mirroring Plan's comparison.
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "getent group", result: &connector.CommandResult{ExitCode: 0, Stdout: "devs:x:1001:bob,alice"}},
	}}}
	m := NewGroupModule(&fakeManager{conn: conn}, logger.New())
	config := map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"name":            "devs",
		"members":         []any{"alice", "bob"},
	}

	plan, err := m.Plan(context.Background(), config)
	require.NoError(t, err)
	assert.False(t, plan.WillChange)

	res, err := m.Apply(context.Background(), config)
	require.NoError(t, err)
	assert.False(t, res.Changed)
	assert.Empty(t, conn.escalatedCommands)
}

func TestGroupPlan_WindowsNonExistentGroupIsAbsentOnExitCode2(t *testing.T) {
	// Regression: WinRM returns ExitCode 2 with err == nil when `net localgroup`
	// finds no such group; Plan used to ignore ExitCode and report "+ Remove group".
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "net localgroup", result: &connector.CommandResult{ExitCode: 2, Stderr: "System error 1376 has occurred.\r\nThe specified local group does not exist.\r\n"}},
	}}
	m := NewGroupModule(&fakeManager{conn: conn}, logger.New())

	plan, err := m.Plan(context.Background(), map[string]any{
		"_host":           "win1",
		"_host_os_family": "windows",
		"name":            "NoSuchGroup",
		"state":           "absent",
	})
	require.NoError(t, err)
	assert.False(t, plan.WillChange)
}
