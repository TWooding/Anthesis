package executor

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/ssh"
)

func TestSSHConnectFailureDiagnostic(t *testing.T) {
	wrap := func(err error) error {
		return fmt.Errorf("failed to create SSH connection: failed to dial SSH: ssh: handshake failed: %w", err)
	}

	tests := []struct {
		name     string
		err      error
		wantCode string
	}{
		{"changed host key", wrap(&knownhosts.KeyError{Want: []knownhosts.KnownKey{{}}}), diagnostic.ErrCodeConnectionHostKey},
		{"revoked host key", wrap(&knownhosts.RevokedError{}), diagnostic.ErrCodeConnectionHostKey},
		{"rejected credentials", wrap(errors.New("ssh: unable to authenticate, attempted methods [none password]")), diagnostic.ErrCodeConnectionAuth},
		{"unusable known_hosts file", fmt.Errorf("failed to create SSH connection: %w", &ssh.KnownHostsError{Path: "/home/u/.ssh/known_hosts", Err: errors.New("bad line")}), diagnostic.ErrCodeConnectionFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diag := sshConnectFailureDiagnostic("School-Server-02", "password", tt.err)

			assert.Equal(t, tt.wantCode, diag.Code)
		})
	}
}
