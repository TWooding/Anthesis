package builtin

import (
	"context"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

// posixCopyHandler implements copyHandler for Linux/macOS systems.
// It reuses posixFileHandler.execute for bash -c escalation wrapping.
type posixCopyHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *posixCopyHandler) execute(ctx context.Context, conn connector.Connection, cmd string) (*connector.CommandResult, error) {
	return escalatedExecute(ctx, conn, cmd, h.escConfig)
}

func (h *posixCopyHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	return resolvePosixGlobs(ctx, conn, pattern, h.escConfig)
}

func (h *posixCopyHandler) fileExists(ctx context.Context, conn connector.Connection, path string) (bool, error) {
	cmd := fmt.Sprintf("test -e %s", shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	return res.ExitCode == 0, nil
}

func (h *posixCopyHandler) copyFile(ctx context.Context, conn connector.Connection, src, dest string, recursive, force bool) (bool, error) {
	flags := []string{}
	if recursive {
		flags = append(flags, "-r")
	}
	// -n = no-clobber (don't overwrite if exists), skip when force is false
	if !force {
		flags = append(flags, "-n")
	}

	cmd := fmt.Sprintf("cp %s %s %s", strings.Join(flags, " "), shellQuote(src), shellQuote(dest))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("cp failed: %s", strings.TrimSpace(res.Stderr))
	}
	return true, nil
}

func (h *posixCopyHandler) setPermissions(ctx context.Context, conn connector.Connection, dest, mode string, recursive bool) (bool, error) {
	cmd := fmt.Sprintf("chmod %s %s", mode, shellQuote(dest))
	if recursive {
		cmd = fmt.Sprintf("chmod -R %s %s", mode, shellQuote(dest))
	}
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("chmod failed: %s", strings.TrimSpace(res.Stderr))
	}
	return true, nil
}

func (h *posixCopyHandler) setOwnership(ctx context.Context, conn connector.Connection, dest, owner, group string, recursive bool) (bool, error) {
	target := owner
	if group != "" {
		target = fmt.Sprintf("%s:%s", owner, group)
	}
	cmd := fmt.Sprintf("chown %s %s", target, shellQuote(dest))
	if recursive {
		cmd = fmt.Sprintf("chown -R %s %s", target, shellQuote(dest))
	}
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("chown failed: %s", strings.TrimSpace(res.Stderr))
	}
	return true, nil
}

func (h *posixCopyHandler) getCurrentMode(ctx context.Context, conn connector.Connection, path string) (string, error) {
	cmd := fmt.Sprintf("stat -c '%%a' %s 2>/dev/null || stat -f '%%Lp' %s 2>/dev/null", shellQuote(path), shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

func (h *posixCopyHandler) getCurrentOwner(ctx context.Context, conn connector.Connection, path string) (string, string, error) {
	cmd := fmt.Sprintf("stat -c '%%U %%G' %s 2>/dev/null || stat -f '%%Su %%Sg' %s 2>/dev/null", shellQuote(path), shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return "", "", err
	}
	parts := strings.Fields(strings.TrimSpace(res.Stdout))
	if len(parts) >= 2 {
		return parts[0], parts[1], nil
	}
	if len(parts) == 1 {
		return parts[0], "", nil
	}
	return "", "", nil
}

// windowsCopyHandler implements copyHandler for Windows systems.
type windowsCopyHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *windowsCopyHandler) execute(ctx context.Context, conn connector.Connection, cmd string) (*connector.CommandResult, error) {
	return executePowerShell(ctx, conn, cmd, h.escConfig)
}

func (h *windowsCopyHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string) ([]string, error) {
	return resolveWindowsGlobs(ctx, conn, pattern, h.escConfig)
}

func (h *windowsCopyHandler) fileExists(ctx context.Context, conn connector.Connection, path string) (bool, error) {
	cmd := fmt.Sprintf("Test-Path -LiteralPath %s", psQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("Test-Path failed: %s", getErrorMsg(res, nil))
	}
	return strings.TrimSpace(res.Stdout) == "True", nil
}

func (h *windowsCopyHandler) copyFile(ctx context.Context, conn connector.Connection, src, dest string, recursive, force bool) (bool, error) {
	flags := []string{"-LiteralPath", psQuote(src), "-Destination", psQuote(dest)}
	if recursive {
		flags = append(flags, "-Recurse")
	}
	if force {
		flags = append(flags, "-Force")
	}
	cmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; Copy-Item %s", strings.Join(flags, " "))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("Copy-Item failed: %s", getErrorMsg(res, nil))
	}
	return true, nil
}
func (h *windowsCopyHandler) setPermissions(ctx context.Context, conn connector.Connection, dest, mode string, recursive bool) (bool, error) {
	// Windows uses icacls for ACL management; mode is not directly applicable.
	// This is a no-op on Windows — permissions are managed via owner/group ACLs.
	return false, nil
}

func (h *windowsCopyHandler) setOwnership(ctx context.Context, conn connector.Connection, dest, owner, group string, recursive bool) (bool, error) {
	destArg, err := cmdQuote(dest)
	if err != nil {
		return false, err
	}
	ownerArg, err := cmdQuote(owner)
	if err != nil {
		return false, err
	}
	flags := ""
	if recursive {
		flags = " /T"
	}
	cmd := fmt.Sprintf("icacls %s%s /setowner %s", destArg, flags, ownerArg)
	var res *connector.CommandResult
	if h.escConfig != nil {
		res, err = conn.ExecuteEscalatedCommand(ctx, cmd, *h.escConfig)
	} else {
		res, err = conn.ExecuteCommand(ctx, cmd)
	}
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("icacls failed: %s", getErrorMsg(res, nil))
	}
	return true, nil
}

func (h *windowsCopyHandler) getCurrentMode(ctx context.Context, conn connector.Connection, path string) (string, error) {
	return "", nil
}

func (h *windowsCopyHandler) getCurrentOwner(ctx context.Context, conn connector.Connection, path string) (string, string, error) {
	cmd := fmt.Sprintf("(Get-Acl -LiteralPath %s).Owner", psQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil || res.ExitCode != 0 {
		return "", "", err
	}
	owner := strings.TrimSpace(res.Stdout)
	return owner, "", nil
}
