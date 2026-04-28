package crypto_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/twooding/anthesis/internal/crypto"
	"github.com/twooding/anthesis/internal/diagnostic"
)

func TestEncryptDecrypt(t *testing.T) {
	secret := "my-secret-key"
	plainText := "hello-world"

	encrypted, err := crypto.EncryptCredential(secret, plainText)
	require.NoError(t, err)
	assert.Contains(t, encrypted, "enc:v1:")

	decrypted, err := crypto.DecryptCredential(secret, encrypted)
	require.NoError(t, err)
	assert.Equal(t, plainText, decrypted)
}

func TestDecryptErrors(t *testing.T) {
	secret := "my-secret-key"

	t.Run("invalid base64", func(t *testing.T) {
		_, err := crypto.DecryptCredential(secret, "enc:v1:not-base64-!!!")
		var diag *diagnostic.Diagnostic
		require.True(t, errors.As(err, &diag))
		assert.Equal(t, "E603", diag.Code)
	})

	t.Run("payload too short", func(t *testing.T) {
		_, err := crypto.DecryptCredential(secret, "enc:v1:YQ==") // base64 for "a"
		var diag *diagnostic.Diagnostic
		require.True(t, errors.As(err, &diag))
		assert.Equal(t, "E604", diag.Code)
	})

	t.Run("wrong secret", func(t *testing.T) {
		encrypted, _ := crypto.EncryptCredential(secret, "plain")
		_, err := crypto.DecryptCredential("wrong-secret", encrypted)
		var diag *diagnostic.Diagnostic
		require.True(t, errors.As(err, &diag))
		assert.Equal(t, "E605", diag.Code)
	})
}
