package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
)

// EditModule makes targeted changes to an existing text file: ensure a line,
// remove lines, or regex-replace. Edits must be idempotent (checked before
// anything is written) and the file is replaced atomically.
type EditModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// EditConfig is the parsed module configuration.
type EditConfig struct {
	Path     string
	Create   bool
	Backup   bool
	Validate string
	Edits    []editOp
}

// editOp is one edit; exactly one of Line, Absent or Replace is set.
type editOp struct {
	Line    string
	Match   *regexp.Regexp
	After   *regexp.Regexp
	Before  *regexp.Regexp
	Absent  *regexp.Regexp
	Replace *regexp.Regexp
	With    string
}

var (
	editConfigFields = []string{"path", "create", "backup", "validate", "edits"}
	editOpFields     = map[string][]string{
		"line":    {"line", "match", "after", "before"},
		"absent":  {"absent"},
		"replace": {"replace", "with"},
	}
	pythonBackrefPattern = regexp.MustCompile(`\\[0-9]`)
)

// NewEditModule creates a new edit module.
func NewEditModule(connManager connector.Manager, logger logger.Logger) *EditModule {
	return &EditModule{connManager: connManager, logger: logger}
}

func (m *EditModule) Name() string {
	return "edit"
}

func (m *EditModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: editConfigFields,
		ListItemFieldsFunc: map[string]func(item map[string]any) ([]string, bool){
			"edits": func(item map[string]any) ([]string, bool) {
				var kinds []string
				for _, kind := range []string{"line", "absent", "replace"} {
					if _, ok := item[kind]; ok {
						kinds = append(kinds, kind)
					}
				}
				if len(kinds) != 1 {
					return nil, false
				}
				return editOpFields[kinds[0]], true
			},
		},
	}
}

func (m *EditModule) Validate(config any) error {
	_, err := parseEditConfig(config)
	return err
}

func (m *EditModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	run, err := m.prepare(ctx, config)
	if err != nil {
		return nil, err
	}

	changes := run.changes
	if run.willChange() && !run.exists {
		changes = append([]string{"create " + run.path}, changes...)
	}
	return &module.PlanResult{
		WillChange: run.willChange(),
		Changes:    changes,
		Details:    map[string]any{"path": run.path},
	}, nil
}

func (m *EditModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	run, err := m.prepare(ctx, config)
	if err != nil {
		return nil, err
	}

	if !run.willChange() {
		return &module.ApplyResult{
			Changed: false,
			Message: fmt.Sprintf("%s already in desired state", run.path),
			Details: map[string]any{"path": run.path},
		}, nil
	}

	if err := run.write(ctx); err != nil {
		return nil, err
	}

	return &module.ApplyResult{
		Changed: true,
		Message: fmt.Sprintf("Edited %s (%d change(s))", run.path, len(run.changes)),
		Changes: run.changes,
		Details: map[string]any{"path": run.path},
	}, nil
}

// editRun is what Plan and Apply share: the file as read and the content the
// edits produce, so the plan is exactly what Apply writes.
type editRun struct {
	cfg          *EditConfig
	conn         connector.Connection
	esc          *connector.EscalationConfig
	windows      bool
	path         string // symlinks resolved, so the link itself is never replaced
	exists       bool
	expectedHash string // sha256 of the content as read; verified before the rename
	old          string
	new          string
	changes      []string
}

func (r *editRun) willChange() bool {
	return r.new != r.old
}

