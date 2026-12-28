package utils

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	. "github.com/go-yaaf/yaaf-common-net/model"
)

// tokenSecret (AES key) and signingKy (JWT HMAC key) MUST be provided by the
// application via TokenUtils().WithSecrets(...). They are intentionally empty by
// default so the library fails closed instead of running on shared, source-visible
// secrets that would allow anyone to forge tokens and API keys.
var (
	tokenConfigMu     sync.RWMutex
	tokenSecret       = []byte{}
	signingKy         = []byte{}
	legacyCTRFallback = false
)

// credentialsAAD binds credentials ciphertext to its purpose so it cannot be replayed as an API key.
var credentialsAAD = []byte("yaaf:credentials")

// TokenUtilsStruct is a structure for token utilities
type TokenUtilsStruct struct {
}

var doOnceForTokenUtils sync.Once

var tokenUtilsSingleton *TokenUtilsStruct = nil

// TokenUtils is a factory method that acts as a static member
func TokenUtils() *TokenUtilsStruct {
	doOnceForTokenUtils.Do(func() {
		tokenUtilsSingleton = &TokenUtilsStruct{}
	})
	return tokenUtilsSingleton
}

// WithSecrets sets the API secret and signing key
func (t *TokenUtilsStruct) WithSecrets(apiSecret, signingKey string) *TokenUtilsStruct {
	if len(apiSecret) < 32 {
		panic(errors.New("api secret too short"))
	}
	if len(signingKey) < 32 {
		panic(errors.New("signing key too short"))
	}

	tokenConfigMu.Lock()
	tokenSecret = []byte(apiSecret[:32])
	signingKy = []byte(signingKey[:32])
	tokenConfigMu.Unlock()
	return t
}

// WithLegacyCTRFallback toggles opt-in fallback to legacy unauthenticated AES-CTR
// decryption when AES-GCM decryption fails. It defaults to false (strict AES-GCM).
func (t *TokenUtilsStruct) WithLegacyCTRFallback(enabled bool) *TokenUtilsStruct {
	tokenConfigMu.Lock()
	legacyCTRFallback = enabled
	tokenConfigMu.Unlock()
	return t
}

// LegacyCTRFallbackEnabled reports whether legacy AES-CTR decryption fallback is enabled.
func (t *TokenUtilsStruct) LegacyCTRFallbackEnabled() bool {
	tokenConfigMu.RLock()
	defer tokenConfigMu.RUnlock()
	return legacyCTRFallback
}

// region Access Token parsing helpers ---------------------------------------------------------------------------------

// TokenClaims represents the claims in a JWT token
type TokenClaims struct {
	jwt.RegisteredClaims
	TokenData
}

// CreateToken build JWT token from Token Data structure
func (t *TokenUtilsStruct) CreateToken(td *TokenData) (string, error) {
	_, signKey, _ := t.snapshotKeys()

	claims := TokenClaims{}
	claims.AccountId = td.AccountId
	claims.SubjectId = td.SubjectId
	claims.SubjectType = td.SubjectType
	claims.SubjectRole = td.SubjectRole
	claims.Status = td.Status
	claims.ExpiresIn = td.ExpiresIn
	claims.ClientId = td.ClientId
	claims.Scope = td.Scope
	claims.Subject = td.SubjectId
	claims.TokenData.IssuedAt = td.IssuedAt
	if claims.TokenData.IssuedAt == 0 {
		claims.TokenData.IssuedAt = time.Now().UnixMilli()
	}

	// Bind the registered "exp" claim to the caller-supplied expiration so the JWT
	// library actually rejects expired tokens. ExpiresIn is an absolute epoch-millis
	// timestamp; when it is 0 the token carries no expiry (backward compatible).
	if td.ExpiresIn > 0 {
		claims.ExpiresAt = jwt.NewNumericDate(time.UnixMilli(td.ExpiresIn))
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(signKey)
}

// ParseToken rebuild Token Data structure from JWT token
func (t *TokenUtilsStruct) ParseToken(tokenString string) (*TokenData, error) {
	_, signKey, _ := t.snapshotKeys()

	// Parse the token, pinning the accepted signing algorithm to HS256 to prevent
	// algorithm-substitution attacks (e.g. "none" or an asymmetric alg).
	token, err := jwt.ParseWithClaims(tokenString, &TokenClaims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return signKey, nil
	}, jwt.WithValidMethods([]string{"HS256"}))

	if err != nil {
		return nil, err
	}

	// Validate the token and extract the claims
	if claims, ok := token.Claims.(*TokenClaims); ok && token.Valid {
		return &TokenData{
			AccountId:   claims.AccountId,
			SubjectId:   claims.SubjectId,
			SubjectType: claims.SubjectType,
			SubjectRole: claims.SubjectRole,
			Status:      claims.Status,
			ExpiresIn:   claims.ExpiresIn,
			ClientId:    claims.ClientId,
			Scope:       claims.Scope,
			IssuedAt:    claims.TokenData.IssuedAt,
		}, nil
	} else {
		return nil, fmt.Errorf("invalid token")
	}
}

