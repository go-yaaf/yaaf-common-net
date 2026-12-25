package test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	exmodel "github.com/go-yaaf/yaaf-common-net/examples/rest_server/model"
	"github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
	"github.com/go-yaaf/yaaf-common-net/web"
	"github.com/go-yaaf/yaaf-common/entity"
	"github.com/stretchr/testify/require"
)

type testItemsEndpoint struct {
	web.BaseEndPoint
}

func (e *testItemsEndpoint) Path() string { return "/v1/items" }

func (e *testItemsEndpoint) RestEntries() []web.RestEntry {
	return []web.RestEntry{
		{Method: http.MethodGet, Path: "/:id", Handler: func(c *gin.Context) {
			td := e.GetTokenData(c)
			sub := ""
			if td != nil {
				sub = td.SubjectId
			}
			c.JSON(http.StatusOK, gin.H{"id": c.Param("id"), "subject": sub})
		}},
		{Method: http.MethodGet, Path: "/admin", Role: 4, Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}},
		{Method: http.MethodGet, Path: "/skip-apikey", Skip: web.APIKEY, Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}},
		{Method: http.MethodPost, Path: "/skip-token", Skip: web.SKIP_TOKEN, Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}},
		{Method: http.MethodGet, Path: "/public", Skip: web.TOKEN, Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}},
	}
}

type testHealthEndpoint struct {
	web.BaseEndPoint
}

func (e *testHealthEndpoint) Path() string { return "/" }

func (e *testHealthEndpoint) RestEntries() []web.RestEntry {
	return []web.RestEntry{
		{Method: http.MethodGet, Path: "/", Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
		}},
	}
}

type testRootOAuthEndpoint struct {
	web.BaseEndPoint
}

func (e *testRootOAuthEndpoint) Path() string { return "" }

func (e *testRootOAuthEndpoint) RestEntries() []web.RestEntry {
	return []web.RestEntry{
		{Method: http.MethodGet, Path: "/oauth/authorize", Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"page": "authorize"})
		}},
		{Method: http.MethodGet, Path: "/.well-known/oauth-authorization-server", Handler: func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"issuer": "test"})
		}},
	}
}

func newTestServer(t *testing.T) (*web.Server, string, string, string) {
	t.Helper()
	tu := utils.TokenUtils().WithSecrets(secret, signing)

	apiKey, err := tu.CreateApiKey("test-app")
	require.NoError(t, err)

	userToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "user-1",
		SubjectType: 1,
		SubjectRole: 2,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)

	adminToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "admin-1",
		SubjectType: 1,
		SubjectRole: 4,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)

	srv := web.NewWebServer().
		WithAPIVersion("2.3.4").
		WithSecrets(secret, signing).
		WithAppName("test-app").
		AddRESTEndpoints(&testItemsEndpoint{}, &testHealthEndpoint{}, &testRootOAuthEndpoint{})

	return srv, apiKey, userToken, adminToken
}

func performReq(handler http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func TestServerAuthMiddlewareEnforced(t *testing.T) {
	srv, apiKey, userToken, _ := newTestServer(t)

	// Missing API key -> 403
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/42", nil)
	require.Equal(t, http.StatusForbidden, w.Code)

	// Valid API key, missing token -> 401
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY": apiKey,
	})
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Valid API key + token -> 200 with version, no-cache, and renewed X-ACCESS-TOKEN
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": userToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "2.3.4", w.Header().Get("X-API-VERSION"))
	require.Equal(t, "no-cache, no-store", w.Header().Get("Cache-Control"))
	require.NotEmpty(t, w.Header().Get("X-ACCESS-TOKEN"))
	require.Contains(t, w.Body.String(), `"subject":"user-1"`)
}

func TestServerSkipFlags(t *testing.T) {
	srv, apiKey, userToken, _ := newTestServer(t)

	// APIKEY skip: no API key, no token -> 401; no API key, valid token -> 200
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/skip-apikey", nil)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/skip-apikey", map[string]string{
		"X-ACCESS-TOKEN": userToken,
	})
	require.Equal(t, http.StatusOK, w.Code)

	// SKIP_TOKEN: requires API key (403 without), skips token (200 with API key only)
	w = performReq(srv.Handler(), http.MethodPost, "/v1/items/skip-token", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = performReq(srv.Handler(), http.MethodPost, "/v1/items/skip-token", map[string]string{
		"X-API-KEY": apiKey,
	})
	require.Equal(t, http.StatusOK, w.Code)

	// TOKEN (3): skips both API key and token
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/public", nil)
	require.Equal(t, http.StatusOK, w.Code)
}

