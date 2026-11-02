package connector

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/logger"
)

func TestEscalationContextRoundTrip(t *testing.T) {
	ctx := context.Background()

	// No escalation declared.
	_, present := EscalationFromContext(ctx)
	assert.False(t, present)
	assert.False(t, EscalationForbidden(ctx))

	// Declared escalation.
	cfg := &EscalationConfig{Method: "sudo", User: "deploy", Password: "secret"}
	ctx = WithEscalation(ctx, cfg)
	got, present := EscalationFromContext(ctx)
	assert.True(t, present)
	require.NotNil(t, got)
	assert.Equal(t, "deploy", got.User)
	assert.Equal(t, "secret", got.Password)
	assert.False(t, EscalationForbidden(ctx))

	// Forbidden sentinel: present but nil.
	ctx = WithEscalation(context.Background(), nil)
	got, present = EscalationFromContext(ctx)
	assert.True(t, present)
	assert.Nil(t, got)
	assert.True(t, EscalationForbidden(ctx))
}

func TestLocalExecuteEscalatedCommandForbidden(t *testing.T) {
	mgr := NewLocalManager(logger.New())
	conn, err := mgr.GetConnection("localhost")
	require.NoError(t, err)

	// as: none → every escalated execution is refused before any command runs.
	ctx := WithEscalation(context.Background(), nil)
	_, err = conn.ExecuteEscalatedCommand(ctx, "whoami", EscalationConfig{Method: "sudo"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrEscalationForbidden))
}
