package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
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

func TestScheduledJobReEnforcesAuthzAtExecutionTime(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	seedRemoteHost(t, s, "web-remote-1", "198.51.100.10")
	seedRemoteHost(t, s, "web-remote-2", "198.51.100.20")

	opID := seedTestUser(t, s, "opuser", "operator")
	aliceID := seedTestUser(t, s, "alice", "operator")
	adminID := seedTestUser(t, s, "rootadmin", "admin")

	remoteYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: remote-pb
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: ping
    module: debug
    config:
      message: "hi"
`

	assertJobRefused := func(t *testing.T, jobID int, pbID int64) {
		t.Helper()
		s.scheduler.executeScheduledJob(jobID, int(pbID))

		job, err := s.scheduler.GetScheduledJob(jobID)
		require.NoError(t, err)
		require.NotNil(t, job.LastStatus)
		assert.Equal(t, "failed", *job.LastStatus)

		var execCount int
		require.NoError(t, s.db.QueryRow("SELECT COUNT(*) FROM executions WHERE playbook_id = ?", pbID).Scan(&execCount))
		assert.Equal(t, 0, execCount, "refused scheduled job must not execute playbook")
	}

	t.Run("operator edits scheduled playbook to target localhost", func(t *testing.T) {
		res, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('op-local-escalation', '', ?, ?, 'private')`,
			remoteYAML, opID,
		)
		require.NoError(t, err)
		pbID, err := res.LastInsertId()
		require.NoError(t, err)

		cSched, wSched := newAuthedContext(http.MethodPost, "/api/v1/scheduled-jobs", map[string]any{
			"name":        "op-local-job",
			"playbook_id": int(pbID),
			"cron_expr":   "0 0 * * *",
		}, opID, "opuser", "operator", nil)
		s.CreateScheduledJob(cSched)
		require.Equal(t, http.StatusCreated, wSched.Code, wSched.Body.String())

		var job ScheduledJob
		require.NoError(t, json.Unmarshal(wSched.Body.Bytes(), &job))

		// Now mutate the scheduled playbook to target localhost.
		localYAML := strings.Replace(remoteYAML, "targets: [web-remote-1]", "targets: [localhost]", 1)
		idStr := fmt.Sprintf("%d", pbID)
		cUpd, wUpd := newAuthedContext(http.MethodPut, "/api/v1/playbooks/"+idStr, map[string]any{
			"name":    "op-local-escalation",
			"content": localYAML,
		}, opID, "opuser", "operator", gin.Params{{Key: "id", Value: idStr}})
		s.UpdatePlaybook(cUpd)
		require.Equal(t, http.StatusOK, wUpd.Code, wUpd.Body.String())

		assertJobRefused(t, job.ID, pbID)
	})

	t.Run("operator edits scheduled playbook to use transfer module", func(t *testing.T) {
		res, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('op-transfer-escalation', '', ?, ?, 'private')`,
			remoteYAML, opID,
		)
		require.NoError(t, err)
		pbID, err := res.LastInsertId()
		require.NoError(t, err)

		job, err := s.scheduler.CreateScheduledJob("op-transfer-job", "", int(pbID), "0 0 * * *", opID)
		require.NoError(t, err)

		transferYAML := `apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: op-transfer-escalation
  version: "1.0.0"
targets: [web-remote-1]
steps:
  - name: exfil
    module: transfer
    config:
      src: ./README.md
      dest: /tmp/out
`
		_, err = s.db.Exec("UPDATE playbooks SET content = ? WHERE id = ?", transferYAML, pbID)
		require.NoError(t, err)

		assertJobRefused(t, job.ID, pbID)
	})

	t.Run("operator repoints target host to 127.0.0.1 after scheduling", func(t *testing.T) {
		pb2YAML := strings.Replace(remoteYAML, "web-remote-1", "web-remote-2", 1)
		res, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('op-host-repoint', '', ?, ?, 'private')`,
			pb2YAML, opID,
		)
		require.NoError(t, err)
		pbID, err := res.LastInsertId()
		require.NoError(t, err)

		job, err := s.scheduler.CreateScheduledJob("op-repoint-job", "", int(pbID), "0 0 * * *", opID)
		require.NoError(t, err)

		cUpdHost, wUpdHost := newAuthedContext(http.MethodPut, "/api/v1/inventory/web-remote-2", map[string]any{
			"address":        "127.0.0.1",
			"port":           22,
			"connector_type": "ssh",
		}, opID, "opuser", "operator", gin.Params{{Key: "id", Value: "web-remote-2"}})
		s.UpdateHost(cUpdHost)
		require.Equal(t, http.StatusOK, wUpdHost.Code, wUpdHost.Body.String())

		assertJobRefused(t, job.ID, pbID)
	})

	t.Run("demoted or deleted owner and revoked share are refused at fire time", func(t *testing.T) {
		demotedID := seedTestUser(t, s, "demoted", "operator")
		res, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('demoted-pb', '', ?, ?, 'private')`,
			remoteYAML, demotedID,
		)
		require.NoError(t, err)
		pbID, err := res.LastInsertId()
		require.NoError(t, err)
		job, err := s.scheduler.CreateScheduledJob("demoted-job", "", int(pbID), "0 0 * * *", demotedID)
		require.NoError(t, err)

		// Demote owner to viewer.
		_, err = s.db.Exec("UPDATE users SET role = 'viewer' WHERE id = ?", demotedID)
		require.NoError(t, err)
		assertJobRefused(t, job.ID, pbID)

		// Delete owner altogether.
		_, err = s.db.Exec("DELETE FROM users WHERE id = ?", demotedID)
		require.NoError(t, err)
		assertJobRefused(t, job.ID, pbID)

		// Shared playbook made private after scheduling.
		res2, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('alice-revoked', '', ?, ?, 'shared')`,
			remoteYAML, aliceID,
		)
		require.NoError(t, err)
		sharedPBID, err := res2.LastInsertId()
		require.NoError(t, err)
		require.NoError(t, s.savePlaybookShares(sharedPBID, []string{"opuser"}, nil, "shared"))
		sharedJob, err := s.scheduler.CreateScheduledJob("shared-job", "", int(sharedPBID), "0 0 * * *", opID)
		require.NoError(t, err)

		_, err = s.db.Exec("UPDATE playbooks SET visibility = 'private' WHERE id = ?", sharedPBID)
		require.NoError(t, err)
		assertJobRefused(t, sharedJob.ID, sharedPBID)
	})

	t.Run("admin scheduled job targeting localhost still executes", func(t *testing.T) {
		localYAML := strings.Replace(remoteYAML, "targets: [web-remote-1]", "targets: [localhost]", 1)
		res, err := s.db.Exec(
			`INSERT INTO playbooks (name, description, content, owner_id, visibility) VALUES ('admin-local-ok', '', ?, ?, 'private')`,
			localYAML, adminID,
		)
		require.NoError(t, err)
		pbID, err := res.LastInsertId()
		require.NoError(t, err)

		job, err := s.scheduler.CreateScheduledJob("admin-local-job", "", int(pbID), "0 0 * * *", adminID)
		require.NoError(t, err)

		s.scheduler.executeScheduledJob(job.ID, int(pbID))

		updated, err := s.scheduler.GetScheduledJob(job.ID)
		require.NoError(t, err)
		require.NotNil(t, updated.LastStatus)
		assert.Equal(t, "completed", *updated.LastStatus)

		var execCount int
		require.NoError(t, s.db.QueryRow("SELECT COUNT(*) FROM executions WHERE playbook_id = ? AND status = 'completed'", pbID).Scan(&execCount))
		assert.Equal(t, 1, execCount)
	})
}