func (m *EditModule) prepare(ctx context.Context, config any) (*editRun, error) {
	cfg, err := parseEditConfig(config)
	if err != nil {
		return nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, m.connManager, m.logger)
	if err != nil {
		return nil, err
	}
	conn := hostCtx.Connection

	windowsTarget := isWindows(detectOS(ctx, conn, hostCtx.OSFamily)) || isWinRMConn(conn)
	effectiveOS := hostCtx.OSFamily
	if windowsTarget {
		effectiveOS = "windows"
	}

	if err := expandHomePaths(ctx, conn, effectiveOS, &cfg.Path); err != nil {
		return nil, err
	}
	if windowsTarget {
		if !isWindowsAbsPath(cfg.Path) {
			return nil, diagnostic.ModuleValidationError("edit", fmt.Sprintf("path %q must be absolute (e.g. C:\\path\\to\\file)", cfg.Path))
		}
	} else if !strings.HasPrefix(cfg.Path, "/") {
		return nil, diagnostic.ModuleValidationError("edit", fmt.Sprintf("path %q must be absolute", cfg.Path))
	}

	run := &editRun{cfg: cfg, conn: conn, esc: module.HandlerEscalation(ctx), windows: windowsTarget}
	if err := run.read(ctx); err != nil {
		return nil, err
	}
	if !run.exists && !cfg.Create {
		return nil, diagnostic.ModuleValidationError("edit", fmt.Sprintf("%s does not exist; set create: true to create it", run.path))
	}

	run.new, run.changes, err = planEdits(run.old, cfg.Edits)
	if err != nil {
		return nil, err
	}
	return run, nil
}

// read loads the target file. The content is base64-encoded in transit so
// it round-trips byte for byte.
func (r *editRun) read(ctx context.Context) error {
	if r.windows {
		return r.readWindows(ctx)
	}
	q := shellQuote(r.cfg.Path)
	cmd := fmt.Sprintf(`r=$(readlink -f %s 2>/dev/null) || r=%s; `+
		`if [ -f "$r" ]; then echo file; echo "$r"; base64 < "$r"; `+
		`elif [ -e "$r" ]; then echo other; echo "$r"; `+
		`else echo missing; echo "$r"; fi`, q, q)

	res, err := escalatedExecute(ctx, r.conn, cmd, r.esc)
	if err != nil || res == nil || res.ExitCode != 0 {
		return fmt.Errorf("failed to read %s: %s", r.cfg.Path, getErrorMsg(res, err))
	}
	return r.parseReadOutput(res.Stdout)
}

func (r *editRun) parseReadOutput(stdout string) error {
	normalized := strings.ReplaceAll(stdout, "\r\n", "\n")
	parts := strings.SplitN(normalized, "\n", 3)
	// parsed into up to 3 lines: state, resolved path, base64 payload
	if len(parts) < 2 {
		return fmt.Errorf("failed to read %s: unexpected output %q", r.cfg.Path, stdout)
	}
	state, resolved := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	r.path = resolved

	switch state {
	case "missing":
		return nil
	case "other":
		return diagnostic.ModuleValidationError("edit", fmt.Sprintf("%s exists but is not a regular file", resolved))
	case "file":
		encoded := ""
		if len(parts) == 3 {
			encoded = strings.Join(strings.Fields(parts[2]), "")
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return fmt.Errorf("failed to decode content of %s: %w", resolved, err)
		}
		sum := sha256.Sum256(data)
		r.exists, r.old = true, string(data)
		r.expectedHash = hex.EncodeToString(sum[:])
		return nil
	default:
		return fmt.Errorf("failed to read %s: unexpected output %q", r.cfg.Path, stdout)
	}
}

func (r *editRun) readWindows(ctx context.Context) error {
	winPath := strings.ReplaceAll(r.cfg.Path, "/", `\`)
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$r = %s
for ($i = 0; $i -lt 16; $i++) {
    if (-not (Test-Path -LiteralPath $r)) { break }
    $it = Get-Item -LiteralPath $r -Force
    if ($it.LinkType -ne 'SymbolicLink' -or -not $it.Target) { break }
    $tgt = if ($it.Target -is [array]) { $it.Target[0] } else { [string]$it.Target }
    if ([System.IO.Path]::IsPathRooted($tgt)) {
        $r = $tgt
    } else {
        $r = [System.IO.Path]::GetFullPath((Join-Path (Split-Path -Parent $r) $tgt))
    }
}
if (Test-Path -LiteralPath $r -PathType Leaf) {
    Write-Output 'file'
    Write-Output $r
    $bytes = [System.IO.File]::ReadAllBytes($r)
    if ($bytes.Length -gt 0) { Write-Output ([Convert]::ToBase64String($bytes)) }
} elseif (Test-Path -LiteralPath $r) {
    Write-Output 'other'
    Write-Output $r
} else {
    Write-Output 'missing'
    Write-Output $r
}`, psQuote(winPath))

	res, err := executePowerShell(ctx, r.conn, script, r.esc)
	if err != nil || res == nil || res.ExitCode != 0 {
		return fmt.Errorf("failed to read %s: %s", r.cfg.Path, getErrorMsg(res, err))
	}
	return r.parseReadOutput(res.Stdout)
}

