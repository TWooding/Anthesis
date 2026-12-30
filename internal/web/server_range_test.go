package web

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/glebarez/sqlite"
	"github.com/twooding/anthesis/internal/config"
	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/module"
	"github.com/twooding/anthesis/internal/module/builtin"
)

// helper to create a Server backed by an in-memory sqlite database
func makeTestServer(t *testing.T) *Server {
	// use a development logger for tests
	log := logger.NewWithLevel("debug")

	// configuration service with a default session secret
	cfg := config.NewService()
	cfg.Get().SessionSecret = "testsesh"

	// inventory manager must be the multi-inventory variant
	invMgr := inventory.NewMultiInventoryManager(log)

	// build a minimal executor - modules are not used by range handlers
	connManagers := make(map[connector.ConnectionType]connector.Manager)
	// include local manager so executor initialization succeeds
	connManagers[connector.ConnectionTypeLocal] = connector.NewLocalManager(log)
	registry := module.NewRegistry()
	_ = registry.Register("debug", builtin.NewDebugModule(connManagers[connector.ConnectionTypeLocal], log))
	exec := executor.New(log, invMgr, registry, connManagers, cfg.Get().MaxParallel, false)

	s, err := NewServer(log, "127.0.0.1", "0", ":memory:", invMgr, exec, cfg)
	if err != nil {
		t.Fatalf("failed to create test server: %v", err)
	}
	return s
}

