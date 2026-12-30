package web

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module/builtin"
)

func createTemplateForTest(t *testing.T, s *Server, userID int64, username, role string, payload map[string]any) int64 {
	t.Helper()
	c, w := newAuthedContext(http.MethodPost, "/api/v1/templates", payload, userID, username, role, nil)
	s.CreateTemplate(c)
	require.Equal(t, http.StatusCreated, w.Code, "create template failed: %s", w.Body.String())
	var resp struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotZero(t, resp.ID)
	return resp.ID
}

func listTemplateNames(t *testing.T, s *Server, userID int64, username, role string) []string {
	t.Helper()
	c, w := newAuthedContext(http.MethodGet, "/api/v1/templates", nil, userID, username, role, nil)
	s.ListTemplates(c)
	require.Equal(t, http.StatusOK, w.Code, "list templates failed: %s", w.Body.String())
	var rows []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	sort.Strings(names)
	return names
}

func templateIDParams(id int64) gin.Params {
	return gin.Params{{Key: "id", Value: strconv.FormatInt(id, 10)}}
}

func TestTemplateCRUDAndVisibilityScoping(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	aliceID := seedTestUser(t, s, "alice", "operator")
	bobID := seedTestUser(t, s, "bob", "operator")
	malloryID := seedTestUser(t, s, "mallory", "operator")
	adminID := seedTestUser(t, s, "rootadmin", "admin")

	tplID := createTemplateForTest(t, s, aliceID, "alice", "operator", map[string]any{
		"name":        "app.conf",
		"description": "initial",
		"content":     "hello",
		"visibility":  "private",
	})
	idStr := strconv.FormatInt(tplID, 10)

	// Duplicate names are rejected.
	cDup, wDup := newAuthedContext(http.MethodPost, "/api/v1/templates", map[string]any{
		"name": "app.conf", "content": "other",
	}, aliceID, "alice", "operator", nil)
	s.CreateTemplate(cDup)
	assert.Equal(t, http.StatusConflict, wDup.Code)

	// Private template is hidden from other operators but visible to admin.
	assert.Equal(t, []string{"app.conf"}, listTemplateNames(t, s, aliceID, "alice", "operator"))
	assert.Empty(t, listTemplateNames(t, s, malloryID, "mallory", "operator"))

	cGet, wGet := newAuthedContext(http.MethodGet, "/api/v1/templates/"+idStr, nil, malloryID, "mallory", "operator", templateIDParams(tplID))
	s.GetTemplate(cGet)
	assert.Equal(t, http.StatusForbidden, wGet.Code)

	cAdminGet, wAdminGet := newAuthedContext(http.MethodGet, "/api/v1/templates/"+idStr, nil, adminID, "rootadmin", "admin", templateIDParams(tplID))
	s.GetTemplate(cAdminGet)
	require.Equal(t, http.StatusOK, wAdminGet.Code)
	assert.Contains(t, wAdminGet.Body.String(), "hello")

	cMalloryUpdate, wMalloryUpdate := newAuthedContext(http.MethodPut, "/api/v1/templates/"+idStr, map[string]any{
		"name": "app.conf", "content": "hijacked", "visibility": "global",
	}, malloryID, "mallory", "operator", templateIDParams(tplID))
	s.UpdateTemplate(cMalloryUpdate)
	assert.Equal(t, http.StatusForbidden, wMalloryUpdate.Code)

	// Share with bob only.
	cShare, wShare := newAuthedContext(http.MethodPut, "/api/v1/templates/"+idStr, map[string]any{
		"name":         "app.conf",
		"description":  "shared with bob",
		"content":      "hello bob",
		"visibility":   "shared",
		"shared_users": []string{"bob"},
	}, aliceID, "alice", "operator", templateIDParams(tplID))
	s.UpdateTemplate(cShare)
	require.Equal(t, http.StatusOK, wShare.Code, wShare.Body.String())

	assert.Equal(t, []string{"app.conf"}, listTemplateNames(t, s, bobID, "bob", "operator"))
	assert.Empty(t, listTemplateNames(t, s, malloryID, "mallory", "operator"))

	cBobGet, wBobGet := newAuthedContext(http.MethodGet, "/api/v1/templates/"+idStr, nil, bobID, "bob", "operator", templateIDParams(tplID))
	s.GetTemplate(cBobGet)
	require.Equal(t, http.StatusOK, wBobGet.Code)
	assert.Contains(t, wBobGet.Body.String(), "hello bob")

	cMalloryGet, wMalloryGet := newAuthedContext(http.MethodGet, "/api/v1/templates/"+idStr, nil, malloryID, "mallory", "operator", templateIDParams(tplID))
	s.GetTemplate(cMalloryGet)
	assert.Equal(t, http.StatusForbidden, wMalloryGet.Code)

	// Make it global; mallory can now read it but still cannot modify or delete it.
	cGlobal, wGlobal := newAuthedContext(http.MethodPut, "/api/v1/templates/"+idStr, map[string]any{
		"name": "app.conf", "description": "global", "content": "hello all", "visibility": "global",
	}, aliceID, "alice", "operator", templateIDParams(tplID))
	s.UpdateTemplate(cGlobal)
	require.Equal(t, http.StatusOK, wGlobal.Code, wGlobal.Body.String())
	assert.Equal(t, []string{"app.conf"}, listTemplateNames(t, s, malloryID, "mallory", "operator"))

	cMalloryDelete, wMalloryDelete := newAuthedContext(http.MethodDelete, "/api/v1/templates/"+idStr, nil, malloryID, "mallory", "operator", templateIDParams(tplID))
	s.DeleteTemplate(cMalloryDelete)
	assert.Equal(t, http.StatusForbidden, wMalloryDelete.Code)

	cDelete, wDelete := newAuthedContext(http.MethodDelete, "/api/v1/templates/"+idStr, nil, aliceID, "alice", "operator", templateIDParams(tplID))
	s.DeleteTemplate(cDelete)
	require.Equal(t, http.StatusOK, wDelete.Code)

	cGone, wGone := newAuthedContext(http.MethodGet, "/api/v1/templates/"+idStr, nil, aliceID, "alice", "operator", templateIDParams(tplID))
	s.GetTemplate(cGone)
	assert.Equal(t, http.StatusNotFound, wGone.Code)
}

