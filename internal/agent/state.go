package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const agentStateSchema = 1

// State is the agent's persistent record of the last converged revision. It
// never contains credentials or failure payloads beyond a truncated message.
type State struct {
	Schema              int        `json:"schema"`
	SourceID            string     `json:"source_id,omitempty"`
	Source              string     `json:"source,omitempty"`
	Revision            string     `json:"revision,omitempty"`
	Digest              string     `json:"digest,omitempty"`
	ConvergedAt         *time.Time `json:"converged_at,omitempty"`
	LastChangeAt        *time.Time `json:"last_change_at,omitempty"`
	LastCheckAt         *time.Time `json:"last_check_at,omitempty"`
	LastResult          string     `json:"last_result,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
}

// loadState reads path. A missing file returns an empty state and nil error;
// a symlinked or corrupt file returns an empty state and an error.
func loadState(path string) (State, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return State{}, nil
		}
		return State{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return State{}, fmt.Errorf("state file %s is a symlink", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("parse state file: %w", err)
	}
	if st.Schema != agentStateSchema {
		return State{}, fmt.Errorf("unsupported state schema %d", st.Schema)
	}
	return st, nil
}

// saveState atomically replaces path with st: temp file in the same directory,
// fsync, rename, then best-effort directory fsync.
func saveState(path string, st State) error {
	st.Schema = agentStateSchema
	st.LastError = truncateError(st.LastError)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("state file %s is a symlink", path)
	}

	tmp, err := os.CreateTemp(dir, ".agent-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary state file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close state: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace state file: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func truncateError(message string) string {
	message = strings.TrimSpace(message)
	const maxLen = 512
	if len(message) > maxLen {
		return strings.ToValidUTF8(message[:maxLen-3], "") + "..."
	}
	return message
}
