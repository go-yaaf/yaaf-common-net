package utils

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/go-yaaf/yaaf-common-net/model"
)

var (
	// ErrSecretsNotConfigured is returned when crypto operations are called before secrets are set.
	ErrSecretsNotConfigured = errors.New("encryption secrets are not configured, call WithSecrets or SetSecrets first")
	// ErrSecretTooShort is returned when an API secret or JWT signing key is shorter than 32 bytes.
	ErrSecretTooShort = errors.New("secret must be at least 32 bytes")
)

// credentialsAAD binds credentials ciphertext to its purpose so it cannot be replayed as an API key.
var credentialsAAD = []byte("yaaf:credentials")

// TokenUtilsStruct provides JWT token, API-key, and credentials crypto utilities.
// Each instance maintains its own derived keys and legacy fallback setting; callers
// may use NewTokenUtils for isolated instances or TokenUtils() for the shared singleton.
type TokenUtilsStruct struct {
	mu                sync.RWMutex
	aesKey            []byte
	signingKey        []byte
	aesBlock          cipher.Block
	aesGCM            cipher.AEAD
	legacyCTRBlock    cipher.Block
	legacyCTRFallback bool
}

var (
	doOnceForTokenUtils sync.Once
	tokenUtilsSingleton *TokenUtilsStruct
)

// TokenUtils returns the shared singleton TokenUtilsStruct instance.
func TokenUtils() *TokenUtilsStruct {
	doOnceForTokenUtils.Do(func() {
		tokenUtilsSingleton = &TokenUtilsStruct{}
	})
	return tokenUtilsSingleton
}

// NewTokenUtils creates an independent TokenUtilsStruct configured with the given secrets.
func NewTokenUtils(apiSecret, signingKey string) (*TokenUtilsStruct, error) {
	tu := &TokenUtilsStruct{}
	if err := tu.SetSecrets(apiSecret, signingKey); err != nil {
		return nil, err
	}
	return tu, nil
}

// SetSecrets validates and derives domain-separated 256-bit keys from apiSecret and signingKey
// using HKDF-SHA256. Both secrets must be at least 32 bytes.
func (t *TokenUtilsStruct) SetSecrets(apiSecret, signingKey string) error {
	if len(apiSecret) < 32 {
		return fmt.Errorf("api secret: %w", ErrSecretTooShort)
	}
	if len(signingKey) < 32 {
		return fmt.Errorf("signing key: %w", ErrSecretTooShort)
	}

	aesKey, err := hkdf.Key(sha256.New, []byte(apiSecret), nil, "yaaf:aes-256-gcm", 32)
	if err != nil {
		return fmt.Errorf("derive AES key: %w", err)
	}
	jwtKey, err := hkdf.Key(sha256.New, []byte(signingKey), nil, "yaaf:jwt-hs256", 32)
	if err != nil {
		return fmt.Errorf("derive JWT signing key: %w", err)
	}

	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return fmt.Errorf("init AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("init AES-GCM: %w", err)
	}
	legacyBlock, err := aes.NewCipher([]byte(apiSecret[:32]))
	if err != nil {
		return fmt.Errorf("init legacy AES cipher: %w", err)
	}

	t.mu.Lock()
	t.aesKey = aesKey
	t.signingKey = jwtKey
	t.aesBlock = block
	t.aesGCM = gcm
	t.legacyCTRBlock = legacyBlock
	t.mu.Unlock()
	return nil
}

// WithSecrets sets the API secret and JWT signing key, returning an error if validation or derivation fails.
func (t *TokenUtilsStruct) WithSecrets(apiSecret, signingKey string) (*TokenUtilsStruct, error) {
	if err := t.SetSecrets(apiSecret, signingKey); err != nil {
		return nil, err
	}
	return t, nil
}

// WithLegacyCTRFallback toggles opt-in fallback to legacy unauthenticated AES-CTR
// decryption when AES-GCM decryption fails. It defaults to false (strict AES-GCM).
func (t *TokenUtilsStruct) WithLegacyCTRFallback(enabled bool) *TokenUtilsStruct {
	t.mu.Lock()
	t.legacyCTRFallback = enabled
	t.mu.Unlock()
	return t
}

// LegacyCTRFallbackEnabled reports whether legacy AES-CTR decryption fallback is enabled.
func (t *TokenUtilsStruct) LegacyCTRFallbackEnabled() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.legacyCTRFallback
}

// region Access Token parsing helpers ---------------------------------------------------------------------------------

// TokenClaims represents the claims in a JWT token.
type TokenClaims struct {
	jwt.RegisteredClaims
	model.TokenData
}

