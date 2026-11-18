package executor

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

func TestRedactModuleResultPresentation(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "SUPERSECRET123"})
	e := &Executor{variableSubstitutor: vs}

	applyRes := &module.ApplyResult{
		Changed: true,
		Message: "Command executed: login SUPERSECRET123",
		Changes: []string{"Executed: login SUPERSECRET123"},
		Details: map[string]any{
			"command": "echo SUPERSECRET123",
			"stdout":  "ok",
		},
	}
	res := ModuleResult{
		StepName:     "login",
		Success:      true,
		Message:      "Command executed: login SUPERSECRET123",
		ErrorMessage: "failed with SUPERSECRET123",
		Details: map[string]any{
			"nested": map[string]any{"token": "SUPERSECRET123"},
			"list":   []any{"SUPERSECRET123", "kept"},
		},
		HostResults: map[string]any{"web1": applyRes},
	}

	out := e.redactModuleResultPresentation(res)

	assert.NotContains(t, out.Message, "SUPERSECRET123", "message must be masked at rest")
	assert.Contains(t, out.Message, "<redacted:ghcr_pat>")
	assert.NotContains(t, out.ErrorMessage, "SUPERSECRET123")
	assert.NotContains(t, fmt.Sprintf("%v", out.Details), "SUPERSECRET123")
	assert.Contains(t, fmt.Sprintf("%v", out.Details["list"]), "kept", "non-secret detail values survive")

	// HostResults' ApplyResult is redacted in place.
	require.NotNil(t, applyRes)
	assert.NotContains(t, applyRes.Message, "SUPERSECRET123")
	assert.NotContains(t, applyRes.Changes[0], "SUPERSECRET123")
	assert.Equal(t, "ok", applyRes.Details["stdout"])
	assert.Contains(t, applyRes.Details["command"], "<redacted:ghcr_pat>")
}

func TestRedactModuleResultPresentationRedactsErrorsAndDiagnosticData(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{"ghcr_pat": "SUPERSECRET123"})
	e := &Executor{variableSubstitutor: vs}

	diag := diagnostic.ExecutionFailedError("shell", "web1", errors.New("stderr leaked SUPERSECRET123"))
	res := ModuleResult{
		StepName:     "login",
		Success:      false,
		Error:        diag,
		ErrorMessage: diag.Error(),
		Diagnostic:   diag.ToStructuredData(),
	}

	out := e.redactModuleResultPresentation(res)

	require.Error(t, out.Error)
	assert.NotContains(t, out.Error.Error(), "SUPERSECRET123")
	assert.Contains(t, out.Error.Error(), "<redacted:ghcr_pat>")

	var unwrappedDiag *diagnostic.Diagnostic
	require.True(t, errors.As(out.Error, &unwrappedDiag))
	assert.NotContains(t, unwrappedDiag.Render(false), "SUPERSECRET123")

	diagData, ok := out.Diagnostic.(diagnostic.DiagnosticData)
	require.True(t, ok)
	assert.NotContains(t, fmt.Sprintf("%+v", diagData), "SUPERSECRET123")
}

func TestBuildHostScopeIsolatesSecretsAcrossHosts(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	e := &Executor{variableSubstitutor: vs}

	// hostA has a secret; hostB has none.
	hostASecrets := map[string]any{"db_pass": "SECRET_A_ONLY"}
	vs.RegisterSecrets(hostASecrets)
	e.setHostSecrets("hostA", hostASecrets)
	e.setHostSecrets("hostB", nil)

	resA, err := vs.SubstituteWithScope(map[string]any{"v": "{{ secrets.db_pass }}"}, e.buildHostScope("hostA"))
	require.NoError(t, err)
	assert.Equal(t, "SECRET_A_ONLY", resA["v"])

	// hostB must NOT inherit hostA's secret via the global map.
	_, err = vs.SubstituteWithScope(map[string]any{"v": "{{ secrets.db_pass }}"}, e.buildHostScope("hostB"))
	require.Error(t, err, "hostB must not fall back to hostA's secret")

	// A registered variable literally named "secrets" on hostB must not shadow
	// the host's isolated secrets scope.
	vs.RegisterVariable("host_hostB_vars", map[string]any{
		"secrets": map[string]any{"db_pass": "injected"},
	})
	_, err = vs.SubstituteWithScope(map[string]any{"v": "{{ secrets.db_pass }}"}, e.buildHostScope("hostB"))
	require.Error(t, err, "registered variable named 'secrets' must not shadow the secrets namespace")
}

func TestConcurrentPlanAndApplySubstitutionsAreIsolated(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	e := &Executor{variableSubstitutor: vs}

	secs := map[string]any{"ghcr_pat": "SUPERSECRET123"}
	vs.RegisterSecrets(secs)
	e.setHostSecrets("web1", secs)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			scope := e.buildHostScope("web1")
			res, err := vs.SubstituteWithScopeAndPlanMode(map[string]any{"v": "{{ secrets.ghcr_pat }}"}, scope, true)
			assert.NoError(t, err)
			assert.Equal(t, "<redacted:ghcr_pat>", res["v"])
		}()
		go func() {
			defer wg.Done()
			scope := e.buildHostScope("web1")
			res, err := vs.SubstituteWithScope(map[string]any{"v": "{{ secrets.ghcr_pat }}"}, scope)
			assert.NoError(t, err)
			assert.Equal(t, "SUPERSECRET123", res["v"])
		}()
	}
	wg.Wait()
}

func TestRedactStringDeterministicAndSkipsWhitespaceSecrets(t *testing.T) {
	vs := NewVariableSubstitutor(logger.New())
	vs.RegisterSecrets(map[string]any{
		"space_only": "   ",
		"newline":    "\n",
		"z_token":    "SAMEVALUE123",
		"a_token":    "SAMEVALUE123",
	})

	// Whitespace-only values must not corrupt spaces in normal text, and
	// duplicate values must deterministically use the lexically-last key
	// after sorted registration.
	out := vs.RedactString("hello SAMEVALUE123 world")
	assert.Equal(t, "hello <redacted:z_token> world", out)
}
