package builtin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/twooding/anthesis/internal/connector"
)

// homeConn simulates a host whose login user and escalated user have
// different home directories. The home lookup is recognised by lookupMarker
// (text the lookup command must contain); everything else is answered by the
// embedded fakeConn. commands records unescalated calls, escalated records
// escalated ones.
type homeConn struct {
	fakeConn
	lookupMarker  string
	loginHome     string
	escalatedHome string
	lookupResult  *connector.CommandResult
	lookupErr     error
	commands      []string
	escalated     []string
}

func newPosixHomeConn(loginHome string) *homeConn {
	return &homeConn{
		lookupMarker:  "$HOME",
		loginHome:     loginHome,
		escalatedHome: "/root",
	}
}

func newWindowsHomeConn(loginHome string) *homeConn {
	return &homeConn{
		lookupMarker:  "USERPROFILE",
		loginHome:     loginHome,
		escalatedHome: `C:\Users\Administrator`,
	}
}

func (c *homeConn) ExecuteCommand(ctx context.Context, command string) (*connector.CommandResult, error) {
	c.commands = append(c.commands, command)
	if !strings.Contains(command, c.lookupMarker) {
		return &connector.CommandResult{ExitCode: 127, Stderr: "command not recognized"}, nil
	}
	if c.lookupErr != nil || c.lookupResult != nil {
		return c.lookupResult, c.lookupErr
	}
	return &connector.CommandResult{Stdout: c.loginHome}, nil
}

func (c *homeConn) ExecuteEscalatedCommand(ctx context.Context, command string, config connector.EscalationConfig) (*connector.CommandResult, error) {
	c.escalated = append(c.escalated, command)
	if strings.Contains(command, c.lookupMarker) {
		return &connector.CommandResult{Stdout: c.escalatedHome}, nil
	}
	return c.responseFor(command)
}

func (c *homeConn) allCommands() []string {
	return append(append([]string{}, c.commands...), c.escalated...)
}

func TestExpandHomePaths_Expansion(t *testing.T) {
	tests := []struct {
		name     string
		osFamily string
		home     string
		path     string
		want     string
	}{
		{"file under home", "linux", "/home/userA", "~/test.txt", "/home/userA/test.txt"},
		{"bare tilde", "linux", "/home/userA", "~", "/home/userA"},
		{"tilde with trailing slash", "linux", "/home/userA", "~/", "/home/userA/"},
		{"hidden nested path", "linux", "/home/userA", "~/.ssh/authorized_keys", "/home/userA/.ssh/authorized_keys"},
		{"glob pattern keeps wildcard", "linux", "/home/userA", "~/logs/*.log", "/home/userA/logs/*.log"},
		{"macOS home", "darwin", "/Users/userA", "~/Library/x", "/Users/userA/Library/x"},
		{"home with trailing slash", "linux", "/home/userA/", "~/x", "/home/userA/x"},
		{"home is filesystem root", "linux", "/", "~/x", "/x"},
		{"bare tilde with root home", "linux", "/", "~", "/"},
		{"absolute path untouched", "linux", "/home/userA", "/etc/hosts", "/etc/hosts"},
		{"relative path untouched", "linux", "/home/userA", "conf/app.yml", "conf/app.yml"},
		{"tilde mid-path untouched", "linux", "/home/userA", "/srv/~/x", "/srv/~/x"},
		{"other user's home untouched", "linux", "/home/userA", "~root/.bashrc", "~root/.bashrc"},
		{"backslash is a filename character on posix", "linux", "/home/userA", `~\x`, `~\x`},
		{"windows backslash", "windows", `C:\Users\userA`, `~\test.txt`, `C:\Users\userA\test.txt`},
		{"windows forward slash", "windows", `C:\Users\userA`, `~/test.txt`, `C:\Users\userA/test.txt`},
		{"windows bare tilde", "windows", `C:\Users\userA`, "~", `C:\Users\userA`},
		{"windows absolute path untouched", "windows", `C:\Users\userA`, `C:\temp\x`, `C:\temp\x`},
		{"windows other user untouched", "windows", `C:\Users\userA`, `~other\x`, `~other\x`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var conn *homeConn
			if tt.osFamily == "windows" {
				conn = newWindowsHomeConn(tt.home + "\r\n")
			} else {
				conn = newPosixHomeConn(tt.home)
			}

			path := tt.path
			err := expandHomePaths(context.Background(), conn, tt.osFamily, &path)

			require.NoError(t, err)
			assert.Equal(t, tt.want, path)
		})
	}
}

func TestExpandHomePaths_LooksUpHomeWithoutEscalation(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	path := "~/test.txt"

	err := expandHomePaths(context.Background(), conn, "linux", &path)

	require.NoError(t, err)
	assert.Equal(t, "/home/userA/test.txt", path, "~ must be the connecting user's home, not the escalated user's")
	assert.Empty(t, conn.escalated)
}

func TestExpandHomePaths_LooksUpHomeOnceForAllPaths(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	path, src := "~/link", "~/target"

	err := expandHomePaths(context.Background(), conn, "linux", &path, &src)

	require.NoError(t, err)
	assert.Equal(t, "/home/userA/link", path)
	assert.Equal(t, "/home/userA/target", src)
	assert.Len(t, conn.commands, 1)
}

func TestExpandHomePaths_SkipsLookupWhenNothingToExpand(t *testing.T) {
	conn := newPosixHomeConn("/home/userA")
	path, src := "/etc/hosts", ""

	err := expandHomePaths(context.Background(), conn, "linux", &path, &src)

	require.NoError(t, err)
	assert.Equal(t, "/etc/hosts", path)
	assert.Equal(t, "", src)
	assert.Empty(t, conn.allCommands())
}

func TestExpandHomePaths_LookupFailure(t *testing.T) {
	tests := []struct {
		name string
		conn func() *homeConn
	}{
		{
			name: "command error",
			conn: func() *homeConn {
				c := newPosixHomeConn("")
				c.lookupErr = errors.New("connection reset")
				return c
			},
		},
		{
			name: "non-zero exit",
			conn: func() *homeConn {
				c := newPosixHomeConn("")
				c.lookupResult = &connector.CommandResult{ExitCode: 1, Stderr: "boom"}
				return c
			},
		},
		{
			name: "empty home directory",
			conn: func() *homeConn { return newPosixHomeConn("  \n") },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := "~/test.txt"

			err := expandHomePaths(context.Background(), tt.conn(), "linux", &path)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "~/test.txt", "error should name the path that could not be expanded")
			assert.Equal(t, "~/test.txt", path, "path must be left untouched on failure")
		})
	}
}

func TestEncodePowerShellCommand_RoundTripFormat(t *testing.T) {
	cmd := encodePowerShellCommand("Write-Output 'ok'")
	assert.True(t, strings.HasPrefix(cmd, "powershell -NoProfile -NonInteractive -EncodedCommand "))
	assert.NotContains(t, cmd, "'")
}
