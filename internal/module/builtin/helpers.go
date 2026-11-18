package builtin

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/winrm"
)

// sharedHelpers provides canonical implementations of cross-cutting
// concerns used by all built-in modules: escalation wrapping, glob
// resolution, OS detection, and shell quoting. Each function here is
// the single source of truth — modules should call these instead of
// implementing their own.

// escalatedExecute runs a command on the remote host, wrapping it in
// `bash -c '...'` when an escalation config is provided so that sudo
// owns the entire command including pipelines, redirects, and compound
// operators (&&, ||, ;). Without escalation, the command runs as-is.
//
// This is the fix for the class of bugs where `sudo cmd1 && cmd2`
// only elevates cmd1 — wrapping in bash -c ensures sudo owns both.
// encodePowerShellCommand encodes a PowerShell script as UTF-16LE base64 so it
// runs cleanly inside WinRM's default cmd.exe shell without cmd.exe metacharacter
// or quoting corruption.
func encodePowerShellCommand(script string) string {
	wrapped := "$ProgressPreference = 'SilentlyContinue'; " + script
	u16 := utf16.Encode([]rune(wrapped))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(buf)
}

// executePowerShell runs a PowerShell script on a Windows target, encoding it
// via `-EncodedCommand` when connected over WinRM (whose default shell is cmd.exe)
// and passing it directly for local/mock connections.
func executePowerShell(ctx context.Context, conn connector.Connection, script string, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	cmd := script
	if isWinRMConn(conn) {
		cmd = encodePowerShellCommand(script)
	}
	if escConfig != nil {
		return conn.ExecuteEscalatedCommand(ctx, cmd, *escConfig)
	}
	return conn.ExecuteCommand(ctx, cmd)
}

// isWindowsShellConn reports whether conn executes in cmd.exe/PowerShell rather than POSIX sh/bash.
func isWindowsShellConn(conn connector.Connection) bool {
	if isWinRMConn(conn) {
		return true
	}
	if _, isLocal := conn.(*connector.LocalConnection); isLocal && runtime.GOOS == "windows" {
		return true
	}
	return false
}

func escalatedExecute(ctx context.Context, conn connector.Connection, cmd string, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	if escConfig != nil {
		if isWindowsShellConn(conn) {
			return conn.ExecuteEscalatedCommand(ctx, cmd, *escConfig)
		}
		wrappedCmd := fmt.Sprintf("bash -c %s", shellQuote(cmd))
		return conn.ExecuteEscalatedCommand(ctx, wrappedCmd, *escConfig)
	}
	return conn.ExecuteCommand(ctx, cmd)
}

// escalatedExecuteLogin is like escalatedExecute but wraps in a login
// shell (`bash -l -c`) on POSIX hosts to ensure PATH and environment variables
// are available — needed for systemctl and other system commands over SSH.
// On Windows/WinRM connections it runs directly without invoking WSL's bash.exe.
func escalatedExecuteLogin(ctx context.Context, conn connector.Connection, cmd string, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	if escConfig != nil {
		if isWindowsShellConn(conn) {
			return conn.ExecuteEscalatedCommand(ctx, cmd, *escConfig)
		}
		escaped := strings.ReplaceAll(cmd, "'", "'\\''")
		wrappedCmd := fmt.Sprintf("bash -l -c '%s'", escaped)
		return conn.ExecuteEscalatedCommand(ctx, wrappedCmd, *escConfig)
	}
	return conn.ExecuteCommand(ctx, cmd)
}
// resolvePosixGlobs expands a glob pattern on a posix host using shell
// expansion. Returns the list of matching paths that exist.
func resolvePosixGlobs(ctx context.Context, conn connector.Connection, pattern string, escConfig *connector.EscalationConfig) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	cmd := fmt.Sprintf("for f in %s; do [ -e \"$f\" ] && echo \"$f\"; done", pattern)
	res, err := escalatedExecute(ctx, conn, cmd, escConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob: %w", err)
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	return strings.Split(output, "\n"), nil
}

