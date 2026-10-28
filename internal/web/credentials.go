package web

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
)

const credentialCipherPrefix = "enc:v1:"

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

func deriveCredentialKey(secret string) [32]byte {
	// SHA-256 output is 32 bytes, which maps directly to AES-256 key size.
	return sha256.Sum256([]byte(secret))
}

func encryptCredential(secret, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}

	key := deriveCredentialKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("failed to initialize credential cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("failed to initialize credential cipher mode: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("failed to generate credential nonce: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, []byte(plain), nil)
	payload := append(nonce, ciphertext...)
	return credentialCipherPrefix + base64.StdEncoding.EncodeToString(payload), nil
}

func decryptCredential(secret, stored string) (string, error) {
	if stored == "" {
		return "", nil
	}

	if !strings.HasPrefix(stored, credentialCipherPrefix) {
		return stored, nil
	}

	encoded := strings.TrimPrefix(stored, credentialCipherPrefix)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("failed to decode encrypted credential: %w", err)
	}

	key := deriveCredentialKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("failed to initialize credential cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("failed to initialize credential cipher mode: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(payload) < nonceSize {
		return "", fmt.Errorf("encrypted credential payload too short")
	}

	nonce, ciphertext := payload[:nonceSize], payload[nonceSize:]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt credential: %w", err)
	}

	return string(plain), nil
}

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
			if h.Password == "" || strings.HasPrefix(h.Password, credentialCipherPrefix) {
				continue // nothing stored, or already encrypted
			}
		}
		// New input is always encrypted, even if it happens to look like ciphertext.
		enc, err := encryptCredential(secret, h.Password)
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
			if p := hops[i].Password; p != "" && !strings.HasPrefix(p, credentialCipherPrefix) {
				if hops[i].Password, err = encryptCredential(secret, p); err != nil {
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
			decrypted, err := decryptCredential(secret, existing.Password)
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
			decrypted, err := decryptCredential(secret, existing.SudoPassword.String)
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
		encPassword, err := encryptCredential(secret, incomingPassword)
		if err != nil {
			return credentialWriteValues{}, err
		}

		out.Password = encPassword
		currentPassword = incomingPassword
		passwordChanged = true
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
		encSudo, err := encryptCredential(secret, sudoToStore)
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
