package test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"sync"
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

	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)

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

	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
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
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
	raw := `{"type":"service_account","project_id":"demo"}`

	encrypted, err := tu.CreateCredentials(raw)
	require.NoError(t, err)
	require.NotEqual(t, raw, encrypted)

	decrypted, err := tu.ParseCredentials(encrypted)
	require.NoError(t, err)
	require.Equal(t, raw, decrypted)
}

func TestLegacyCTRFallback(t *testing.T) {
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
	defer tu.WithLegacyCTRFallback(false)

	appName := "goox-legacy-app"
	legacyKey := encryptLegacyCTR(t, []byte(secret), appName)

	// Default: strict AES-GCM rejects legacy CTR ciphertext
	tu.WithLegacyCTRFallback(false)
	_, err = tu.ParseApiKey(legacyKey)
	require.Error(t, err, "expected legacy CTR key to be rejected when fallback is disabled")

	// Opt-in fallback: decrypts legacy CTR ciphertext
	tu.WithLegacyCTRFallback(true)
	actual, err := tu.ParseApiKey(legacyKey)
	require.NoError(t, err)
	require.Equal(t, appName, actual)
}

func TestCredentialsNotAcceptedAsApiKey(t *testing.T) {
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
	cred, err := tu.CreateCredentials(`{"user":"u"}`)
	require.NoError(t, err)
	_, err = tu.ParseApiKey(cred)
	require.Error(t, err)
}

func TestCreateTokenNilReturnsError(t *testing.T) {
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
	tok, err := tu.CreateToken(nil)
	require.Error(t, err)
	require.Empty(t, tok)
}

func TestTokenUtilsConcurrentRaceFree(t *testing.T) {
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				key, err := tu.CreateApiKey("race-app")
				require.NoError(t, err)
				name, err := tu.ParseApiKey(key)
				require.NoError(t, err)
				require.Equal(t, "race-app", name)

				tok, err := tu.CreateToken(&model.TokenData{SubjectId: "u1", SubjectRole: 1})
				require.NoError(t, err)
				td, err := tu.ParseToken(tok)
				require.NoError(t, err)
				require.Equal(t, "u1", td.SubjectId)
			}
		}()
	}
	wg.Wait()
}

func TestTokenUtilsErrorsWithoutPanic(t *testing.T) {
	_, err := utils.NewTokenUtils("short", signing)
	require.ErrorIs(t, err, utils.ErrSecretTooShort)

	_, err = utils.NewTokenUtils(secret, "short")
	require.ErrorIs(t, err, utils.ErrSecretTooShort)

	empty := &utils.TokenUtilsStruct{}
	_, err = empty.CreateToken(&model.TokenData{SubjectId: "u"})
	require.ErrorIs(t, err, utils.ErrSecretsNotConfigured)
	_, err = empty.ParseToken("anything")
	require.ErrorIs(t, err, utils.ErrSecretsNotConfigured)
	_, err = empty.CreateApiKey("app")
	require.ErrorIs(t, err, utils.ErrSecretsNotConfigured)
	_, err = empty.ParseApiKey("anything")
	require.ErrorIs(t, err, utils.ErrSecretsNotConfigured)
}

func TestTokenUtilsHKDFUsesFullSecretEntropy(t *testing.T) {
	base := "0123456789abcdef0123456789abcdef"
	tu1, err := utils.NewTokenUtils(base+"-A", base+"-sign-A")
	require.NoError(t, err)
	tu2, err := utils.NewTokenUtils(base+"-B", base+"-sign-B")
	require.NoError(t, err)

	apiKey, err := tu1.CreateApiKey("my-app")
	require.NoError(t, err)
	_, err = tu2.ParseApiKey(apiKey)
	require.Error(t, err)

	tok, err := tu1.CreateToken(&model.TokenData{SubjectId: "u1"})
	require.NoError(t, err)
	_, err = tu2.ParseToken(tok)
	require.Error(t, err)
}

func TestPortUtilsDockerAndLookup(t *testing.T) {
	pu := utils.PortUtils()
	require.Equal(t, "DOCKER", pu.GetName(2375))
	require.Equal(t, "DOCKERS", pu.GetName(2376))
	require.Equal(t, "KAFKA", pu.GetName(9092))
	require.Empty(t, pu.GetName(65534))
	require.Empty(t, pu.GetDescription(65534))
}

func TestIPGeoAddressStringSinglePass(t *testing.T) {
	addr := model.NewIPGeoAddress().
		WithCityName("{zip_code}").
		WithZipCode("94043").
		WithCountryCode("US").
		WithASName("TestAS").
		WithRegionName("CA").
		WithCountryName("USA")

	var _ fmt.Stringer = addr
	// Single-pass replacer must not expand placeholders introduced by field values
	require.Equal(t, "{zip_code} 94043 US", addr.Format("{city_name} {zip_code} {country_code}"))
	// Default format fixed (no stray trailing parenthesis) and implements fmt.Stringer
	require.Equal(t, "[TestAS], {zip_code}, CA, USA 94043", addr.String())
	require.Equal(t, addr.String(), addr.Format(""))
}