// CreateToken builds a JWT token from the provided TokenData structure.
func (t *TokenUtilsStruct) CreateToken(td *model.TokenData) (string, error) {
	if td == nil {
		return "", errors.New("token data is nil")
	}
	_, _, signKey, _, err := t.snapshotState()
	if err != nil {
		return "", err
	}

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

// ParseToken rebuilds a TokenData structure from a signed JWT token.
func (t *TokenUtilsStruct) ParseToken(tokenString string) (*model.TokenData, error) {
	_, _, signKey, _, err := t.snapshotState()
	if err != nil {
		return nil, err
	}

	// Parse the token, pinning the accepted signing algorithm to HS256 to prevent
	// algorithm-substitution attacks (e.g. "none" or an asymmetric alg).
	token, err := jwt.ParseWithClaims(tokenString, &TokenClaims{}, func(token *jwt.Token) (any, error) {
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
		return &model.TokenData{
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
	}
	return nil, errors.New("invalid token")
}

// endregion

// region API Key parsing helpers --------------------------------------------------------------------------------------

// CreateApiKey generates an encrypted API key from an application name.
func (t *TokenUtilsStruct) CreateApiKey(appName string) (string, error) {
	_, gcm, _, _, err := t.snapshotState()
	if err != nil {
		return "", err
	}
	return encrypt(gcm, appName, nil)
}

// ParseApiKey extracts the application name from an encrypted API key.
func (t *TokenUtilsStruct) ParseApiKey(apiKey string) (string, error) {
	legacyBlock, gcm, _, fallback, err := t.snapshotState()
	if err != nil {
		return "", err
	}
	return decrypt(legacyBlock, gcm, apiKey, nil, fallback)
}

// CreateCredentials encrypts a credentials JSON string.
func (t *TokenUtilsStruct) CreateCredentials(credJson string) (string, error) {
	_, gcm, _, _, err := t.snapshotState()
	if err != nil {
		return "", err
	}
	return encrypt(gcm, credJson, credentialsAAD)
}

// ParseCredentials decrypts an encrypted credentials string into JSON.
func (t *TokenUtilsStruct) ParseCredentials(credKey string) (string, error) {
	legacyBlock, gcm, _, fallback, err := t.snapshotState()
	if err != nil {
		return "", err
	}
	if plain, err := decrypt(legacyBlock, gcm, credKey, credentialsAAD, false); err == nil {
		return plain, nil
	}
	// Credentials encrypted before purpose binding carry no additional data.
	return decrypt(legacyBlock, gcm, credKey, nil, fallback)
}

func (t *TokenUtilsStruct) snapshotState() (legacyBlock cipher.Block, gcm cipher.AEAD, signKey []byte, ctrFallback bool, err error) {
	t.mu.RLock()
	legacyBlock = t.legacyCTRBlock
	gcm = t.aesGCM
	signKey = t.signingKey
	ctrFallback = t.legacyCTRFallback
	t.mu.RUnlock()

	if gcm == nil || len(signKey) < 32 {
		return nil, nil, nil, false, ErrSecretsNotConfigured
	}
	return legacyBlock, gcm, signKey, ctrFallback, nil
}

// endregion

// region PRIVATE SECTION ----------------------------------------------------------------------------------------------

// encrypt string using authenticated AES-GCM (with optional additional data) and return hex.
// The random nonce is prepended to the ciphertext. GCM provides both
// confidentiality and integrity, so tampered/forged ciphertext is rejected on
// decrypt (unlike the previous unauthenticated CTR mode).
func encrypt(gcm cipher.AEAD, value string, aad []byte) (string, error) {
	nonceSize := gcm.NonceSize()
	buf := make([]byte, nonceSize, nonceSize+len(value)+gcm.Overhead())
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}

	cipherText := gcm.Seal(buf, buf, []byte(value), aad)
	return hex.EncodeToString(cipherText), nil
}

// decrypt hex string using authenticated AES-GCM with the given additional data.
// When ctrFallback is true, falls back to legacy AES-CTR decryption (keyed with
// apiSecret[:32]) if AES-GCM length check or authentication fails.
func decrypt(legacyBlock cipher.Block, gcm cipher.AEAD, value string, aad []byte, ctrFallback bool) (string, error) {
	cipherTextBytes, err := hex.DecodeString(value)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(cipherTextBytes) >= nonceSize+gcm.Overhead() {
		nonce, cipherText := cipherTextBytes[:nonceSize], cipherTextBytes[nonceSize:]
		if plain, gcmErr := gcm.Open(nil, nonce, cipherText, aad); gcmErr == nil {
			return string(plain), nil
		} else {
			err = gcmErr
		}
	} else {
		err = errors.New("cipher text too short")
	}

	if ctrFallback && legacyBlock != nil {
		if plain, ctrErr := decryptCTR(legacyBlock, cipherTextBytes); ctrErr == nil {
			return plain, nil
		}
	}

	return "", err
}

// decryptCTR decrypts legacy unauthenticated AES-CTR ciphertext with a 16-byte IV prefix.
func decryptCTR(block cipher.Block, cipherTextBytes []byte) (string, error) {
	if len(cipherTextBytes) < aes.BlockSize {
		return "", errors.New("cipher text too short")
	}

	buf := make([]byte, len(cipherTextBytes)-aes.BlockSize)
	iv := cipherTextBytes[:aes.BlockSize]
	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(buf, cipherTextBytes[aes.BlockSize:])
	return string(buf), nil
}

// endregion
