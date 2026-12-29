package builtin

import (
	"context"
	"fmt"
	"sort"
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

func (h *posixCopyHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string, includeHidden bool) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	script := posixGlobScript(pattern, includeHidden)
	res, err := h.execute(ctx, conn, fmt.Sprintf("bash -c %s", shellQuote(script)))
	if err != nil {
		return nil, fmt.Errorf("failed to resolve glob: %w", err)
	}
	if res == nil {
		return nil, fmt.Errorf("failed to resolve glob: no result returned")
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to resolve glob: %s", getErrorMsg(res, nil))
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return []string{}, nil
	}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	matches := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			matches = append(matches, line)
		}
	}
	sort.Strings(matches)
	return matches, nil
}

func posixGlobScript(pattern string, includeHidden bool) string {
	hidden := "0"
	if includeHidden {
		hidden = "1"
	}
	return fmt.Sprintf(`PAT=%s
shopt -s nullglob
if [ "%s" = "1" ]; then shopt -s dotglob; fi
IFS=
for f in $PAT; do
  b=${f##*/}
  if [ "$b" = "." ] || [ "$b" = ".." ]; then continue; fi
  if [ -e "$f" ] || [ -L "$f" ]; then printf '%%s\n' "$f"; fi
done`, shellQuote(pattern), hidden)
}

func (h *posixCopyHandler) fileExists(ctx context.Context, conn connector.Connection, path string) (bool, error) {
	cmd := fmt.Sprintf("test -e %s", shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	return res.ExitCode == 0, nil
}

func (h *posixCopyHandler) statEntry(ctx context.Context, conn connector.Connection, path string) (*copyEntryInfo, error) {
	script := fmt.Sprintf(`p=%s
if [ -L "$p" ]; then
  printf 'link\n'
  readlink "$p" 2>/dev/null || true
elif [ -d "$p" ]; then
  printf 'dir\n'
elif [ -f "$p" ]; then
  printf 'file\n'
elif [ -e "$p" ]; then
  printf 'other\n'
else
  printf 'missing\n'
fi`, shellQuote(path))
	res, err := h.execute(ctx, conn, script)
	if err != nil {
		return nil, err
	}
	if res == nil || res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to stat %s: %s", path, getErrorMsg(res, err))
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimRight(res.Stdout, "\r\n"), "\r\n", "\n"), "\n")
	kind := strings.TrimSpace(lines[0])
	info := &copyEntryInfo{}
	switch kind {
	case "link":
		info.Kind = copyEntryLink
		if len(lines) > 1 {
			info.Target = strings.TrimSpace(lines[1])
		}
	case "dir":
		info.Kind = copyEntryDir
	case "file":
		info.Kind = copyEntryFile
	case "other":
		info.Kind = copyEntryOther
	case "":
		// Preserve compatibility with mock connections that return an empty
		// successful result for untargeted commands.
		info.Kind = copyEntryFile
	default:
		info.Kind = copyEntryMissing
	}
	return info, nil
}

func (h *posixCopyHandler) listDir(ctx context.Context, conn connector.Connection, path string) ([]string, error) {
	cmd := fmt.Sprintf("find %s -mindepth 1 -maxdepth 1 -print", shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return nil, err
	}
	if res == nil || res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to list directory %s: %s", path, getErrorMsg(res, err))
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	names := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, copyBase(line))
		}
	}
	sort.Strings(names)
	return names, nil
}

func (h *posixCopyHandler) sameContent(ctx context.Context, conn connector.Connection, src, dest string) (bool, error) {
	cmd := fmt.Sprintf("cmp -s %s %s", shellQuote(src), shellQuote(dest))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res == nil {
		return false, fmt.Errorf("failed to compare %s and %s: no result returned", src, dest)
	}
	switch res.ExitCode {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("failed to compare %s and %s: %s", src, dest, getErrorMsg(res, nil))
	}
}

func (h *posixCopyHandler) copyFile(ctx context.Context, conn connector.Connection, src, dest string, recursive, force bool) (bool, error) {
	flags := []string{}
	if recursive {
		flags = append(flags, "-r")
	}
	// -n = no-clobber (don't overwrite if exists), skip when force is false
	if !force {
		flags = append(flags, "-n")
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

	// Replacing a destination symlink must remove the link itself rather than
	// writing through it to the link target.
	cmd := fmt.Sprintf("if [ -L %s ]; then rm -f %s; fi; cp %s %s %s",
		shellQuote(dest), shellQuote(dest), strings.Join(flags, " "), shellQuote(src), shellQuote(dest))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("cp failed: %s", strings.TrimSpace(res.Stderr))
	}
	return true, nil
}

func (h *posixCopyHandler) copySymlink(ctx context.Context, conn connector.Connection, target, dest string) error {
	cmd := fmt.Sprintf("if [ -d %s ] && [ ! -L %s ]; then echo 'destination is a directory' >&2; exit 1; fi; rm -f %s; ln -s %s %s",
		shellQuote(dest), shellQuote(dest), shellQuote(dest), shellQuote(target), shellQuote(dest))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s", getErrorMsg(res, err))
	}
	return nil
}

