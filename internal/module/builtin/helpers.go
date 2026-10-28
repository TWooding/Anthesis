package builtin

import (
	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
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
func escalatedExecute(ctx context.Context, conn connector.Connection, cmd string, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	if escConfig != nil {
		wrappedCmd := fmt.Sprintf("bash -c %s", shellQuote(cmd))
		return conn.ExecuteEscalatedCommand(ctx, wrappedCmd, *escConfig)
	}
	return conn.ExecuteCommand(ctx, cmd)
}

// escalatedExecuteLogin is like escalatedExecute but wraps in a login
// shell (`bash -l -c`) to ensure PATH and environment variables are
// available — needed for systemctl and other system commands over SSH.
func escalatedExecuteLogin(ctx context.Context, conn connector.Connection, cmd string, escConfig *connector.EscalationConfig) (*connector.CommandResult, error) {
	if escConfig != nil {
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
	cmd := fmt.Sprintf("Resolve-Path '%s' | Select-Object -ExpandProperty Path -ErrorAction SilentlyContinue", pattern)
	res, err := escalatedExecute(ctx, conn, cmd, escConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob on Windows: %w", err)
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	lines := strings.Split(output, "\r\n")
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
	if os == "" {
		res, err := conn.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
		if err == nil {
			os = strings.ToLower(strings.TrimSpace(res.Stdout))
		}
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
		cmd = `Write-Host $env:USERPROFILE`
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
