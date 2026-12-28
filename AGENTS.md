# AGENTS.md

Guidance for AI coding assistants (Claude Code, Gemini, Cursor, etc.) working in this
repository or consuming it from another service. Read this before making changes.

## What this library is

`yaaf-common-net` is a Go library providing networking utilities and a batteries-included
web server. It is the networking layer of the `go-yaaf` ecosystem and is consumed as a
dependency by other services — it is **a library, not an application** (the runnable code
under `examples/` is illustrative only).

Module path: `github.com/go-yaaf/yaaf-common-net` (Go `1.26.0`, toolchain `go1.26.12`).

Core capabilities:
- **REST server** built on `gin-gonic/gin` with a fluent builder API, auth/RBAC/OAuth 2.0
  middleware, custom ACL validators, CORS, reverse proxy, `http.Handler`/agent mounting,
  static/SPA fallback serving, HTML templates, and graceful `Shutdown`.
- **WebSocket server** with per-group client registries, broadcast, op-code message
  routing, and strict `Origin` allowlisting.
- **Utilities**: JWT token + API-key/credentials crypto, IP geolocation (IP2Location
  single + bulk with fallback), reverse DNS, and well-known port lookups.

## Package layout

| Path | Purpose |
|------|---------|
| `web/server.go` | REST + WebSocket server (`web.NewWebServer()`), auth/CORS/recovery middleware, static/proxy/agent mounting. |
| `web/base_endpoint.go` | `BaseEndPoint` (param/token helpers), `TokenFromRequest(c)`, skip constants (`UNKNOWN`, `APIKEY`, `SKIP_TOKEN`, `TOKEN`). |
| `web/base_def.go` | `RestEntry`, `RestEndpoint`, and `joinRoutePath` (prevents double slashes in route IDs). |
| `web/messages.go` | Generic JSON request/response envelopes (`ActionResponse`, `EntityResponse`, `EntitiesResponse`, `BaseRestResponse`). |
| `web/web_socket_*.go` | WebSocket listener, client, registry, message header/decoder types, `WithWSClientID`, and `SetAllowedWSOrigins`. |
| `utils/token_utils.go` | JWT create/parse (with OAuth `ClientId`/`Scope`), HKDF-SHA256 key derivation, AES-GCM API-key and credentials crypto, opt-in legacy AES-CTR fallback, per-instance `NewTokenUtils`. |
| `utils/ip-utils.go` | IP geolocation (`IPUtils(apiKey)`), bulk lookup with single-lookup fallback, reverse DNS, known DNS helpers. |
| `utils/port-utils.go` | Well-known port name/description lookup (`PortUtils()` singleton). |
| `model/` | Shared data types: `TokenData` (includes `ClientId`, `Scope`), `IPGeoAddress`, `IPGeoPoint`. |
| `test/` | `testify`-based tests (`server_test.go`, `examples_test.go`, `token_utils_test.go`, `general_test.go`). |
| `utils/ip_utils_test.go` | Unit tests for IP geolocation and bulk fallback behavior. |
| `examples/` | Standalone example servers (`rest_server`, `web_socket_server`) — reference only, not part of the public API surface. |

## Key dependencies (do not casually bump)

- `github.com/gin-gonic/gin` — HTTP framework.
- `github.com/go-yaaf/yaaf-common` — sibling library: `logger`, `entity` (e.g.
  `entity.Now()`, `entity.Timestamp`), `utils/collections`. Prefer these over
  reinventing helpers.
- `github.com/golang-jwt/jwt/v5` — currently `v5.4.0` in `go.mod`. Verify `exp` claim
  parsing/expiration behavior whenever upgrading.
- `github.com/gorilla/websocket`, `github.com/google/uuid`,
  `github.com/ip2location/ip2location-io-go`.

## Conventions in this codebase

- **Instance-scoped server middlewares**: `Server` middleware builders (`corsMiddleware`,
  `apiVersion`, `apiKeyValidator`, `tokenValidator`) are methods on `(s *Server)` so
  multiple `web.Server` instances operate independently (important for tests). `NewWebServer()`
  still assigns `serverInst` for backward compatibility, while `TokenUtils()` and
  `PortUtils()` remain `sync.Once` singletons.
- **Middleware registration order (critical in Gin)**:
  - Global non-auth middlewares (`corsMiddleware`, `gin.CustomRecovery(customRecovery)`,
    `apiVersion`) attach via `engine.Use(...)` inside `NewWebServer()`.
  - Route-group middlewares (`disableCache`, `s.apiKeyValidator()`, `s.tokenValidator()`)
    MUST be attached via `group.Use(...)` **before** calling `group.Handle(...)` /
    `group.Any(...)` (as done in `AddRESTEndpoints`, `AddAgentEndpoint`, `AddHandler`).
  - Do NOT register `group.OPTIONS("/", ...)` per endpoint group — Gin panics if two
    endpoints both resolve to `"/"` or `""`.