func (h *posixCopyHandler) makeDir(ctx context.Context, conn connector.Connection, path string) error {
	cmd := fmt.Sprintf("mkdir -p %s", shellQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("mkdir failed: %s", getErrorMsg(res, err))
	}
	return nil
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

func (h *windowsCopyHandler) resolveGlobs(ctx context.Context, conn connector.Connection, pattern string, includeHidden bool) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}, nil
	}
	allowDot := globPatternHasLeadingDotSegment(pattern)
	include := "false"
	if includeHidden {
		include = "true"
	}
	allow := "false"
	if allowDot {
		allow = "true"
	}
	script := fmt.Sprintf(`$ErrorActionPreference = 'SilentlyContinue'
$pattern = %s
$includeHidden = $%s
$allowDot = $%s
$items = Get-ChildItem -Path $pattern -Force -ErrorAction SilentlyContinue
foreach ($item in $items) {
    $isHidden = $item.Name.StartsWith('.') -or (($item.Attributes -band [System.IO.FileAttributes]::Hidden) -ne 0)
    if ($isHidden -and -not $includeHidden -and -not $allowDot) { continue }
    Write-Output $item.FullName
}`, psQuote(pattern), include, allow)
	res, err := h.execute(ctx, conn, script)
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
	matches := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			matches = append(matches, line)
		}
	}
	sort.Strings(matches)
	return matches, nil
}

func globPatternHasLeadingDotSegment(pattern string) bool {
	normalized := strings.ReplaceAll(pattern, "\\", "/")
	parts := strings.Split(normalized, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if strings.ContainsAny(parts[i], "*?[") {
			return strings.HasPrefix(parts[i], ".")
		}
	}
	return false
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

func (h *windowsCopyHandler) statEntry(ctx context.Context, conn connector.Connection, path string) (*copyEntryInfo, error) {
	script := fmt.Sprintf(`$ErrorActionPreference = 'SilentlyContinue'
$item = Get-Item -LiteralPath %s -Force -ErrorAction SilentlyContinue
if ($null -eq $item) {
    Write-Output 'missing'
} elseif ($item.LinkType -eq 'SymbolicLink' -or $item.LinkType -eq 'Junction') {
    Write-Output 'link'
    Write-Output ([string]($item.Target -join ','))
} elseif ($item.PSIsContainer) {
    Write-Output 'dir'
} else {
    Write-Output 'file'
}`, psQuote(path))
	res, err := h.execute(ctx, conn, script)
	if err != nil {
		return nil, err
	}
	if res == nil || res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to stat %s: %s", path, getErrorMsg(res, err))
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimRight(res.Stdout, "\r\n"), "\r\n", "\n"), "\n")
	kind := strings.TrimSpace(lines[0])
	info := &copyEntryInfo{}
	switch kind {
	case "link":
		info.Kind = copyEntryLink
		if len(lines) > 1 {
			info.Target = strings.TrimSpace(lines[1])
		}
	case "dir":
		info.Kind = copyEntryDir
	case "file":
		info.Kind = copyEntryFile
	case "":
		// Preserve compatibility with mock connections that return an empty
		// successful result for untargeted commands.
		info.Kind = copyEntryFile
	default:
		info.Kind = copyEntryMissing
	}
	return info, nil
}

func (h *windowsCopyHandler) listDir(ctx context.Context, conn connector.Connection, path string) ([]string, error) {
	script := fmt.Sprintf("Get-ChildItem -LiteralPath %s -Force -ErrorAction Stop | ForEach-Object { $_.Name }", psQuote(path))
	res, err := h.execute(ctx, conn, script)
	if err != nil {
		return nil, err
	}
	if res == nil || res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to list directory %s: %s", path, getErrorMsg(res, err))
	}
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	names := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (h *windowsCopyHandler) sameContent(ctx context.Context, conn connector.Connection, src, dest string) (bool, error) {
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$a = (Get-FileHash -LiteralPath %s -Algorithm SHA256).Hash
$b = (Get-FileHash -LiteralPath %s -Algorithm SHA256).Hash
if ($a -eq $b) { Write-Output 'same' } else { Write-Output 'different' }`, psQuote(src), psQuote(dest))
	res, err := h.execute(ctx, conn, script)
	if err != nil {
		return false, err
	}
	if res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("failed to compare %s and %s: %s", src, dest, getErrorMsg(res, err))
	}
	return strings.TrimSpace(res.Stdout) == "same", nil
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
	if force {
		cmd = fmt.Sprintf("$ErrorActionPreference = 'Stop'; $d = %s; if (Test-Path -LiteralPath $d) { $it = Get-Item -LiteralPath $d -Force; if ($it.LinkType -eq 'SymbolicLink' -or $it.LinkType -eq 'Junction') { Remove-Item -LiteralPath $d -Force } }; Copy-Item %s",
			psQuote(dest), strings.Join(flags, " "))
	}
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("Copy-Item failed: %s", getErrorMsg(res, nil))
	}
	return true, nil
}

func (h *windowsCopyHandler) copySymlink(ctx context.Context, conn connector.Connection, target, dest string) error {
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$d = %s
if (Test-Path -LiteralPath $d) {
    $item = Get-Item -LiteralPath $d -Force
    if ($item.PSIsContainer -and $item.LinkType -notin @('SymbolicLink','Junction')) {
        throw "destination is a directory: $d"
    }
    Remove-Item -LiteralPath $d -Force
}
New-Item -ItemType SymbolicLink -Path $d -Target %s | Out-Null`, psQuote(dest), psQuote(target))
	res, err := h.execute(ctx, conn, script)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("failed to create symlink %s -> %s: %s", dest, target, getErrorMsg(res, nil))
	}
	return nil
}

func (h *windowsCopyHandler) makeDir(ctx context.Context, conn connector.Connection, path string) error {
	cmd := fmt.Sprintf("$ErrorActionPreference = 'Stop'; New-Item -ItemType Directory -Force -Path %s | Out-Null", psQuote(path))
	res, err := h.execute(ctx, conn, cmd)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("failed to create directory %s: %s", path, getErrorMsg(res, nil))
	}
	return nil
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