// write replaces the file atomically: the new content goes to a temp file in
// the same directory (same filesystem, so mv is an atomic rename), takes the
// original's mode and ownership, is validated and flushed, then renamed over
// the original. Any failure removes the temp file and leaves the original as it was.
func (r *editRun) write(ctx context.Context) error {
	if r.windows {
		return r.writeWindows(ctx)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(r.new))
	source, stage := fmt.Sprintf("printf '%%s' %s | base64 -d", shellQuote(encoded)), ""
	if len(encoded) > editChunkSize {
		var err error
		if stage, err = r.stage(ctx, encoded); err != nil {
			return err
		}
		source = `base64 -d < "$s"`
	}

	var b strings.Builder
	b.WriteString("set -e\n")
	fmt.Fprintf(&b, "p=%s\n", shellQuote(r.path))
	fmt.Fprintf(&b, "s=%s\n", shellQuote(stage))
	if !r.exists {
		b.WriteString(`mkdir -p "$(dirname "$p")"` + "\n")
	}
	b.WriteString(`t=$(mktemp "$(dirname "$p")/.anthesis-edit.XXXXXX")` + "\n")
	b.WriteString(`trap 'rm -f "$t" ${s:+"$s"}' EXIT` + "\n")
	if r.exists {
		// Writing into a copy keeps the original's mode, owner and group on the new file.
		b.WriteString(`cp -p "$p" "$t"` + "\n")
	} else {
		b.WriteString(`chmod 0644 "$t"` + "\n")
	}
	fmt.Fprintf(&b, "%s > \"$t\"\n", source)
	if r.cfg.Validate != "" {
		validate := strings.ReplaceAll(r.cfg.Validate, "%s", `"$t"`)
		fmt.Fprintf(&b, "if ! ( %s ) >&2; then echo \"validate failed; $p left unchanged\" >&2; exit 1; fi\n", validate)
	}
	b.WriteString(`sync "$t" 2>/dev/null || sync` + "\n")
	// Verify the file is unchanged since it was read so a concurrent writer is
	// never clobbered: the rename is refused if the content no longer matches.
	if r.exists {
		fmt.Fprintf(&b, `h=$( { sha256sum "$p" 2>/dev/null || shasum -a 256 "$p" 2>/dev/null; } | cut -d' ' -f1); `+
			`if [ "$h" != %s ]; then echo "file changed since it was read; $p left unchanged" >&2; exit 1; fi`+"\n", shellQuote(r.expectedHash))
	} else {
		b.WriteString(`if [ -e "$p" ]; then echo "file $p appeared since it was read; not creating" >&2; exit 1; fi` + "\n")
	}
	if r.cfg.Backup && r.exists {
		fmt.Fprintf(&b, "cp -p \"$p\" \"$p.%s.bak\"\n", time.Now().UTC().Format("20060102T150405Z"))
	}
	// The EXIT trap stays armed: after the rename $t is gone, and it still removes the staged upload.
	b.WriteString(`mv -f "$t" "$p"` + "\n")

	res, err := escalatedExecute(ctx, r.conn, b.String(), r.esc)
	if err != nil || res == nil || res.ExitCode != 0 {
		return fmt.Errorf("failed to write %s: %s", r.path, getErrorMsg(res, err))
	}
	return nil
}

// editChunkSize is the most base64 sent per command. A command is a single
// argument to the remote shell, which Linux caps at 128 KiB.
const editChunkSize = 64 << 10

