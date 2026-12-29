package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestState_RoundTripAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.json")
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	st := State{
		SourceID:            "source-1",
		Source:              "git+https://example.com/repo.git@refs/heads/main:playbook.yaml",
		Revision:            "abcdef1234567890",
		Digest:              "abcdef1234567890",
		ConvergedAt:         &now,
		LastCheckAt:         &now,
		LastResult:          "converged",
		ConsecutiveFailures: 0,
	}
	require.NoError(t, saveState(path, st))

	loaded, err := loadState(path)
	require.NoError(t, err)
	assert.Equal(t, st.SourceID, loaded.SourceID)
	assert.Equal(t, st.Revision, loaded.Revision)
	assert.Equal(t, st.ConvergedAt, loaded.ConvergedAt)

	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary state files should remain")
}

func TestState_MissingIsZeroAndCorruptIsError(t *testing.T) {
	st, err := loadState(filepath.Join(t.TempDir(), "missing.json"))
	require.NoError(t, err)
	assert.Equal(t, State{}, st)

	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o600))
	_, err = loadState(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse state file")

	require.NoError(t, os.WriteFile(path, []byte(`{"schema":99}`), 0o600))
	_, err = loadState(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported state schema")
}

func TestState_RejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	require.NoError(t, os.WriteFile(target, []byte(`{"schema":1}`), 0o600))
	link := filepath.Join(dir, "state.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	_, err := loadState(link)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
	err = saveState(link, State{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
	// The target file must be untouched.
	data, readErr := os.ReadFile(target)
	require.NoError(t, readErr)
	assert.Equal(t, `{"schema":1}`, string(data))
}

func TestState_TruncatesLongError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, saveState(path, State{LastError: strings.Repeat("x", 2000)}))
	loaded, err := loadState(path)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(loaded.LastError), 512)
}