// resolveWindowsGlobs expands a glob pattern on a Windows host using
// PowerShell Resolve-Path.
func resolveWindowsGlobs(ctx context.Context, conn connector.Connection, pattern string, escConfig *connector.EscalationConfig) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	cmd := fmt.Sprintf("Resolve-Path -Path %s -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Path", psQuote(pattern))
	res, err := executePowerShell(ctx, conn, cmd, escConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob on Windows: %w", err)
	}
	if res != nil && res.ExitCode != 0 {
		return []string{}, nil
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	result := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			result = append(result, l)
		}
	}
	return result, nil
}

// detectOS returns the OS family string for a host, falling back to
// `uname -s` when the provided osFamily is empty (which happens when
// facts collection degrades for remote hosts). Returns a lowercase
// string like "linux", "windows", "darwin".
func detectOS(ctx context.Context, conn connector.Connection, osFamily string) string {
	os := strings.ToLower(strings.TrimSpace(osFamily))
	if os != "" {
		return os
	}
	if isWinRMConn(conn) {
		return "windows"
	}
	res, err := conn.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
	if err == nil {
		os = strings.ToLower(strings.TrimSpace(res.Stdout))
	}
	return os
}

// isWindows returns true if the OS family string indicates Windows.
func isWindows(osFamily string) bool {
	return strings.EqualFold(osFamily, "windows")
}

// shellQuote wraps a string in single quotes, escaping any embedded
// single quotes. This is the canonical shell quoting function — all
// modules should use this instead of inline ad-hoc escaping.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// psQuote wraps a value in single quotes for a PowerShell command line,
// doubling any embedded single quotes — the PowerShell literal-string escape.
func psQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// cmdQuote wraps a value in double quotes for interpolation into a cmd.exe
// command line. Embedded double quotes cannot be escaped portably by cmd.exe,
// so they are rejected rather than risking argument injection.
func cmdQuote(value string) (string, error) {
	if strings.Contains(value, `"`) {
		return "", fmt.Errorf("value %q contains a double quote, which cannot be safely quoted for cmd.exe", value)
	}
	return `"` + value + `"`, nil
}

