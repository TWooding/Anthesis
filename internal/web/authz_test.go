package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/web/models"
)

func models_RoleInfo_forTest(name string, perms []string) *models.RoleInfo {
	return &models.RoleInfo{
		Name:        name,
		Permissions: perms,
	}
}

func seedTestUser(t *testing.T, s *Server, username, role string) int64 {
	t.Helper()
	res, err := s.db.Exec(
		"INSERT INTO users (username, password_hash, role, session_token) VALUES (?, ?, ?, ?)",
		username, "$2a$10$dummy", role, "tok-"+username,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

func seedRemoteHost(t *testing.T, s *Server, hostID, addr string) {
	t.Helper()
	_, err := s.db.Exec(
		`INSERT INTO hosts (id, address, port, user, ssh_password_enc, sudo_password_enc, key_file, auth_method, groups, metadata, tags, connector_type, ssh_jump)
		 VALUES (?, ?, 22, 'ubuntu', '', '', '', 'agent', '', '{}', '{}', 'ssh', '[]')`,
		hostID, addr,
	)
	require.NoError(t, err)
	require.NoError(t, s.loadDatabaseHostsIntoInventory())
}

func newAuthedContext(method, path string, body any, userID int64, username, role string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	var reader *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	c.Request = httptest.NewRequest(method, path, reader)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	c.Set("currentUserID", userID)
	c.Set("currentUser", username)
	c.Set("currentRole", role)
	return c, w
}

func TestSharedPlaybookIDOR_ExecuteAndPlan(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")

	ownerID := seedTestUser(t, s, "alice", "operator")
	sharedUserID := seedTestUser(t, s, "bob", "operator")
	unsharedUserID := seedTestUser(t, s, "mallory", "operator")

	pbYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: shared-deploy
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: ping
    module: debug
    config:
      message: "hi"
`
	res, err := s.db.Exec(
		`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, ?, ?, ?, 'shared')`,
		"shared-deploy", "desc", pbYAML, ownerID,
	)
	require.NoError(t, err)
	pbID, err := res.LastInsertId()
	require.NoError(t, err)
	require.NoError(t, s.savePlaybookShares(pbID, []string{"bob"}, nil, "shared"))

	idStr := fmt.Sprintf("%d", pbID)

	// Unshared operator mallory must be denied Plan and Execute on a shared playbook
	cPlan, wPlan := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+idStr+"/plan", nil, unsharedUserID, "mallory", "operator", gin.Params{{Key: "id", Value: idStr}})
	s.PlanPlaybook(cPlan)
	assert.Equal(t, http.StatusForbidden, wPlan.Code, "unshared user must not plan shared playbook: %s", wPlan.Body.String())

	cExec, wExec := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+idStr+"/execute", nil, unsharedUserID, "mallory", "operator", gin.Params{{Key: "id", Value: idStr}})
	s.ExecutePlaybook(cExec)
	assert.Equal(t, http.StatusForbidden, wExec.Code, "unshared user must not execute shared playbook: %s", wExec.Body.String())

	// Shared user bob can plan the shared playbook
	cBobPlan, wBobPlan := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+idStr+"/plan", nil, sharedUserID, "bob", "operator", gin.Params{{Key: "id", Value: idStr}})
	s.PlanPlaybook(cBobPlan)
	assert.Equal(t, http.StatusOK, wBobPlan.Code, "shared user should be allowed to plan shared playbook: %s", wBobPlan.Body.String())
}

func TestScheduledJobsAuthorizationAndIDOR(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")

	aliceID := seedTestUser(t, s, "alice", "operator")
	malloryID := seedTestUser(t, s, "mallory", "operator")

	pbYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: alice-private
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: s1
    module: debug
    config:
      message: "secret"
`
	res, err := s.db.Exec(
		`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, ?, ?, ?, 'private')`,
		"alice-private", "private pb", pbYAML, aliceID,
	)
	require.NoError(t, err)
	privatePBID, err := res.LastInsertId()
	require.NoError(t, err)

	// 1. Mallory cannot create a scheduled job for Alice's private playbook
	cCreate, wCreate := newAuthedContext(http.MethodPost, "/api/v1/scheduled-jobs", map[string]any{
		"name":        "mallory-hijack",
		"description": "steal private pb",
		"playbook_id": int(privatePBID),
		"cron_expr":   "0 0 * * *",
	}, malloryID, "mallory", "operator", nil)
	s.CreateScheduledJob(cCreate)
	assert.Equal(t, http.StatusForbidden, wCreate.Code, "operator must not schedule another user's private playbook: %s", wCreate.Body.String())

	// 2. Alice creates her own scheduled job
	cAliceCreate, wAliceCreate := newAuthedContext(http.MethodPost, "/api/v1/scheduled-jobs", map[string]any{
		"name":        "alice-nightly",
		"description": "alice job",
		"playbook_id": int(privatePBID),
		"cron_expr":   "0 0 * * *",
	}, aliceID, "alice", "operator", nil)
	s.CreateScheduledJob(cAliceCreate)
	require.Equal(t, http.StatusCreated, wAliceCreate.Code, "alice should create scheduled job: %s", wAliceCreate.Body.String())

	var createdJob ScheduledJob
	require.NoError(t, json.Unmarshal(wAliceCreate.Body.Bytes(), &createdJob))
	jobIDStr := fmt.Sprintf("%d", createdJob.ID)

	// 3. Mallory cannot overwrite Alice's job via idempotent POST with same name
	cOverwrite, wOverwrite := newAuthedContext(http.MethodPost, "/api/v1/scheduled-jobs", map[string]any{
		"name":        "alice-nightly",
		"description": "overwritten",
		"playbook_id": int(privatePBID),
		"cron_expr":   "*/5 * * * *",
	}, malloryID, "mallory", "operator", nil)
	s.CreateScheduledJob(cOverwrite)
	assert.Equal(t, http.StatusForbidden, wOverwrite.Code, "mallory must not overwrite alice's job by name")

	// 4. Mallory cannot GET, PUT, or DELETE Alice's scheduled job
	cGet, wGet := newAuthedContext(http.MethodGet, "/api/v1/scheduled-jobs/"+jobIDStr, nil, malloryID, "mallory", "operator", gin.Params{{Key: "id", Value: jobIDStr}})
	s.GetScheduledJob(cGet)
	assert.Equal(t, http.StatusForbidden, wGet.Code, "mallory must not view alice's private-playbook job")

	cUpdate, wUpdate := newAuthedContext(http.MethodPut, "/api/v1/scheduled-jobs/"+jobIDStr, map[string]any{
		"cron_expr": "*/10 * * * *",
	}, malloryID, "mallory", "operator", gin.Params{{Key: "id", Value: jobIDStr}})
	s.UpdateScheduledJob(cUpdate)
	assert.Equal(t, http.StatusForbidden, wUpdate.Code, "mallory must not update alice's scheduled job")

	cDelete, wDelete := newAuthedContext(http.MethodDelete, "/api/v1/scheduled-jobs/"+jobIDStr, nil, malloryID, "mallory", "operator", gin.Params{{Key: "id", Value: jobIDStr}})
	s.DeleteScheduledJob(cDelete)
	assert.Equal(t, http.StatusForbidden, wDelete.Code, "mallory must not delete alice's scheduled job")
}

func TestOperatorCannotBypassLocalExecViaTransferStepTargetsOrScheduler(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")
	seedRemoteHost(t, s, "loopback-ssh", "127.0.0.1")

	opID := seedTestUser(t, s, "opuser", "operator")

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "transfer module reads controller filesystem",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: exfil-transfer
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: grab-file
    module: transfer
    config:
      src: ./README.md
      dest: /tmp/readme
`,
		},
		{
			name: "step-level localhost target bypass",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: step-local-bypass
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: run-on-local
    module: debug
    targets: [localhost]
    config:
      message: "pwn"
`,
		},
		{
			name: "ssh host with loopback address",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: loopback-ssh-bypass
  version: "1.0.0"
targets: [loopback-ssh]
steps:
  - name: ping
    module: debug
    config:
      message: "pwn"
`,
		},
		{
			name: "nested playbook step reads controller filesystem",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: nested-pb-bypass
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: include-local-pb
    playbook: ./other.yaml
`,
		},
		{
			name: "file content_file reads controller filesystem",
			yaml: `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: content-file-bypass
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: write-config
    module: file
    config:
      path: /tmp/config
      state: file
      content_file: /etc/hostname
`,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := s.db.Exec(
				`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, '', ?, ?, 'private')`,
				fmt.Sprintf("pb-%d", i), tc.yaml, opID,
			)
			require.NoError(t, err)
			pbID, err := res.LastInsertId()
			require.NoError(t, err)
			idStr := fmt.Sprintf("%d", pbID)

			cPlan, wPlan := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+idStr+"/plan", nil, opID, "opuser", "operator", gin.Params{{Key: "id", Value: idStr}})
			s.PlanPlaybook(cPlan)
			assert.Equal(t, http.StatusForbidden, wPlan.Code, "PlanPlaybook must forbid %s for operator without playbook.local.exec: %s", tc.name, wPlan.Body.String())

			cExec, wExec := newAuthedContext(http.MethodPost, "/api/v1/playbooks/"+idStr+"/execute", nil, opID, "opuser", "operator", gin.Params{{Key: "id", Value: idStr}})
			s.ExecutePlaybook(cExec)
			assert.Equal(t, http.StatusForbidden, wExec.Code, "ExecutePlaybook must forbid %s for operator without playbook.local.exec: %s", tc.name, wExec.Body.String())

			cSched, wSched := newAuthedContext(http.MethodPost, "/api/v1/scheduled-jobs", map[string]any{
				"name":        fmt.Sprintf("job-%d", i),
				"playbook_id": int(pbID),
				"cron_expr":   "0 0 * * *",
			}, opID, "opuser", "operator", nil)
			s.CreateScheduledJob(cSched)
			assert.Equal(t, http.StatusForbidden, wSched.Code, "CreateScheduledJob must forbid %s for operator without playbook.local.exec: %s", tc.name, wSched.Body.String())
		})
	}
}

