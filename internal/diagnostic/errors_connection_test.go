package diagnostic

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConnectionKnownHostsError(t *testing.T) {
	cause := errors.New("cannot use known_hosts file /home/u/.ssh/known_hosts: bad line")

	diag := ConnectionKnownHostsError("School-Server-02", cause)

	assert.Equal(t, ErrCodeConnectionFailed, diag.Code)
	assert.Contains(t, diag.Message, "School-Server-02")
	assert.Contains(t, diag.Message, "bad line", "the underlying cause must stay visible")
	assert.Contains(t, diag.Help, "known_hosts")

	advice := diag.Help + "\n" + strings.Join(diag.Notes, "\n") + "\n" + strings.Join(diag.SuggestedFixes, "\n")
	assert.NotContains(t, strings.ToLower(advice), "password", "a known_hosts problem is not a credential problem")
	assert.NotEmpty(t, diag.DocsURL)
}

func TestConnectionHostKeyError(t *testing.T) {
	cause := errors.New("ssh: handshake failed: knownhosts: key mismatch")

	diag := ConnectionHostKeyError("School-Server-02", cause)

	assert.Equal(t, "E303", diag.Code, "must match the E303 entry in docs/v1/usage/error-guide.md")
	assert.Contains(t, diag.Message, "School-Server-02")
	assert.Contains(t, diag.Message, "knownhosts: key mismatch", "the underlying cause must stay visible")

	fixes := strings.Join(diag.SuggestedFixes, "\n")
	assert.Contains(t, fixes, "ssh-keygen -R School-Server-02", "must tell the user how to drop the stale entry")

	advice := diag.Help + "\n" + strings.Join(diag.Notes, "\n") + "\n" + fixes + "\n" + strings.Join(diag.SimilarIssues, "\n")
	assert.NotContains(t, strings.ToLower(advice), "password", "host key failures are not credential problems")
	assert.NotEmpty(t, diag.DocsURL)
}
