package module

import (
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

const defaultSysctlConfigFile = "/etc/sysctl.d/99-anthesis.conf"

// SysctlModule manages Linux kernel parameters.
type SysctlModule struct {
	connManager connector.Manager
	logger      logger.Logger
}

// SysctlConfig represents module configuration.
type SysctlConfig struct {
	Params     map[string]string `yaml:"params,omitempty" json:"params,omitempty"`
	Persist    bool              `yaml:"persist,omitempty" json:"persist,omitempty"`
	Reload     bool              `yaml:"reload,omitempty" json:"reload,omitempty"`
	ConfigFile string            `yaml:"config_file,omitempty" json:"config_file,omitempty"`
}

// NewSysctlModule creates a new sysctl module.
func NewSysctlModule(connManager connector.Manager, logger logger.Logger) *SysctlModule {
	return &SysctlModule{
		connManager: connManager,
		logger:      logger,
	}
}

func (s *SysctlModule) Name() string {
	return "sysctl"
}

func (s *SysctlModule) Version() string {
	return "1.0.0"
}

func (s *SysctlModule) Validate(config any) error {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return diagnostic.ModuleValidationError("sysctl", "configuration must be a map")
	}

	allowedFields := map[string]struct{}{
		"name":            {},
		"value":           {},
		"params":          {},
		"persist":         {},
		"reload":          {},
		"config_file":     {},
		"_host":           {},
		"_host_address":   {},
		"_host_key":       {},
		"_host_os_family": {},
		"_host_password":  {},
	}

	unsupportedFields := make([]string, 0)
	for key := range cfgMap {
		if _, allowed := allowedFields[key]; !allowed {
			unsupportedFields = append(unsupportedFields, key)
		}
	}

	if len(unsupportedFields) > 0 {
		sort.Strings(unsupportedFields)
		return diagnostic.ModuleUnsupportedFieldsError(
			"sysctl",
			unsupportedFields,
			[]string{"name", "value", "params", "persist", "reload", "config_file"},
		)
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		return diagnostic.ModuleValidationError("sysctl", err.Error())
	}

	for key := range cfg.Params {
		if strings.TrimSpace(key) == "" {
			return diagnostic.ModuleValidationError("sysctl", "parameter name cannot be empty")
		}
	}

	if strings.TrimSpace(cfg.ConfigFile) == "" && cfg.Persist {
		return diagnostic.ModuleValidationError("sysctl", "config_file cannot be empty when persist is true")
	}

	return nil
}

func (s *SysctlModule) Plan(ctx context.Context, config any) (*PlanResult, error) {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		return nil, err
	}

	hostID, ok := cfgMap["_host"].(string)
	if !ok || strings.TrimSpace(hostID) == "" {
		return nil, fmt.Errorf("host information not available in config")
	}

	if s.connManager == nil {
		return nil, fmt.Errorf("connection manager not initialized")
	}

	conn, err := s.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	isLinux, err := s.isLinuxTarget(ctx, conn, cfgMap)
	if err != nil {
		return nil, err
	}
	if !isLinux {
		return &PlanResult{
			WillChange: false,
			Changes:    []string{"Skip sysctl configuration (unsupported on this OS)"},
			Details:    map[string]interface{}{"skipped": true},
		}, nil
	}

	keys := sortedSysctlKeys(cfg.Params)
	changes := make([]string, 0, len(keys)*2)
	willChange := false
	persistentNeedsChange := false
	persistentFileContent := ""
	persistentReadErr := error(nil)

	if cfg.Persist {
		persistentFileContent, persistentReadErr = s.readRemoteFile(ctx, conn, cfg.ConfigFile)
	}

	for _, key := range keys {
		desired := cfg.Params[key]

		currentRuntime, exists, err := s.getRuntimeValue(ctx, conn, key)
		if err != nil {
			willChange = true
			changes = append(changes, fmt.Sprintf("Set runtime sysctl %s=%s", key, desired))
		} else if !exists || normalizeSysctlValue(currentRuntime) != normalizeSysctlValue(desired) {
			willChange = true
			changes = append(changes, fmt.Sprintf("Set runtime sysctl %s=%s", key, desired))
		}

		if cfg.Persist {
			if persistentReadErr != nil {
				willChange = true
				persistentNeedsChange = true
				changes = append(changes, fmt.Sprintf("Persist sysctl %s=%s in %s", key, desired, cfg.ConfigFile))
				continue
			}

			persistValue, persisted := findSysctlValue(persistentFileContent, key)
			if !persisted || normalizeSysctlValue(persistValue) != normalizeSysctlValue(desired) {
				willChange = true
				persistentNeedsChange = true
				changes = append(changes, fmt.Sprintf("Persist sysctl %s=%s in %s", key, desired, cfg.ConfigFile))
			}
		}
	}

	if cfg.Reload && (!cfg.Persist || persistentNeedsChange) {
		if cfg.ConfigFile != "" && cfg.ConfigFile != defaultSysctlConfigFile {
			changes = append(changes, fmt.Sprintf("Reload sysctl settings from %s", cfg.ConfigFile))
		} else {
			changes = append(changes, "Reload system sysctl settings")
		}
	}

	return &PlanResult{
		WillChange: willChange,
		Changes:    changes,
		Details: map[string]interface{}{
			"parameter_count": len(cfg.Params),
			"persist":         cfg.Persist,
			"reload":          cfg.Reload,
			"config_file":     cfg.ConfigFile,
		},
	}, nil
}

