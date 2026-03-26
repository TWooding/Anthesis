package web

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/twooding/anthesis/internal/logger"
	"golang.org/x/crypto/bcrypt"
)

const credentialCipherPrefix = "enc:v1:"

type credentialRecord struct {
	Password         string
	SudoPassword     sql.NullString
	PasswordHash     sql.NullString
	SudoPasswordHash sql.NullString
}

type credentialWriteValues struct {
	Password         string
	SudoPassword     sql.NullString
	PasswordHash     sql.NullString
	SudoPasswordHash sql.NullString
}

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

func hashCredential(plain string) (sql.NullString, error) {
	if plain == "" {
		return sql.NullString{}, nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("failed to hash credential: %w", err)
	}

	return sql.NullString{String: string(hash), Valid: true}, nil
}

func resolveCredentialWriteValues(l logger.Logger, secret, incomingPassword, incomingSudo string, existing *credentialRecord) (credentialWriteValues, error) {
	out := credentialWriteValues{}

	currentPassword := ""
	currentSudo := ""

	if existing != nil {
		out.Password = existing.Password
		out.SudoPassword = existing.SudoPassword
		out.PasswordHash = existing.PasswordHash
		out.SudoPasswordHash = existing.SudoPasswordHash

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
		hash, err := hashCredential(incomingPassword)
		if err != nil {
			return credentialWriteValues{}, err
		}

		out.Password = encPassword
		out.PasswordHash = hash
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
		hash, err := hashCredential(sudoToStore)
		if err != nil {
			return credentialWriteValues{}, err
		}
		out.SudoPassword = sql.NullString{String: encSudo, Valid: true}
		out.SudoPasswordHash = hash
	} else {
		out.SudoPassword = sql.NullString{}
		out.SudoPasswordHash = sql.NullString{}
	}

	if !passwordChanged && existing == nil {
		out.Password = ""
		out.PasswordHash = sql.NullString{}
	}

	return out, nil
}
