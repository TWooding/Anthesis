package module

import (
	"context"
	"fmt"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// TargetHostCtx contains commonly used information extracted from module configuration
type TargetHostCtx struct {
	HostID     string
	OSFamily   string
	IsRemote   bool
	Escalation connector.EscalationConfig
	Connection connector.Connection
}

// GetTargetHostCtx extracts standard host information from the module configuration
// and retrieves the correct connector.Connection.
func GetTargetHostCtx(ctx context.Context, config any, connManager connector.Manager, logger logger.Logger) (*TargetHostCtx, error) {
	configMap, ok := config.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	hostID, hostExists := configMap["_host"].(string)
	targetOS, _ := configMap["_host_os_family"].(string)

	isRemote := hostExists && hostID != "localhost"

	targetCtx := &TargetHostCtx{
		HostID:   hostID,
		OSFamily: targetOS,
		IsRemote: isRemote,
	}
	targetCtx.Escalation = escalationFromContext(ctx)

	var conn connector.Connection
	var err error

	if isRemote {
		if connManager == nil {
			return nil, fmt.Errorf("connection manager not initialized for remote operation")
		}
		conn, err = connManager.GetConnection(hostID)
	} else {
		// Use local connection
		localMgr := connector.NewLocalManager(logger)
		conn, err = localMgr.GetConnection("localhost")
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}

	targetCtx.Connection = conn
	return targetCtx, nil
}

// escalationFromContext resolves the step's escalation config from the
// context. When no escalation context is declared (module invoked outside the
// executor, e.g. unit tests) it falls back to a default sudo config, matching
// the pre-context behavior. A forbidden step gets the zero config; combined
// with the connector-level guard, any ExecuteEscalatedCommand call then fails
// with connector.ErrEscalationForbidden.
func escalationFromContext(ctx context.Context) connector.EscalationConfig {
	if connector.EscalationForbidden(ctx) {
		return connector.EscalationConfig{}
	}
	if esc, ok := connector.EscalationFromContext(ctx); ok && esc != nil {
		resolved := *esc
		if resolved.Method == "" {
			resolved.Method = "sudo"
		}
		return resolved
	}
	return connector.EscalationConfig{Method: "sudo"}
}

// HandlerEscalation returns the escalation config for modules that attach
// escalation to per-command handlers (file, copy). It returns nil when the
// step forbids escalation so handlers fall back to plain execution.
func HandlerEscalation(ctx context.Context) *connector.EscalationConfig {
	if connector.EscalationForbidden(ctx) {
		return nil
	}
	esc := escalationFromContext(ctx)
	return &esc
}
