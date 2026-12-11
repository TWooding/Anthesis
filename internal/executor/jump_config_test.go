package executor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
)

func newTestSSHExecutor(t *testing.T) *Executor {
	t.Helper()
	log := logger.New()
	invMgr := inventory.NewMultiInventoryManager(log)
	managers := map[connector.ConnectionType]connector.Manager{
		connector.ConnectionTypeSSH: &dummyManager{},
	}
	return New(log, invMgr, module.NewRegistry(), managers, 2, false)
}

func TestGetConnectionManagerAndConfig_SSHJumpKeyResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))
	defaultKey := filepath.Join(sshDir, "id_ed25519")
	require.NoError(t, os.WriteFile(defaultKey, []byte("dummy"), 0o600))
	hostKey := filepath.Join(sshDir, "prod_key")
	require.NoError(t, os.WriteFile(hostKey, []byte("dummy"), 0o600))
	jumpKey := filepath.Join(sshDir, "bastion_key")
	require.NoError(t, os.WriteFile(jumpKey, []byte("dummy"), 0o600))

	exec := newTestSSHExecutor(t)

	t.Run("jump key blank inherits target host key", func(t *testing.T) {
		host := &inventory.Host{
			ID:            "internal-1",
			Address:       "10.0.0.10",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.example.com", User: "jump", AuthMethod: "key"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		assert.Equal(t, hostKey, cfg.PrivateKeyPath)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, hostKey, cfg.SSHJump[0].PrivateKeyPath)
		assert.False(t, cfg.SSHJump[0].UseAgent)
	})

	t.Run("jump key blank falls back to default key when target uses password", func(t *testing.T) {
		host := &inventory.Host{
			ID:            "internal-2",
			Address:       "10.0.0.11",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "password",
			Password:      "pw",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.example.com", User: "jump", AuthMethod: "ssh_key"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		assert.Empty(t, cfg.PrivateKeyPath)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, defaultKey, cfg.SSHJump[0].PrivateKeyPath)
	})

	t.Run("jump explicit key expands tilde", func(t *testing.T) {
		host := &inventory.Host{
			ID:            "internal-3",
			Address:       "10.0.0.12",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.example.com", User: "jump", AuthMethod: "ssh_key", KeyFile: "~/.ssh/bastion_key"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, jumpKey, cfg.SSHJump[0].PrivateKeyPath)
	})

	t.Run("agent auth wires UseAgent without forcing default key", func(t *testing.T) {
		host := &inventory.Host{
			ID:            "internal-4",
			Address:       "10.0.0.13",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "agent",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.example.com", User: "jump", AuthMethod: "agent"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		assert.True(t, cfg.UseAgent)
		assert.Empty(t, cfg.PrivateKeyPath)
		require.Len(t, cfg.SSHJump, 1)
		assert.True(t, cfg.SSHJump[0].UseAgent)
		assert.Empty(t, cfg.SSHJump[0].PrivateKeyPath)
	})

	t.Run("jump password auth ignores stale key_file", func(t *testing.T) {
		host := &inventory.Host{
			ID:            "internal-5",
			Address:       "10.0.0.14",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.example.com", User: "jump", AuthMethod: "password", Password: "secret", KeyFile: "~/.ssh/bastion_key"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Empty(t, cfg.SSHJump[0].PrivateKeyPath)
		assert.False(t, cfg.SSHJump[0].UseAgent)
		assert.Equal(t, "secret", cfg.SSHJump[0].Password)
	})

	t.Run("jump resolves inventory host first, then hostname, then IP fallback", func(t *testing.T) {
		inv := inventory.NewInventory(logger.New())
		inv.AddHost(&inventory.Host{
			ID:            "steppingstone",
			Address:       "10.20.30.40",
			Port:          2222,
			User:          "bastionuser",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/bastion_key",
		})
		inv.AddHost(&inventory.Host{
			ID:            "pw-bastion",
			Address:       "10.20.30.41",
			Port:          2201,
			User:          "pwuser",
			ConnectorType: "ssh",
			AuthMethod:    "password",
			Password:      "bastionpw",
		})
		inv.AddHost(&inventory.Host{
			ID:            "dns-bastion.internal",
			Address:       "",
			User:          "dnsuser",
			ConnectorType: "ssh",
			AuthMethod:    "key",
		})
		inv.AddHost(&inventory.Host{
			ID:            "winrm-box",
			Address:       "10.20.30.99",
			Port:          5985,
			User:          "Administrator",
			ConnectorType: "winrm",
			AuthMethod:    "password",
			Password:      "winpw",
		})
		exec.invMgr.ReplaceInventory("test", inv)

		// 1. Inventory host (exact & case-insensitive): inherits IP, port, user, key
		host := &inventory.Host{
			ID:            "internal-inv",
			Address:       "10.0.0.20",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "SteppingStone"},
			},
		}
		_, cfg, err := exec.getConnectionManagerAndConfig(context.Background(), host)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, "10.20.30.40", cfg.SSHJump[0].Host)
		assert.Equal(t, 2222, cfg.SSHJump[0].Port)
		assert.Equal(t, "bastionuser", cfg.SSHJump[0].User)
		assert.Equal(t, jumpKey, cfg.SSHJump[0].PrivateKeyPath)

		// 2. Inventory password host inherits password without attaching target key
		hostPwJump := &inventory.Host{
			ID:            "internal-inv-pw",
			Address:       "10.0.0.21",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "pw-bastion"},
			},
		}
		_, cfg, err = exec.getConnectionManagerAndConfig(context.Background(), hostPwJump)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, "10.20.30.41", cfg.SSHJump[0].Host)
		assert.Equal(t, 2201, cfg.SSHJump[0].Port)
		assert.Equal(t, "pwuser", cfg.SSHJump[0].User)
		assert.Equal(t, "bastionpw", cfg.SSHJump[0].Password)
		assert.Empty(t, cfg.SSHJump[0].PrivateKeyPath)

		// 3. Explicit hop overrides win while still using inventory address
		hostOverride := &inventory.Host{
			ID:            "internal-override",
			Address:       "10.0.0.22",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "steppingstone", Port: 2200, User: "altuser", AuthMethod: "key", KeyFile: "~/.ssh/prod_key"},
			},
		}
		_, cfg, err = exec.getConnectionManagerAndConfig(context.Background(), hostOverride)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, "10.20.30.40", cfg.SSHJump[0].Host)
		assert.Equal(t, 2200, cfg.SSHJump[0].Port)
		assert.Equal(t, "altuser", cfg.SSHJump[0].User)
		assert.Equal(t, hostKey, cfg.SSHJump[0].PrivateKeyPath)

		// 4. Inventory host with empty Address uses its hostname (ID)
		hostDNSInv := &inventory.Host{
			ID:            "internal-inv-dns",
			Address:       "10.0.0.23",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "dns-bastion.internal"},
			},
		}
		_, cfg, err = exec.getConnectionManagerAndConfig(context.Background(), hostDNSInv)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 1)
		assert.Equal(t, "dns-bastion.internal", cfg.SSHJump[0].Host)
		assert.Equal(t, 22, cfg.SSHJump[0].Port)
		assert.Equal(t, "dnsuser", cfg.SSHJump[0].User)

		// 5. Not in inventory -> hostname, then IP fallback; non-SSH inventory hosts ignored
		hostFallbacks := &inventory.Host{
			ID:            "internal-fallbacks",
			Address:       "10.0.0.24",
			User:          "ops",
			ConnectorType: "ssh",
			AuthMethod:    "key",
			KeyFile:       "~/.ssh/prod_key",
			SSHJump: []inventory.SSHHop{
				{Host: "bastion.external.example", User: "ext"},
				{Host: "198.51.100.10", User: "ipuser"},
				{Host: "winrm-box", User: "sshuser"},
			},
		}
		_, cfg, err = exec.getConnectionManagerAndConfig(context.Background(), hostFallbacks)
		require.NoError(t, err)
		require.Len(t, cfg.SSHJump, 3)
		assert.Equal(t, "bastion.external.example", cfg.SSHJump[0].Host)
		assert.Equal(t, 22, cfg.SSHJump[0].Port)
		assert.Equal(t, "198.51.100.10", cfg.SSHJump[1].Host)
		assert.Equal(t, 22, cfg.SSHJump[1].Port)
		assert.Equal(t, "winrm-box", cfg.SSHJump[2].Host)
		assert.Equal(t, 22, cfg.SSHJump[2].Port)
		assert.Equal(t, "sshuser", cfg.SSHJump[2].User)
	})
}