func TestServerSkipPathPrefixAndRootSafety(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	srv.WithSkipPath("/", web.TOKEN).
		WithSkipPath("/oauth/", web.TOKEN).
		WithSkipPath("/.well-known/", web.TOKEN)

	// Root "/" matches exact root only
	w := performReq(srv.Handler(), http.MethodGet, "/", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// "/oauth/" and "/.well-known/" prefixes are skipped
	w = performReq(srv.Handler(), http.MethodGet, "/oauth/authorize", nil)
	require.Equal(t, http.StatusOK, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/.well-known/oauth-authorization-server", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// "/" prefix must NOT skip auth on other routes
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestServerCustomApiKeyAndOAuthValidators(t *testing.T) {
	tu := utils.TokenUtils().WithSecrets(secret, signing)
	apiKey, err := tu.CreateApiKey("partner-app")
	require.NoError(t, err)

	oauthToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "pilot-1",
		SubjectType: 1,
		SubjectRole: 2,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
		ClientId:    "oauth-client-1",
		Scope:       "items:read",
	})
	require.NoError(t, err)

	var seenApiPath, seenOAuthPath, seenScope string
	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithPathPrefixStrip("/v1/").
		WithApiKeyValidator(func(appName, restPath, method string) error {
			seenApiPath = restPath
			if appName == "partner-app" && restPath == "/items/42" && method == http.MethodGet {
				return nil
			}
			return fmt.Errorf("denied")
		}).
		WithOAuthValidator(func(td *model.TokenData, restPath, method string) error {
			seenOAuthPath = restPath
			seenScope = td.Scope
			if td.ClientId == "oauth-client-1" && restPath == "/items/42" && method == http.MethodGet {
				return nil
			}
			return fmt.Errorf("insufficient scope")
		}).
		AddRESTEndpoints(&testItemsEndpoint{})

	// API key validator receives stripped path
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY":     apiKey,
		"Authorization": "Bearer " + mustCreateUserToken(t, tu),
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "/items/42", seenApiPath)

	// Denied by custom API key validator
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/99", map[string]string{
		"X-API-KEY":     apiKey,
		"Authorization": "Bearer " + mustCreateUserToken(t, tu),
	})
	require.Equal(t, http.StatusForbidden, w.Code)

	// OAuth bearer token bypasses X-API-KEY, invokes OAuth validator, and is NOT renewed
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"Authorization": "Bearer " + oauthToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "/items/42", seenOAuthPath)
	require.Equal(t, "items:read", seenScope)
	require.Empty(t, w.Header().Get("X-ACCESS-TOKEN"))

	// Denied by OAuth validator
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/99", map[string]string{
		"Authorization": "Bearer " + oauthToken,
	})
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestServerQueryTokenAndRoleGuard(t *testing.T) {
	srv, apiKey, userToken, adminToken := newTestServer(t)

	// ?token= query parameter works for middleware and GetTokenData
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/7?token="+userToken, map[string]string{
		"X-API-KEY": apiKey,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subject":"user-1"`)

	// Wrong role -> 401
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/admin", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": userToken,
	})
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Matching role -> 200
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/admin", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": adminToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
}

func TestServerCORSPreflightAndAllowedOrigins(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	srv.WithAllowedOrigins("https://app.example.com")

	// Disallowed origin does not get Access-Control-Allow-Origin
	w := performReq(srv.Handler(), http.MethodOptions, "/v1/items/42", map[string]string{
		"Origin": "https://evil.example.com",
	})
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))
	require.Contains(t, w.Header().Get("Access-Control-Allow-Headers"), "X-TIMEZONE-OFFSET")
	require.Contains(t, w.Header().Get("Access-Control-Expose-Headers"), "X-TIMEZONE-OFFSET")

	// Allowed origin is reflected with credentials enabled
	w = performReq(srv.Handler(), http.MethodOptions, "/v1/items/42", map[string]string{
		"Origin": "https://app.example.com",
	})
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, "https://app.example.com", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
}

func TestServerAgentEndpointAndStaticEndpoint(t *testing.T) {
	srv, apiKey, userToken, _ := newTestServer(t)

	agentHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("agent-ok:" + r.URL.Path))
	})
	srv.AddAgentEndpoint("support", agentHandler)

	// Agent requires auth by default
	w := performReq(srv.Handler(), http.MethodGet, "/agent/support/chat", nil)
	require.Equal(t, http.StatusForbidden, w.Code)

	w = performReq(srv.Handler(), http.MethodGet, "/agent/support/chat", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": userToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "agent-ok:/agent/support/chat")

	// Agent respects WithSkipPath
	srv.WithSkipPath("/agent/support/", web.TOKEN)
	w = performReq(srv.Handler(), http.MethodGet, "/agent/support/chat", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Static endpoint is not blocked by REST auth middleware
	tmpDir := t.TempDir()
	err := os.WriteFile(filepath.Join(tmpDir, "index.txt"), []byte("hello-static"), 0o600)
	require.NoError(t, err)
	srv.AddStaticEndpoint("/doc", tmpDir)

	w = performReq(srv.Handler(), http.MethodGet, "/doc/index.txt", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "hello-static", w.Body.String())
}

func mustCreateUserToken(t *testing.T, tu *utils.TokenUtilsStruct) string {
	t.Helper()
	tok, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "user-2",
		SubjectType: 1,
		SubjectRole: 2,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)
	return tok
}