// stage uploads base64 content too large for one command, in chunks, to a
// private (mode 0600) temp file and returns its path. The write script
// deletes it; on an upload failure it is deleted here.
func (r *editRun) stage(ctx context.Context, encoded string) (string, error) {
	stage := ""
	for start := 0; start < len(encoded); start += editChunkSize {
		chunk := shellQuote(encoded[start:min(start+editChunkSize, len(encoded))])
		cmd := fmt.Sprintf("printf '%%s' %s >> %s", chunk, shellQuote(stage))
		if stage == "" {
			cmd = fmt.Sprintf(`s=$(mktemp) && printf '%%s' %s > "$s" && echo "$s"`, chunk)
		}

		res, err := escalatedExecute(ctx, r.conn, cmd, r.esc)
		if err == nil && res != nil && res.ExitCode == 0 && stage == "" {
			lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
			stage = strings.TrimSpace(lines[len(lines)-1])
		}
		if err != nil || res == nil || res.ExitCode != 0 || !strings.HasPrefix(stage, "/") {
			if strings.HasPrefix(stage, "/") {
				_, _ = escalatedExecute(ctx, r.conn, "rm -f "+shellQuote(stage), r.esc)
			}
			return "", fmt.Errorf("failed to upload new content of %s: %s", r.path, getErrorMsg(res, err))
		}
	}
	return stage, nil
}

// windowsEditStageChunkBytes caps raw base64 sent via stdin per WinRM command.
const windowsEditStageChunkBytes = 64 << 10

func (r *editRun) stageWindows(ctx context.Context, encoded string) (string, error) {
	initScript := `$ErrorActionPreference = 'Stop'; $s = [System.IO.Path]::GetTempFileName(); Write-Output $s`
	res, err := executePowerShell(connector.WithStdin(ctx, nil), r.conn, initScript, r.esc)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", fmt.Errorf("failed to create stage file for %s: %s", r.path, getErrorMsg(res, err))
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	stage := strings.TrimSpace(lines[len(lines)-1])
	if !isWindowsAbsPath(stage) {
		return "", fmt.Errorf("failed to create stage file for %s: unexpected path %q", r.path, stage)
	}

	appendScript := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$chunk = [Console]::In.ReadToEnd().Trim()
[System.IO.File]::AppendAllText(%s, $chunk)`, psQuote(stage))

	for start := 0; start < len(encoded); start += windowsEditStageChunkBytes {
		chunk := encoded[start:min(start+windowsEditStageChunkBytes, len(encoded))]
		cRes, cErr := executePowerShell(connector.WithStdin(ctx, []byte(chunk)), r.conn, appendScript, r.esc)
		if cErr != nil || cRes == nil || cRes.ExitCode != 0 {
			_, _ = executePowerShell(connector.WithStdin(ctx, nil), r.conn, fmt.Sprintf(`Remove-Item -LiteralPath %s -Force -ErrorAction SilentlyContinue`, psQuote(stage)), r.esc)
			return "", fmt.Errorf("failed to upload new content of %s: %s", r.path, getErrorMsg(cRes, cErr))
		}
	}
	return stage, nil
}

func (r *editRun) writeWindows(ctx context.Context) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(r.new))
	stage := ""
	var stdinPayload []byte
	if len(encoded) > windowsEditStageChunkBytes {
		var err error
		if stage, err = r.stageWindows(ctx, encoded); err != nil {
			return err
		}
	} else {
		stdinPayload = []byte(encoded)
	}

	var validateBlock string
	if r.cfg.Validate != "" {
		// Quote $t for cmd.exe and run the caller's validation command before replacing the original.
		escapedVal := strings.ReplaceAll(r.cfg.Validate, "'", "''")
		validateBlock = fmt.Sprintf(`
    $valCmd = ('%s').Replace('%%s', ('"' + $t + '"'))
    & cmd.exe /c $valCmd | Out-Null
    if ($LASTEXITCODE -ne 0) {
        [Console]::Error.WriteLine("validate failed; $p left unchanged")
        exit 1
    }`, escapedVal)
	}

	var verifyBlock string
	if r.exists {
		verifyBlock = fmt.Sprintf(`
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) {
        [Console]::Error.WriteLine("file changed since it was read; $p left unchanged")
        exit 1
    }
    $curHash = (Get-FileHash -LiteralPath $p -Algorithm SHA256).Hash.ToLower()
    if ($curHash -ne %s) {
        [Console]::Error.WriteLine("file changed since it was read; $p left unchanged")
        exit 1
    }`, psQuote(r.expectedHash))
	} else {
		verifyBlock = `
    if (Test-Path -LiteralPath $p) {
        [Console]::Error.WriteLine("file $p appeared since it was read; not creating")
        exit 1
    }`
	}

	var backupBlock string
	if r.cfg.Backup && r.exists {
		ts := time.Now().UTC().Format("20060102T150405Z")
		backupBlock = fmt.Sprintf(`
    Copy-Item -LiteralPath $p -Destination ($p + '.%s.bak') -Force`, ts)
	}

	readBytesLine := `$b64 = [Console]::In.ReadToEnd().Trim()`
	if stage != "" {
		readBytesLine = `$b64 = [System.IO.File]::ReadAllText($s).Trim()`
	}

	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$p = %s
$s = %s
$dir = Split-Path -Parent $p
if ($dir -and -not (Test-Path -LiteralPath $dir)) {
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
}
$t = Join-Path $dir ('.anthesis-edit.' + [guid]::NewGuid().ToString('N'))
try {
    %s
    $bytes = if ($b64.Length -gt 0) { [Convert]::FromBase64String($b64) } else { [byte[]]@() }
    [System.IO.File]::WriteAllBytes($t, $bytes)
    if (Test-Path -LiteralPath $p -PathType Leaf) {
        try {
            $acl = Get-Acl -LiteralPath $p
            Set-Acl -LiteralPath $t -AclObject $acl -ErrorAction SilentlyContinue
        } catch {}
    }%s%s%s
    Move-Item -LiteralPath $t -Destination $p -Force
} finally {
    if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Force -ErrorAction SilentlyContinue }
    if ($s -and (Test-Path -LiteralPath $s)) { Remove-Item -LiteralPath $s -Force -ErrorAction SilentlyContinue }
}`, psQuote(r.path), psQuote(stage), readBytesLine, validateBlock, verifyBlock, backupBlock)

	res, err := executePowerShell(connector.WithStdin(ctx, stdinPayload), r.conn, script, r.esc)
	if err != nil || res == nil || res.ExitCode != 0 {
		if stage != "" {
			_, _ = executePowerShell(connector.WithStdin(ctx, nil), r.conn, fmt.Sprintf(`Remove-Item -LiteralPath %s -Force -ErrorAction SilentlyContinue`, psQuote(stage)), r.esc)
		}
		return fmt.Errorf("failed to write %s: %s", r.path, getErrorMsg(res, err))
	}
	return nil
}