func TestAddHostRange_SavesMetadataAndTags(t *testing.T) {
	s := makeTestServer(t)

	// prepare request payload
	payload := map[string]interface{}{
		"prefix":         "host-",
		"start":          "1",
		"end":            "3",
		"port":           22,
		"user":           "root",
		"groups":         "grp",
		"connector_type": "ssh",
		"metadata":       `{"foo":"bar"}`,
		"tags":           `{"env":"prod"}`,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	// verify that all hosts in the range were created with metadata/tags preserved
	rows, err := s.db.Query("SELECT id, metadata, tags FROM hosts ORDER BY id")
	if err != nil {
		t.Fatalf("db query failed: %v", err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var id string
		var metadataStr, tagsStr sql.NullString
		if err := rows.Scan(&id, &metadataStr, &tagsStr); err != nil {
			t.Fatalf("scan failed: %v", err)
		}
		count++
		if !metadataStr.Valid {
			t.Errorf("host %s metadata missing", id)
			continue
		}
		// metadata should include user key and the internal keys
		var meta map[string]string
		if err := json.Unmarshal([]byte(metadataStr.String), &meta); err != nil {
			t.Errorf("metadata is not json: %v", err)
			continue
		}
		if meta["foo"] != "bar" {
			t.Errorf("metadata foo not preserved for host %s: %v", id, meta)
		}
		if _, ok := meta["_range_def"]; !ok {
			t.Errorf("metadata _range_def missing for host %s", id)
		}
		if tagsStr.Valid {
			var tags map[string]string
			if err := json.Unmarshal([]byte(tagsStr.String), &tags); err != nil {
				t.Errorf("tags not valid json: %v", err)
			} else if tags["env"] != "prod" {
				t.Errorf("tag env not preserved for host %s: %v", id, tags)
			}
		} else {
			t.Errorf("tags missing for host %s", id)
		}
	}
	if count != 3 {
		t.Errorf("expected 3 hosts created, got %d", count)
	}
}

func TestAddHostRange_ReturnsWarningForPasswordAuth(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix":      "host-",
		"start":       "1",
		"end":         "1",
		"port":        22,
		"user":        "root",
		"password":    "secretpw",
		"auth_method": "password",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to parse JSON response: %v", err)
	}

	warnings, ok := response["warnings"]
	if !ok {
		t.Fatal("expected warning field in response for password auth")
	}
	warnList, ok := warnings.([]interface{})
	if !ok || len(warnList) == 0 {
		t.Fatalf("expected non-empty warnings array, got %v", warnings)
	}
}

func TestAddHost_ReturnsWarningForPasswordAuth(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"id":          "password-host",
		"address":     "10.0.0.5",
		"port":        22,
		"user":        "admin",
		"password":    "secretpw",
		"auth_method": "password",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHost(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to parse JSON response: %v", err)
	}

	warnings, ok := response["warnings"]
	if !ok {
		t.Fatal("expected warning field in response for password auth")
	}
	warnList, ok := warnings.([]interface{})
	if !ok || len(warnList) == 0 {
		t.Fatalf("expected non-empty warnings array, got %v", warnings)
	}
}

func TestAddHost_WinRMDefaultPort(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"id":             "winrm-host",
		"address":        "192.168.122.15",
		"connector_type": "winrm",
		"user":           "Administrator",
		"password":       "Secret123",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHost(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var port int
	err := s.db.QueryRow("SELECT port FROM hosts WHERE id = ?", "winrm-host").Scan(&port)
	if err != nil {
		t.Fatalf("failed to query host record: %v", err)
	}
	if port != 5985 {
		t.Fatalf("expected default winrm port 5985, got %d", port)
	}
}

func TestAddHostRange_WinRMDefaultPort(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix":         "winrm-",
		"start":          "1",
		"end":            "1",
		"connector_type": "winrm",
		"user":           "Administrator",
		"password":       "Secret123",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var port int
	err := s.db.QueryRow("SELECT port FROM hosts WHERE id = ?", "winrm-1").Scan(&port)
	if err != nil {
		t.Fatalf("failed to query host range record: %v", err)
	}
	if port != 5985 {
		t.Fatalf("expected default winrm range port 5985, got %d", port)
	}
}

func TestAddHostRange_NoZeroPadding(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix": "MA-",
		"start":  "91",
		"end":    "100",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var metadataStr sql.NullString
	err := s.db.QueryRow("SELECT metadata FROM hosts WHERE id = ?", "MA-91").Scan(&metadataStr)
	if err != nil {
		t.Fatalf("failed to query host record: %v", err)
	}

	var meta map[string]string
	if err := json.Unmarshal([]byte(metadataStr.String), &meta); err != nil {
		t.Fatalf("failed to parse metadata: %v", err)
	}
	if meta["_range_def"] != "MA-[91..100]" {
		t.Fatalf("expected range definition MA-[91..100], got %q", meta["_range_def"])
	}
}

func TestAddHostRange_ExplicitPadding(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix": "srv-",
		"start":  "01",
		"end":    "03",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	var metadataStr sql.NullString
	err := s.db.QueryRow("SELECT metadata FROM hosts WHERE id = ?", "srv-01").Scan(&metadataStr)
	if err != nil {
		t.Fatalf("failed to query host record: %v", err)
	}

	var meta map[string]string
	if err := json.Unmarshal([]byte(metadataStr.String), &meta); err != nil {
		t.Fatalf("failed to parse metadata: %v", err)
	}
	if meta["_range_def"] != "srv-[01..03]" {
		t.Fatalf("expected range definition srv-[01..03], got %q", meta["_range_def"])
	}
}

func TestAddHostRange_WithStep(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix": "step-",
		"start":  "1",
		"end":    "10",
		"step":   2,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected status 201 got %d body=%s", w.Code, w.Body.String())
	}

	rows, err := s.db.Query("SELECT id FROM hosts ORDER BY id")
	if err != nil {
		t.Fatalf("db query failed: %v", err)
	}
	defer rows.Close()

	expected := []string{"step-1", "step-3", "step-5", "step-7", "step-9"}
	index := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan failed: %v", err)
		}
		if index >= len(expected) {
			t.Fatalf("unexpected extra host %s", id)
		}
		if id != expected[index] {
			t.Fatalf("expected %s, got %s", expected[index], id)
		}
		index++
	}
	if index != len(expected) {
		t.Fatalf("expected %d hosts, got %d", len(expected), index)
	}
}

