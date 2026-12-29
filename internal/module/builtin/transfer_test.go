package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/winrm"
)

func TestPlanMetadataEntries(t *testing.T) {
	// Only fields the user specified are compared, mirroring
	// setPermissionsAndOwnership; unknown metadata assumes a change.
	tests := []struct {
		name      string
		cfg       *TransferConfig
		current   *remoteFileMetadata
		wantMode  bool
		wantOwner bool
	}{
		{
			name:      "unknown metadata with mode promises permissions",
			cfg:       &TransferConfig{Mode: "0644"},
			current:   nil,
			wantMode:  true,
			wantOwner: false,
		},
		{
			name:      "matching mode promises nothing",
			cfg:       &TransferConfig{Mode: "0644"},
			current:   &remoteFileMetadata{mode: "644"},
			wantMode:  false,
			wantOwner: false,
		},
		{
			name:      "mismatched mode promises permissions",
			cfg:       &TransferConfig{Mode: "0640"},
			current:   &remoteFileMetadata{mode: "644"},
			wantMode:  true,
			wantOwner: false,
		},
		{
			name:      "owner only compares owner, not group",
			cfg:       &TransferConfig{Owner: "ubuntu"},
			current:   &remoteFileMetadata{mode: "644", owner: "ubuntu", group: "root"},
			wantMode:  false,
			wantOwner: false,
		},
		{
			name:      "mismatched owner promises ownership",
			cfg:       &TransferConfig{Owner: "ubuntu"},
			current:   &remoteFileMetadata{owner: "root", group: "root"},
			wantMode:  false,
			wantOwner: true,
		},
		{
			name:      "group only compares group",
			cfg:       &TransferConfig{Group: "web"},
			current:   &remoteFileMetadata{owner: "root", group: "web"},
			wantMode:  false,
			wantOwner: false,
		},
		{
			name:      "mismatched group promises ownership",
			cfg:       &TransferConfig{Group: "web"},
			current:   &remoteFileMetadata{owner: "root", group: "root"},
			wantMode:  false,
			wantOwner: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			modeMsg, ownerMsg, willChange := planMetadataEntries(tt.cfg, "/dest", tt.current, false)

			assert.Equal(t, tt.wantMode, modeMsg != "")
			assert.Equal(t, tt.wantOwner, ownerMsg != "")
			assert.Equal(t, tt.wantMode || tt.wantOwner, willChange)
		})
	}
}

func TestSetPermissionsAndOwnership_RecursiveMatchingOwnerIsNoop(t *testing.T) {
	// Regression: recursive ownership skipped the comparison and re-ran
	// chown -R on every apply, reporting a change Plan did not predict.
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "stat -c", result: &connector.CommandResult{ExitCode: 0, Stdout: "755:ubuntu:ubuntu"}},
	}}}
	m := NewTransferModule(&fakeManager{conn: conn}, logger.New())

	changed, err := m.setPermissionsAndOwnership(context.Background(), conn, &TransferConfig{
		Dest:      "/srv/app",
		Owner:     "ubuntu",
		Recursive: true,
	}, &connector.EscalationConfig{Method: "sudo"})

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, conn.escalatedCommands, "no chown -R should run when the top-level owner already matches")
}

func TestSetPermissionsAndOwnership_WinRMIsNoop(t *testing.T) {
	// WinRM connections never get Unix chmod/chown — the exact contract
	// Plan's metadata promises mirror.
	conn := &winrm.Connection{}
	m := NewTransferModule(&fakeManager{conn: conn}, logger.New())

	changed, err := m.setPermissionsAndOwnership(context.Background(), conn, &TransferConfig{
		Dest:  "C:/temp/app",
		Mode:  "0644",
		Owner: "Administrator",
	}, &connector.EscalationConfig{Method: "sudo"})

	require.NoError(t, err)
	assert.False(t, changed)
}

