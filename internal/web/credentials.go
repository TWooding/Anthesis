package web

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/crypto"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

// hostTarget is where a host's stored credentials get sent. Credentials are
// bound to it: if the target changes and no new password is supplied, the
// stored credentials are dropped, so whoever can edit the inventory can't
// point a host at their own machine and harvest the password.
type hostTarget struct {
	ID            string // also dialled as a hostname before Address (executor)
	Address       string
	Port          int
	ConnectorType string
	SSHJump       string // JSON list of hops; only host:port matters
}

// normalized canonicalizes the target so equivalent spellings compare equal.
// Unparsable ssh_jump JSON is logged (when a logger is given) and treated as
// no hops, same as loadDatabaseHostsIntoInventory.
func (t hostTarget) normalized(l logger.Logger) hostTarget {
	t.ID = strings.TrimSpace(t.ID)
	t.Address = strings.ToLower(strings.TrimSpace(t.Address))
	t.ConnectorType = strings.ToLower(strings.TrimSpace(t.ConnectorType))
	if t.ConnectorType == "" {
		t.ConnectorType = "ssh"
	}

	var hops []inventory.SSHHop
	if s := strings.TrimSpace(t.SSHJump); s != "" {
		if err := json.Unmarshal([]byte(s), &hops); err != nil && l != nil {
			l.Warn("Unparsable ssh_jump JSON; treating as no jump hosts", "error", err)
		}
	}
	parts := make([]string, len(hops))
	for i, h := range hops {
		parts[i] = hopKey(h)
	}
	t.SSHJump = strings.Join(parts, ",")
	return t
}

// hopKey identifies where a jump hop connects to.
func hopKey(h inventory.SSHHop) string {
	port := h.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("%s:%d", strings.ToLower(strings.TrimSpace(h.Host)), port)
}

type credentialRecord struct {
	Target       hostTarget
	Password     string
	SudoPassword sql.NullString
}

type credentialWriteValues struct {
	Password     string
	SudoPassword sql.NullString
	// Cleared reports that stored credentials were dropped because the
	// connection target changed without a new password.
	Cleared bool
}

const credentialsClearedWarning = "Stored password(s) were cleared because the host's connection target (id, address, port, connector or jump hosts) changed. Re-enter them to keep using password authentication."

// sealJumpHosts prepares the ssh_jump JSON for storage: passwords supplied in
// incoming are encrypted, and a hop sent without a password keeps the stored
// one only if its host, port and user are unchanged (same binding rule as the
// host's own credentials). Legacy plaintext hop passwords get encrypted.
func sealJumpHosts(secret, incoming, stored string) (string, error) {
	if strings.TrimSpace(incoming) == "" {
		return "", nil
	}
	var hops, old []inventory.SSHHop
	if err := json.Unmarshal([]byte(incoming), &hops); err != nil {
		return "", fmt.Errorf("invalid ssh_jump JSON: %w", err)
	}
	// A stored blob we can't parse (corrupt or hand-edited) carries no hop
	// passwords forward — the safe direction — so the error is ignored.
	_ = json.Unmarshal([]byte(stored), &old)

	sameHop := func(a, b inventory.SSHHop) bool {
		return hopKey(a) == hopKey(b) && strings.TrimSpace(a.User) == strings.TrimSpace(b.User)
	}

	for i := range hops {
		h := &hops[i]
		if h.Password == "" {
			for _, o := range old {
				if sameHop(*h, o) {
					h.Password = o.Password
					break
				}
			}
			if h.Password == "" || strings.HasPrefix(h.Password, crypto.CredentialCipherPrefix) {
				continue // nothing stored, or already encrypted
			}
		}
		// New input is always encrypted, even if it happens to look like ciphertext.
		enc, err := crypto.EncryptCredential(secret, h.Password)
		if err != nil {
			return "", err
		}
		h.Password = enc
	}
	return marshalJSON(hops)
}

// redactJumpHosts renders hops for API responses: passwords are replaced by a
// has_password flag.
func redactJumpHosts(hops []inventory.SSHHop) (string, error) {
	type hopView struct {
		inventory.SSHHop
		HasPassword bool `json:"has_password,omitempty"`
	}
	views := make([]hopView, len(hops))
	for i, h := range hops {
		views[i] = hopView{SSHHop: h, HasPassword: h.Password != ""}
		views[i].Password = ""
	}
	return marshalJSON(views)
}

func marshalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("failed to marshal JSON: %w", err)
	}
	return string(b), nil
}

