package inventory

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// LoadSecretsFile reads an env-format KEY=VALUE file into a map. Blank lines
// and # comments are ignored; values may be single- or double-quoted. A
// leading ~ expands to the user's home directory; relative paths resolve
// against the process working directory, matching key_file behavior. On Unix
// systems, files accessible by group or others (mode & 0o077 != 0) are
// rejected to match SSH private-key permission hygiene.
func LoadSecretsFile(path string) (map[string]any, error) {
	expanded, err := expandHomePath(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(expanded)
	if err != nil {
		return nil, fmt.Errorf("read secrets file: %w", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("secrets file %s has insecure permissions %04o (must not be group- or world-accessible; chmod 0600)", path, info.Mode().Perm())
	}

	data, err := os.ReadFile(expanded)
	if err != nil {
		return nil, fmt.Errorf("read secrets file: %w", err)
	}

	secrets := map[string]any{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("secrets file %s line %d: expected KEY=VALUE", path, i+1)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("secrets file %s line %d: empty key", path, i+1)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 &&
			((value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		secrets[key] = value
	}

	if len(secrets) == 0 {
		return nil, nil
	}
	return secrets, nil
}

// expandHomePath expands a leading ~ to the user's home directory, like the
// executor's key_file handling.
func expandHomePath(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand ~ in %s: %w", path, err)
	}
	if path == "~" {
		return home, nil
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// SecretsForHost merges the secrets declared for a host: group secrets in the
// order the host lists its groups (each group's secrets_file first, then its
// inline map), then the host's own secrets_file and inline map. Files load
// lazily here so a bad path fails the run that targets the host — the same
// doctrine as key_file's lazy read at connect time. A host belongs to the
// first inventory that defines it.
func (m *MultiInventoryManager) SecretsForHost(h *Host) (map[string]any, error) {
	merged := map[string]any{}

	for _, invName := range m.ListInventories() {
		cfg, ok := m.GetInventoryConfig(invName)
		if !ok {
			continue
		}
		owns := false
		for i := range cfg.Hosts {
			if cfg.Hosts[i].ID == h.ID {
				owns = true
				break
			}
		}
		if !owns {
			continue
		}

		for _, groupName := range h.Groups {
			gc, ok := cfg.Groups[groupName]
			if !ok {
				continue
			}
			if gc.SecretsFile != "" {
				fileSecrets, err := LoadSecretsFile(gc.SecretsFile)
				if err != nil {
					return nil, fmt.Errorf("host %s group %s: %w", h.ID, groupName, err)
				}
				maps.Copy(merged, fileSecrets)
			}
			maps.Copy(merged, gc.Secrets)
		}
		break
	}

	if h.SecretsFile != "" {
		fileSecrets, err := LoadSecretsFile(h.SecretsFile)
		if err != nil {
			return nil, fmt.Errorf("host %s: %w", h.ID, err)
		}
		maps.Copy(merged, fileSecrets)
	}
	maps.Copy(merged, h.Secrets)

	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}
