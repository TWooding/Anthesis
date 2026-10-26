package executor

import (
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/ssh"
)

// sshConnectFailureDiagnostic picks the diagnostic that matches why an SSH
// connection failed, so host key problems are not reported as bad credentials.
func sshConnectFailureDiagnostic(hostID, authMethod string, err error) *diagnostic.Diagnostic {
	switch {
	case ssh.IsHostKeyError(err):
		return diagnostic.ConnectionHostKeyError(hostID, err)
	case ssh.IsKnownHostsError(err):
		return diagnostic.ConnectionKnownHostsError(hostID, err)
	default:
		return diagnostic.ConnectionAuthError(hostID, authMethod, err)
	}
}
