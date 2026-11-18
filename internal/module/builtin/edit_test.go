package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/logger"
)

func editConfig(edits ...map[string]any) map[string]any {
	list := make([]any, len(edits))
	for i, e := range edits {
		list[i] = e
	}
	return map[string]any{
		"_host":           "web1",
		"_host_os_family": "linux",
		"path":            "/etc/ssh/sshd_config",
		"edits":           list,
	}
}

func mustEdits(t *testing.T, edits ...map[string]any) []editOp {
	t.Helper()
	cfg, err := parseEditConfig(editConfig(edits...))
	require.NoError(t, err)
	return cfg.Edits
}

func TestApplyEdits(t *testing.T) {
	tests := []struct {
		name    string
		content string
		edit    map[string]any
		want    string
	}{
		{
			name:    "replaces matching line",
			content: "Port 22\n#PermitRootLogin yes\nUsePAM yes\n",
			edit:    map[string]any{"line": "PermitRootLogin no", "match": `^#?\s*PermitRootLogin\b`},
			want:    "Port 22\nPermitRootLogin no\nUsePAM yes\n",
		},
		{
			name:    "collapses duplicates to one line",
			content: "PermitRootLogin yes\nX 1\nPermitRootLogin no\n",
			edit:    map[string]any{"line": "PermitRootLogin no", "match": `^PermitRootLogin\b`},
			want:    "PermitRootLogin no\nX 1\n",
		},
		{
			name:    "inserts after first anchor",
			content: "[Time]\n[Other]\n",
			edit:    map[string]any{"line": "NTP=10.0.0.1", "match": `^NTP=`, "after": `^\[Time\]`},
			want:    "[Time]\nNTP=10.0.0.1\n[Other]\n",
		},
		{
			name:    "inserts before anchor",
			content: "a\nb\n",
			edit:    map[string]any{"line": "x", "before": `^b$`},
			want:    "a\nx\nb\n",
		},
		{
			name:    "missing anchor appends at end",
			content: "a\n",
			edit:    map[string]any{"line": "x", "after": `^nope$`},
			want:    "a\nx\n",
		},
		{
			name:    "keeps missing trailing newline",
			content: "a",
			edit:    map[string]any{"line": "b"},
			want:    "a\nb",
		},
		{
			name:    "new file ends with newline",
			content: "",
			edit:    map[string]any{"line": "a"},
			want:    "a\n",
		},
		{
			name:    "removes all matching lines",
			content: "keep\nX11Forwarding yes\nkeep2\nX11Forwarding  yes\n",
			edit:    map[string]any{"absent": `^X11Forwarding\s+yes`},
			want:    "keep\nkeep2\n",
		},
		{
			name:    "replace with group reference is multiline",
			content: "APT::Install-Recommends \"1\";\nAPT::Install-Suggests \"1\";\n",
			edit:    map[string]any{"replace": `^APT::Install-(Recommends|Suggests) "1"`, "with": `APT::Install-${1} "0"`},
			want:    "APT::Install-Recommends \"0\";\nAPT::Install-Suggests \"0\";\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changes, err := planEdits(tt.content, mustEdits(t, tt.edit))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.NotEmpty(t, changes)

			again, changes, err := planEdits(got, mustEdits(t, tt.edit))
			require.NoError(t, err)
			assert.Equal(t, got, again, "second run must not change the file")
			assert.Empty(t, changes)
		})
	}
}

func TestApplyEditsCRLF(t *testing.T) {
	tests := []struct {
		name    string
		content string
		edit    map[string]any
		want    string
	}{
		{
			name:    "replaces matching line in CRLF file",
			content: "Port 22\r\n#PermitRootLogin yes\r\nUsePAM yes\r\n",
			edit:    map[string]any{"line": "PermitRootLogin no", "match": `^#?\s*PermitRootLogin\b`},
			want:    "Port 22\r\nPermitRootLogin no\r\nUsePAM yes\r\n",
		},
		{
			name:    "removes matching line in CRLF file",
			content: "keep\r\nX11Forwarding yes\r\nkeep2\r\n",
			edit:    map[string]any{"absent": `^X11Forwarding\s+yes`},
			want:    "keep\r\nkeep2\r\n",
		},
		{
			name:    "replace with line anchor in CRLF file",
			content: "APT::Install-Recommends \"1\";\r\n",
			edit:    map[string]any{"replace": `^APT::Install-Recommends "1"`, "with": `APT::Install-Recommends "0"`},
			want:    "APT::Install-Recommends \"0\";\r\n",
		},
		{
			name:    "inserted line uses CRLF",
			content: "[Time]\r\n[Other]\r\n",
			edit:    map[string]any{"line": "NTP=10.0.0.1", "match": `^NTP=`, "after": `^\[Time\]`},
			want:    "[Time]\r\nNTP=10.0.0.1\r\n[Other]\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changes, err := planEdits(tt.content, mustEdits(t, tt.edit))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.NotEmpty(t, changes)

			again, changes, err := planEdits(got, mustEdits(t, tt.edit))
			require.NoError(t, err)
			assert.Equal(t, got, again, "second run must not change the file")
			assert.Empty(t, changes)
		})
	}

	t.Run("already in desired state leaves CRLF file untouched", func(t *testing.T) {
		content := "A\r\nC\r\n"
		got, changes, err := planEdits(content, mustEdits(t, map[string]any{"line": "C"}))
		require.NoError(t, err)
		assert.Equal(t, content, got)
		assert.Empty(t, changes)
	})
}