func TestTemplateValidationAndVisibilityPermission(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	writerID := seedTestUser(t, s, "writer", "template_writer")
	s.roleStore.LoadCustomRole(models_RoleInfo_forTest("template_writer", []string{
		"playbook.read", "playbook.write", "playbook.update.own", "playbook.delete.own",
	}))

	// A role without playbook.set_visibility cannot create shared/global templates.
	cGlobal, wGlobal := newAuthedContext(http.MethodPost, "/api/v1/templates", map[string]any{
		"name": "public.conf", "content": "x", "visibility": "global",
	}, writerID, "writer", "template_writer", nil)
	s.CreateTemplate(cGlobal)
	assert.Equal(t, http.StatusForbidden, wGlobal.Code)

	// Invalid names and oversized content are rejected.
	for _, payload := range []map[string]any{
		{"name": "bad name", "content": "x"},
		{"name": "", "content": "x"},
		{"name": ".", "content": "x"},
		{"name": "..", "content": "x"},
		{"name": "templates/../app.conf", "content": "x"},
		{"name": "/templates/app.conf", "content": "x"},
		{"name": "templates/app.conf/", "content": "x"},
		{"name": `templates\app.conf`, "content": "x"},
		{"name": "database:app.conf", "content": "x"},
		{"name": "-leading-dash", "content": "x"},
		{"name": "huge.conf", "content": strings.Repeat("a", maxTemplateContentBytes+1)},
	} {
		c, w := newAuthedContext(http.MethodPost, "/api/v1/templates", payload, writerID, "writer", "template_writer", nil)
		s.CreateTemplate(c)
		assert.Equal(t, http.StatusBadRequest, w.Code, "payload %v", payload)
	}

	// Private creation with nested slash paths and dotfiles succeeds.
	for _, name := range []string{"site-1_v2.conf", "templates/nginx/site.conf", "dotfiles/.bashrc"} {
		createTemplateForTest(t, s, writerID, "writer", "template_writer", map[string]any{
			"name": name, "content": "x", "visibility": "private",
		})
	}
}

