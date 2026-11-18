package builtin

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestWindowsScheduleFromCron(t *testing.T) {
	tests := []struct {
		name string
		cfg  *CronConfig
		want windowsTaskSchedule
		ok   bool
	}{
		{
			name: "empty fields mean every minute",
			cfg:  &CronConfig{},
			want: windowsTaskSchedule{frequency: "MINUTE", modifier: "1"},
			ok:   true,
		},
		{
			name: "every five minutes",
			cfg:  &CronConfig{Schedule: "*/5 * * * *"},
			want: windowsTaskSchedule{frequency: "MINUTE", modifier: "5"},
			ok:   true,
		},
		{
			name: "daily at 04:30 via fields",
			cfg:  &CronConfig{Minute: "30", Hour: "4"},
			want: windowsTaskSchedule{frequency: "DAILY", startTime: "04:30"},
			ok:   true,
		},
		{
			name: "weekly monday at 04:30",
			cfg:  &CronConfig{Minute: "30", Hour: "4", Weekday: "1"},
			want: windowsTaskSchedule{frequency: "WEEKLY", startTime: "04:30", day: "MON"},
			ok:   true,
		},
		{
			name: "weekly sunday via schedule string",
			cfg:  &CronConfig{Schedule: "30 4 * * sun"},
			want: windowsTaskSchedule{frequency: "WEEKLY", startTime: "04:30", day: "SUN"},
			ok:   true,
		},
		{
			name: "monthly on the 15th",
			cfg:  &CronConfig{Schedule: "30 4 15 * *"},
			want: windowsTaskSchedule{frequency: "MONTHLY", startTime: "04:30", day: "15"},
			ok:   true,
		},
		{
			name: "hour intervals cannot pin the minute",
			cfg:  &CronConfig{Schedule: "30 */2 * * *"},
			ok:   false,
		},
		{
			name: "minute lists unsupported",
			cfg:  &CronConfig{Schedule: "1,2 * * * *"},
			ok:   false,
		},
		{
			name: "month-bound schedules unsupported",
			cfg:  &CronConfig{Schedule: "30 4 * 3 *"},
			ok:   false,
		},
		{
			name: "malformed schedule string",
			cfg:  &CronConfig{Schedule: "junk"},
			ok:   false,
		},
		{
			name: "out of range hour",
			cfg:  &CronConfig{Minute: "30", Hour: "24"},
			ok:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := windowsScheduleFromCron(tt.cfg)
			assert.Equal(t, tt.ok, ok)
			if tt.ok {
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestCronApply_WindowsPresentUsesSchtasks(t *testing.T) {
	// Regression: Apply's present branch ran Unix crontab commands on
	// Windows hosts while Plan inspected the schtasks task.
	conn := &commandRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "schtasks /Query", result: &connector.CommandResult{ExitCode: 1, Stderr: "ERROR: The system cannot find the file specified."}},
	}}}
	m := NewCronModule(&fakeManager{conn: conn}, logger.New())

	res, err := m.Apply(context.Background(), map[string]any{
		"_host":           "win1",
		"_host_os_family": "windows",
		"name":            "anthesis-test",
		"state":           "present",
		"minute":          "30",
		"hour":            "4",
		"job":             "echo hello",
	})

	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Contains(t, res.Message, "Created scheduled task anthesis-test")

	require.Len(t, conn.commands, 2)
	assert.Contains(t, conn.commands[0], `schtasks /Query /TN "anthesis-test"`)
	assert.Contains(t, conn.commands[1], `schtasks /Create /F /TN "anthesis-test" /SC DAILY /ST 04:30 /TR "echo hello"`)
}

func TestCronPlanAndApplyAgree_WindowsUnmappableSchedule(t *testing.T) {
	// A schedule schtasks cannot represent must fail in BOTH plan and
	// apply, instead of plan promising a change apply cannot make.
	config := map[string]any{
		"_host":           "win1",
		"_host_os_family": "windows",
		"name":            "anthesis-test",
		"state":           "present",
		"schedule":        "1,2 * * * *",
		"job":             "echo hello",
	}
	m := NewCronModule(&fakeManager{conn: &fakeConn{}}, logger.New())

	_, planErr := m.Plan(context.Background(), config)
	require.Error(t, planErr)
	assert.Contains(t, planErr.Error(), "cannot be represented as a Windows scheduled task")

	_, applyErr := m.Apply(context.Background(), config)
	require.Error(t, applyErr)
	assert.Contains(t, applyErr.Error(), "cannot be represented as a Windows scheduled task")
}

func TestCronPlan_StateReadFailureAssumesChange(t *testing.T) {
	// Regression: plan-time crontab reads run without the sudo password the
	// executor only attaches at apply time; a failed privileged read used to
	// fail the whole plan instead of predicting the change apply verifies.
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "crontab -l", result: &connector.CommandResult{ExitCode: 1, Stderr: "must be privileged to use -u"}},
	}}
	m := NewCronModule(&fakeManager{conn: conn}, logger.New())

	res, err := m.Plan(context.Background(), map[string]any{
		"_host":  "web1",
		"name":   "anthesis-cron-test",
		"state":  "present",
		"user":   "root",
		"minute": "30",
		"hour":   "4",
		"job":    "echo hello",
	})

	require.NoError(t, err)
	assert.True(t, res.WillChange)
	assert.Contains(t, res.Changes, "Create cron job anthesis-cron-test")
}

func TestCronPlanAndApplyAgree_UnixAlreadyAbsent(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "crontab -l", result: &connector.CommandResult{ExitCode: 1, Stderr: "no crontab for fakeuser"}},
	}}
	m := NewCronModule(&fakeManager{conn: conn}, logger.New())
	config := map[string]any{
		"_host": "web1",
		"name":  "anthesis-cron-test",
		"state": "absent",
		"job":   "echo hello",
	}

	planRes, err := m.Plan(context.Background(), config)
	require.NoError(t, err)
	assert.False(t, planRes.WillChange)
	assert.Contains(t, planRes.Changes, "Cron job anthesis-cron-test is absent")

	applyRes, err := m.Apply(context.Background(), config)
	require.NoError(t, err)
	assert.False(t, applyRes.Changed)
	assert.Contains(t, applyRes.Message, "already absent")
}
