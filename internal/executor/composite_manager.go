package executor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
)

// CompositeManager allows routing connection requests to the appropriate manager
// based on the host's configuration in the inventory.
type CompositeManager struct {
	managers map[connector.ConnectionType]connector.Manager
	invMgr   *inventory.MultiInventoryManager
}

// NewCompositeManager creates a new CompositeManager
func NewCompositeManager(invMgr *inventory.MultiInventoryManager, managers map[connector.ConnectionType]connector.Manager) *CompositeManager {
	return &CompositeManager{
		managers: managers,
		invMgr:   invMgr,
	}
}

// Connect establishes a connection to a host.
// Note: This implementation might need to infer the connector type from the config or defaults if not explicit.
func (m *CompositeManager) Connect(ctx context.Context, config connector.ConnectionConfig) (connector.Connection, error) {
	// Connect usually requires knowing the target type.
	// Validating against all managers or a default is complex.
	// Ideally, Connect is called by specific logic.
	// But for our usage, we rely heavily on GetConnection routing for Playbooks.
	return nil, fmt.Errorf("CompositeManager.Connect not fully implemented; use GetConnection")
}

// GetConnection retrieves an existing connection by host ID, routing to the correct manager
func (m *CompositeManager) GetConnection(hostID string) (connector.Connection, error) {
	host, err := m.invMgr.GetHost(hostID)
	if err != nil {
		// "localhost" is always resolvable as a local connection, even when no
		// inventory defines it (pull agent, inventory-less playbooks)
		if hostID == "localhost" {
			if mgr, ok := m.managers[connector.ConnectionTypeLocal]; ok {
				return mgr.GetConnection(hostID)
			}
			return nil, fmt.Errorf("no connection manager found for type: local")
		}
		return nil, fmt.Errorf("failed to resolve host %s: %w", hostID, err)
	}

	connType := connector.ConnectionType(host.ConnectorType)
	if connType == "" {
		// Default to SSH if not specified
		connType = connector.ConnectionTypeSSH
	}

	manager, ok := m.managers[connType]
	if !ok {
		return nil, fmt.Errorf("no connection manager found for type: %s", connType)
	}

	return manager.GetConnection(hostID)
}

// CloseConnection closes a specific connection
func (m *CompositeManager) CloseConnection(hostID string) error {
	// We need to know which manager owns this host to close it efficiently.
	// We could iterate, or lookup the host again.
	host, err := m.invMgr.GetHost(hostID)
	if err != nil {
		// Try to close on all managers to be safe
		var errs []error
		for _, ct := range slices.Sorted(maps.Keys(m.managers)) {
			if err := m.managers[ct].CloseConnection(hostID); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}

	connType := connector.ConnectionType(host.ConnectorType)
	if connType == "" {
		connType = connector.ConnectionTypeSSH
	}

	if mgr, ok := m.managers[connType]; ok {
		return mgr.CloseConnection(hostID)
	}

	return nil
}

// CloseAll closes all connections in all managers
func (m *CompositeManager) CloseAll() error {
	var errs []error
	for _, ct := range slices.Sorted(maps.Keys(m.managers)) {
		if err := m.managers[ct].CloseAll(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Type returns a placeholder type
func (m *CompositeManager) Type() connector.ConnectionType {
	return "composite"
}
