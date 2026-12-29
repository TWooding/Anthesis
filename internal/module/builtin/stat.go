package builtin

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
	module "github.com/twooding/anthesis/internal/module"
)

// StatModule inspects path metadata without modifying the target host.
type StatModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// StatConfig represents configuration for the stat module.
type StatConfig struct {
	Path   string `yaml:"path" json:"path"`
	Follow bool   `yaml:"follow,omitempty" json:"follow,omitempty"`
}

// statResult is the normalized metadata returned for a path.
type statResult struct {
	Path        string
	Exists      bool
	IsFile      bool
	IsDir       bool
	IsLink      bool
	Target      string
	Mode        string
	Owner       string
	Group       string
	Size        int64
	EntryCount  int
	HasContents bool
}

func (r *statResult) details() map[string]any {
	return map[string]any{
		"path":         r.Path,
		"exists":       r.Exists,
		"is_file":      r.IsFile,
		"is_dir":       r.IsDir,
		"is_link":      r.IsLink,
		"target":       r.Target,
		"mode":         r.Mode,
		"owner":        r.Owner,
		"group":        r.Group,
		"size":         r.Size,
		"entry_count":  r.EntryCount,
		"has_contents": r.HasContents,
	}
}

func (r *statResult) summary() string {
	if !r.Exists {
		return "path does not exist"
	}
	switch {
	case r.IsDir:
		return fmt.Sprintf("directory with %d entries", r.EntryCount)
	case r.IsFile:
		return fmt.Sprintf("file (%d bytes)", r.Size)
	case r.IsLink:
		if r.Target == "" {
			return "symbolic link"
		}
		return fmt.Sprintf("symbolic link -> %s", r.Target)
	default:
		return "path exists"
	}
}

// statHandler abstracts platform-specific path inspection.
type statHandler interface {
	inspect(ctx context.Context, conn connector.Connection, cfg *StatConfig) (*statResult, error)
}

// NewStatModule creates a new stat module.
func NewStatModule(connManager connector.Manager, logger logger.Logger) *StatModule {
	return &StatModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (s *StatModule) Name() string {
	return "stat"
}

func (s *StatModule) ConfigSchema() module.ConfigSchema {
	return module.ConfigSchema{
		Fields: []string{"path", "follow"},
	}
}

func (s *StatModule) Validate(config any) error {
	cfgMap, err := module.ValidateConfigMap("stat", config)
	if err != nil {
		return err
	}
	if err := module.ValidateConfigSchema("stat", cfgMap, s.ConfigSchema()); err != nil {
		return err
	}
	_, err = parseStatConfigMap(cfgMap)
	return err
}

func (s *StatModule) Plan(ctx context.Context, config any) (*module.PlanResult, error) {
	cfg, res, err := s.inspect(ctx, config)
	if err != nil {
		return nil, err
	}

	return &module.PlanResult{
		WillChange: false,
		Changes:    []string{fmt.Sprintf("Inspect %s: %s", cfg.Path, res.summary())},
		Details:    res.details(),
	}, nil
}

func (s *StatModule) Apply(ctx context.Context, config any) (*module.ApplyResult, error) {
	cfg, res, err := s.inspect(ctx, config)
	if err != nil {
		return nil, err
	}

	return &module.ApplyResult{
		Changed: false,
		Message: fmt.Sprintf("Stat %s: %s", cfg.Path, res.summary()),
		Changes: []string{},
		Details: res.details(),
	}, nil
}

func (s *StatModule) inspect(ctx context.Context, config any) (*StatConfig, *statResult, error) {
	cfg, err := s.parseConfig(config)
	if err != nil {
		return nil, nil, err
	}

	hostCtx, err := module.GetTargetHostCtx(ctx, config, s.connManager, s.logger)
	if err != nil {
		return nil, nil, err
	}

	if err := expandHomePaths(ctx, hostCtx.Connection, hostCtx.OSFamily, &cfg.Path); err != nil {
		return nil, nil, err
	}

	res, err := s.getHandler(ctx, config).inspect(ctx, hostCtx.Connection, cfg)
	if err != nil {
		return nil, nil, err
	}
	return cfg, res, nil
}

func (s *StatModule) parseConfig(config any) (*StatConfig, error) {
	cfgMap, err := module.ValidateConfigMap("stat", config)
	if err != nil {
		return nil, err
	}
	return parseStatConfigMap(cfgMap)
}

func parseStatConfigMap(cfgMap map[string]any) (*StatConfig, error) {
	path, err := module.ParseRequiredStringField("stat", cfgMap, "path")
	if err != nil {
		return nil, err
	}
	follow, err := module.ParseOptionalBoolField("stat", cfgMap, "follow")
	if err != nil {
		return nil, err
	}
	return &StatConfig{Path: path, Follow: follow}, nil
}

func (s *StatModule) getHandler(ctx context.Context, config any) statHandler {
	configMap, ok := config.(map[string]any)
	if !ok {
		return &posixStatHandler{logger: s.logger, escConfig: module.HandlerEscalation(ctx)}
	}

	escConfig := module.HandlerEscalation(ctx)
	osFamily, _ := configMap["_host_os_family"].(string)
	if strings.EqualFold(strings.TrimSpace(osFamily), "windows") {
		return &windowsStatHandler{logger: s.logger, escConfig: escConfig}
	}
	return &posixStatHandler{logger: s.logger, escConfig: escConfig}
}

type posixStatHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *posixStatHandler) inspect(ctx context.Context, conn connector.Connection, cfg *StatConfig) (*statResult, error) {
	res, err := escalatedExecute(ctx, conn, posixStatScript(cfg.Path, cfg.Follow), h.escConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to stat %s: %w", cfg.Path, err)
	}
	if res == nil {
		return nil, fmt.Errorf("failed to stat %s: no result returned", cfg.Path)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to stat %s: %s", cfg.Path, getErrorMsg(res, err))
	}
	return parseStatOutput(cfg.Path, res.Stdout), nil
}