func (s *SysctlModule) Apply(ctx context.Context, config any) (*ApplyResult, error) {
	cfgMap, ok := config.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("configuration must be a map")
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		return nil, err
	}

	hostID, ok := cfgMap["_host"].(string)
	if !ok || strings.TrimSpace(hostID) == "" {
		return nil, fmt.Errorf("host information not available in config")
	}

	hostPassword, _ := cfgMap["_host_password"].(string)

	if s.connManager == nil {
		return nil, fmt.Errorf("connection manager not initialized")
	}

	conn, err := s.connManager.GetConnection(hostID)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for host %s: %w", hostID, err)
	}

	isLinux, err := s.isLinuxTarget(ctx, conn, cfgMap)
	if err != nil {
		return nil, err
	}
	if !isLinux {
		return &ApplyResult{
			Changed: false,
			Message: "Skipped: sysctl module supports Linux targets only",
			Changes: []string{"Skip sysctl configuration (unsupported on this OS)"},
			Details: map[string]interface{}{"skipped": true},
		}, nil
	}

	esc := connector.EscalationConfig{
		Method:   "sudo",
		Password: hostPassword,
	}

	keys := sortedSysctlKeys(cfg.Params)
	changed := false
	changes := make([]string, 0, len(keys)*2)

	for _, key := range keys {
		desired := cfg.Params[key]

		currentRuntime, exists, err := s.getRuntimeValue(ctx, conn, key)
		if err != nil {
			if s.logger != nil {
				s.logger.Debug("failed to read runtime sysctl value", "key", key, "error", err)
			}
		}

		if err != nil || !exists || normalizeSysctlValue(currentRuntime) != normalizeSysctlValue(desired) {
			cmd := fmt.Sprintf("sysctl -w %s=%s", key, shellQuote(desired))
			result, execErr := conn.ExecuteEscalatedCommand(ctx, cmd, esc)
			if execErr != nil {
				return nil, fmt.Errorf("failed to set runtime sysctl %s: %w", key, execErr)
			}
			if result.ExitCode != 0 {
				return nil, fmt.Errorf("failed to set runtime sysctl %s: %s", key, strings.TrimSpace(result.Stderr))
			}

			changed = true
			changes = append(changes, fmt.Sprintf("Set runtime sysctl %s=%s", key, desired))
		}
	}

	persistentChanged := false
	if cfg.Persist {
		content, err := s.readRemoteFile(ctx, conn, cfg.ConfigFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read sysctl config file %s: %w", cfg.ConfigFile, err)
		}

		updatedContent, fileChanged := upsertSysctlValues(content, cfg.Params)
		if fileChanged {
			if err := s.writeRemoteFile(ctx, conn, cfg.ConfigFile, updatedContent, esc); err != nil {
				return nil, fmt.Errorf("failed to update sysctl config file %s: %w", cfg.ConfigFile, err)
			}

			changed = true
			persistentChanged = true
			for _, key := range keys {
				changes = append(changes, fmt.Sprintf("Persisted sysctl %s=%s in %s", key, cfg.Params[key], cfg.ConfigFile))
			}
		}
	}

	if cfg.Reload && (!cfg.Persist || persistentChanged) {
		reloadCmd := ""
		if cfg.ConfigFile != "" && cfg.ConfigFile != defaultSysctlConfigFile {
			reloadCmd = fmt.Sprintf("sysctl -p %s", shellQuote(cfg.ConfigFile))
		} else {
			reloadCmd = "sysctl --system"
		}

		reloadResult, reloadErr := conn.ExecuteEscalatedCommand(ctx, reloadCmd, esc)
		if reloadErr != nil {
			return nil, fmt.Errorf("failed to reload sysctl settings: %w", reloadErr)
		}
		if reloadResult.ExitCode != 0 {
			// fallback to -p if --system isn't supported on very old distros
			if reloadCmd == "sysctl --system" {
				reloadCmd = "sysctl -p"
				reloadResult, reloadErr = conn.ExecuteEscalatedCommand(ctx, reloadCmd, esc)
				if reloadErr != nil || reloadResult.ExitCode != 0 {
					return nil, fmt.Errorf("failed to reload sysctl settings: %s", strings.TrimSpace(reloadResult.Stderr))
				}
			} else {
				return nil, fmt.Errorf("failed to reload sysctl settings: %s", strings.TrimSpace(reloadResult.Stderr))
			}
		}

		if cfg.ConfigFile != "" && cfg.ConfigFile != defaultSysctlConfigFile {
			changes = append(changes, fmt.Sprintf("Reloaded sysctl settings from %s", cfg.ConfigFile))
		} else {
			changes = append(changes, "Reloaded system sysctl settings")
		}
	}

	message := "No changes required"
	if changed {
		message = fmt.Sprintf("Applied %d sysctl setting(s)", len(cfg.Params))
	}

	return &ApplyResult{
		Changed: changed,
		Message: message,
		Changes: changes,
		Details: map[string]interface{}{
			"parameter_count": len(cfg.Params),
			"persist":         cfg.Persist,
			"reload":          cfg.Reload,
			"config_file":     cfg.ConfigFile,
		},
	}, nil
}