func isWindowsAbsPath(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func isAnyAbsOrHomePath(p string) bool {
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || isWindowsAbsPath(p)
}

// planEdits applies the edits and refuses edits that would change the file
// again on a second run, so every edit that is written is idempotent.
//
// Line endings are normalized to LF before the edits run and restored to the
// file's dominant ending after, so patterns and inserted lines work identically
// on CRLF and LF files. A file no edit matches is returned byte for byte.
func planEdits(content string, ops []editOp) (string, []string, error) {
	ending := detectLineEnding(content)
	canonical := toCanonical(content)
	next, changes := applyEdits(canonical, ops)
	if next == canonical {
		return content, nil, nil
	}
	if again, extra := applyEdits(next, ops); again != next {
		reason := "a second run changes it again"
		if len(extra) > 0 {
			reason = "a second run would " + extra[0]
		}
		return "", nil, diagnostic.ModuleValidationError("edit", "edits are not idempotent: "+reason+"; tighten the pattern so it no longer matches its own result")
	}
	return toLineEnding(next, ending), changes, nil
}

// detectLineEnding reports the line ending the content predominantly uses.
// CRLF wins when it is at least as common as bare LF, so a file that is mostly
// CRLF with a stray LF is still normalized to CRLF.
func detectLineEnding(content string) string {
	crlf := strings.Count(content, "\r\n")
	if crlf > strings.Count(content, "\n")-crlf {
		return "\r\n"
	}
	return "\n"
}

// toCanonical rewrites CRLF line endings to LF so edits and patterns operate
// on a single, well-defined line boundary.
func toCanonical(content string) string {
	return strings.ReplaceAll(content, "\r\n", "\n")
}

// toLineEnding rewrites canonical LF content to the file's line ending.
func toLineEnding(content, ending string) string {
	if ending == "\n" {
		return content
	}
	return strings.ReplaceAll(content, "\n", ending)
}

// applyEdits applies the edits in order and describes each change.
func applyEdits(content string, ops []editOp) (string, []string) {
	var changes []string
	for i, op := range ops {
		var desc []string
		switch {
		case op.Replace != nil:
			if next := op.Replace.ReplaceAllString(content, op.With); next != content {
				n := len(op.Replace.FindAllStringIndex(content, -1))
				desc = []string{fmt.Sprintf("replace %d match(es) of %q", n, op.Replace.String())}
				content = next
			}
		default:
			lines, trailingNewline := splitLines(content)
			if op.Absent != nil {
				lines, desc = removeLines(lines, op.Absent)
			} else {
				lines, desc = ensureLine(lines, op)
			}
			content = joinLines(lines, trailingNewline)
		}
		for _, d := range desc {
			changes = append(changes, fmt.Sprintf("edits[%d]: %s", i, d))
		}
	}
	return content, changes
}

// ensureLine leaves exactly one line matching op.Match, equal to op.Line:
// the first match is set to op.Line and later matches are removed. With no
// match, op.Line is inserted after the first op.After match, before the first
// op.Before match, or at the end of the file.
func ensureLine(lines []string, op editOp) ([]string, []string) {
	out := make([]string, 0, len(lines)+1)
	var desc []string
	found := false
	for n, l := range lines {
		if !op.Match.MatchString(l) {
			out = append(out, l)
			continue
		}
		if found {
			desc = append(desc, fmt.Sprintf("remove duplicate line %d %q", n+1, l))
			continue
		}
		found = true
		if l != op.Line {
			desc = append(desc, fmt.Sprintf("line %d: %q -> %q", n+1, l, op.Line))
		}
		out = append(out, op.Line)
	}
	if found {
		return out, desc
	}

	at, where := len(out), "at end of file"
	anchor, offset, label := op.After, 1, "after"
	if op.Before != nil {
		anchor, offset, label = op.Before, 0, "before"
	}
	if anchor != nil {
		if idx := slices.IndexFunc(out, anchor.MatchString); idx >= 0 {
			at, where = idx+offset, fmt.Sprintf("%s line %d", label, idx+1)
		} else {
			where = fmt.Sprintf("at end of file (no line matches %s %q)", label, anchor.String())
		}
	}
	return slices.Insert(out, at, op.Line), append(desc, fmt.Sprintf("insert %q %s", op.Line, where))
}

func removeLines(lines []string, pattern *regexp.Regexp) ([]string, []string) {
	out := make([]string, 0, len(lines))
	var desc []string
	for n, l := range lines {
		if pattern.MatchString(l) {
			desc = append(desc, fmt.Sprintf("remove line %d %q", n+1, l))
			continue
		}
		out = append(out, l)
	}
	return out, desc
}

// splitLines splits content into lines; an empty file counts as ending in a
// newline so lines added to it are newline-terminated.
func splitLines(content string) ([]string, bool) {
	if content == "" {
		return nil, true
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n"), strings.HasSuffix(content, "\n")
}

func joinLines(lines []string, trailingNewline bool) string {
	if len(lines) == 0 {
		return ""
	}
	joined := strings.Join(lines, "\n")
	if trailingNewline {
		joined += "\n"
	}
	return joined
}

func parseEditConfig(config any) (*EditConfig, error) {
	cfgMap, err := module.ValidateConfigMap("edit", config)
	if err != nil {
		return nil, err
	}
	if err := rejectUnknownEditFields(cfgMap, editConfigFields, ""); err != nil {
		return nil, err
	}

	cfg := &EditConfig{}
	if cfg.Path, err = module.ParseRequiredStringField("edit", cfgMap, "path"); err != nil {
		return nil, err
	}
	if !isAnyAbsOrHomePath(cfg.Path) {
		return nil, diagnostic.ModuleValidationError("edit", fmt.Sprintf("path %q must be absolute", cfg.Path))
	}
	if cfg.Create, err = module.ParseOptionalBoolField("edit", cfgMap, "create"); err != nil {
		return nil, err
	}
	if cfg.Backup, err = module.ParseOptionalBoolField("edit", cfgMap, "backup"); err != nil {
		return nil, err
	}
	if cfg.Validate, err = module.ParseOptionalStringField("edit", cfgMap, "validate"); err != nil {
		return nil, err
	}
	if cfg.Validate != "" && !strings.Contains(cfg.Validate, "%s") {
		return nil, diagnostic.ModuleValidationError("edit", "validate must contain %s, which is replaced by the path of the new file before it is put in place")
	}

	rawEdits, ok := cfgMap["edits"].([]any)
	if !ok || len(rawEdits) == 0 {
		return nil, diagnostic.ModuleValidationError("edit", "edits is required and must be a non-empty list")
	}
	for i, raw := range rawEdits {
		op, err := parseEditOp(i, raw)
		if err != nil {
			return nil, err
		}
		cfg.Edits = append(cfg.Edits, op)
	}
	return cfg, nil
}

func parseEditOp(i int, raw any) (editOp, error) {
	fail := func(format string, args ...any) (editOp, error) {
		return editOp{}, diagnostic.ModuleValidationError("edit", fmt.Sprintf("edits[%d]: ", i)+fmt.Sprintf(format, args...))
	}

	m, ok := raw.(map[string]any)
	if !ok {
		return fail("must be a map")
	}

	var kinds []string
	for _, kind := range []string{"line", "absent", "replace"} {
		if _, ok := m[kind]; ok {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) != 1 {
		return fail("must set exactly one of line, absent or replace")
	}
	kind := kinds[0]
	if err := rejectUnknownEditFields(m, editOpFields[kind], fmt.Sprintf("edits[%d]", i)); err != nil {
		return editOp{}, err
	}

	str := func(key string) (string, error) {
		v, exists := m[key]
		if !exists || v == nil {
			return "", nil
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("%s must be a string", key)
		}
		return s, nil
	}
	pattern := func(key, prefix string) (*regexp.Regexp, error) {
		s, err := str(key)
		if err != nil || s == "" {
			return nil, err
		}
		re, err := regexp.Compile(prefix + s)
		if err != nil {
			return nil, fmt.Errorf("%s is not a valid regular expression: %v", key, err)
		}
		return re, nil
	}

	var op editOp
	var err error
	switch kind {
	case "line":
		if op.Line, err = str("line"); err != nil {
			return fail("%v", err)
		}
		if op.Line == "" || strings.ContainsAny(op.Line, "\r\n") {
			return fail("line must be a single, non-empty line")
		}
		if op.Match, err = pattern("match", ""); err != nil {
			return fail("%v", err)
		}
		if op.Match == nil {
			op.Match = regexp.MustCompile("^" + regexp.QuoteMeta(op.Line) + "$")
		}
		if !op.Match.MatchString(op.Line) {
			return fail("match %q does not match line %q, so the line would be added again on every run", op.Match.String(), op.Line)
		}
		if op.After, err = pattern("after", ""); err != nil {
			return fail("%v", err)
		}
		if op.Before, err = pattern("before", ""); err != nil {
			return fail("%v", err)
		}
		if op.After != nil && op.Before != nil {
			return fail("set after or before, not both")
		}
	case "absent":
		if op.Absent, err = pattern("absent", ""); err != nil {
			return fail("%v", err)
		}
		if op.Absent == nil {
			return fail("absent must be a non-empty regular expression")
		}
	case "replace":
		// (?m): ^ and $ match at line boundaries, the useful default for config files.
		if op.Replace, err = pattern("replace", "(?m)"); err != nil {
			return fail("%v", err)
		}
		if op.Replace == nil {
			return fail("replace must be a non-empty regular expression")
		}
		if op.With, err = str("with"); err != nil {
			return fail("%v", err)
		}
		if pythonBackrefPattern.MatchString(op.With) {
			return fail("with uses \\N back-references; use ${N} instead (e.g. ${1})")
		}
	}
	return op, nil
}

// rejectUnknownEditFields catches typos such as "mach:" that would otherwise
// be ignored. Keys starting with "_" are injected by the executor.
func rejectUnknownEditFields(m map[string]any, allowed []string, scope string) error {
	var unknown []string
	for key := range m {
		if !strings.HasPrefix(key, "_") && !slices.Contains(allowed, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	if scope != "" {
		for i, key := range unknown {
			unknown[i] = scope + "." + key
		}
	}
	return diagnostic.ModuleUnsupportedFieldsError("edit", unknown, allowed)
}