- **Route IDs**: `RestEntry.ID(base)` uses `joinRoutePath(base, b.Path)` so root groups
  (`"/"` or `""`) never produce double slashes (`//oauth/authorize`).
- **Fluent builders**: `Server` methods (`WithAppName`, `WithSecrets`, `WithTokenUtils`, `WithAPIVersion`,
  `WithLegacyCTRFallback`, `WithApiKeyValidator`, `WithOAuthValidator`, `WithTokenValidator`,
  `WithMaxSessionLifetime`, `WithSkipPath`,
  `WithPathPrefixStrip`, `WithAllowedOrigins`, `WithAllowedWSOrigins`, `WithTimeouts`, `WithMaxBodyBytes`,
  `WithTrustedProxies`, `WithSecurityHeaders`, `WithHeader`, `WithMiddleware`,
  `WithReverseProxy`, `WithHtmlTemplates`, `AddRESTEndpoints`, `AddAgentEndpoint`,
  `AddHandler`, `AddAuthenticatedWebSocketEndpoints`, …) return `*Server` for chaining.
- **Accessors & lifecycle**: `Engine() *gin.Engine`, `Handler() http.Handler`,
  `Start(port int) error`, and `Shutdown(ctx context.Context) error`.
- **Endpoints**: implement `web.RestEndpoint` (`Path()` + `RestEntries()`) and embed
  `web.BaseEndPoint` to inherit param parsing (`GetParamAsInt`, `GetParamAsEnum`,
  `GetParamAsTimestamp`, …) and `GetTokenData(c)`.
- **Auth model**:
  - `web.TokenFromRequest(c)` reads `X-ACCESS-TOKEN`, then `Authorization: Bearer <token>`,
    then `?token=`.
  - Skip bit-flags: `UNKNOWN = 0` (require both), `APIKEY = 1` (skip API key),
    `SKIP_TOKEN = 2` (skip token only), `TOKEN = 3` (skip both: `APIKEY | SKIP_TOKEN`).
  - `getEntrySkipFlag` ORs the matched entry's `Skip` flag with matching `skipList` (exact)
    and `skipPrefixes` (`WithSkipPath`) flags across both raw and stripped paths.
  - `WithPathPrefixStrip("/v1/")` strips the prefix before ACL validation and skip-prefix
    matching.
  - `WithApiKeyValidator(fn)` replaces the default `s.appName == appName` check when set.
  - `WithOAuthValidator(fn)` validates signed JWTs carrying a non-empty `ClientId` instead
    of requiring `X-API-KEY`.
  - `RestEntry.Role` is a bitmask matched against `TokenData.SubjectRole`.
  - First-party tokens (`ClientId == ""`) with `ExpiresIn > 0` are re-issued with a fresh
    30-min expiry in `X-ACCESS-TOKEN`, capped at `IssuedAt + WithMaxSessionLifetime` (default
    24h); OAuth tokens (`ClientId != ""`) are **not** renewed.
  - `WithTokenValidator(fn)` runs on every authenticated request (status/revocation checks).
  - Skip matching: paths with `.`/`..` segments never skip; prefixes without a trailing slash
    match only at a segment boundary; `skipList` is keyed by `"method path"`.
  - Reverse-proxy routes are authenticated (use `WithSkipPath` for public upstreams) and strip
    `Authorization`, `X-API-KEY`, `X-ACCESS-TOKEN`, `Cookie`, and `?token=` before forwarding.
  - Defaults: `ReadTimeout` 60s, request body cap 10 MiB (`WithMaxBodyBytes(0)` disables), no
    trusted proxies until `WithTrustedProxies`.
- **WebSocket endpoints**: implement `web.IWSEndpointConfig` (`Group()`, `Path()`,
  `WSEntries()`); embed `web.WSMessageHeader` in message structs; `NewListener` keys
  handlers by `OpCode` and auto-registers factories with `web.AddMessageFactory`; reply
  with `c.Send(m)` / `c.SendRaw(...)`. All writes are serialized through each client's
  `writePump`, and `Shutdown(ctx)` stops registries and closes clients cleanly.
- Region-style `// region ... // endregion` comment blocks group related code — keep them.
- Doc comments start with the identifier name (standard Go style). Match the surrounding
  comment density and naming when editing.

## Using `yaaf-common-net` in a consuming service