// expandHomePaths replaces a leading "~" in each path with the home directory
// of the user the connection logs in as. Only a bare "~" or "~" followed by a
// path separator is expanded ("~\" counts as a separator on Windows only);
// "~user/..." forms are left untouched.
//
// The home directory is looked up at most once, and never through escalation:
// modules run their commands under sudo, which would otherwise resolve "~" to
// root's home. On failure no path is modified and an error is returned, so
// callers never act on a literal "~".
func expandHomePaths(ctx context.Context, conn connector.Connection, osFamily string, paths ...*string) error {
	windows := isWindows(osFamily)
	trimChars := "/"
	if windows {
		trimChars = `/\`
	}

	expanded := make([]string, len(paths))
	home := ""
	for i, p := range paths {
		rest, ok := trimHomePrefix(*p, windows)
		if !ok {
			expanded[i] = *p
			continue
		}
		if home == "" {
			var err error
			if home, err = lookupHomeDir(ctx, conn, windows); err != nil {
				return fmt.Errorf("failed to expand ~ in path %q: could not determine the home directory of user %q on host %s: %w; use an absolute path instead",
					*p, conn.User(), conn.Host(), err)
			}
		}
		expanded[i] = strings.TrimRight(home, trimChars) + rest
		if expanded[i] == "" {
			expanded[i] = home
		}
	}

	for i, p := range paths {
		*p = expanded[i]
	}
	return nil
}

// trimHomePrefix returns the part of p after a leading "~" and true when p
// refers to the current user's home directory.
func trimHomePrefix(p string, windows bool) (string, bool) {
	rest, ok := strings.CutPrefix(p, "~")
	if !ok {
		return "", false
	}
	if rest == "" || rest[0] == '/' || (windows && rest[0] == '\\') {
		return rest, true
	}
	return "", false
}

// lookupHomeDir asks the host for the home directory of the connecting user,
// without escalation.
func lookupHomeDir(ctx context.Context, conn connector.Connection, windows bool) (string, error) {
	cmd := `printf '%s' "$HOME"`
	if windows {
		if isWinRMConn(conn) {
			cmd = `echo %USERPROFILE%`
		} else {
			cmd = `Write-Host $env:USERPROFILE`
		}
	}
	res, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", fmt.Errorf("home directory lookup failed: %s", getErrorMsg(res, err))
	}

	home := strings.TrimSpace(res.Stdout)
	if home == "" {
		return "", fmt.Errorf("the host reported an empty home directory")
	}
	return home, nil
}

// runCommandResult runs cmd on the target host — through connManager when
// isRemote, otherwise as a local process (PowerShell on Windows, sh
// elsewhere). A non-nil escConfig runs the remote command escalated. Local
// execution merges stdout and stderr into both result fields.
func runCommandResult(ctx context.Context, isRemote bool, hostID, cmd string, connManager connector.Manager, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	if isRemote {
		if connManager == nil {
			return nil, fmt.Errorf("connection manager is not initialized")
		}
		conn, err := connManager.GetConnection(hostID)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection: %w", err)
		}
		if escConfig != nil {
			return conn.ExecuteEscalatedCommand(ctx, cmd, *escConfig)
		}
		return conn.ExecuteCommand(ctx, cmd)
	}

	var execCmd *exec.Cmd
	if strings.EqualFold(runtime.GOOS, "windows") {
		execCmd = exec.CommandContext(ctx, "powershell", "-Command", cmd)
	} else {
		execCmd = exec.CommandContext(ctx, "sh", "-c", cmd)
	}

	out, err := execCmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, fmt.Errorf("failed to execute local command: %w", err)
		}
	}

	// Best-effort split: local CombinedOutput doesn't separate stdout/stderr.
	combined := string(out)
	return &connector.CommandResult{ExitCode: exitCode, Stdout: combined, Stderr: combined, Duration: 0}, nil
}

// sameStringSet reports whether a and b contain the same elements,
// ignoring order.
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	slices.Sort(as)
	slices.Sort(bs)

	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}

	return true
}

// executeLocalCommand runs command as a local process (cmd /C on Windows,
// sh -c elsewhere), returning an error that includes the combined output
// when it fails.
func executeLocalCommand(ctx context.Context, command string) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	if strings.EqualFold(runtime.GOOS, "windows") {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("command failed: %w, output: %s", err, string(output))
	}
	return nil
}

// isWinRMConn reports whether conn is a WinRM connection. Windows targets
// reached over WinRM don't support the Unix mode/owner/group operations.
func isWinRMConn(conn connector.Connection) bool {
	_, ok := conn.(*winrm.Connection)
	return ok
}

// getErrorMsg returns the most useful description of a failed command:
// its stderr when present, otherwise the execution error.
func getErrorMsg(res *connector.CommandResult, err error) string {
	if res != nil && res.Stderr != "" {
		return strings.TrimSpace(res.Stderr)
	}
	if err != nil {
		return err.Error()
	}
	return "unknown error"
}

// normalizeModeForCompare canonicalizes an octal mode string ("0644",
// "644") so two modes can be compared; empty input stays empty.
func normalizeModeForCompare(mode string) (string, error) {
	trimmed := strings.TrimSpace(mode)
	if trimmed == "" {
		return "", nil
	}

	parsed, err := strconv.ParseUint(trimmed, 8, 32)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%o", parsed), nil
}

// parseMode parses a file mode string (octal or symbolic)
func parseMode(modeStr string) (os.FileMode, error) {
	// Try parsing as octal
	if parsed, err := strconv.ParseUint(modeStr, 8, 32); err == nil {
		return os.FileMode(parsed), nil
	}

	// Try parsing as symbolic (e.g. "rwxr-xr-x")
	if len(modeStr) == 9 {
		var mode uint32
		perms := []byte{'r', 'w', 'x'}
		for i := 0; i < 9; i++ {
			expected := perms[i%3]
			if modeStr[i] == expected {
				mode |= (1 << (8 - i))
			} else if modeStr[i] != '-' {
				return 0, fmt.Errorf("invalid character '%c' at position %d", modeStr[i], i)
			}
		}
		return os.FileMode(mode), nil
	}

	return 0, fmt.Errorf("must be octal (e.g., '0644') or symbolic (e.g., 'rwxr-xr-x')")
}

// sortedKeys returns the keys of m in ascending order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