func TestServerWhitelistSuffixBlockedAndJSONAuthErrors(t *testing.T) {
	srv, apiKey, _, _ := newTestServer(t)

	// Suffix "/favicon.ico" on an API path MUST NOT bypass auth
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/favicon.ico", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	var errResp web.BaseRestResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
	require.Equal(t, http.StatusForbidden, errResp.Code)
	require.NotEmpty(t, errResp.Error)

	// Missing token returns JSON 401
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY": apiKey,
	})
	require.Equal(t, http.StatusUnauthorized, w.Code)
	errResp = web.BaseRestResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errResp))
	require.Equal(t, http.StatusUnauthorized, errResp.Code)
	require.NotEmpty(t, errResp.Error)
}

func TestServerBaseEndpointHelpersAndNonExpiringToken(t *testing.T) {
	tu := utils.TokenUtils().WithSecrets(secret, signing)
	apiKey, err := tu.CreateApiKey("helpers-app")
	require.NoError(t, err)

	nonExpiringToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "static-user",
		SubjectType: 1,
		SubjectRole: 1,
		Status:      1,
		ExpiresIn:   0,
	})
	require.NoError(t, err)

	var ep web.BaseEndPoint
	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithAppName("helpers-app").
		WithSecurityHeaders().
		WithMaxBodyBytes(16)

	srv.Engine().GET("/helpers", func(c *gin.Context) {
		roleVal := ep.GetParamAsEnum(c, "role", exmodel.Roles, -1)
		floatVal := ep.GetParamAsFloat(c, "val", 0)
		c.JSON(http.StatusOK, gin.H{"role": roleVal, "val": floatVal})
	})
	srv.Engine().POST("/upload", func(c *gin.Context) {
		_, readErr := io.ReadAll(c.Request.Body)
		if readErr != nil {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "too large"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	srv.AddRESTEndpoints(&testItemsEndpoint{})

	// Unknown enum name on struct with func fields returns default without panicking,
	// and float64 preserves full precision.
	w := performReq(srv.Handler(), http.MethodGet, "/helpers?role=UNKNOWN_ROLE&val=3.141592653589793", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
	require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	var helperBody struct {
		Role int     `json:"role"`
		Val  float64 `json:"val"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &helperBody))
	require.Equal(t, -1, helperBody.Role)
	require.Equal(t, 3.141592653589793, helperBody.Val)

	// Non-expiring token (ExpiresIn == 0) is NOT re-signed on every response
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": nonExpiringToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Header().Get("X-ACCESS-TOKEN"))

	// Oversized request body rejected via MaxBytesReader
	req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("x", 64)))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestServerSPAFallbackWithRootHealthEndpoint(t *testing.T) {
	srv, _, _, _ := newTestServer(t)

	tmpDir := t.TempDir()
	indexFile := filepath.Join(tmpDir, "index.html")
	require.NoError(t, os.WriteFile(indexFile, []byte("<html>spa-shell</html>"), 0o600))
	srv.AddNFallbackPath(indexFile)

	// Client-side route falls back to index.html even though HealthEndPoint ("/") is registered
	w := performReq(srv.Handler(), http.MethodGet, "/dashboard/flights", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "<html>spa-shell</html>", w.Body.String())

	// Unknown nested API route returns 404 (not index.html)
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/unknown/nested", nil)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestServerReverseProxyInvalidTargetReturnsError(t *testing.T) {
	srv := web.NewWebServer().
		WithReverseProxy("/proxy/*path", "://bad-url", nil)

	err := srv.Start(0)
	require.Error(t, err)
}

func TestServerReverseProxyOverwritesHeader(t *testing.T) {
	var seenHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = strings.Join(r.Header.Values("X-Injected"), ",")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer upstream.Close()

	// Pick a free ephemeral port so the test never collides with a running service
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	srv := web.NewWebServer().
		WithReverseProxy("/proxy/*path", upstream.URL, map[string]string{
			"X-Injected": "trusted",
		})

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Start(port)
	}()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		require.NoError(t, <-errCh)
	}()

	targetURL := fmt.Sprintf("http://127.0.0.1:%d/proxy/hello", port)
	var resp *http.Response
	require.Eventually(t, func() bool {
		req, reqErr := http.NewRequest(http.MethodGet, targetURL, nil)
		if reqErr != nil {
			return false
		}
		req.Header.Set("X-Injected", "spoofed")
		r, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			return false
		}
		resp = r
		return true
	}, 2*time.Second, 20*time.Millisecond)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "proxied-ok", string(body))
	require.Equal(t, "trusted", seenHeader)
}