// sealStoredHostCredentials encrypts legacy plaintext SSH, sudo, and jump-host
// passwords stored before encryption at rest was introduced. Runs at startup;
// a no-op once all credentials carry the enc:v1: prefix.
func sealStoredHostCredentials(db *sql.DB, secret string) error {
	type row struct {
		id       string
		sshPass  string
		sudoPass sql.NullString
	}
	rows, err := db.Query(`
		SELECT id, COALESCE(ssh_password_enc, ''), sudo_password_enc
		FROM hosts
		WHERE (ssh_password_enc IS NOT NULL AND ssh_password_enc != '' AND ssh_password_enc NOT LIKE ?)
		   OR (sudo_password_enc IS NOT NULL AND sudo_password_enc != '' AND sudo_password_enc NOT LIKE ?)`,
		crypto.CredentialCipherPrefix+"%", crypto.CredentialCipherPrefix+"%",
	)
	if err != nil {
		return err
	}
	var toSeal []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sshPass, &r.sudoPass); err != nil {
			rows.Close()
			return err
		}
		toSeal = append(toSeal, r)
	}
	rows.Close() // single-connection pool: close before writing
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range toSeal {
		sshPass := r.sshPass
		if sshPass != "" && !strings.HasPrefix(sshPass, crypto.CredentialCipherPrefix) {
			enc, err := crypto.EncryptCredential(secret, sshPass)
			if err != nil {
				return err
			}
			sshPass = enc
		}
		sudoPass := r.sudoPass
		if sudoPass.Valid && sudoPass.String != "" && !strings.HasPrefix(sudoPass.String, crypto.CredentialCipherPrefix) {
			enc, err := crypto.EncryptCredential(secret, sudoPass.String)
			if err != nil {
				return err
			}
			sudoPass = sql.NullString{String: enc, Valid: true}
		}
		if _, err := db.Exec("UPDATE hosts SET ssh_password_enc = ?, sudo_password_enc = ? WHERE id = ?", sshPass, sudoPass, r.id); err != nil {
			return err
		}
	}

	return sealStoredJumpHosts(db, secret)
}

// sealStoredJumpHosts encrypts plaintext jump-host passwords written before
// they were encrypted on save. Runs at startup; a no-op once all are sealed.
func sealStoredJumpHosts(db *sql.DB, secret string) error {
	rows, err := db.Query(`SELECT id, ssh_jump FROM hosts WHERE ssh_jump LIKE '%"password"%'`)
	if err != nil {
		return err
	}
	stored := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		stored[id] = raw
	}
	rows.Close() // single-connection pool: close before writing
	if err := rows.Err(); err != nil {
		return err
	}

	for id, raw := range stored {
		var hops []inventory.SSHHop
		if json.Unmarshal([]byte(raw), &hops) != nil {
			continue
		}
		changed := false
		for i := range hops {
			if p := hops[i].Password; p != "" && !strings.HasPrefix(p, crypto.CredentialCipherPrefix) {
				if hops[i].Password, err = crypto.EncryptCredential(secret, p); err != nil {
					return err
				}
				changed = true
			}
		}
		if changed {
			payload, err := marshalJSON(hops)
			if err != nil {
				return err
			}
			if _, err := db.Exec("UPDATE hosts SET ssh_jump = ? WHERE id = ?", payload, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveCredentialWriteValues(l logger.Logger, secret, incomingPassword, incomingSudo string, existing *credentialRecord, target hostTarget) (credentialWriteValues, error) {
	out := credentialWriteValues{}

	if existing != nil && existing.Target.normalized(l) != target.normalized(l) {
		// Treat as a new host: only freshly supplied credentials are kept.
		out.Cleared = incomingPassword == "" && (existing.Password != "" || existing.SudoPassword.String != "")
		if out.Cleared && l != nil {
			l.Warn("Host connection target changed; stored credentials cleared", "host_id", existing.Target.ID, "new_host_id", target.ID)
		}
		existing = nil
	}

	currentPassword := ""
	currentSudo := ""

	if existing != nil {
		out.Password = existing.Password
		out.SudoPassword = existing.SudoPassword

		if existing.Password != "" {
			decrypted, err := crypto.DecryptCredential(secret, existing.Password)
			if err != nil {
				// If decryption fails, we continue with currentPassword as empty string.
				// This allows incoming passwords to overwrite the corrupted/unreadable ones.
				if l != nil {
					l.Warn("failed to decrypt existing SSH password (secret change?)", "error", err)
				}
			} else {
				currentPassword = decrypted
			}
		}

		if existing.SudoPassword.Valid && existing.SudoPassword.String != "" {
			decrypted, err := crypto.DecryptCredential(secret, existing.SudoPassword.String)
			if err != nil {
				// If decryption fails, we continue with currentSudo as empty string.
				if l != nil {
					l.Warn("failed to decrypt existing sudo password (secret change?)", "error", err)
				}
			} else {
				currentSudo = decrypted
			}
		}
	}

	passwordChanged := false
	if incomingPassword != "" {
		encPassword, err := crypto.EncryptCredential(secret, incomingPassword)
		if err != nil {
			return credentialWriteValues{}, err
		}

		out.Password = encPassword
		currentPassword = incomingPassword
		passwordChanged = true
	} else if out.Password != "" && !strings.HasPrefix(out.Password, crypto.CredentialCipherPrefix) {
		// Seal legacy plaintext SSH password instead of copying it back unencrypted.
		encPassword, err := crypto.EncryptCredential(secret, out.Password)
		if err != nil {
			return credentialWriteValues{}, err
		}
		out.Password = encPassword
	}

	sudoToStore := ""
	sudoShouldStore := false

	switch {
	case incomingSudo != "":
		sudoToStore = incomingSudo
		sudoShouldStore = true
	case incomingPassword != "":
		sudoToStore = incomingPassword
		sudoShouldStore = true
	case currentSudo != "":
		sudoToStore = currentSudo
		sudoShouldStore = true
	case currentPassword != "":
		sudoToStore = currentPassword
		sudoShouldStore = true
	}

	if sudoShouldStore {
		encSudo, err := crypto.EncryptCredential(secret, sudoToStore)
		if err != nil {
			return credentialWriteValues{}, err
		}
		out.SudoPassword = sql.NullString{String: encSudo, Valid: true}
	} else {
		out.SudoPassword = sql.NullString{}
	}

	if !passwordChanged && existing == nil {
		out.Password = ""
	}

	return out, nil
}