```go
srv := web.NewWebServer().
	WithAPIVersion(version).
	WithSecrets(apiSecret, jwtSecret). // both >= 32 bytes
	WithPathPrefixStrip("/v1/").
	WithSkipPath("/", web.TOKEN).
	WithSkipPath("/oauth/", web.TOKEN).
	WithSkipPath("/user/authorize", web.SKIP_TOKEN).
	WithAllowedOrigins("https://app.example.com").
	WithApiKeyValidator(aclCache.ValidateApiKeyPermissions).
	WithOAuthValidator(func(td *model.TokenData, restPath, method string) error {
		return aclCache.ValidateOAuthToken(td.ClientId, td.Scope, restPath, method)
	}).
	AddRESTEndpoints(endpoints...).
	AddAgentEndpoint("support", agentHandler).
	AddStaticEndpoint("/doc", "./doc")

// In tests, call srv.Handler().ServeHTTP(httptest.NewRecorder(), req).
```

## Build / test / verify

```bash
gofmt -l .             # must print nothing; format before committing
go build ./...         # compile library, tests, and examples
go vet ./...           # static checks across the whole repo
go test -race -count=1 ./... # run all tests with race detector (both ./test and ./utils)
```

Always run `go build ./...`, `go vet ./...`, and `go test -count=1 ./...` after changes.
There is a GitHub Actions workflow (`.github/workflows/build.yml`) — keep it green.

## Security-sensitive areas — handle with care

This library is on the auth/crypto path. When touching these files, prefer secure-by-default
behavior and never reintroduce hardcoded credentials:

- **`utils/token_utils.go`** — JWT signing key and AES key are **empty by default** and
  MUST be supplied via `utils.NewTokenUtils(apiSecret, signingKey)`, `Server.WithSecrets(...)`,
  or `TokenUtils().WithSecrets(apiSecret, signingKey)` (both ≥ 32 bytes; returns an error
  instead of panicking). Keys are derived with HKDF-SHA256 using domain separation. Unconfigured
  instances **fail closed** by returning `ErrSecretsNotConfigured`. Do not add fallback/default
  secrets. JWT parsing pins the algorithm to HS256; `encrypt` always uses authenticated
  **AES-GCM**. Legacy unauthenticated AES-CTR decryption is strictly opt-in via
  `WithLegacyCTRFallback(true)` and defaults to `false`; when enabled the server rejects API
  keys unless `WithAppName` or `WithApiKeyValidator` is set. Credentials are encrypted with
  purpose-bound GCM additional data so they cannot be used as API keys.
- **`utils/ip-utils.go`** — the IP2Location API key must be passed by the caller
  (`IPUtils(apiKey)`); lookups return an error when it is empty. Do **not** hardcode a key.
- **`web/web_socket_listener.go`** — WebSocket `CheckOrigin` allows same-host (with non-empty
  scheme and host) and no-Origin (non-browser) clients only; additional origins must be
  allowlisted via `Server.WithAllowedWSOrigins(...)`, `NewListenerWithAllowedOrigins(...)`, or
  the package-level fallback `web.SetAllowedWSOrigins(...)`. Use `web.WithWSClientID` /
  `web.WSClientIDFromContext` for context-supplied client IDs. Do not revert to "allow all
  origins". Keep `EnableCompression: false` (gorilla's read limit counts compressed bytes), and
  keep the per-client handler semaphore in `web_socket_client.go`.
- **`web/server.go`** —
  - CORS never defaults `Access-Control-Allow-Origin` to `*` (credential/token headers are
    exposed). Allowed origins are reflected explicitly via `WithAllowedOrigins` (defaulting
    to `localhost:4200` and `localhost:3000` when empty) or set via `WithHeader`.
  - `WithSkipPath("/", ...)` / `WithSkipPath("", ...)` matches **only** exact `"/"` / `""`
    via `matchSkipPrefix`; never regress to `strings.HasPrefix(path, "/")`.
  - `customRecovery` must not echo panic details to the response.
- **`web/base_endpoint.go`** — `ResolveRemoteIp` delegates to `c.ClientIP()`, which honors
  `WithTrustedProxies` and ignores spoofed `X-Forwarded-For` headers when no proxies are trusted.

If you change auth, crypto, CORS, or origin handling, call it out explicitly in your
summary so a human can review it.

## Things to avoid

- Introducing new global mutable state beyond the existing singleton pattern (and keep
  tests resetting global `TokenUtils` flags like `WithLegacyCTRFallback(false)` via `defer`).
- Adding hardcoded secrets, API keys, or credentials anywhere (including tests/examples —
  use obvious placeholders like `"put your secret string..."`).
- Calling `group.Use(...)` after `group.Handle(...)` in Gin.
- Treating `examples/` as part of the public API surface.