func TestListSSHKeys_OnlyRegularPrivateKeysWithPortablePaths(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(filepath.Join(sshDir, "subdir"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "id_ed25519"), []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "id_rsa"), []byte("-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "id_ed25519.pub"), []byte("ssh-ed25519 AAAA test\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "known_hosts"), []byte("example.com ssh-ed25519 AAAA\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "known_hosts.old"), []byte("example.com ssh-ed25519 AAAA\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sshDir, "notes.txt"), []byte("not a key\n"), 0o600))

	c, w := newAuthedContext(http.MethodGet, "/api/v1/ssh-keys", nil, 1, "op", "operator", nil)
	s.ListSSHKeys(c)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Keys []string `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.ElementsMatch(t, []string{"~/.ssh/id_ed25519", "~/.ssh/id_rsa"}, resp.Keys)
	assert.NotContains(t, w.Body.String(), home, "home directory path must not leak")
}

func TestProcessSetup_AtomicUnderConcurrency(t *testing.T) {
	s := makeTestServer(t)
	defer s.Stop()

	runSetup := func(username string) *httptest.ResponseRecorder {
		form := url.Values{
			"username":         {username},
			"password":         {"StrongPass1!"},
			"confirm_password": {"StrongPass1!"},
		}
		w := httptest.NewRecorder()
		_, engine := gin.CreateTestContext(w)
		engine.Use(sessions.Sessions("anthesis-session", cookie.NewStore([]byte("0123456789abcdef0123456789abcdef"))))
		engine.POST("/setup", s.ProcessSetup)
		req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		engine.ServeHTTP(w, req)
		return w
	}

	const workers = 6
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = runSetup(fmt.Sprintf("admin-%d", idx))
		}(i)
	}
	wg.Wait()

	var adminCount int
	require.NoError(t, s.db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&adminCount))
	assert.Equal(t, 1, adminCount, "concurrent setup requests must create exactly one admin")

	var won, redirectedToLogin int
	for _, w := range results {
		require.Equal(t, http.StatusFound, w.Code)
		switch w.Header().Get("Location") {
		case "/":
			won++
		case "/login":
			redirectedToLogin++
		default:
			t.Fatalf("unexpected redirect location: %q", w.Header().Get("Location"))
		}
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, workers-1, redirectedToLogin)
}
