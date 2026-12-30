package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"github.com/twooding/anthesis/internal/diagnostic"
)

// CredentialCipherPrefix identifies credentials encrypted by EncryptCredential.
const CredentialCipherPrefix = "enc:v1:"

func deriveCredentialKey(secret string) [32]byte {
	return sha256.Sum256([]byte(secret))
}

func credentialCipher(secret string) (cipher.AEAD, error) {
	key := deriveCredentialKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, diagnostic.NewError("E600", "failed to initialize credential cipher").
			WithNote(err.Error())
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, diagnostic.NewError("E601", "failed to initialize credential cipher mode").
			WithNote(err.Error())
	}
	return gcm, nil
}

// EncryptCredential encrypts a credential with AES-256-GCM under a key derived
// from secret, returning it prefixed with "enc:v1:". An empty plaintext is
// passed through as "" — there is nothing to encrypt.
func EncryptCredential(secret, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}

	gcm, err := credentialCipher(secret)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", diagnostic.NewError("E602", "failed to generate credential nonce").
			WithNote(err.Error())
	}

	ciphertext := gcm.Seal(nil, nonce, []byte(plain), nil)
	payload := append(nonce, ciphertext...)
	return CredentialCipherPrefix + base64.StdEncoding.EncodeToString(payload), nil
}

// DecryptCredential decrypts a credential produced by EncryptCredential.
// A value without the "enc:v1:" prefix is returned as-is: this is a
// deliberate migration passthrough so credentials stored before encryption
// was introduced keep working. An empty stored value decrypts to "".
func DecryptCredential(secret, stored string) (string, error) {
	if stored == "" {
		return "", nil
	}

	if !strings.HasPrefix(stored, CredentialCipherPrefix) {
		return stored, nil
	}

	encoded := strings.TrimPrefix(stored, CredentialCipherPrefix)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", diagnostic.NewError("E603", "failed to decode encrypted credential").
			WithNote(err.Error()).
			WithHelp("The encrypted credential format is invalid or corrupted.")
	}

	gcm, err := credentialCipher(secret)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(payload) < nonceSize {
		return "", diagnostic.NewError("E604", "encrypted credential payload too short").
			WithHelp("The credential payload appears to be truncated or corrupted.")
	}

	nonce, ciphertext := payload[:nonceSize], payload[nonceSize:]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", diagnostic.NewError("E605", "failed to decrypt credential").
			WithNote(err.Error()).
			WithHelp("Ensure the encryption secret matches the one used to encrypt the credential.")
	}

	return string(plain), nil
}
