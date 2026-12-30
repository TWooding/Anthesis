package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/crypto"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/middleware"
	"github.com/twooding/anthesis/internal/web/models"
)

func TestExportInventory_ExcludesPasswordsAndRoundTrips(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()
	s.config.Get().CredentialSecret = "0123456789abcdef0123456789abcdef"

	// Seed a key-auth host with jump host (having an encrypted jump password),
	// internal metadata keys, and tags.
	encJump, err := sealJumpHosts(
		s.config.Get().CredentialSecret,
		`[{"host":"bastion","port":2222,"user":"jumpuser","auth_method":"password","password":"super-secret-jump-pw"}]`,
		"",
	)
	require.NoError(t, err)

	_, err = s.db.Exec(`INSERT INTO hosts
		(id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"app-01", "10.0.1.10", 22, "deploy", "", "", "~/.ssh/prod_key", "key",
		"web,prod", `{"role":"web","_source":"database","_range_def":"app-[01..02]"}`, `{"env":"prod"}`, "ssh", encJump,
	)
	require.NoError(t, err)

	// Seed a password-auth host with encrypted SSH and sudo passwords.
	encHostPw, err := crypto.EncryptCredential(s.config.Get().CredentialSecret, "super-secret-host-pw")
	require.NoError(t, err)
	encSudoPw, err := crypto.EncryptCredential(s.config.Get().CredentialSecret, "super-secret-sudo-pw")
	require.NoError(t, err)

	_, err = s.db.Exec(`INSERT INTO hosts
		(id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"legacy-01", "10.0.1.20", 22, "admin", encHostPw, encSudoPw, "", "password",
		"legacy", `{}`, `{}`, "ssh", "",
	)
	require.NoError(t, err)

	// Seed an inventory group.
	_, err = s.db.Exec(`INSERT INTO inventory_groups (name, selector, vars) VALUES (?, ?, ?)`,
		"web", `["role=web"]`, `{"http_port":8080}`,
	)
	require.NoError(t, err)

	// Export as YAML.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/inventory/export", nil)
	s.ExportInventory(c)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "yaml")
	assert.Contains(t, w.Header().Get("Content-Disposition"), "attachment;")
	assert.Contains(t, w.Header().Get("Content-Disposition"), ".yaml")

	exported := w.Body.String()

	// No plaintext passwords, ciphertexts, password keys, or internal metadata may leak.
	for _, forbidden := range []string{
		"super-secret-host-pw",
		"super-secret-sudo-pw",
		"super-secret-jump-pw",
		"enc:v1:",
		"password:",
		"sudo_password:",
		"_source",
		"_range_def",
	} {
		assert.NotContains(t, exported, forbidden, "exported YAML leaked %q", forbidden)
	}

	assert.Contains(t, exported, "apiVersion: anthesis/v1")
	assert.Contains(t, exported, "kind: Inventory")

	// Round-trip 1: CLI inventory loader parses exported YAML cleanly.
	invMgr := inventory.NewMultiInventoryManager(logger.New())
	require.NoError(t, invMgr.LoadInventoriesFromBytes([]byte(exported), "backup.yaml"))

	h1, err := invMgr.GetHost("app-01")
	require.NoError(t, err)
	assert.Equal(t, "10.0.1.10", h1.Address)
	assert.Equal(t, "~/.ssh/prod_key", h1.KeyFile)
	assert.Equal(t, "web", h1.Metadata["role"])
	assert.Equal(t, "prod", h1.Tags["env"])
	require.Len(t, h1.SSHJump, 1)
	assert.Equal(t, "bastion", h1.SSHJump[0].Host)
	assert.Equal(t, 2222, h1.SSHJump[0].Port)
	assert.Empty(t, h1.SSHJump[0].Password)

	h2, err := invMgr.GetHost("legacy-01")
	require.NoError(t, err)
	assert.Equal(t, "password", h2.AuthMethod)
	assert.Empty(t, h2.Password)
	assert.Empty(t, h2.SudoPassword)

	// Round-trip 2: ImportInventory accepts the exported YAML into a fresh DB.
	s2 := makeTestServer(t)
	defer s2.Stop()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "backup.yaml")
	require.NoError(t, err)
	_, err = fw.Write([]byte(exported))
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/v1/inventory/import", &body)
	c2.Request.Header.Set("Content-Type", mw.FormDataContentType())
	s2.ImportInventory(c2)

	require.Equal(t, http.StatusOK, w2.Code, "import failed: %s", w2.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp))
	assert.Equal(t, float64(2), resp["imported"])

	var groupSel string
	require.NoError(t, s2.db.QueryRow(`SELECT selector FROM inventory_groups WHERE name = 'web'`).Scan(&groupSel))
	assert.True(t, strings.Contains(groupSel, "role=web"))
}

func TestExportInventory_RequiresInventoryExportPermission(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	// Grant a custom backup role only inventory.export.
	s.roleStore.LoadCustomRole(&models.RoleInfo{
		Name:        "backup-agent",
		Permissions: []string{string(models.PermInventoryExport)},
	})

	router := gin.New()
	router.Use(sessions.Sessions("test-session", cookie.NewStore([]byte("0123456789abcdef0123456789abcdef"))))
	router.GET("/api/v1/inventory/export", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("role", c.GetHeader("X-Test-Role"))
		c.Next()
	}, middleware.RequirePermission(models.PermInventoryExport), s.ExportInventory)

	cases := []struct {
		role       string
		wantStatus int
	}{
		{"admin", http.StatusOK},
		{"operator", http.StatusForbidden},
		{"viewer", http.StatusForbidden},
		{"backup-agent", http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/inventory/export", nil)
			req.Header.Set("X-Test-Role", tc.role)
			router.ServeHTTP(w, req)
			assert.Equal(t, tc.wantStatus, w.Code)
		})
	}
}