func TestPlanEditsRejectsNonIdempotentReplace(t *testing.T) {
	ops := mustEdits(t, map[string]any{
		"replace": `^(GRUB_CMDLINE_LINUX=".*)"$`,
		"with":    `${1} audit=1"`,
	})

	_, _, err := planEdits("GRUB_CMDLINE_LINUX=\"quiet\"\n", ops)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not idempotent")
}

func TestEditValidateRejects(t *testing.T) {
	tests := []struct {
		name string
		cfg  map[string]any
		want string
	}{
		{"match does not cover line", editConfig(map[string]any{"line": "PermitRootLogin no", "match": `^#PermitRootLogin`}), "added again on every run"},
		{"two kinds", editConfig(map[string]any{"line": "a", "absent": "b"}), "exactly one of"},
		{"typo in edit field", editConfig(map[string]any{"line": "a", "mach": "a"}), "edits[0].mach"},
		{"python back-reference", editConfig(map[string]any{"replace": "(a)", "with": `\1`}), "${N}"},
		{"bad regex", editConfig(map[string]any{"absent": "("}), "not a valid regular expression"},
		{"after and before", editConfig(map[string]any{"line": "a", "after": "x", "before": "y"}), "not both"},
		{"no edits", editConfig(), "non-empty list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := NewEditModule(nil, logger.New()).Validate(tt.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}

	relative := editConfig(map[string]any{"line": "a"})
	relative["path"] = "etc/x"
	assert.ErrorContains(t, NewEditModule(nil, logger.New()).Validate(relative), "must be absolute")

	noPlaceholder := editConfig(map[string]any{"line": "a"})
	noPlaceholder["validate"] = "sshd -t"
	assert.ErrorContains(t, NewEditModule(nil, logger.New()).Validate(noPlaceholder), "%s")
}

func editReadResponse(content string) fakeResponse {
	stdout := "file\n/etc/ssh/sshd_config\n" + base64.StdEncoding.EncodeToString([]byte(content)) + "\n"
	return fakeResponse{contains: "readlink -f", result: &connector.CommandResult{ExitCode: 0, Stdout: stdout}}
}

func TestEditApplyWritesAtomically(t *testing.T) {
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		editReadResponse("PermitRootLogin yes\n"),
	}}}
	cfg := editConfig(map[string]any{"line": "PermitRootLogin no", "match": `^PermitRootLogin\b`})
	cfg["validate"] = "sshd -t -f %s"

	res, err := NewEditModule(&fakeManager{conn: conn}, logger.New()).Apply(context.Background(), cfg)

	require.NoError(t, err)
	assert.True(t, res.Changed)
	require.Len(t, conn.escalatedCommands, 2, "one read, one write")
	write := conn.escalatedCommands[1]
	assert.Contains(t, write, base64.StdEncoding.EncodeToString([]byte("PermitRootLogin no\n")))
	for _, step := range []string{"mktemp", `cp -p "$p" "$t"`, `sshd -t -f "$t"`, `mv -f "$t" "$p"`} {
		assert.Contains(t, write, step)
	}
	assert.Less(t, strings.Index(write, "sshd -t"), strings.Index(write, "mv -f"), "validate must run before the file is replaced")
}

func TestEditApplyVerifiesContentUnchanged(t *testing.T) {
	content := "PermitRootLogin yes\n"
	sum := sha256.Sum256([]byte(content))
	expected := hex.EncodeToString(sum[:])

	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		editReadResponse(content),
	}}}
	cfg := editConfig(map[string]any{"line": "PermitRootLogin no", "match": `^PermitRootLogin\b`})

	res, err := NewEditModule(&fakeManager{conn: conn}, logger.New()).Apply(context.Background(), cfg)

	require.NoError(t, err)
	assert.True(t, res.Changed)
	require.Len(t, conn.escalatedCommands, 2)
	write := conn.escalatedCommands[1]
	assert.Contains(t, write, "sha256sum", "write must re-hash the file before the rename")
	assert.Contains(t, write, expected, "write must compare against the hash of the content it read")
	assert.Less(t, strings.Index(write, "sha256sum"), strings.Index(write, `mv -f`), "verify must run before the rename")
}

