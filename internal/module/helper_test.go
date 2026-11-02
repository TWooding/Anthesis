package module

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func TestGetTargetHostCtxEscalationFromContext(t *testing.T) {
	log := logger.New()
	config := map[string]any{"_host": "localhost"}

	// No escalation context (module invoked outside the executor) →
	// legacy default: sudo with an empty password.
	hostCtx, err := GetTargetHostCtx(context.Background(), config, nil, log)
	require.NoError(t, err)
	assert.Equal(t, "sudo", hostCtx.Escalation.Method)
	assert.Empty(t, hostCtx.Escalation.User)
	assert.Empty(t, hostCtx.Escalation.Password)

	// Declared context: fully propagated, including the target user.
	ctx := connector.WithEscalation(context.Background(), &connector.EscalationConfig{
		Method:   "sudo",
		User:     "deploy",
		Password: "secret",
	})
	hostCtx, err = GetTargetHostCtx(ctx, config, nil, log)
	require.NoError(t, err)
	assert.Equal(t, "sudo", hostCtx.Escalation.Method)
	assert.Equal(t, "deploy", hostCtx.Escalation.User)
	assert.Equal(t, "secret", hostCtx.Escalation.Password)

	// Empty method defaults to sudo.
	ctx = connector.WithEscalation(context.Background(), &connector.EscalationConfig{User: "x"})
	hostCtx, err = GetTargetHostCtx(ctx, config, nil, log)
	require.NoError(t, err)
	assert.Equal(t, "sudo", hostCtx.Escalation.Method)

	// Forbidden step: zero escalation. Any ExecuteEscalatedCommand call on the
	// connection is rejected by the connector-level guard.
	ctx = connector.WithEscalation(context.Background(), nil)
	hostCtx, err = GetTargetHostCtx(ctx, config, nil, log)
	require.NoError(t, err)
	assert.Equal(t, connector.EscalationConfig{}, hostCtx.Escalation)
}
