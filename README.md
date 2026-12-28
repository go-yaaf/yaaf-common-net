# yaaf-common-net

[![Build](https://github.com/go-yaaf/yaaf-common-net/actions/workflows/build.yml/badge.svg)](https://github.com/go-yaaf/yaaf-common-net/actions/workflows/build.yml)

`yaaf-common-net` is a Go library providing networking utilities and a batteries-included HTTP/WebSocket server built on `gin-gonic/gin` and `go-yaaf/yaaf-common`.

## Features

- **REST Server (`web`)**: Fluent builder API over Gin with CORS, panic recovery, `Cache-Control: no-cache, no-store`, `X-API-VERSION` header injection, graceful `Shutdown`, and direct access to `Engine()` / `Handler()`.
- **Authentication, RBAC & OAuth 2.0**:
  - `X-API-KEY` encrypted app identity validation (AES-GCM, with opt-in legacy AES-CTR decryption fallback).
  - HS256 JWT access token validation with sliding 30-minute renewal for expiring first-party tokens.
  - Multi-source token extraction (`X-ACCESS-TOKEN`, `Authorization: Bearer <token>`, `?token=`) via `web.TokenFromRequest`.
  - Per-route `Skip` flags (`UNKNOWN`, `APIKEY`, `SKIP_TOKEN`, `TOKEN`) and `Role` bitmask checks.
  - Prefix-based skip rules (`WithSkipPath`) and prefix stripping (`WithPathPrefixStrip`).
  - Pluggable ACL and OAuth 2.0 validators (`WithApiKeyValidator`, `WithOAuthValidator`).
- **Handler & Agent Mounting**: Mount arbitrary `http.Handler` instances (e.g., AI agents or third-party muxes) behind the server's cache/auth middleware via `AddAgentEndpoint` and `AddHandler`.
- **Static Files, SPA Fallback, Templates & Reverse Proxy**: Serve directories, single files, SPA fallback (`index.html`), Go HTML templates, and reverse-proxied upstream routes.
- **WebSocket Server**: Group-based client registries, broadcast support, op-code JSON message routing, and strict `Origin` allowlisting (`SetAllowedWSOrigins`).
- **Networking Utilities (`utils`)**:
  - `TokenUtils()`: HS256 JWT creation/parsing (including OAuth `ClientId` / `Scope` claims), AES-GCM API key and credentials encryption/decryption.
  - `IPUtils(apiKey)`: IP2Location single and bulk geolocation lookups (with automatic single-lookup fallback), WKT formatting, reverse DNS, and known-DNS checks.
  - `PortUtils()`: Well-known TCP/UDP port name and description lookup.

## Installation

Requires Go `1.25.8` (see `go.mod`).

```bash
go get -u github.com/go-yaaf/yaaf-common-net
```

## REST Server Quick Start

> **Important**: `TokenUtils()` fails closed — secrets **must** be supplied via `Server.WithSecrets(apiSecret, signingKey)`, `utils.NewTokenUtils(...)`, or `TokenUtils().WithSecrets(...)` (both ≥ 32 bytes; returns `ErrSecretsNotConfigured` / `ErrSecretTooShort` instead of panicking). Keys are derived with HKDF-SHA256. `Server.WithSecrets` creates an isolated per-server `TokenUtilsStruct`, failing closed in middleware and returning validation errors from `Start`.

```go
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-yaaf/yaaf-common-net/web"
	"github.com/go-yaaf/yaaf-common/logger"
)

func main() {
	logger.Init()

	restServer := web.NewWebServer().
		WithAPIVersion("1.0.0").
		WithSecrets(os.Getenv("API_SECRET"), os.Getenv("JWT_SIGNING_KEY")).
		WithAppName("my-rest-app").
		WithAllowedOrigins("https://app.example.com").
		AddStaticEndpoint("/doc", "./doc")

	// Register your web.RestEndpoint implementations
	// restServer.AddRESTEndpoints(NewItemsEndPoint())

	go func() {
		if err := restServer.Start(8080); err != nil {
			logger.Fatal("Failed to start server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = restServer.Shutdown(ctx)
}
```

## Defining a REST Endpoint

Embed `web.BaseEndPoint` to inherit parameter parsers (`GetParamAsString`, `GetParamAsInt`, `GetParamAsFloat`, `GetParamAsBool`, `GetParamAsStringArray`, `GetParamAsIntArray`, `GetParamAsEnum`, `GetParamAsEnumArray`, `GetParamAsTimestamp`, `GetPathParamAsString`, `GetPathParamAsInt`, `GetPathParamAsEnum`, `GetTimezoneOffset`, `ResolveRemoteIp`) and `GetTokenData(c)`. Implement `web.RestEndpoint` (`Path()` and `RestEntries()`).

```go
package items

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/go-yaaf/yaaf-common-net/web"
)

const (
	RoleViewer = 1
	RoleAdmin  = 4
)

type ItemsEndPoint struct {
	web.BaseEndPoint
}

func NewItemsEndPoint() web.RestEndpoint {
	return &ItemsEndPoint{}
}

func (e *ItemsEndPoint) Path() string {
	return "/v1/items"
}

func (e *ItemsEndPoint) RestEntries() []web.RestEntry {
	return []web.RestEntry{
		{Method: http.MethodGet, Path: "/public", Skip: web.TOKEN, Handler: e.publicInfo},
		{Method: http.MethodPost, Path: "/login", Skip: web.SKIP_TOKEN, Handler: e.login},
		{Method: http.MethodGet, Path: "/:id", Handler: e.getItem},
		{Method: http.MethodDelete, Path: "/:id", Role: RoleAdmin, Handler: e.deleteItem},
	}
}

func (e *ItemsEndPoint) publicInfo(c *gin.Context) {
	c.JSON(http.StatusOK, web.NewActionResponse("items", "ok"))
}

func (e *ItemsEndPoint) login(c *gin.Context) {
	c.JSON(http.StatusOK, web.NewActionResponse("login", "issued"))
}

func (e *ItemsEndPoint) getItem(c *gin.Context) {
	td := e.GetTokenData(c)
	if td == nil {
		c.JSON(http.StatusUnauthorized, web.NewErrorResponse(errors.New("unauthorized")))
		return
	}
	id := e.GetPathParamAsString(c, "id", "")
	c.JSON(http.StatusOK, web.NewActionResponse(id, td.SubjectId))
}

func (e *ItemsEndPoint) deleteItem(c *gin.Context) {
	id := e.GetPathParamAsString(c, "id", "")
	c.JSON(http.StatusOK, web.NewActionResponse(id, "deleted"))
}
```

### Standard Response Helpers

`web/messages.go` provides JSON response envelopes for `entity.Entity` types (from `yaaf-common`):
- `web.NewActionResponse(key, data string)`
- `web.NewEntityResponse[T Entity](entity T)`
- `web.NewEntitiesResponse[T Entity](entities []T, page, size, total int)`
- `web.NewErrorResponse(err error)` / `web.NewErrorResponseWithCode(code int, err error)`

### `RestEntry.Skip` Flags

| Constant | Value | API Key Check | Access Token Check |
|---|---|---|---|
| `web.UNKNOWN` | `0` | Required | Required |
| `web.APIKEY` | `1` | Skipped | Required |
| `web.SKIP_TOKEN` | `2` | Required | Skipped |
| `web.TOKEN` | `3` | Skipped | Skipped |

`RestEntry.Role` is a bitmask checked against `TokenData.SubjectRole`. When `Role > 0`, requests where `Role&td.SubjectRole == 0` are rejected with `401 Unauthorized`.

## Authentication, Custom ACLs & OAuth 2.0

The server reads access tokens using `web.TokenFromRequest(c)` in this order:
1. `X-ACCESS-TOKEN` header
2. `Authorization: Bearer <token>` header
3. `token` query parameter (`?token=...`)

Token renewal behavior:
- First-party tokens (`ClientId == ""`) with `ExpiresIn > 0` are automatically re-issued with a new 30-minute expiration in the `X-ACCESS-TOKEN` response header.
- OAuth 2.0 tokens (`ClientId != ""`) are **not** renewed; clients use their refresh token.

For services with per-client API key ACLs, OAuth 2.0 scopes, versioned paths, or legacy AES-CTR keys:

```go
srv := web.NewWebServer().
	WithAPIVersion("2.0.0").
	WithSecrets(apiSecret, signingKey).
	WithPathPrefixStrip("/v1/").
	WithSkipPath("/", web.TOKEN).                  // Exact root "/" only — does NOT bypass auth on other paths
	WithSkipPath("/oauth/", web.TOKEN).            // Public OAuth endpoints
	WithSkipPath("/user/authorize", web.SKIP_TOKEN). // Requires X-API-KEY, skips token
	WithApiKeyValidator(func(appName, restPath, method string) error {
		// restPath has "/v1/" stripped to "/" (e.g. "/items/42")
		return aclCache.ValidateApiKeyPermissions(appName, restPath, method)
	}).
	WithOAuthValidator(func(td *model.TokenData, restPath, method string) error {
		// Invoked instead of X-API-KEY when a valid JWT carries a non-empty ClientId
		return aclCache.ValidateOAuthToken(td.ClientId, td.Scope, restPath, method)
	}).
	WithLegacyCTRFallback(true). // Opt-in only: decrypts legacy AES-CTR API keys if AES-GCM fails
	AddRESTEndpoints(endpoints...)
```

> **Note**: `WithLegacyCTRFallback` defaults to `false` (strict AES-GCM). `CreateApiKey` and `CreateCredentials` always encrypt with AES-GCM.

## Mounting Custom Handlers, AI Agents, Static Files & Reverse Proxy

```go
// Mount an http.Handler under /agent/support/*any behind cache & auth middleware
srv.AddAgentEndpoint("support", supportAgentHandler)

// Mount an http.Handler under /custom/*any behind cache & auth middleware
srv.AddHandler("/custom", customHandler)

// Serve static directories or a single file (not wrapped in REST auth middleware)
srv.AddStaticEndpoint("/doc", "./doc")
srv.AddStaticFile("/favicon.ico", "./assets/favicon.ico")

// Serve an SPA index.html for unmatched non-API, non-extension routes
srv.AddNFallbackPath("./dist/index.html")

// Load Go HTML templates (rendered via c.HTML in handlers)
srv.WithHtmlTemplates("examples/web_socket_server/templates/*.html")

// Register a reverse proxy route before calling Start
srv.WithReverseProxy("/proxy/*path", "https://api.example.com", map[string]string{
	"X-Forwarded-By": "yaaf-gateway",
})

// Attach custom global Gin middleware or access the underlying engine directly
srv.WithMiddleware(customLoggerMiddleware)
engine := srv.Engine()
_ = engine
```

## Testing REST Servers with `httptest`

Use `srv.Handler()` to test endpoints in-process without binding a network port:

```go
req := httptest.NewRequest(http.MethodGet, "/v1/items/42", nil)
req.Header.Set("X-API-KEY", apiKey)
req.Header.Set("Authorization", "Bearer "+userToken)

w := httptest.NewRecorder()
srv.Handler().ServeHTTP(w, req)
```

See [test/server_test.go](./test/server_test.go) and [test/examples_test.go](./test/examples_test.go) for complete test patterns.

## WebSocket Server

WebSocket endpoints implement `web.IWSEndpointConfig` (`Group()`, `Path()`, `WSEntries()`). Custom messages embed `web.WSMessageHeader` and implement `Payload() any`; register factories with `web.AddMessageFactory` so `JsonDecoder` decodes incoming frames into your concrete type.

By default, `CheckOrigin` accepts same-host browser requests (with non-empty scheme and host) and non-browser clients (no `Origin` header). Allow additional browser origins explicitly per server via `Server.WithAllowedWSOrigins`, per listener via `web.NewListenerWithAllowedOrigins`, or via the fallback `web.SetAllowedWSOrigins`. Use `web.WithWSClientID` / `web.WSClientIDFromContext` for context-supplied client IDs.

```go
package main

import (
	"time"

	"github.com/go-yaaf/yaaf-common-net/web"
	"github.com/go-yaaf/yaaf-common/logger"
)

const opUpdate = 1

type UpdateMessage struct {
	web.WSMessageHeader
	Text string `json:"text"`
}

func NewUpdateMessage() web.IWSMessage {
	return &UpdateMessage{WSMessageHeader: web.WSMessageHeader{OpCode: opUpdate}}
}

func (m *UpdateMessage) Payload() any { return m.Text }

type UpdatesWSEndpoint struct{}

func (ws *UpdatesWSEndpoint) Group() string { return "updates" }
func (ws *UpdatesWSEndpoint) Path() string  { return "/ws/v1/updates" }
func (ws *UpdatesWSEndpoint) WSEntries() []web.WSEntry {
	return []web.WSEntry{
		{
			OpCode:  opUpdate,
			Message: NewUpdateMessage,
			Handler: func(m web.IWSMessage, c web.IWSClient) error {
				logger.Info("Received from %s: %v", c.ID(), m.Payload())
				return c.Send(m)
			},
		},
	}
}

func main() {
	web.AddMessageFactory(opUpdate, NewUpdateMessage)
	web.SetAllowedWSOrigins("https://app.example.com")

	srv := web.NewWebServer().
		WithAPIVersion("1.0.0").
		AddWebSocketEndpoints(&UpdatesWSEndpoint{})

	go srv.Start(8080)

	registry := srv.WebSocketRegistry("updates")
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		registry.Broadcast([]byte(`{"type":"heartbeat"}`))
	}
}
```

## Networking Utilities

### Token & Crypto Utilities (`utils.TokenUtils`)

```go
tu, err := utils.NewTokenUtils(apiSecret, signingKey) // both must be >= 32 bytes; HKDF-SHA256 derived

// JWT tokens (HS256, optional OAuth ClientId and Scope)
token, err := tu.CreateToken(&model.TokenData{
	AccountId:   "acct-1",
	SubjectId:   "user@example.com",
	SubjectType: 1,
	SubjectRole: 4,
	Status:      1,
	ExpiresIn:   0, // epoch ms; 0 means no expiration claim
	ClientId:    "oauth-client-1",
	Scope:       "items:read",
})
td, err := tu.ParseToken(token)

// API keys and credentials (AES-GCM; opt-in legacy CTR decryption via WithLegacyCTRFallback(true))
apiKey, err := tu.CreateApiKey("my-app")
appName, err := tu.ParseApiKey(apiKey)

encCreds, err := tu.CreateCredentials(`{"project_id":"demo"}`)
rawCreds, err := tu.ParseCredentials(encCreds)
```

### IP Geolocation & DNS (`utils.IPUtils`)

The IP2Location API key must be supplied by the caller; lookup methods return an error if it is empty.

```go
ipu := utils.IPUtils(os.Getenv("IP2LOCATION_API_KEY"))

addr, err := ipu.FullAddressLookup("8.8.8.8")
addrs, err := ipu.LookupGeoAndAddress([]string{"8.8.8.8", "1.1.1.1"}) // uses bulk API with single-lookup fallback on bulk unauthorized
wkt, err := ipu.GeoLookupWKT("8.8.8.8")

host, err := ipu.DnsLookup("8.8.8.8")
isKnown := ipu.IsKnownDnsIP("8.8.8.8")
```

### Well-Known Port Lookup (`utils.PortUtils`)

```go
pu := utils.PortUtils()
name := pu.GetName(443)        // "HTTPS"
desc := pu.GetDescription(443) // description string
```

## `web.Server` Configuration Reference

| Method | Description |
|---|---|
| `WithAPIVersion(version string)` | Sets the `X-API-VERSION` response header (default `"1.0.0"`). |
| `WithAppName(appName string)` | Enforces expected app name decoded from `X-API-KEY` when no custom API key validator is set. |
| `WithSecrets(apiSecret, signingKey string)` | Sets instance-scoped HKDF-SHA256 derived AES and JWT HS256 keys (both ≥ 32 bytes; invalid secrets fail closed and error on `Start`). |
| `WithTokenUtils(tu *utils.TokenUtilsStruct)` | Attaches an explicit `TokenUtilsStruct` instance to this server. |
| `WithAllowedWSOrigins(origins ...string)` | Sets an instance-scoped WebSocket `Origin` allowlist for this server. |
| `WithLegacyCTRFallback(enabled bool)` | Enables opt-in fallback to legacy AES-CTR decryption when AES-GCM fails (default `false`). |
| `WithApiKeyValidator(fn ApiKeyValidatorFunc)` | Sets custom API key ACL validator `(appName, restPath, method) error`. |
| `WithOAuthValidator(fn OAuthTokenValidatorFunc)` | Sets custom OAuth validator `(td, restPath, method) error` for tokens with non-empty `ClientId`. |
| `WithSkipPath(pathPrefix string, skipFlag int)` | Skips auth by path prefix (exact root match only when prefix is `"/"` or `""`). |
| `WithPathPrefixStrip(prefix string)` | Strips a leading prefix (e.g. `"/v1/"`) before ACL and skip-prefix matching. |
| `WithAllowedOrigins(origins ...string)` | Sets explicit CORS allowed origins (defaults to `localhost:4200` and `localhost:3000`; never defaults to `*`). |
| `WithTimeouts(read, write, idle time.Duration)` | Configures HTTP server read/write/idle timeouts (default `IdleTimeout: 60s`, `ReadHeaderTimeout: 10s`, `MaxHeaderBytes: 1 MiB`). |
| `WithMaxBodyBytes(maxBytes int64)` | Caps request body size via `http.MaxBytesReader`. |
| `WithTrustedProxies(proxies []string)` | Configures trusted proxy CIDRs/IPs on Gin (defaults to `nil`). |
| `WithSecurityHeaders()` | Adds `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Referrer-Policy: no-referrer`. |
| `WithHeader(header, value string)` | Sets/overrides response headers in CORS middleware. |
| `WithMiddleware(middlewares ...gin.HandlerFunc)` | Registers additional global Gin middleware. |
| `WithHtmlTemplates(glob string)` | Loads Go HTML templates via `LoadHTMLGlob` on `Start`. |
| `WithReverseProxy(path, target string, headers map[string]string)` | Proxies matching requests to `target` with extra headers. |
| `AddRESTEndpoints(endpoints ...RestEndpoint)` | Registers REST endpoint groups with cache and auth middleware. |
| `AddAgentEndpoint(agentPath string, handler http.Handler)` | Mounts an `http.Handler` at `/agent/<agentPath>/*any` behind cache and auth middleware. |
| `AddHandler(basePath string, handler http.Handler)` | Mounts an `http.Handler` at `<basePath>/*any` behind cache and auth middleware. |
| `AddStaticEndpoint(path, folder string)` | Serves a directory of static files. |
| `AddStaticFile(path, relativePath string)` | Serves a single static file. |
| `AddNFallbackPath(fallbackPath string)` | Serves an SPA fallback file for unmatched non-API, non-extension paths. |
| `AddWebSocketEndpoints(endpoints ...IWSEndpointConfig)` | Registers unauthenticated WebSocket endpoints and creates per-group client registries. |
| `AddAuthenticatedWebSocketEndpoints(endpoints ...IWSEndpointConfig)` | Registers WebSocket endpoints guarded by API key and JWT validation (e.g. via `?token=`). |
| `WebSocketRegistry(name string)` | Returns the `IWSClientRegistry` for a WebSocket group. |
| `Engine()` / `Handler()` | Returns the underlying `*gin.Engine` or `http.Handler`. |
| `Start(port int)` / `Shutdown(ctx context.Context)` | Starts the HTTP server (default port `8080`) and gracefully shuts it down. |

## Examples

Runnable reference examples live under `examples/`:
- [REST Server Example](./examples/rest_server)
- [WebSocket Server Example](./examples/web_socket_server)

## License

This project is licensed under the [MIT License](./LICENSE).
