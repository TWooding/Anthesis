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
	configMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	hostID, hostExists := configMap["_host"].(string)
	targetOS, _ := configMap["_host_os_family"].(string)
	hostPassword, _ := configMap["_host_password"].(string)

	isRemote := hostExists && hostID != "localhost"

	targetCtx := &TargetHostCtx{
		HostID:   hostID,
		OSFamily: targetOS,
		IsRemote: isRemote,
		Escalation: connector.EscalationConfig{
			Method:   "sudo",
			Password: hostPassword,
		},
	}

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