func parseSysctlConfig(configMap map[string]interface{}) (*SysctlConfig, error) {
	cfg := &SysctlConfig{
		Params:     map[string]string{},
		Persist:    true,
		Reload:     false,
		ConfigFile: defaultSysctlConfigFile,
	}

	if persistValue, exists := configMap["persist"]; exists {
		if persist, ok := persistValue.(bool); ok {
			cfg.Persist = persist
		} else if persistStr, ok := persistValue.(string); ok {
			cfg.Persist = strings.ToLower(strings.TrimSpace(persistStr)) == "true"
		} else {
			return nil, fmt.Errorf("persist must be a boolean")
		}
	}

	if reloadValue, exists := configMap["reload"]; exists {
		if reload, ok := reloadValue.(bool); ok {
			cfg.Reload = reload
		} else if reloadStr, ok := reloadValue.(string); ok {
			cfg.Reload = strings.ToLower(strings.TrimSpace(reloadStr)) == "true"
		} else {
			return nil, fmt.Errorf("reload must be a boolean")
		}
	}

	if configFile, exists := configMap["config_file"]; exists {
		if configFileStr, ok := configFile.(string); ok {
			configFileStr = strings.TrimSpace(configFileStr)
			cfg.ConfigFile = configFileStr
		} else {
			return nil, fmt.Errorf("config_file must be a string")
		}
	}

	if paramsValue, exists := configMap["params"]; exists {
		paramsMap, ok := paramsValue.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("params must be a map")
		}

		for key, rawValue := range paramsMap {
			value, err := configValueToString(rawValue)
			if err != nil {
				return nil, fmt.Errorf("invalid value for params.%s: %w", key, err)
			}
			cfg.Params[strings.TrimSpace(key)] = value
		}
	}

	if singleName, exists := configMap["name"]; exists {
		name, ok := singleName.(string)
		if !ok {
			return nil, fmt.Errorf("name must be a string")
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("name cannot be empty")
		}

		rawValue, exists := configMap["value"]
		if !exists {
			return nil, fmt.Errorf("value is required when name is provided")
		}
		value, err := configValueToString(rawValue)
		if err != nil {
			return nil, fmt.Errorf("invalid value for %s: %w", name, err)
		}
		cfg.Params[name] = value
	}

	if len(cfg.Params) == 0 {
		return nil, fmt.Errorf("either params map or name/value pair is required")
	}

	if !cfg.Persist && cfg.Reload && cfg.ConfigFile != "" && configMap["config_file"] != nil {
		// allow it, just informational if they set a specific config file to reload even though persist is false
	}

	return cfg, nil
}

