package builtin

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestUserPlanAndApplyAgree(t *testing.T) {
	// Regression: Apply re-ran usermod with every configured field on each
	// run (reporting a change), while Plan compared fields and reported none.
	passwd := "deploy:x:999:999::/home/deploy:/usr/sbin/nologin"

	tests := []struct {
		name        string
		shell       string
		wantChange  bool
		wantPlan    []string
		wantCommand []string
	}{
		{
			name:        "matching account is a no-op",
			shell:       "/usr/sbin/nologin",
			wantChange:  false,
			wantPlan:    []string{"Ensure user deploy exists with correct properties"},
			wantCommand: nil,
		},
		{
			name:        "only the differing field is modified",
			shell:       "/bin/bash",
			wantChange:  true,
			wantPlan:    []string{"Change shell from /usr/sbin/nologin to /bin/bash"},
			wantCommand: []string{"usermod -s '/bin/bash' 'deploy'"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
				{contains: "id -u deploy", result: &connector.CommandResult{ExitCode: 0, Stdout: "999"}},
				{contains: "getent passwd deploy", result: &connector.CommandResult{ExitCode: 0, Stdout: passwd}},
				{contains: "id -gn deploy", result: &connector.CommandResult{ExitCode: 0, Stdout: "deploy"}},
			}}}
			m := NewUserModule(&fakeManager{conn: conn}, logger.New())
			config := map[string]any{
				"_host":           "web1",
				"_host_os_family": "linux",
				"name":            "deploy",
				"shell":           tt.shell,
				"create_home":     false,
			}

			plan, err := m.Plan(context.Background(), config)
			require.NoError(t, err)
			assert.Equal(t, tt.wantChange, plan.WillChange)
			assert.Equal(t, tt.wantPlan, plan.Changes)

			res, err := m.Apply(context.Background(), config)
			require.NoError(t, err)
			assert.Equal(t, tt.wantChange, res.Changed, "Apply must agree with Plan")
			assert.Equal(t, tt.wantCommand, conn.escalatedCommands)
		})
	}
}

func TestUserPlan_OmittedStateDefaultsToPresent(t *testing.T) {
	// Regression: parseConfig overwrote the "present" default with "" when
	// state was omitted, so neither Plan nor Apply did anything.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "id -u deploy", result: &connector.CommandResult{ExitCode: 1}},
	}}
	m := NewUserModule(&fakeManager{conn: conn}, logger.New())

	plan, err := m.Plan(context.Background(), map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"name":            "deploy",
	})

	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.Equal(t, []string{"Create user deploy"}, plan.Changes)
}