func TestAddHostRange_InvalidJSON(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix": "h-",
		"start":  "1",
		"end":    "1",
		// malformed metadata
		"metadata": "not-a-json",
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	s.AddHostRange(c)
	if w.Code != 400 {
		t.Fatalf("expected 400 for invalid metadata, got %d", w.Code)
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("Invalid metadata JSON")) {
		t.Errorf("unexpected body: %s", w.Body.String())
	}
}

func TestUpdateHostRange_PreservesMetadataAndTags(t *testing.T) {
	s := makeTestServer(t)
	// first add a range
	payload := map[string]interface{}{
		"prefix":   "x-",
		"start":    "10",
		"end":      "12",
		"metadata": `{"a":"b"}`,
		"tags":     `{"t":"v"}`,
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("initial add failed: %d %s", w.Code, w.Body.String())
	}

	// now update the same range id
	upd := map[string]interface{}{
		"port":     2222,
		"metadata": `{"a":"b","new":"yes"}`,
		"tags":     `{"t":"v","extra":"1"}`,
	}
	body2, _ := json.Marshal(upd)
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	// range ID is x-[10..12] (padLen=2 for end)
	c2.Params = gin.Params{{Key: "id", Value: "x-[10..12]"}}
	c2.Request = httptest.NewRequest("PUT", "/api/v1/inventory/range/x-[10..12]", bytes.NewReader(body2))
	c2.Request.Header.Set("Content-Type", "application/json")
	s.UpdateHostRange(c2)
	if w2.Code != 200 {
		t.Fatalf("update failed: %d %s", w2.Code, w2.Body.String())
	}

	// verify one of the hosts has updated metadata and tags
	var metadataStr, tagsStr sql.NullString
	err := s.db.QueryRow("SELECT metadata,tags FROM hosts WHERE id = ?", "x-10").Scan(&metadataStr, &tagsStr)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	var meta map[string]string
	json.Unmarshal([]byte(metadataStr.String), &meta)
	if meta["new"] != "yes" {
		t.Errorf("update did not apply metadata change: %v", meta)
	}
	var tags map[string]string
	json.Unmarshal([]byte(tagsStr.String), &tags)
	if tags["extra"] != "1" {
		t.Errorf("update did not apply tag change: %v", tags)
	}
}

func TestUpdateHostRange_ChangesRangeBoundaries(t *testing.T) {
	s := makeTestServer(t)

	payload := map[string]interface{}{
		"prefix":   "x-",
		"start":    "10",
		"end":      "11",
		"metadata": `{"a":"b"}`,
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("initial add failed: %d %s", w.Code, w.Body.String())
	}

	upd := map[string]interface{}{
		"start":    "09",
		"end":      "13",
		"metadata": `{"a":"b","new":"yes"}`,
	}
	body2, _ := json.Marshal(upd)
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Params = gin.Params{{Key: "id", Value: "x-[10..11]"}}
	c2.Request = httptest.NewRequest("PUT", "/api/v1/inventory/range/x-[10..11]", bytes.NewReader(body2))
	c2.Request.Header.Set("Content-Type", "application/json")
	s.UpdateHostRange(c2)
	if w2.Code != 200 {
		t.Fatalf("update failed: %d %s", w2.Code, w2.Body.String())
	}

	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM hosts WHERE id IN (?, ?, ?)", "x-09", "x-13", "x-10").Scan(&count)
	if err != nil {
		t.Fatalf("failed to query expanded range hosts: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 hosts in updated boundary set, got %d", count)
	}

	var metadataStr sql.NullString
	err = s.db.QueryRow("SELECT metadata FROM hosts WHERE id = ?", "x-10").Scan(&metadataStr)
	if err != nil {
		t.Fatalf("failed to query host record: %v", err)
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(metadataStr.String), &meta); err != nil {
		t.Fatalf("failed to parse metadata: %v", err)
	}
	if meta["_range_def"] != "x-[09..13]" {
		t.Fatalf("expected updated range definition x-[09..13], got %q", meta["_range_def"])
	}
}