func configValueToString(value interface{}) (string, error) {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "", fmt.Errorf("value cannot be empty")
		}
		return v, nil
	case int:
		return fmt.Sprintf("%d", v), nil
	case int32:
		return fmt.Sprintf("%d", v), nil
	case int64:
		return fmt.Sprintf("%d", v), nil
	case float32:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%f", v), "0"), "."), nil
	case float64:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%f", v), "0"), "."), nil
	case bool:
		if v {
			return "1", nil
		}
		return "0", nil
	default:
		return "", fmt.Errorf("unsupported value type %T", value)
	}
}

func (s *SysctlModule) isLinuxTarget(ctx context.Context, conn connector.Connection, configMap map[string]interface{}) (bool, error) {
	if osFamily, ok := configMap["_host_os_family"].(string); ok && strings.TrimSpace(osFamily) != "" {
		return strings.Contains(strings.ToLower(osFamily), "linux"), nil
	}

	result, err := conn.ExecuteCommand(ctx, "uname -s 2>/dev/null || echo Windows")
	if err != nil {
		return false, fmt.Errorf("failed to detect target operating system: %w", err)
	}

	osName := strings.ToLower(strings.TrimSpace(result.Stdout))
	return strings.Contains(osName, "linux"), nil
}

func (s *SysctlModule) getRuntimeValue(ctx context.Context, conn connector.Connection, key string) (string, bool, error) {
	cmd := fmt.Sprintf("sysctl -n %s", shellQuote(key))
	result, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return "", false, err
	}

	if result.ExitCode != 0 {
		return "", false, nil
	}

	return strings.TrimSpace(result.Stdout), true, nil
}

func (s *SysctlModule) readRemoteFile(ctx context.Context, conn connector.Connection, filePath string) (string, error) {
	cmd := fmt.Sprintf("if [ -f %s ]; then cat %s; fi", shellQuote(filePath), shellQuote(filePath))
	result, err := conn.ExecuteCommand(ctx, cmd)
	if err != nil {
		return "", err
	}

	if result.ExitCode != 0 {
		return "", fmt.Errorf("failed reading file %s: %s", filePath, strings.TrimSpace(result.Stderr))
	}

	return result.Stdout, nil
}

func (s *SysctlModule) writeRemoteFile(
	ctx context.Context,
	conn connector.Connection,
	filePath string,
	content string,
	esc connector.EscalationConfig,
) error {
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	dir := path.Dir(filePath)
	cmd := fmt.Sprintf(
		"mkdir -p %s && printf %%s %s | base64 -d > %s",
		shellQuote(dir),
		shellQuote(encoded),
		shellQuote(filePath),
	)

	result, err := conn.ExecuteEscalatedCommand(ctx, cmd, esc)
	if err != nil {
		return err
	}

	if result.ExitCode != 0 {
		return fmt.Errorf("write failed: %s", strings.TrimSpace(result.Stderr))
	}

	return nil
}

func sortedSysctlKeys(params map[string]string) []string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func normalizeSysctlValue(value string) string {
	return strings.TrimSpace(value)
}

func findSysctlValue(content string, targetKey string) (string, bool) {
	lines := strings.Split(content, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		key, value, ok := parseSysctlLine(lines[i])
		if ok && key == targetKey {
			return value, true
		}
	}
	return "", false
}

func parseSysctlLine(line string) (string, string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", false
	}

	idx := strings.Index(trimmed, "=")
	if idx <= 0 {
		return "", "", false
	}

	key := strings.TrimSpace(trimmed[:idx])
	value := strings.TrimSpace(trimmed[idx+1:])
	if key == "" || value == "" {
		return "", "", false
	}

	return key, value, true
}

func upsertSysctlValues(content string, params map[string]string) (string, bool) {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines)+len(params))
	seen := make(map[string]bool)
	changed := false

	for _, line := range lines {
		key, value, ok := parseSysctlLine(line)
		if !ok {
			out = append(out, line)
			continue
		}

		desired, managed := params[key]
		if !managed {
			out = append(out, line)
			continue
		}

		if seen[key] {
			changed = true
			continue
		}

		if normalizeSysctlValue(value) == normalizeSysctlValue(desired) {
			out = append(out, line)
		} else {
			out = append(out, fmt.Sprintf("%s = %s", key, desired))
			changed = true
		}

		seen[key] = true
	}

	missing := make([]string, 0)
	for key := range params {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	for _, key := range missing {
		out = append(out, fmt.Sprintf("%s = %s", key, params[key]))
		changed = true
	}

	return strings.Join(out, "\n"), changed
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
