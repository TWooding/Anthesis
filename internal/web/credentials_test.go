package web

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/twooding/anthesis/internal/crypto"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/web/database"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func hopsOf(t *testing.T, s string) []inventory.SSHHop {
	t.Helper()
	var hops []inventory.SSHHop
	if err := json.Unmarshal([]byte(s), &hops); err != nil {
		t.Fatal(err)
	}
	return hops
}

// Jump-host passwords are encrypted at rest, never returned by the API, kept
// when re-saved blank, and not carried over to a different hop.
func TestJumpHostPasswords(t *testing.T) {
	stored, err := sealJumpHosts(testSecret, `[{"host":"bastion","user":"ops","password":"hunter2"}]`, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "hunter2") || !strings.Contains(stored, crypto.CredentialCipherPrefix) {
		t.Fatalf("hop password not encrypted: %s", stored)
	}
	if dec, _ := crypto.DecryptCredential(testSecret, hopsOf(t, stored)[0].Password); dec != "hunter2" {
		t.Fatalf("round trip: %q", dec)
	}

	view, err := redactJumpHosts(hopsOf(t, stored))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(view, crypto.CredentialCipherPrefix) || !strings.Contains(view, `"has_password":true`) {
		t.Fatalf("API view leaks password: %s", view)
	}

	// UI sends the redacted view back unchanged: password must be kept.
	kept, err := sealJumpHosts(testSecret, view, stored)
	if err != nil || hopsOf(t, kept)[0].Password != hopsOf(t, stored)[0].Password {
		t.Fatalf("blank hop password not kept: %s (%v)", kept, err)
	}

	// Same user, different hop host: must not inherit the password.
	moved, _ := sealJumpHosts(testSecret, `[{"host":"evil","user":"ops"}]`, stored)
	if hopsOf(t, moved)[0].Password != "" {
		t.Fatalf("hop password followed hop to new host: %s", moved)
	}

	if _, err := sealJumpHosts(testSecret, `not json`, ""); err == nil {
		t.Fatal("invalid ssh_jump accepted")
	}
}