func TestHostRange_SavesAndUpdatesSSHJump(t *testing.T) {
	s := makeTestServer(t)
	s.config.Get().CredentialSecret = "0123456789abcdef0123456789abcdef"

	addPayload := map[string]interface{}{
		"prefix":         "jump-",
		"start":          "1",
		"end":            "2",
		"connector_type": "ssh",
		"auth_method":    "password",
		"password":       "hostpw",
		"ssh_jump":       `[{"host":"bastion-1","port":22,"user":"ops","auth_method":"password","password":"jumppw"}]`,
	}
	body, _ := json.Marshal(addPayload)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/v1/inventory/range", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	s.AddHostRange(c)
	if w.Code != 201 {
		t.Fatalf("expected 201, got %d body=%s", w.Code, w.Body.String())
	}

	var storedJump string
	if err := s.db.QueryRow("SELECT ssh_jump FROM hosts WHERE id = ?", "jump-1").Scan(&storedJump); err != nil {
		t.Fatalf("query ssh_jump failed: %v", err)
	}
	if !bytes.Contains([]byte(storedJump), []byte("bastion-1")) {
		t.Fatalf("expected bastion-1 in ssh_jump, got %q", storedJump)
	}
	if bytes.Contains([]byte(storedJump), []byte("jumppw")) {
		t.Fatalf("expected jump password to be encrypted, got %q", storedJump)
	}

	// Updating without ssh_jump preserves existing ssh_jump and credentials.
	updKeep := map[string]interface{}{"port": 22, "connector_type": "ssh", "auth_method": "password"}
	bodyKeep, _ := json.Marshal(updKeep)
	wKeep := httptest.NewRecorder()
	cKeep, _ := gin.CreateTestContext(wKeep)
	cKeep.Params = gin.Params{{Key: "id", Value: "jump-[1..2]"}}
	cKeep.Request = httptest.NewRequest("PUT", "/api/v1/inventory/range/jump-[1..2]", bytes.NewReader(bodyKeep))
	cKeep.Request.Header.Set("Content-Type", "application/json")
	s.UpdateHostRange(cKeep)
	if wKeep.Code != 200 {
		t.Fatalf("expected 200, got %d body=%s", wKeep.Code, wKeep.Body.String())
	}
	var afterKeep string
	if err := s.db.QueryRow("SELECT ssh_jump FROM hosts WHERE id = ?", "jump-1").Scan(&afterKeep); err != nil {
		t.Fatalf("query ssh_jump failed: %v", err)
	}
	if afterKeep != storedJump {
		t.Fatalf("expected ssh_jump preserved, got %q vs %q", afterKeep, storedJump)
	}

	// Changing ssh_jump updates it and clears stored host password per target binding.
	updChange := map[string]interface{}{
		"port":           22,
		"connector_type": "ssh",
		"auth_method":    "password",
		"ssh_jump":       `[{"host":"bastion-2","port":22,"user":"ops","auth_method":"key","key_file":"/keys/b2"}]`,
	}
	bodyChange, _ := json.Marshal(updChange)
	wChange := httptest.NewRecorder()
	cChange, _ := gin.CreateTestContext(wChange)
	cChange.Params = gin.Params{{Key: "id", Value: "jump-[1..2]"}}
	cChange.Request = httptest.NewRequest("PUT", "/api/v1/inventory/range/jump-[1..2]", bytes.NewReader(bodyChange))
	cChange.Request.Header.Set("Content-Type", "application/json")
	s.UpdateHostRange(cChange)
	if wChange.Code != 200 {
		t.Fatalf("expected 200, got %d body=%s", wChange.Code, wChange.Body.String())
	}
	var afterChange, hostPw string
	if err := s.db.QueryRow("SELECT ssh_jump, ssh_password_enc FROM hosts WHERE id = ?", "jump-1").Scan(&afterChange, &hostPw); err != nil {
		t.Fatalf("query after change failed: %v", err)
	}
	if !bytes.Contains([]byte(afterChange), []byte("bastion-2")) {
		t.Fatalf("expected bastion-2 in updated ssh_jump, got %q", afterChange)
	}
	if hostPw != "" {
		t.Fatalf("expected stored host password cleared when ssh_jump changed, got %q", hostPw)
	}
}
