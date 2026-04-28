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

const credentialCipherPrefix = "enc:v1:"

func deriveCredentialKey(secret string) [32]byte {
	return sha256.Sum256([]byte(secret))
}

func EncryptCredential(secret, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}

	key := deriveCredentialKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", diagnostic.NewError("E600", "failed to initialize credential cipher").
			WithNote(err.Error())
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", diagnostic.NewError("E601", "failed to initialize credential cipher mode").
			WithNote(err.Error())
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", diagnostic.NewError("E602", "failed to generate credential nonce").
			WithNote(err.Error())
	}

	ciphertext := gcm.Seal(nil, nonce, []byte(plain), nil)
	payload := append(nonce, ciphertext...)
	return credentialCipherPrefix + base64.StdEncoding.EncodeToString(payload), nil
}

func DecryptCredential(secret, stored string) (string, error) {
	if stored == "" {
		return "", nil
	}

	if !strings.HasPrefix(stored, credentialCipherPrefix) {
		return stored, nil
	}

	encoded := strings.TrimPrefix(stored, credentialCipherPrefix)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", diagnostic.NewError("E603", "failed to decode encrypted credential").
			WithNote(err.Error()).
			WithHelp("The encrypted credential format is invalid or corrupted.")
	}

	key := deriveCredentialKey(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", diagnostic.NewError("E600", "failed to initialize credential cipher").
			WithNote(err.Error())
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", diagnostic.NewError("E601", "failed to initialize credential cipher mode").
			WithNote(err.Error())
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
