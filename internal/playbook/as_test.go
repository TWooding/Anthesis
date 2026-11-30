package playbook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeAs(t *testing.T) {
	spec, err := normalizeAs(nil)
	require.NoError(t, err)
	assert.Nil(t, spec)

	spec, err = normalizeAs(map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, spec, "empty map should be treated as absent")

	spec, err = normalizeAs("none")
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, AsModeNone, spec.Mode)

	spec, err = normalizeAs("inherit")
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, AsModeInherit, spec.Mode)

	spec, err = normalizeAs(map[string]any{"user": "www-data", "escalate": true})
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, "www-data", spec.User)
	require.NotNil(t, spec.Escalate)
	assert.True(t, *spec.Escalate)

	spec, err = normalizeAs(map[string]any{"method": "doas", "mode": "none"})
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, "doas", spec.Method)
	assert.Equal(t, AsModeNone, spec.Mode)

	_, err = normalizeAs(map[string]any{"password_ref": "prod"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "password_ref")

	_, err = normalizeAs(map[string]any{"mode": "sudo"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "as.mode")

	_, err = normalizeAs(map[string]any{"method": "ninjas"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "as.method")

	// String shorthand: any non-reserved string is a target user.
	spec, err = normalizeAs("root")
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, "root", spec.User)
	assert.Empty(t, spec.Mode)

	spec, err = normalizeAs("deploy")
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.Equal(t, "deploy", spec.User)

	_, err = normalizeAs(42)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'as' must be a map, a user string")
}

func TestResolveStepAsPrecedence(t *testing.T) {
	pb := &Playbook{}
	step := &Step{Name: "s", Module: "shell"}

	// No declarations anywhere.
	res, err := ResolveStepAs(pb, step, "", false)
	require.NoError(t, err)
	assert.False(t, res.Forbidden)
	assert.Empty(t, res.User)
	assert.False(t, res.Escalate)

	// CLI layer applies when nothing else is declared.
	res, err = ResolveStepAs(pb, step, "deploy", true)
	require.NoError(t, err)
	assert.Equal(t, "deploy", res.User)
	assert.True(t, res.Escalate)

	// Playbook layer beats the CLI layer.
	pbUser := &Playbook{As: map[string]any{"user": "app"}}
	res, err = ResolveStepAs(pbUser, step, "deploy", true)
	require.NoError(t, err)
	assert.Equal(t, "app", res.User)
	assert.False(t, res.Escalate)

	// Step layer beats the playbook layer.
	stepUser := &Step{Name: "s", Module: "shell", As: map[string]any{"user": "web"}}
	res, err = ResolveStepAs(pbUser, stepUser, "deploy", true)
	require.NoError(t, err)
	assert.Equal(t, "web", res.User)

	// Step `inherit` defers to the playbook layer.
	stepInherit := &Step{Name: "s", Module: "shell", As: "inherit"}
	res, err = ResolveStepAs(pbUser, stepInherit, "deploy", true)
	require.NoError(t, err)
	assert.Equal(t, "app", res.User)

	// Step-level user shorthand beats the playbook layer and CLI flags.
	stepShorthand := &Step{Name: "s", Module: "shell", As: "svc"}
	res, err = ResolveStepAs(pbUser, stepShorthand, "deploy", true)
	require.NoError(t, err)
	assert.Equal(t, "svc", res.User)

	// Playbook-level none is never overridden by CLI flags.
	pbNone := &Playbook{As: "none"}
	res, err = ResolveStepAs(pbNone, step, "deploy", true)
	require.NoError(t, err)
	assert.True(t, res.Forbidden)

	// Step-level none beats everything.
	stepNone := &Step{Name: "s", Module: "shell", As: "none"}
	res, err = ResolveStepAs(pbNone, stepNone, "deploy", true)
	require.NoError(t, err)
	assert.True(t, res.Forbidden)

	// A step declaration overrides a playbook-level prohibition.
	res, err = ResolveStepAs(pbNone, stepUser, "", false)
	require.NoError(t, err)
	assert.False(t, res.Forbidden)
	assert.Equal(t, "web", res.User)

	// Invalid step as errors and names the offending step.
	stepBad := &Step{Name: "bad-step", Module: "shell", As: map[string]any{"nope": 1}}
	_, err = ResolveStepAs(pb, stepBad, "", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad-step")

	// Escalate + user: user stays the target, escalate is reported.
	stepEsc := &Step{Name: "s", Module: "shell", As: map[string]any{"user": "web", "escalate": true}}
	res, err = ResolveStepAs(pb, stepEsc, "", false)
	require.NoError(t, err)
	assert.Equal(t, "web", res.User)
	assert.True(t, res.Escalate)

	// nil playbook is tolerated.
	res, err = ResolveStepAs(nil, step, "deploy", false)
	require.NoError(t, err)
	assert.Equal(t, "deploy", res.User)
}

func TestLoadPlaybookWithAs(t *testing.T) {
	pb, err := LoadFromBytes([]byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: as-test
  version: "1.0.0"
targets:
  - local
as:
  user: deploy
steps:
  - name: run
    module: shell
    as:
      escalate: true
    config:
      command: whoami
  - name: locked
    module: shell
    as: none
    config:
      command: id
`))
	require.NoError(t, err)
	require.NotNil(t, pb)

	// Step as wins over the playbook layer.
	res, err := ResolveStepAs(pb, &pb.Steps[0], "", false)
	require.NoError(t, err)
	assert.True(t, res.Escalate)
	assert.Empty(t, res.User)

	// Step none wins over the playbook-level user.
	res, err = ResolveStepAs(pb, &pb.Steps[1], "", false)
	require.NoError(t, err)
	assert.True(t, res.Forbidden)

	// A step without as inherits the playbook layer.
	step := &Step{Name: "other", Module: "shell"}
	res, err = ResolveStepAs(pb, step, "", false)
	require.NoError(t, err)
	assert.Equal(t, "deploy", res.User)
}

func TestLoadPlaybookRejectsInvalidAs(t *testing.T) {
	_, err := LoadFromBytes([]byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: as-invalid
  version: "1.0.0"
targets:
  - local
steps:
  - name: bad
    module: shell
    as:
      user: [not, a, string]
    config:
      command: whoami
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "as.user")
}

func TestLoadPlaybookRejectsInvalidPlaybookAs(t *testing.T) {
	_, err := LoadFromBytes([]byte(`apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: as-invalid-pb
  version: "1.0.0"
targets:
  - local
as:
  method: teleport
steps:
  - name: run
    module: shell
    config:
      command: whoami
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "as.method")
}

func TestNormalizeAs_RejectsShellInjectionUser(t *testing.T) {
	for _, bad := range []string{
		"root; id",
		"root echo injected #",
		"-u root",
		"user$(whoami)",
	} {
		_, err := normalizeAs(bad)
		require.Error(t, err, "expected %q to be rejected", bad)
		_, err = normalizeAs(map[string]any{"user": bad})
		require.Error(t, err, "expected map user %q to be rejected", bad)
	}

	// Single template placeholder is allowed at parse time and validated after substitution.
	spec, err := normalizeAs("{{ app_user }}")
	require.NoError(t, err)
	assert.Equal(t, "{{ app_user }}", spec.User)
}

func TestResolveStepAs_ExplicitEscalateFalseForbidsEscalation(t *testing.T) {
	pb := &Playbook{As: map[string]any{"escalate": true}}
	step := &Step{
		Name:   "unprivileged",
		Module: "file",
		As:     map[string]any{"escalate": false},
	}

	res, err := ResolveStepAs(pb, step, "", true)
	require.NoError(t, err)
	assert.False(t, res.Escalate)
	assert.True(t, res.Forbidden, "explicit escalate: false without user must disable escalation")
}
