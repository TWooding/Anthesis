package module

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistry(t *testing.T) {
	registry := NewRegistry()

	t.Run("register and get module", func(t *testing.T) {
		testModule := &DebugModule{}
		err := registry.Register("test/module", testModule)
		require.NoError(t, err)

		retrieved, err := registry.Get("test/module")
		require.NoError(t, err)
		assert.Equal(t, testModule, retrieved)
	})

	t.Run("duplicate registration", func(t *testing.T) {
		testModule := &DebugModule{}
		err := registry.Register("duplicate", testModule)
		require.NoError(t, err)

		err = registry.Register("duplicate", testModule)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "already registered")
	})

	t.Run("get non-existent module", func(t *testing.T) {
		_, err := registry.Get("non-existent")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("list modules", func(t *testing.T) {
		types := registry.List()
		assert.Contains(t, types, "anthesis.io/debug") // Built-in module
	})
}

func TestDebugModule(t *testing.T) {
	module := &DebugModule{}
	ctx := context.Background()

	t.Run("module info", func(t *testing.T) {
		assert.Equal(t, "debug", module.Name())
		assert.Equal(t, "1.0.0", module.Version())
	})

	t.Run("validate config", func(t *testing.T) {
		validConfig := map[string]interface{}{
			"message": "test message",
		}
		err := module.Validate(validConfig)
		assert.NoError(t, err)

		invalidConfig := "not a map"
		err = module.Validate(invalidConfig)
		assert.Error(t, err)
	})

	t.Run("plan execution", func(t *testing.T) {
		config := map[string]interface{}{
			"message": "test message",
		}

		plan, err := module.Plan(ctx, config)
		require.NoError(t, err)
		assert.False(t, plan.WillChange)
		assert.Len(t, plan.Changes, 1)
	})

	t.Run("apply execution", func(t *testing.T) {
		config := map[string]interface{}{
			"message": "test message",
		}

		result, err := module.Apply(ctx, config)
		require.NoError(t, err)
		assert.False(t, result.Changed)
		assert.Equal(t, "test message", result.Message)
		assert.Equal(t, config, result.Details)
	})

	t.Run("apply with default message", func(t *testing.T) {
		config := map[string]interface{}{}

		result, err := module.Apply(ctx, config)
		require.NoError(t, err)
		assert.Equal(t, "Debug module executed", result.Message)
	})
}