func TestEditApplyCreateVerifiesFileAbsent(t *testing.T) {
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{contains: "readlink -f", result: &connector.CommandResult{ExitCode: 0, Stdout: "missing\n/etc/new.conf\n"}},
	}}}
	cfg := editConfig(map[string]any{"line": "a=1"})
	cfg["create"] = true

	res, err := NewEditModule(&fakeManager{conn: conn}, logger.New()).Apply(context.Background(), cfg)

	require.NoError(t, err)
	assert.True(t, res.Changed)
	require.Len(t, conn.escalatedCommands, 2)
	write := conn.escalatedCommands[1]
	assert.Contains(t, write, `[ -e "$p" ]`, "create must refuse if the file appeared since the read")
}

func TestEditApplyStagesLargeContentInChunks(t *testing.T) {
	big := strings.Repeat("# filler line to make the file large\n", 6000) // ~220 KiB
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		editReadResponse(big + "PermitRootLogin yes\n"),
		{contains: `s=$(mktemp) &&`, result: &connector.CommandResult{ExitCode: 0, Stdout: "/tmp/tmp.stage\n"}},
	}}}
	cfg := editConfig(map[string]any{"line": "PermitRootLogin no", "match": `^PermitRootLogin\b`})

	res, err := NewEditModule(&fakeManager{conn: conn}, logger.New()).Apply(context.Background(), cfg)

	require.NoError(t, err)
	assert.True(t, res.Changed)
	encoded := base64.StdEncoding.EncodeToString([]byte(big + "PermitRootLogin no\n"))
	chunks := (len(encoded) + editChunkSize - 1) / editChunkSize
	require.Len(t, conn.escalatedCommands, 1+chunks+1, "read, one command per chunk, write")

	for i, cmd := range conn.escalatedCommands[1 : 1+chunks] {
		assert.Less(t, len(cmd), 128<<10, "chunk %d must fit in one command argument", i)
		start := i * editChunkSize
		assert.Contains(t, cmd, encoded[start:min(start+editChunkSize, len(encoded))], "chunk %d content", i)
		if i > 0 {
			assert.Contains(t, cmd, "/tmp/tmp.stage", "chunk %d appends to the staged file", i)
		}
	}
	write := conn.escalatedCommands[len(conn.escalatedCommands)-1]
	assert.Contains(t, write, `base64 -d < "$s" > "$t"`)
	assert.Contains(t, write, "/tmp/tmp.stage")
}

func TestEditApplyInDesiredStateDoesNotWrite(t *testing.T) {
	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		editReadResponse("PermitRootLogin no\n"),
	}}}
	cfg := editConfig(map[string]any{"line": "PermitRootLogin no", "match": `^PermitRootLogin\b`})

	res, err := NewEditModule(&fakeManager{conn: conn}, logger.New()).Apply(context.Background(), cfg)

	require.NoError(t, err)
	assert.False(t, res.Changed)
	assert.Len(t, conn.escalatedCommands, 1, "only the read")
}

func TestEditPlanMissingFileNeedsCreate(t *testing.T) {
	conn := &fakeConn{responses: []fakeResponse{
		{contains: "readlink -f", result: &connector.CommandResult{ExitCode: 0, Stdout: "missing\n/etc/new.conf\n"}},
	}}
	m := NewEditModule(&fakeManager{conn: conn}, logger.New())
	cfg := editConfig(map[string]any{"line": "a=1"})

	_, err := m.Plan(context.Background(), cfg)
	assert.ErrorContains(t, err, "set create: true")

	cfg["create"] = true
	plan, err := m.Plan(context.Background(), cfg)
	require.NoError(t, err)
	assert.True(t, plan.WillChange)
	assert.Equal(t, "create /etc/new.conf", plan.Changes[0])
}

func TestEditWindowsReadWriteAndVerify(t *testing.T) {
	content := "setting=old\r\nkeep=1\r\n"
	sum := sha256.Sum256([]byte(content))
	expectedHash := hex.EncodeToString(sum[:])

	conn := &escalationRecordingConn{fakeConn: fakeConn{responses: []fakeResponse{
		{
			contains: "ReadAllBytes",
			result: &connector.CommandResult{
				ExitCode: 0,
				Stdout:   "file\r\nC:\\App\\config.ini\r\n" + base64.StdEncoding.EncodeToString([]byte(content)) + "\r\n",
			},
		},
	}}}
	cfg := map[string]any{
		"_host":           "win1",
		"_host_os_family": "windows",
		"path":            `C:\App\config.ini`,
		"backup":          true,
		"validate":        `cmd /c type %s`,
		"edits": []any{
			map[string]any{"line": "setting=new", "match": `^setting=`},
		},
	}

	m := NewEditModule(&fakeManager{conn: conn}, logger.New())
	require.NoError(t, m.Validate(cfg))

	res, err := m.Apply(context.Background(), cfg)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	require.Len(t, conn.escalatedCommands, 2)
	writeScript := conn.escalatedCommands[1]
	assert.Contains(t, writeScript, expectedHash, "Windows write must verify SHA-256 before Move-Item")
	assert.Contains(t, writeScript, "Move-Item -LiteralPath $t -Destination $p -Force")
	assert.Contains(t, writeScript, ".bak")
}