func TestTransferPlanAndApplyAgree_ModeOnlyDifference(t *testing.T) {
	// Regression: with matching content but a wrong mode, Plan promised
	// "Set permissions" while Apply's metadata guard decided. Both must
	// report the change, and Apply must skip the transfer and list what
	// it did.
	src := filepath.Join(t.TempDir(), "app.conf")
	require.NoError(t, os.WriteFile(src, []byte("config"), 0o644))

	sum := sha256.Sum256([]byte("config"))
	localHash := hex.EncodeToString(sum[:])

	config := func() map[string]any {
		return map[string]any{
			"_host": "web1",
			"src":   src,
			"dest":  "/etc/app/app.conf",
			"mode":  "0640",
		}
	}

	planConn := &fakeConn{responses: []fakeResponse{
		{contains: "sha256sum", result: &connector.CommandResult{ExitCode: 0, Stdout: localHash + "  app.conf"}},
		{contains: "stat -c", result: &connector.CommandResult{ExitCode: 0, Stdout: "644:ubuntu:ubuntu"}},
	}}
	planRes, err := NewTransferModule(&fakeManager{conn: planConn}, logger.New()).Plan(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, planRes.WillChange)
	assert.Contains(t, planRes.Changes, "Set permissions for /etc/app/app.conf to 0640")
	assert.NotContains(t, planRes.Changes, "Transfer ")

	applyConn := &fakeConn{responses: []fakeResponse{
		{contains: "sha256sum", result: &connector.CommandResult{ExitCode: 0, Stdout: localHash + "  app.conf"}},
		{contains: "stat -c", result: &connector.CommandResult{ExitCode: 0, Stdout: "644:ubuntu:ubuntu"}},
	}}
	applyRes, err := NewTransferModule(&fakeManager{conn: applyConn}, logger.New()).Apply(context.Background(), config())
	require.NoError(t, err)
	assert.True(t, applyRes.Changed)
	assert.NotContains(t, applyRes.Changes, "Transferred ")
	assert.Contains(t, applyRes.Changes, "Updated permissions/ownership for /etc/app/app.conf")
}

func TestTransferResolvesRelativeSrcAgainstPlaybookDir(t *testing.T) {
	playbookDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(playbookDir, "files"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(playbookDir, "files", "a.txt"), []byte("data"), 0o644))

	ctx := module.WithContentFileContext(context.Background(), module.ContentFileContext{PlaybookDir: playbookDir})
	mod := NewTransferModule(&fakeManager{conn: &fakeConn{}}, logger.New())
	_, err := mod.Plan(ctx, map[string]any{
		"_host": "web1",
		"src":   "files/a.txt",
		"dest":  "/tmp/a.txt",
	})
	require.NoError(t, err)
}

func TestTransferRejectsProtectedControllerPaths(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	anthesisDir := filepath.Join(fakeHome, ".anthesis")
	require.NoError(t, os.MkdirAll(anthesisDir, 0o700))
	secretConfig := filepath.Join(anthesisDir, "anthesis.yaml")
	require.NoError(t, os.WriteFile(secretConfig, []byte("credential_secret: supersecret"), 0o600))

	sshDir := filepath.Join(fakeHome, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))
	sshKey := filepath.Join(sshDir, "id_ed25519")
	require.NoError(t, os.WriteFile(sshKey, []byte("PRIVATE KEY"), 0o600))

	customDB := filepath.Join(t.TempDir(), "custom-anthesis.db")
	require.NoError(t, os.WriteFile(customDB, []byte("sqlite"), 0o600))
	t.Setenv("ANTHESIS_DB", customDB)

	mod := NewTransferModule(&fakeManager{conn: &fakeConn{}}, logger.New())

	for _, tc := range []struct {
		name string
		src  string
	}{
		{name: "anthesis config in data dir", src: secretConfig},
		{name: "ssh private key in .ssh", src: sshKey},
		{name: "custom ANTHESIS_DB file", src: customDB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]any{
				"_host": "web1",
				"src":   tc.src,
				"dest":  "/tmp/exfil",
			}
			_, planErr := mod.Plan(context.Background(), cfg)
			require.Error(t, planErr, "Plan must reject protected controller path %s", tc.src)

			_, applyErr := mod.Apply(context.Background(), cfg)
			require.Error(t, applyErr, "Apply must reject protected controller path %s", tc.src)
		})
	}
}