func posixStatScript(path string, follow bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "path=%s\n", shellQuote(path))
	if follow {
		b.WriteString("follow=1\n")
	} else {
		b.WriteString("follow=0\n")
	}
	b.WriteString(`exists=0
is_file=0
is_dir=0
is_link=0
target=''
mode=''
owner=''
group=''
size=0
entry_count=0

if [ -L "$path" ]; then
  is_link=1
  target=$(readlink "$path" 2>/dev/null || true)
fi

if [ "$follow" = "1" ]; then
  if [ -e "$path" ]; then exists=1; fi
else
  if [ -e "$path" ] || [ -L "$path" ]; then exists=1; fi
fi

if [ "$exists" = "1" ]; then
  if [ "$follow" = "1" ] || [ "$is_link" = "0" ]; then
    if [ -f "$path" ]; then is_file=1; fi
    if [ -d "$path" ]; then is_dir=1; fi
  fi

  if [ "$follow" = "1" ]; then
    meta=$(stat -L -c '%a|%U|%G|%s' "$path" 2>/dev/null || stat -L -f '%Lp|%Su|%Sg|%z' "$path" 2>/dev/null || true)
  else
    meta=$(stat -c '%a|%U|%G|%s' "$path" 2>/dev/null || stat -f '%Lp|%Su|%Sg|%z' "$path" 2>/dev/null || true)
  fi

  if [ -n "$meta" ]; then
    mode=${meta%%|*}
    rest=${meta#*|}
    owner=${rest%%|*}
    rest=${rest#*|}
    group=${rest%%|*}
    size=${rest#*|}
  fi

  if [ "$is_dir" = "1" ]; then
    entry_count=$(find "$path/." -mindepth 1 -maxdepth 1 -print 2>/dev/null | wc -l | tr -d ' ')
  fi
fi

printf 'exists=%s\n' "$exists"
printf 'is_file=%s\n' "$is_file"
printf 'is_dir=%s\n' "$is_dir"
printf 'is_link=%s\n' "$is_link"
printf 'target=%s\n' "$target"
printf 'mode=%s\n' "$mode"
printf 'owner=%s\n' "$owner"
printf 'group=%s\n' "$group"
printf 'size=%s\n' "$size"
printf 'entry_count=%s\n' "$entry_count"
`)
	return b.String()
}

type windowsStatHandler struct {
	logger    logger.Logger
	escConfig *connector.EscalationConfig
}

