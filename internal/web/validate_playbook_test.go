package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
)

type validateResponse struct {
	Valid       bool                        `json:"valid"`
	Diagnostics []diagnostic.DiagnosticData `json:"diagnostics"`
	Warnings    []diagnostic.DiagnosticData `json:"warnings"`
	Summary     map[string]any              `json:"summary"`
}

func TestValidatePlaybookEndpoint(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-1", "198.51.100.10")
	userID := seedTestUser(t, s, "alice", "operator")

	t.Run("valid playbook with resolved inventory target", func(t *testing.T) {
		yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: hello
  version: "1.0.0"
targets:
  - web-1
steps:
  - name: greet
    module: debug
    config:
      message: "hi"
`
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": yaml}, userID, "alice", "operator", nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code)

		var resp validateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.Valid)
		assert.Empty(t, resp.Diagnostics)
		assert.Empty(t, resp.Warnings)
		assert.Equal(t, "hello", resp.Summary["name"])
		assert.Equal(t, float64(1), resp.Summary["steps"])
		assert.Equal(t, float64(1), resp.Summary["resolved_hosts"])
	})

	t.Run("unknown inventory target returned as warning while valid stays true", func(t *testing.T) {
		yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: hello
  version: "1.0.0"
targets:
  - does-not-exist
steps:
  - name: greet
    module: debug
    config:
      message: "hi"
`
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": yaml}, userID, "alice", "operator", nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code)

		var resp validateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.Valid)
		assert.Empty(t, resp.Diagnostics)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, "warning", resp.Warnings[0].Severity)
		assert.Equal(t, diagnostic.ErrCodePlaybookInvalidTargets, resp.Warnings[0].Code)
	})

	t.Run("multiple syntax, unknown field, and module errors returned with exact lines", func(t *testing.T) {
		yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: broken
  version: "1.0.0"
targets:
  - web-1
steps:
  - name: bad-step
    module: debugg
    run_as: root
    config:
      message: "hi"
`
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": yaml}, userID, "alice", "operator", nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code)

		var resp validateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.False(t, resp.Valid)
		require.Len(t, resp.Diagnostics, 2)

		// Diagnostics are ordered by source line: line 10 (module) before line 11 (run_as).
		assert.Equal(t, diagnostic.ErrCodeModuleNotFound, resp.Diagnostics[0].Code)
		require.NotNil(t, resp.Diagnostics[0].Location)
		assert.Equal(t, 10, resp.Diagnostics[0].Location.Line)

		assert.Equal(t, diagnostic.ErrCodePlaybookUnknownField, resp.Diagnostics[1].Code)
		require.NotNil(t, resp.Diagnostics[1].Location)
		assert.Equal(t, 11, resp.Diagnostics[1].Location.Line)
	})

	t.Run("unauthenticated request to router is rejected before handler", func(t *testing.T) {
		// Seed an admin so SetupRequiredMiddleware passes and CSRF/APIAuthRequired run.
		seedTestUser(t, s, "setup-admin", "admin")

		// Grab a valid session cookie + CSRF token from /login so we exercise
		// APIAuthRequired directly past the CSRF middleware.
		loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
		loginW := httptest.NewRecorder()
		s.router.ServeHTTP(loginW, loginReq)
		require.Equal(t, http.StatusOK, loginW.Code)

		body, _ := json.Marshal(map[string]string{"content": "kind: Playbook"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/playbooks/validate", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for _, ck := range loginW.Result().Cookies() {
			req.AddCookie(ck)
		}
		// Extract CSRF token from login form hidden input.
		html := loginW.Body.String()
		const marker = `name="_csrf" value="`
		idx := strings.Index(html, marker)
		require.NotEqual(t, -1, idx, "expected CSRF token in /login HTML")
		rest := html[idx+len(marker):]
		end := strings.IndexByte(rest, '"')
		require.NotEqual(t, -1, end)
		req.Header.Set("X-CSRF-TOKEN", rest[:end])

		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("viewer without playbook.write is forbidden", func(t *testing.T) {
		viewerID := seedTestUser(t, s, "viewer1", "viewer")
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": "kind: Playbook"}, viewerID, "viewer1", "viewer", nil)
		s.ValidatePlaybook(c)
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("role without inventory.read does not leak inventory hosts in target warnings", func(t *testing.T) {
		writerID := seedTestUser(t, s, "pbwriter", "pb_writer_only")
		s.roleStore.LoadCustomRole(models_RoleInfo_forTest("pb_writer_only", []string{"playbook.read", "playbook.write"}))
		yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: no-inv-read
  version: "1.0.0"
targets:
  - missing-target
steps:
  - name: greet
    module: debug
    config:
      message: "hi"
`
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": yaml}, writerID, "pbwriter", "pb_writer_only", nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code)
		assert.NotContains(t, w.Body.String(), "web-1")
	})

	t.Run("unknown module config field is rejected with exact line even when templated", func(t *testing.T) {
		yaml := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: bad-config-key
  version: "1.0.0"
targets:
  - web-1
steps:
  - name: greet
    module: debug
    config:
      message: "{{ vars.greeting }}"
      bogus_key: "nope"
`
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": yaml}, userID, "alice", "operator", nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code)

		var resp validateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.False(t, resp.Valid)
		require.Len(t, resp.Diagnostics, 1)
		assert.Equal(t, diagnostic.ErrCodeModuleConfig, resp.Diagnostics[0].Code)
		assert.Contains(t, resp.Diagnostics[0].Message, "bogus_key")
		require.NotNil(t, resp.Diagnostics[0].Location)
		assert.Equal(t, 13, resp.Diagnostics[0].Location.Line)
	})

	t.Run("oversized payload returns 413", func(t *testing.T) {
		huge := strings.Repeat("a", maxPlaybookValidateBytes+1)
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": huge}, userID, "alice", "operator", nil)
		s.ValidatePlaybook(c)
		assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	})
}
