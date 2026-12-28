package test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"testing"

	"github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"

	"github.com/stretchr/testify/require"
)

var secret = "put your secret string. It must be at least 32 characters long"
var signing = "put your signing key string. It must be at least 32 characters long"

func encryptLegacyCTR(t *testing.T, key []byte, value string) string {
	t.Helper()
	block, err := aes.NewCipher(key[:32])
	require.NoError(t, err)

	cipherText := make([]byte, aes.BlockSize+len(value))
	iv := cipherText[:aes.BlockSize]
	_, err = io.ReadFull(rand.Reader, iv)
	require.NoError(t, err)

	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(cipherText[aes.BlockSize:], []byte(value))
	return hex.EncodeToString(cipherText)
}

func TestToken(t *testing.T) {

	tu := utils.TokenUtils().WithSecrets(secret, signing)

	td := &model.TokenData{
		AccountId:   "accountId",
		SubjectId:   "subject@email.com",
		SubjectType: 2,
		SubjectRole: 12,
		Status:      1,
		ExpiresIn:   0,
		ClientId:    "oauth-client-123",
		Scope:       "flights:read bookings:write",
	}

	token, err := tu.CreateToken(td)
	require.NoError(t, err)
	fmt.Println(token)

	// Parse token
	actual, er := tu.ParseToken(token)

	require.Nil(t, er, "actual is nil")
	require.Equal(t, td.AccountId, actual.AccountId, "incompatible Account ID")
	require.Equal(t, td.SubjectId, actual.SubjectId, "incompatible Subject ID")
	require.Equal(t, td.SubjectType, actual.SubjectType, "incompatible Subject Type")
	require.Equal(t, td.SubjectRole, actual.SubjectRole, "incompatible Subject Role")
	require.Equal(t, td.Status, actual.Status, "incompatible Status")
	require.Equal(t, td.ClientId, actual.ClientId, "incompatible ClientId")
	require.Equal(t, td.Scope, actual.Scope, "incompatible Scope")
}

func TestApiKey(t *testing.T) {

	tu := utils.TokenUtils().WithSecrets(secret, signing)
	appName := "rest-server-example"
	apiKey, err := tu.CreateApiKey(appName)
	require.NoError(t, err)
	fmt.Println(apiKey)

	// Parse token
	actual, er := tu.ParseApiKey(apiKey)

	require.Nil(t, er, "actual is nil")
	require.Equal(t, actual, appName, "incompatible App Name")
}

func TestCredentials(t *testing.T) {
	tu := utils.TokenUtils().WithSecrets(secret, signing)
	raw := `{"type":"service_account","project_id":"demo"}`

	encrypted, err := tu.CreateCredentials(raw)
	require.NoError(t, err)
	require.NotEqual(t, raw, encrypted)

	decrypted, err := tu.ParseCredentials(encrypted)
	require.NoError(t, err)
	require.Equal(t, raw, decrypted)
}

func TestLegacyCTRFallback(t *testing.T) {
	tu := utils.TokenUtils().WithSecrets(secret, signing)
	defer tu.WithLegacyCTRFallback(false)

	appName := "goox-legacy-app"
	legacyKey := encryptLegacyCTR(t, []byte(secret), appName)

	// Default: strict AES-GCM rejects legacy CTR ciphertext
	tu.WithLegacyCTRFallback(false)
	_, err := tu.ParseApiKey(legacyKey)
	require.Error(t, err, "expected legacy CTR key to be rejected when fallback is disabled")

	// Opt-in fallback: decrypts legacy CTR ciphertext
	tu.WithLegacyCTRFallback(true)
	actual, err := tu.ParseApiKey(legacyKey)
	require.NoError(t, err)
	require.Equal(t, appName, actual)
}

func TestCredentialsNotAcceptedAsApiKey(t *testing.T) {
	tu := utils.TokenUtils().WithSecrets(secret, signing)
	cred, err := tu.CreateCredentials(`{"user":"u"}`)
	require.NoError(t, err)
	_, err = tu.ParseApiKey(cred)
	require.Error(t, err)
}