func (h *windowsStatHandler) inspect(ctx context.Context, conn connector.Connection, cfg *StatConfig) (*statResult, error) {
	res, err := executePowerShell(ctx, conn, windowsStatScript(cfg.Path, cfg.Follow), h.escConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to stat %s: %w", cfg.Path, err)
	}
	if res == nil {
		return nil, fmt.Errorf("failed to stat %s: no result returned", cfg.Path)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("failed to stat %s: %s", cfg.Path, getErrorMsg(res, err))
	}
	return parseStatOutput(cfg.Path, res.Stdout), nil
}

func windowsStatScript(path string, follow bool) string {
	followValue := "$false"
	if follow {
		followValue = "$true"
	}
	return fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$p = %s
$follow = %s
$exists = $false
$isFile = $false
$isDir = $false
$isLink = $false
$target = ''
$mode = ''
$owner = ''
$group = ''
$size = [int64]0
$entryCount = 0

$item = Get-Item -LiteralPath $p -Force -ErrorAction SilentlyContinue
if ($null -ne $item) {
    $isLink = ($item.LinkType -eq 'SymbolicLink' -or $item.LinkType -eq 'Junction')
    if ($isLink) {
        if ($item.Target) {
            $target = ([string]($item.Target -join ','))
        }
    }
    if ($follow -and $isLink) {
        $resolved = Resolve-Path -LiteralPath $p -ErrorAction SilentlyContinue
        if ($null -ne $resolved) {
            $exists = $true
            $metaItem = Get-Item -LiteralPath $resolved.Path -Force -ErrorAction SilentlyContinue
            $metaPath = $resolved.Path
        }
    } else {
        $exists = $true
        $metaItem = $item
        $metaPath = $p
    }
    if ($exists -and $null -ne $metaItem) {
        if ($follow -or -not $isLink) {
            $isDir = [bool]$metaItem.PSIsContainer
            $isFile = -not $isDir
        }
        if (-not $isDir -and $null -ne $metaItem.Length) {
            $size = [int64]$metaItem.Length
        }
        $acl = Get-Acl -LiteralPath $metaPath -ErrorAction SilentlyContinue
        if ($null -ne $acl) {
            $owner = [string]$acl.Owner
        }
        if ($isDir) {
            $entryCount = @(Get-ChildItem -LiteralPath $metaPath -Force -ErrorAction SilentlyContinue).Count
        }
    }
}

Write-Output ('exists=' + $exists.ToString().ToLower())
Write-Output ('is_file=' + $isFile.ToString().ToLower())
Write-Output ('is_dir=' + $isDir.ToString().ToLower())
Write-Output ('is_link=' + $isLink.ToString().ToLower())
Write-Output ('target=' + $target)
Write-Output ('mode=' + $mode)
Write-Output ('owner=' + $owner)
Write-Output ('group=' + $group)
Write-Output ('size=' + $size)
Write-Output ('entry_count=' + $entryCount)
`, psQuote(path), followValue)
}

func parseStatOutput(path, output string) *statResult {
	res := &statResult{Path: path}
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "exists":
			res.Exists = parseStatBool(value)
		case "is_file":
			res.IsFile = parseStatBool(value)
		case "is_dir":
			res.IsDir = parseStatBool(value)
		case "is_link":
			res.IsLink = parseStatBool(value)
		case "target":
			res.Target = value
		case "mode":
			res.Mode = normalizeStatMode(value)
		case "owner":
			res.Owner = strings.TrimSpace(value)
		case "group":
			res.Group = strings.TrimSpace(value)
		case "size":
			if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
				res.Size = n
			}
		case "entry_count":
			if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				res.EntryCount = n
			}
		}
	}
	res.HasContents = res.IsDir && res.EntryCount > 0
	return res
}

func parseStatBool(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "true") || strings.TrimSpace(value) == "1"
}

func normalizeStatMode(mode string) string {
	trimmed := strings.TrimSpace(mode)
	if trimmed == "" {
		return ""
	}
	parsed, err := strconv.ParseUint(trimmed, 8, 32)
	if err != nil {
		return trimmed
	}
	return fmt.Sprintf("%04o", parsed)
}
