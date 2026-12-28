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
	"sync"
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
	tu, err := utils.NewTokenUtils(secret, signing)
	require.NoError(t, err)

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
	tu, err := utils.NewTokenUtils(secret, signing)
	require.NoError(t, err)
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
	tu, err := utils.NewTokenUtils(secret, signing)
	require.NoError(t, err)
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
	var seenHeader, seenAuth, seenCookie, seenQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = strings.Join(r.Header.Values("X-Injected"), ",")
		seenAuth = r.Header.Get("Authorization") + r.Header.Get("X-API-KEY") + r.Header.Get("X-ACCESS-TOKEN")
		seenCookie = r.Header.Get("Cookie")
		seenQuery = r.URL.RawQuery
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
		WithSecrets(secret, signing).
		WithSkipPath("/proxy/", web.TOKEN).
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

	targetURL := fmt.Sprintf("http://127.0.0.1:%d/proxy/hello?token=secret-token&q=1", port)
	var resp *http.Response
	require.Eventually(t, func() bool {
		req, reqErr := http.NewRequest(http.MethodGet, targetURL, nil)
		if reqErr != nil {
			return false
		}
		req.Header.Set("X-Injected", "spoofed")
		req.Header.Set("Authorization", "Bearer client-token")
		req.Header.Set("X-API-KEY", "client-key")
		req.Header.Set("Cookie", "session=client")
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
	// Client credentials are never forwarded upstream
	require.Empty(t, seenAuth)
	require.Empty(t, seenCookie)
	require.Equal(t, "q=1", seenQuery)
}

func TestServerReverseProxyRequiresAuthByDefault(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithReverseProxy("/internal/*path", upstream.URL, nil)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start(port) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		require.NoError(t, <-errCh)
	}()

	require.Eventually(t, func() bool {
		resp, doErr := http.Get(fmt.Sprintf("http://127.0.0.1:%d/internal/x", port))
		if doErr != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusForbidden
	}, 2*time.Second, 20*time.Millisecond)
}