func TestGranularPlaybookUpdateAndDeletePermissions(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")

	aliceID := seedTestUser(t, s, "alice", "operator")
	deleterID := seedTestUser(t, s, "deleter", "deleter_only")
	updaterID := seedTestUser(t, s, "updater", "updater_only")

	s.roleStore.LoadCustomRole(models_RoleInfo_forTest("deleter_only", []string{"playbook.read", "playbook.write", "playbook.delete.any"}))
	s.roleStore.LoadCustomRole(models_RoleInfo_forTest("updater_only", []string{"playbook.read", "playbook.write", "playbook.update.any"}))

	pbYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: alice-pb
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: s1
    module: debug
    config:
      message: "hi"
`
	res, err := s.db.Exec(
		`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES (?, '', ?, ?, 'global')`,
		"alice-pb", pbYAML, aliceID,
	)
	require.NoError(t, err)
	pbID, err := res.LastInsertId()
	require.NoError(t, err)
	idStr := fmt.Sprintf("%d", pbID)

	// deleter_only has playbook.delete.any, NOT playbook.update.any -> UpdatePlaybook must return 403
	cUpd, wUpd := newAuthedContext(http.MethodPut, "/api/v1/playbooks/"+idStr, map[string]any{
		"name":    "alice-pb",
		"content": pbYAML,
	}, deleterID, "deleter", "deleter_only", gin.Params{{Key: "id", Value: idStr}})
	s.UpdatePlaybook(cUpd)
	assert.Equal(t, http.StatusForbidden, wUpd.Code, "deleter_only must not update another user's playbook")

	// updater_only has playbook.update.any, NOT playbook.delete.any -> DeletePlaybook must return 403
	cDel, wDel := newAuthedContext(http.MethodDelete, "/api/v1/playbooks/"+idStr, nil, updaterID, "updater", "updater_only", gin.Params{{Key: "id", Value: idStr}})
	s.DeletePlaybook(cDel)
	assert.Equal(t, http.StatusForbidden, wDel.Code, "updater_only must not delete another user's playbook")
}

func TestGetExecutionsAndListScheduledJobs_FilterByPlaybookAccess(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")

	aliceID := seedTestUser(t, s, "alice", "operator")
	malloryID := seedTestUser(t, s, "mallory", "operator")
	adminID := seedTestUser(t, s, "rootadmin", "admin")

	pbYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: alice-secret
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: s1
    module: debug
    config:
      message: "secret"
`
	res, err := s.db.Exec(
		`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('alice-secret', '', ?, ?, 'private')`,
		pbYAML, aliceID,
	)
	require.NoError(t, err)
	privatePBID, err := res.LastInsertId()
	require.NoError(t, err)

	_, err = s.db.Exec(
		`INSERT INTO executions (playbook_id, status, started_at, results, executed_by) VALUES (?, 'completed', CURRENT_TIMESTAMP, '{"Results":[{"Message":"private output"}]}', 'alice')`,
		privatePBID,
	)
	require.NoError(t, err)

	_, err = s.scheduler.CreateScheduledJob("alice-private-job", "secret", int(privatePBID), "0 0 * * *", aliceID)
	require.NoError(t, err)

	// Mallory (operator) must not see Alice's private playbook execution or scheduled job
	cExec, wExec := newAuthedContext(http.MethodGet, "/api/v1/executions", nil, malloryID, "mallory", "operator", nil)
	s.GetExecutions(cExec)
	require.Equal(t, http.StatusOK, wExec.Code)
	assert.NotContains(t, wExec.Body.String(), "alice-secret")
	assert.NotContains(t, wExec.Body.String(), "private output")

	cJobs, wJobs := newAuthedContext(http.MethodGet, "/api/v1/scheduled-jobs", nil, malloryID, "mallory", "operator", nil)
	s.ListScheduledJobs(cJobs)
	require.Equal(t, http.StatusOK, wJobs.Code)
	assert.NotContains(t, wJobs.Body.String(), "alice-private-job")

	// Alice (owner) and Admin can see them
	cAliceExec, wAliceExec := newAuthedContext(http.MethodGet, "/api/v1/executions", nil, aliceID, "alice", "operator", nil)
	s.GetExecutions(cAliceExec)
	require.Equal(t, http.StatusOK, wAliceExec.Code)
	assert.Contains(t, wAliceExec.Body.String(), "alice-secret")

	cAdminJobs, wAdminJobs := newAuthedContext(http.MethodGet, "/api/v1/scheduled-jobs", nil, adminID, "rootadmin", "admin", nil)
	s.ListScheduledJobs(cAdminJobs)
	require.Equal(t, http.StatusOK, wAdminJobs.Code)
	assert.Contains(t, wAdminJobs.Body.String(), "alice-private-job")
}