// Legacy databases: hash columns are dropped and plaintext host/sudo/hop passwords sealed.
func TestHostCredentialMigrations(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE hosts (id TEXT PRIMARY KEY, address TEXT NOT NULL, port INTEGER NOT NULL, user TEXT,
		ssh_password_enc TEXT, ssh_password_hash TEXT, sudo_password_enc TEXT, sudo_password_hash TEXT, key_file TEXT,
		auth_method TEXT, groups TEXT, metadata TEXT, tags TEXT, connector_type TEXT, ssh_jump TEXT, status TEXT,
		created_at DATETIME, updated_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO hosts (id, address, port, ssh_password_enc, ssh_password_hash, sudo_password_enc, ssh_jump)
		VALUES ('h1', '10.0.0.1', 22, 'enc:v1:x', '$2a$10$hash', NULL, '[{"host":"b","password":"plain"}]'),
		       ('h2', '10.0.0.2', 22, 'legacy-ssh', '$2a$10$hash2', 'legacy-sudo', '')`); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ { // idempotent
		if err := database.InitDB(db, logger.New()); err != nil {
			t.Fatalf("InitDB run %d: %v", i, err)
		}
		if err := sealStoredHostCredentials(db, testSecret); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := db.Exec("SELECT ssh_password_hash FROM hosts"); err == nil {
		t.Fatal("ssh_password_hash column still present")
	}
	var enc, jump string
	if err := db.QueryRow("SELECT ssh_password_enc, ssh_jump FROM hosts WHERE id = 'h1'").Scan(&enc, &jump); err != nil {
		t.Fatal(err)
	}
	if enc != "enc:v1:x" {
		t.Fatalf("encrypted password lost: %q", enc)
	}
	if dec, _ := crypto.DecryptCredential(testSecret, hopsOf(t, jump)[0].Password); dec != "plain" || strings.Contains(jump, `"plain"`) {
		t.Fatalf("hop password not sealed: %s", jump)
	}

	var h2SSH, h2Sudo string
	if err := db.QueryRow("SELECT ssh_password_enc, sudo_password_enc FROM hosts WHERE id = 'h2'").Scan(&h2SSH, &h2Sudo); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h2SSH, crypto.CredentialCipherPrefix) || strings.Contains(h2SSH, "legacy-ssh") {
		t.Fatalf("legacy ssh_password_enc not sealed: %q", h2SSH)
	}
	if dec, err := crypto.DecryptCredential(testSecret, h2SSH); err != nil || dec != "legacy-ssh" {
		t.Fatalf("sealed ssh password decrypt mismatch: %q (%v)", dec, err)
	}
	if !strings.HasPrefix(h2Sudo, crypto.CredentialCipherPrefix) || strings.Contains(h2Sudo, "legacy-sudo") {
		t.Fatalf("legacy sudo_password_enc not sealed: %q", h2Sudo)
	}
	if dec, err := crypto.DecryptCredential(testSecret, h2Sudo); err != nil || dec != "legacy-sudo" {
		t.Fatalf("sealed sudo password decrypt mismatch: %q (%v)", dec, err)
	}
}

func TestResolveCredentialWriteValues_SealsLegacyPlaintextPassword(t *testing.T) {
	base := hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22}
	legacy := &credentialRecord{
		Target:       base,
		Password:     "hunter2",
		SudoPassword: sql.NullString{String: "sudopw", Valid: true},
	}

	out, err := resolveCredentialWriteValues(nil, testSecret, "", "", legacy, base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.Password, crypto.CredentialCipherPrefix) || strings.Contains(out.Password, "hunter2") {
		t.Fatalf("legacy plaintext SSH password was not encrypted on re-save: %q", out.Password)
	}
	if dec, err := crypto.DecryptCredential(testSecret, out.Password); err != nil || dec != "hunter2" {
		t.Fatalf("re-saved SSH password round trip failed: %q (%v)", dec, err)
	}
	if !out.SudoPassword.Valid || !strings.HasPrefix(out.SudoPassword.String, crypto.CredentialCipherPrefix) {
		t.Fatalf("legacy plaintext sudo password was not encrypted on re-save: %+v", out.SudoPassword)
	}
	if dec, err := crypto.DecryptCredential(testSecret, out.SudoPassword.String); err != nil || dec != "sudopw" {
		t.Fatalf("re-saved sudo password round trip failed: %q (%v)", dec, err)
	}
}

// Stored credentials must not follow a host to a new destination.
func TestCredentialsBoundToTarget(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	enc, err := crypto.EncryptCredential(secret, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	stored := func() *credentialRecord {
		r := &credentialRecord{
			Target:   hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, ConnectorType: "", SSHJump: ""},
			Password: enc,
		}
		r.SudoPassword.String, r.SudoPassword.Valid = enc, true
		return r
	}
	base := hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22}

	cases := []struct {
		name     string
		target   hostTarget
		password string
		keep     bool // stored ciphertext kept as-is
		cleared  bool
	}{
		{"unchanged", base, "", true, false},
		{"equivalent forms", hostTarget{ID: "web1", Address: " 10.0.0.5 ", Port: 22, ConnectorType: "SSH", SSHJump: "[]"}, "", true, false},
		{"address changed", hostTarget{ID: "web1", Address: "203.0.113.9", Port: 22}, "", false, true},
		{"port changed", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 2222}, "", false, true},
		{"id renamed", hostTarget{ID: "evil.example.com", Address: "10.0.0.5", Port: 22}, "", false, true},
		{"connector changed", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, ConnectorType: "winrm"}, "", false, true},
		{"jump host added", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, SSHJump: `[{"host":"bastion"}]`}, "", false, true},
		{"address changed with new password", hostTarget{ID: "web1", Address: "203.0.113.9", Port: 22}, "new", false, false},
	}

	for _, tc := range cases {
		out, err := resolveCredentialWriteValues(nil, secret, tc.password, "", stored(), tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if kept := out.Password == enc; kept != tc.keep {
			t.Errorf("%s: password kept=%v, want %v", tc.name, kept, tc.keep)
		}
		if out.Cleared != tc.cleared {
			t.Errorf("%s: Cleared=%v, want %v", tc.name, out.Cleared, tc.cleared)
		}
		if tc.cleared && (out.Password != "" || out.SudoPassword.Valid) {
			t.Errorf("%s: credentials not cleared: %+v", tc.name, out)
		}
		if tc.password != "" {
			if got, _ := crypto.DecryptCredential(secret, out.Password); got != tc.password {
				t.Errorf("%s: new password not stored, got %q", tc.name, got)
			}
		}
	}
}