func TestServerSkipPathHardening(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	srv.AddHandler("/files", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.WithSkipPath("/files/public/", web.TOKEN).
		WithSkipPath("/oauth", web.TOKEN)

	// Dot segments never inherit a skip prefix
	w := performReq(srv.Handler(), http.MethodGet, "/files/public/../secret", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/files/public/ok", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Prefix without trailing slash matches only at a segment boundary
	srv.AddHandler("/oauthadmin", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	w = performReq(srv.Handler(), http.MethodGet, "/oauthadmin/x", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/oauth/authorize", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Unauthenticated WebSocket path does not skip auth for other methods on the same path
	srv.AddRESTEndpoints(&testHubEndpoint{})
	srv.AddWebSocketEndpoints(&testEchoWSEndpoint{group: "skip-test", path: "/hub/ws"})
	w = performReq(srv.Handler(), http.MethodPost, "/hub/ws", nil)
	require.Equal(t, http.StatusForbidden, w.Code)
}

type testHubEndpoint struct {
	web.BaseEndPoint
}

func (e *testHubEndpoint) Path() string { return "/hub" }

func (e *testHubEndpoint) RestEntries() []web.RestEntry {
	return []web.RestEntry{
		{Method: http.MethodPost, Path: "/ws", Handler: func(c *gin.Context) { c.Status(http.StatusOK) }},
	}
}

func TestServerTokenValidatorAndSessionLifetime(t *testing.T) {
	tu, err := utils.NewTokenUtils(secret, signing)
	require.NoError(t, err)
	apiKey, err := tu.CreateApiKey("test-app")
	require.NoError(t, err)

	now := int64(entity.Now())
	oldSession, err := tu.CreateToken(&model.TokenData{
		SubjectId: "user-old", SubjectRole: 2, Status: 1,
		ExpiresIn: now + 1000*60*10,
		IssuedAt:  now - (24*time.Hour + time.Minute).Milliseconds(),
	})
	require.NoError(t, err)
	disabled, err := tu.CreateToken(&model.TokenData{
		SubjectId: "user-disabled", SubjectRole: 2, Status: 0,
		ExpiresIn: now + 1000*60*10,
	})
	require.NoError(t, err)

	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithAppName("test-app").
		WithTokenValidator(func(td *model.TokenData) error {
			if td.Status != 1 {
				return fmt.Errorf("subject disabled")
			}
			return nil
		}).
		AddRESTEndpoints(&testItemsEndpoint{})

	// Session older than max lifetime is still valid until expiry but no longer renewed
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": apiKey, "X-ACCESS-TOKEN": oldSession})
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Header().Get("X-ACCESS-TOKEN"))

	// Custom token validator rejects disabled subjects
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": apiKey, "X-ACCESS-TOKEN": disabled})
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Renewed tokens preserve the original issue time
	fresh := mustCreateUserToken(t, tu)
	orig, err := tu.ParseToken(fresh)
	require.NoError(t, err)
	w = performReq(srv.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": apiKey, "X-ACCESS-TOKEN": fresh})
	require.Equal(t, http.StatusOK, w.Code)
	renewed, err := tu.ParseToken(w.Header().Get("X-ACCESS-TOKEN"))
	require.NoError(t, err)
	require.Equal(t, orig.IssuedAt, renewed.IssuedAt)
}

func TestServerLegacyCTRFallbackRequiresAppCheck(t *testing.T) {
	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithLegacyCTRFallback(true).
		AddRESTEndpoints(&testItemsEndpoint{})

	// Any hex string decrypts under CTR; without WithAppName/validator it must be rejected
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/skip-token", map[string]string{
		"X-API-KEY": strings.Repeat("ab", 32),
	})
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestServerDefaultBodyLimit(t *testing.T) {
	srv := web.NewWebServer()
	srv.Engine().POST("/upload", func(c *gin.Context) {
		if _, err := io.ReadAll(c.Request.Body); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("x", 11<<20)))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

	// Raising the limit replaces the default rather than stacking with it
	srv.WithMaxBodyBytes(20 << 20)
	req = httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(strings.Repeat("x", 11<<20)))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestServerSPAFallbackRejectsNonGetHeadAndCaseInsensitiveAPI(t *testing.T) {
	srv, _, _, _ := newTestServer(t)

	tmpDir := t.TempDir()
	indexFile := filepath.Join(tmpDir, "index.html")
	require.NoError(t, os.WriteFile(indexFile, []byte("<html>spa-shell</html>"), 0o600))
	srv.AddNFallbackPath(indexFile)

	// HEAD allowed for SPA fallback
	w := performReq(srv.Handler(), http.MethodHead, "/dashboard/flights", nil)
	require.Equal(t, http.StatusOK, w.Code)

	// Non-GET/HEAD returns 404
	w = performReq(srv.Handler(), http.MethodPost, "/dashboard/flights", nil)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Mixed-case API prefix still returns 404 (not SPA shell)
	w = performReq(srv.Handler(), http.MethodGet, "/V1/items/unknown/nested", nil)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestServerReverseProxyRejectsNonHTTPScheme(t *testing.T) {
	srv := web.NewWebServer().
		WithReverseProxy("/proxy/*path", "file:///etc/passwd", nil)
	require.Error(t, srv.Start(0))
}

func TestServerConcurrentNewWebServerAndRequestsRaceFree(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv := web.NewWebServer().WithAPIVersion("1.0.0")
			srv.Engine().GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
			var inner sync.WaitGroup
			inner.Add(2)
			go func() {
				defer inner.Done()
				for range 10 {
					srv.WithSkipPath("/ping", web.TOKEN).WithMaxBodyBytes(1024)
				}
			}()
			go func() {
				defer inner.Done()
				for range 10 {
					w := performReq(srv.Handler(), http.MethodGet, "/ping", nil)
					require.Equal(t, http.StatusOK, w.Code)
				}
			}()
			inner.Wait()
		}()
	}
	wg.Wait()
}

func TestServerCaseInsensitiveBearerToken(t *testing.T) {
	srv, apiKey, userToken, _ := newTestServer(t)
	w := performReq(srv.Handler(), http.MethodGet, "/v1/items/42", map[string]string{
		"X-API-KEY":     apiKey,
		"Authorization": "bearer " + userToken,
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subject":"user-1"`)
}

func TestServerCORSVaryOriginAndCanonicalHeaders(t *testing.T) {
	srv, _, _, _ := newTestServer(t)
	srv.WithAllowedOrigins("https://app.example.com").
		WithHeader("access-control-allow-methods", "GET,POST")

	w := performReq(srv.Handler(), http.MethodOptions, "/v1/items/42", map[string]string{
		"Origin": "https://evil.example.com",
	})
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, "Origin", w.Header().Get("Vary"))
	require.Equal(t, "GET,POST", w.Header().Get("Access-Control-Allow-Methods"))
}

func TestNewEntitiesResponseEdgeCases(t *testing.T) {
	r := web.NewEntitiesResponse[entity.Entity](nil, 1, 0, 5)
	require.Equal(t, 1, r.Size)
	require.Equal(t, 5, r.Pages)

	r = web.NewEntitiesResponse[entity.Entity](nil, 1, -10, 5)
	require.Equal(t, 1, r.Size)
	require.Equal(t, 5, r.Pages)

	r = web.NewEntitiesResponse[entity.Entity](nil, 1, 10, 0)
	require.Equal(t, 0, r.Pages)

	r = web.NewEntitiesResponse[entity.Entity](nil, 1, 10, -3)
	require.Equal(t, 0, r.Pages)

	r = web.NewEntitiesResponse[entity.Entity](nil, 1, 10, 20)
	require.Equal(t, 2, r.Pages)

	r = web.NewEntitiesResponse[entity.Entity](nil, 1, 10, 21)
	require.Equal(t, 3, r.Pages)
}

func TestServerIsolatedPerInstanceSecrets(t *testing.T) {
	secretA := "server-a-api-secret-at-least-32-bytes-long!"
	signA := "server-a-jwt-signing-at-least-32-bytes-long"
	secretB := "server-b-api-secret-at-least-32-bytes-long!"
	signB := "server-b-jwt-signing-at-least-32-bytes-long"

	srvA := web.NewWebServer().WithSecrets(secretA, signA).WithAppName("app-a").AddRESTEndpoints(&testItemsEndpoint{})
	srvB := web.NewWebServer().WithSecrets(secretB, signB).WithAppName("app-b").AddRESTEndpoints(&testItemsEndpoint{})

	keyA, err := srvA.TokenUtils().CreateApiKey("app-a")
	require.NoError(t, err)
	tokA, err := srvA.TokenUtils().CreateToken(&model.TokenData{SubjectId: "alice", SubjectRole: 1})
	require.NoError(t, err)

	keyB, err := srvB.TokenUtils().CreateApiKey("app-b")
	require.NoError(t, err)
	tokB, err := srvB.TokenUtils().CreateToken(&model.TokenData{SubjectId: "bob", SubjectRole: 1})
	require.NoError(t, err)

	// Each server accepts its own credentials
	w := performReq(srvA.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": keyA, "X-ACCESS-TOKEN": tokA})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subject":"alice"`)

	w = performReq(srvB.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": keyB, "X-ACCESS-TOKEN": tokB})
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"subject":"bob"`)

	// Cross-server API key and token are rejected
	w = performReq(srvA.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": keyB, "X-ACCESS-TOKEN": tokA})
	require.Equal(t, http.StatusForbidden, w.Code)
	w = performReq(srvA.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": keyA, "X-ACCESS-TOKEN": tokB})
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Invalid secrets fail closed on Handler() and return error from Start(0) without panicking
	badSrv := web.NewWebServer().WithSecrets("short", "short").AddRESTEndpoints(&testItemsEndpoint{})
	w = performReq(badSrv.Handler(), http.MethodGet, "/v1/items/1", map[string]string{"X-API-KEY": keyA, "X-ACCESS-TOKEN": tokA})
	require.Equal(t, http.StatusForbidden, w.Code)
	err = badSrv.Start(0)
	require.ErrorIs(t, err, utils.ErrSecretTooShort)
}

func TestServerResolveRemoteIpRespectsTrustedProxies(t *testing.T) {
	var ep web.BaseEndPoint
	srv := web.NewWebServer()
	srv.Engine().GET("/ip", func(c *gin.Context) {
		c.String(http.StatusOK, ep.ResolveRemoteIp(c))
	})

	// Untrusted proxy: spoofed X-Forwarded-For is ignored
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	require.Equal(t, "198.51.100.10", w.Body.String())

	// Trusted proxy: X-Forwarded-For is honored
	srv.WithTrustedProxies([]string{"198.51.100.10"})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	require.Equal(t, "203.0.113.99", w.Body.String())
}

func TestNewEntitiesRequest(t *testing.T) {
	req := web.NewEntitiesRequest[entity.Entity](nil)
	require.NotNil(t, req)
	require.Nil(t, req.List)
}