func TestTemplateSnapshotScoping(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	aliceID := seedTestUser(t, s, "alice", "operator")
	bobID := seedTestUser(t, s, "bob", "operator")
	malloryID := seedTestUser(t, s, "mallory", "operator")
	adminID := seedTestUser(t, s, "rootadmin", "admin")

	insert := func(name, visibility string) int64 {
		res, err := s.db.Exec(
			"INSERT INTO templates (name, description, content, owner_id, visibility) VALUES (?, '', ?, ?, ?)",
			name, "content-"+name, aliceID, visibility,
		)
		require.NoError(t, err)
		id, err := res.LastInsertId()
		require.NoError(t, err)
		return id
	}
	insert("private.conf", "private")
	bobSharedID := insert("shared-bob.conf", "shared")
	roleSharedID := insert("shared-role.conf", "shared")
	insert("global.conf", "global")

	_, err := s.db.Exec("INSERT INTO template_shares (template_id, user_id) VALUES (?, ?)", bobSharedID, bobID)
	require.NoError(t, err)
	_, err = s.db.Exec("INSERT INTO template_shares (template_id, role) VALUES (?, ?)", roleSharedID, "operator")
	require.NoError(t, err)

	keys := func(snapshot map[string]string) []string {
		out := make([]string, 0, len(snapshot))
		for k := range snapshot {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	aliceSnap, err := loadTemplateSnapshot(s.db, aliceID, "operator")
	require.NoError(t, err)
	assert.Equal(t, []string{"global.conf", "private.conf", "shared-bob.conf", "shared-role.conf"}, keys(aliceSnap))

	bobSnap, err := loadTemplateSnapshot(s.db, bobID, "operator")
	require.NoError(t, err)
	assert.Equal(t, []string{"global.conf", "shared-bob.conf", "shared-role.conf"}, keys(bobSnap))

	mallorySnap, err := loadTemplateSnapshot(s.db, malloryID, "operator")
	require.NoError(t, err)
	assert.Equal(t, []string{"global.conf", "shared-role.conf"}, keys(mallorySnap))

	adminSnap, err := loadTemplateSnapshot(s.db, adminID, "admin")
	require.NoError(t, err)
	assert.Len(t, adminSnap, 4)

	viewerSnap, err := loadTemplateSnapshot(s.db, malloryID, "viewer")
	require.NoError(t, err)
	assert.Equal(t, []string{"global.conf"}, keys(viewerSnap))

	noUserSnap, noUserRole, err := loadTemplateSnapshotForUser(s.db, 999999)
	require.NoError(t, err)
	assert.Empty(t, noUserSnap)
	assert.Empty(t, noUserRole)
}

func TestPlaybookTemplateReferenceValidationAndAuthorization(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()
	require.NoError(t, s.executor.Registry().Register("file", builtin.NewFileModule(nil, logger.New())))

	seedRemoteHost(t, s, "web-1", "198.51.100.10")
	aliceID := seedTestUser(t, s, "alice", "operator")
	bobID := seedTestUser(t, s, "bob", "operator")

	createTemplateForTest(t, s, aliceID, "alice", "operator", map[string]any{
		"name": "templates/app.conf", "content": "greeting={{ greeting }}\n", "visibility": "private",
	})

	playbookYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: template-playbook
  version: "1.0.0"
targets: [web-1]
steps:
  - name: write-config
    module: file
    config:
      path: /etc/app.conf
      state: file
      content_file: templates/app.conf
`
	validate := func(userID int64, username, role, content string) validateResponse {
		c, w := newAuthedContext(http.MethodPost, "/api/v1/playbooks/validate", map[string]string{"content": content}, userID, username, role, nil)
		s.ValidatePlaybook(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp validateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return resp
	}

	aliceResp := validate(aliceID, "alice", "operator", playbookYAML)
	assert.True(t, aliceResp.Valid)
	assert.Empty(t, aliceResp.Diagnostics)

	// Leading ./ normalizes cleanly against the template root.
	dotSlashResp := validate(aliceID, "alice", "operator", strings.Replace(playbookYAML, "content_file: templates/app.conf", "content_file: ./templates/app.conf", 1))
	assert.True(t, dotSlashResp.Valid)
	assert.Empty(t, dotSlashResp.Diagnostics)

	bobResp := validate(bobID, "bob", "operator", playbookYAML)
	assert.False(t, bobResp.Valid)
	require.NotEmpty(t, bobResp.Diagnostics)
	assert.Equal(t, diagnostic.ErrCodePlaybookValidation, bobResp.Diagnostics[0].Code)
	assert.Contains(t, bobResp.Diagnostics[0].Message, "templates/app.conf")

	missingResp := validate(aliceID, "alice", "operator", strings.Replace(playbookYAML, "content_file: templates/app.conf", "content_file: templates/missing.conf", 1))
	assert.False(t, missingResp.Valid)
	require.NotEmpty(t, missingResp.Diagnostics)
	assert.Contains(t, missingResp.Diagnostics[0].Message, "templates/missing.conf")

	escapeResp := validate(aliceID, "alice", "operator", strings.Replace(playbookYAML, "content_file: templates/app.conf", "content_file: ../secret.conf", 1))
	assert.False(t, escapeResp.Valid)
	require.NotEmpty(t, escapeResp.Diagnostics)
	assert.Contains(t, escapeResp.Diagnostics[0].Message, "escapes the template root")

	// Saving a playbook that references an inaccessible template is rejected.
	cCreate, wCreate := newAuthedContext(http.MethodPost, "/api/v1/playbooks", map[string]any{
		"name": "bob-pb", "content": playbookYAML, "visibility": "private",
	}, bobID, "bob", "operator", nil)
	s.CreatePlaybook(cCreate)
	assert.Equal(t, http.StatusBadRequest, wCreate.Code)

	// The owner can save it.
	cAliceCreate, wAliceCreate := newAuthedContext(http.MethodPost, "/api/v1/playbooks", map[string]any{
		"name": "alice-pb", "content": playbookYAML, "visibility": "private",
	}, aliceID, "alice", "operator", nil)
	s.CreatePlaybook(cAliceCreate)
	require.Equal(t, http.StatusCreated, wAliceCreate.Code, wAliceCreate.Body.String())

	// Execution authorization attaches the caller's SourceFS and sets DisallowLocalFiles for operators.
	pbID := createTemplatePlaybookRow(t, s, "template-playbook", playbookYAML, aliceID, "private")
	cAuth, wAuth := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+strconv.FormatInt(pbID, 10)+"/plan", nil, aliceID, "alice", "operator", gin.Params{{Key: "id", Value: strconv.FormatInt(pbID, 10)}})
	pb, ok := s.authorizePlaybookForExecution(cAuth, int(pbID), "planning")
	require.True(t, ok, "authorization failed with status %d: %s", wAuth.Code, wAuth.Body.String())
	require.NotNil(t, pb)
	require.NotNil(t, pb.SourceFS)
	assert.True(t, pb.DisallowLocalFiles, "operators without playbook.local.exec must never be allowed to read controller disk via templated content_file")
	data, err := fs.ReadFile(pb.SourceFS, "templates/app.conf")
	require.NoError(t, err)
	assert.Equal(t, "greeting={{ greeting }}\n", string(data))

	// A global playbook referencing alice's private template must fail for bob.
	globalPBID := createTemplatePlaybookRow(t, s, "template-playbook-global", playbookYAML, aliceID, "global")
	globalIDStr := strconv.FormatInt(globalPBID, 10)
	cBobAuth, wBobAuth := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+globalIDStr+"/plan", nil, bobID, "bob", "operator", gin.Params{{Key: "id", Value: globalIDStr}})
	_, ok = s.authorizePlaybookForExecution(cBobAuth, int(globalPBID), "planning")
	assert.False(t, ok)
	assert.Equal(t, http.StatusBadRequest, wBobAuth.Code)
	assert.Contains(t, wBobAuth.Body.String(), "templates/app.conf")
}

func createTemplatePlaybookRow(t *testing.T, s *Server, name, content string, ownerID int64, visibility string) int64 {
	t.Helper()
	res, err := s.db.Exec(
		"INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, '', ?, ?, ?)",
		name, content, ownerID, visibility,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}
