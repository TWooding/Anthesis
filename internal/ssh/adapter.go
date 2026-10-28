package ssh

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/twooding/anthesis/internal/connector"
)

// Ensure ConnectionManager implements connector.Manager interface
var _ connector.Manager = (*ConnectionManager)(nil)

// Type returns the connector type
func (cm *ConnectionManager) Type() connector.ConnectionType {
	return connector.ConnectionTypeSSH
}

// Connect establishes an SSH connection (connector.Manager interface)
func (cm *ConnectionManager) Connect(ctx context.Context, cfg connector.ConnectionConfig) (connector.Connection, error) {
	// Convert generic config to SSH-specific config
	sshConfig := ConnectionConfig{
		HostID:          cfg.HostID,
		Host:            cfg.Host,
		Port:            cfg.Port,
		User:            cfg.User,
		Password:        cfg.Password,
		PrivateKeyPath:  cfg.PrivateKeyPath,
		PrivateKeyData:  cfg.PrivateKeyData,
		Timeout:         cfg.Timeout,
		UseAgent:        cfg.UseAgent,
		AuthMethod:      cfg.AuthMethod,
		HostKeyCallback: nil, // Will be set in connection.go
		Insecure:        cfg.Insecure,
		SSHJump:         cfg.SSHJump,
	}

	return cm.connectSSH(ctx, sshConfig, cfg.HostID)
}

// GetConnection retrieves an existing connection (connector.Manager interface)
func (cm *ConnectionManager) GetConnection(hostID string) (connector.Connection, error) {
	return cm.getConnection(hostID)
}

// getConnection is the internal method to retrieve a connection
func (cm *ConnectionManager) getConnection(hostID string) (*Connection, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Log all available connections for debugging
	cm.logger.Debug("Looking for connection", "hostID", hostID)
	for key := range cm.connections {
		cm.logger.Debug("Available connection", "key", key)
	}

	// First try exact match on key
	if conn, exists := cm.connections[hostID]; exists {
		cm.logger.Debug("Found connection by exact key match", "key", hostID)
		return conn, nil
	}

	// Check if we have any connections at all
	if len(cm.connections) == 0 {
		return nil, fmt.Errorf("no connections available in connection manager: %w", connector.ErrConnectionNotFound)
	}

	// Try looking up by host instead of full key. Never fall back to an
	// unrelated connection: a host that failed to connect must not run on
	// another host's connection, which has a different user and machine.
	for key, conn := range cm.connections {
		if conn.host == hostID {
			cm.logger.Debug("Found connection by host match", "key", key, "host", hostID)
			return conn, nil
		}

		// Try as substring of key (user@hostID:port)
		if strings.Contains(key, "@"+hostID+":") {
			cm.logger.Debug("Found connection by substring match", "key", key, "hostID", hostID)
			return conn, nil
		}
	}

	// Log all available connections for debugging errors
	keys := make([]string, 0, len(cm.connections))
	for key := range cm.connections {
		keys = append(keys, key)
	}
	return nil, fmt.Errorf("%w for host: %s (available connections: %v)", connector.ErrConnectionNotFound, hostID, keys)
}

// connectSSH is the internal SSH-specific connection method
func (cm *ConnectionManager) connectSSH(ctx context.Context, config ConnectionConfig, hostID string) (*Connection, error) {
	key := hostID
	if key == "" {
		key = fmt.Sprintf("%s@%s:%d", config.User, config.Host, config.Port)
		if len(config.SSHJump) > 0 {
			var jumps string
			for _, j := range config.SSHJump {
				jumps += fmt.Sprintf(",%s@%s:%d", j.User, j.Host, j.Port)
			}
			key += ";jump=" + jumps
		}
	}

	// Check for an existing live connection under the shared lock only.
	cm.mutex.RLock()
	if conn, exists := cm.connections[key]; exists && conn != nil && conn.IsAlive() {
		cm.mutex.RUnlock()
		cm.logger.Debug("Reusing existing SSH connection", "key", key)
		return conn, nil
	}
	cm.mutex.RUnlock()

	// Dial outside the manager lock: createConnection performs network I/O
	// (ssh.Dial) and must not block other pool operations.
	cm.logger.Debug("Connecting to SSH", "key", key, "host", config.Host, "user", config.User)
	conn, err := cm.createConnection(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create SSH connection: %w", err)
	}

	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Re-check under the exclusive lock: another goroutine may have
	// established the same connection while we were dialing. The loser is
	// closed in the background.
	if existingConn, exists := cm.connections[key]; exists && existingConn != nil && existingConn.IsAlive() {
		cm.logger.Debug("Reusing existing SSH connection (created concurrently)", "key", key)
		go conn.Close()
		return existingConn, nil
	}

	cm.connections[key] = conn
	cm.logger.Debug("SSH connection stored", "key", key, "total_connections", len(cm.connections))
	return conn, nil
}

// CloseConnection closes a specific connection (connector.Manager interface)
func (cm *ConnectionManager) CloseConnection(hostID string) error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	if conn, exists := cm.connections[hostID]; exists {
		err := conn.Close()
		delete(cm.connections, hostID)
		return err
	}

	return fmt.Errorf("%w: %s", connector.ErrConnectionNotFound, hostID)
}

// CloseAll closes all connections (connector.Manager interface) and removes
// the manager from the live-manager registry.
func (cm *ConnectionManager) CloseAll() error {
	defer cm.deregister()

	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	var lastErr error
	for key, conn := range cm.connections {
		if err := conn.Close(); err != nil {
			lastErr = err
			cm.logger.Error("Failed to close connection", "key", key, "error", err)
		}
		delete(cm.connections, key)
	}

	return lastErr
}

// liveManagers tracks every ConnectionManager created in this process.
// The registry exists so interrupt cleanup can reach all live SSH managers
// without the library installing its own signal handlers or calling os.Exit:
// cmd/anthesis drives shutdown through CloseAllRegistered instead.
var (
	liveManagersMu sync.Mutex
	liveManagers   = make(map[*ConnectionManager]struct{})
)

// register adds the manager to the live-manager registry.
func (cm *ConnectionManager) register() {
	liveManagersMu.Lock()
	defer liveManagersMu.Unlock()
	liveManagers[cm] = struct{}{}
}

// deregister removes the manager from the live-manager registry.
func (cm *ConnectionManager) deregister() {
	liveManagersMu.Lock()
	defer liveManagersMu.Unlock()
	delete(liveManagers, cm)
}

// CloseAllRegistered closes all connections held by every live
// ConnectionManager in this process. It is intended for interrupt-driven
// shutdown in cmd/anthesis; the ssh package itself never installs signal
// handlers or exits the process.
func CloseAllRegistered() error {
	liveManagersMu.Lock()
	managers := make([]*ConnectionManager, 0, len(liveManagers))
	for cm := range liveManagers {
		managers = append(managers, cm)
	}
	liveManagersMu.Unlock()

	var lastErr error
	for _, cm := range managers {
		if err := cm.CloseAll(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}