// endregion

// region API Key parsing helpers --------------------------------------------------------------------------------------

// CreateApiKey generate API Key from application name
func (t *TokenUtilsStruct) CreateApiKey(appName string) (string, error) {
	secretKey, _, _ := t.snapshotKeys()
	return encrypt(secretKey, appName, nil)
}

// ParseApiKey extract application name from API key
func (t *TokenUtilsStruct) ParseApiKey(apiKey string) (string, error) {
	secretKey, _, fallback := t.snapshotKeys()
	return decrypt(secretKey, apiKey, nil, fallback)
}

// CreateCredentials encrypts a credentials JSON string
func (t *TokenUtilsStruct) CreateCredentials(credJson string) (string, error) {
	secretKey, _, _ := t.snapshotKeys()
	return encrypt(secretKey, credJson, credentialsAAD)
}

// ParseCredentials decrypts an encrypted credentials string into JSON
func (t *TokenUtilsStruct) ParseCredentials(credKey string) (string, error) {
	secretKey, _, fallback := t.snapshotKeys()
	if plain, err := decrypt(secretKey, credKey, credentialsAAD, false); err == nil {
		return plain, nil
	}
	// Credentials encrypted before purpose binding carry no additional data.
	return decrypt(secretKey, credKey, nil, fallback)
}

func (t *TokenUtilsStruct) snapshotKeys() (secretKey, signKey []byte, ctrFallback bool) {
	tokenConfigMu.RLock()
	secretKey = append([]byte(nil), tokenSecret...)
	signKey = append([]byte(nil), signingKy...)
	ctrFallback = legacyCTRFallback
	tokenConfigMu.RUnlock()

	if len(secretKey) < 32 {
		panic(errors.New("encryption secret is not set, please use WithSecrets to set it"))
	}
	if len(signKey) < 32 {
		panic(errors.New("encryption signing key is not set, please use WithSecrets to set it"))
	}
	return secretKey, signKey, ctrFallback
}

// endregion

// region PRIVATE SECTION ----------------------------------------------------------------------------------------------

// encrypt string using authenticated AES-GCM (with optional additional data) and return hex.
// The random nonce is prepended to the ciphertext. GCM provides both
// confidentiality and integrity, so tampered/forged ciphertext is rejected on
// decrypt (unlike the previous unauthenticated CTR mode).
func encrypt(key []byte, value string, aad []byte) (string, error) {

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, er := io.ReadFull(rand.Reader, nonce); er != nil {
		return "", er
	}

	cipherText := gcm.Seal(nonce, nonce, []byte(value), aad)
	return hex.EncodeToString(cipherText), nil
}

// decrypt hex string using authenticated AES-GCM with the given additional data.
// When ctrFallback is true, falls back to legacy AES-CTR decryption if
// AES-GCM length check or authentication fails.
func decrypt(key []byte, value string, aad []byte, ctrFallback bool) (string, error) {
	cipherTextBytes, err := hex.DecodeString(value)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(cipherTextBytes) >= nonceSize {
		nonce, cipherText := cipherTextBytes[:nonceSize], cipherTextBytes[nonceSize:]
		if plain, gcmErr := gcm.Open(nil, nonce, cipherText, aad); gcmErr == nil {
			return string(plain), nil
		} else {
			err = gcmErr
		}
	} else {
		err = fmt.Errorf("cipher text too short")
	}

	if ctrFallback {
		if plain, ctrErr := decryptCTR(block, cipherTextBytes); ctrErr == nil {
			return plain, nil
		}
	}

	return "", err
}

// decryptCTR decrypts legacy unauthenticated AES-CTR ciphertext with a 16-byte IV prefix.
func decryptCTR(block cipher.Block, cipherTextBytes []byte) (string, error) {
	if len(cipherTextBytes) < aes.BlockSize {
		return "", fmt.Errorf("cipher text too short")
	}

	buf := make([]byte, len(cipherTextBytes)-aes.BlockSize)
	iv := cipherTextBytes[:aes.BlockSize]
	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(buf, cipherTextBytes[aes.BlockSize:])
	return string(buf), nil
}

// endregion
