package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-yaaf/yaaf-common/entity"
	"github.com/go-yaaf/yaaf-common/logger"

	. "github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
)

var whiteList = []string{
	"/com.chrome.devtools.json",
	"/favicon.ico",
}

var sensitiveQueryParams = map[string]struct{}{
	"token":        {},
	"access_token": {},
	"api_key":      {},
	"apikey":       {},
	"secret":       {},
}

// region REST server structure and factory method ---------------------------------------------------------------------
var serverInst *Server = nil

// ApiKeyValidatorFunc validates an API key's application name against the normalized request path and HTTP method.
type ApiKeyValidatorFunc func(appName, restPath, method string) error

// OAuthTokenValidatorFunc validates an OAuth access token (non-empty ClientId) against the normalized request path and HTTP method.
type OAuthTokenValidatorFunc func(td *TokenData, restPath, method string) error

// TokenValidatorFunc validates parsed access token data (e.g. subject status or revocation) on every authenticated request.
type TokenValidatorFunc func(td *TokenData) error

const (
	defaultReadTimeout        = 60 * time.Second
	defaultMaxBodyBytes       = 10 << 20 // 10 MiB
	defaultMaxSessionLifetime = 24 * time.Hour
	tokenRenewalWindow        = 30 * time.Minute
)

// proxyCredentialHeaders are client credentials stripped before forwarding to reverse proxy targets.
var proxyCredentialHeaders = []string{"Authorization", "X-API-KEY", "X-ACCESS-TOKEN", "Cookie"}

type reverseProxyConfig struct {
	path    string
	target  string
	headers map[string]string
}

// Server is the main web server structure.
type Server struct {
	mu                 sync.RWMutex
	engine             *gin.Engine
	httpSrv            *http.Server
	version            string
	appName            string
	templatesPath      string
	trustedProxies     []string
	readTimeout        time.Duration
	writeTimeout       time.Duration
	idleTimeout        time.Duration
	maxBodyBytes       int64
	maxSessionLifetime time.Duration
	entries            map[string]RestEntry         // Map of lowercased "METHOD /full/path" -> RestEntry
	apiPrefixes        []string                     // Non-root registered API base prefixes for SPA fallback
	registries         map[string]IWSClientRegistry // Map of WebSocket group name -> client registry
	skipList           map[string]int               // Exact lowercased "METHOD /path" skip validation flags
	skipPrefixes       map[string]int               // Path prefix skip validation flags
	pathPrefixStrip    string                       // Optional leading prefix stripped before ACL/skip-prefix matching
	allowedOrigins     []string                     // Explicit CORS allowed origins (defaults to localhost dev origins when empty)
	headers            map[string]string            // Custom headers
	apiKeyValidatorFn  ApiKeyValidatorFunc          // Optional custom API key ACL validator
	oauthValidatorFn   OAuthTokenValidatorFunc      // Optional custom OAuth token validator
	tokenValidatorFn   TokenValidatorFunc           // Optional custom access token validator
	proxies            []reverseProxyConfig         // Configured reverse proxies
}

// NewWebServer creates a new Server with CORS, redacted access logging, panic recovery, and API version headers.
func NewWebServer() *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	// Trust no proxies until WithTrustedProxies is called, so ClientIP() is not spoofable via Handler().
	_ = engine.SetTrustedProxies(nil)

	server := &Server{
		engine:             engine,
		version:            "1.0.0",
		readTimeout:        defaultReadTimeout,
		idleTimeout:        60 * time.Second,
		maxBodyBytes:       defaultMaxBodyBytes,
		maxSessionLifetime: defaultMaxSessionLifetime,
		entries:            make(map[string]RestEntry),
		registries:         make(map[string]IWSClientRegistry),
		skipList:           make(map[string]int),
		skipPrefixes:       make(map[string]int),
		headers:            make(map[string]string),
	}

	engine.Use(
		accessLogMiddleware(),
		gin.CustomRecovery(customRecovery),
		server.corsMiddleware(),
		server.apiVersion(),
		server.maxBodyLimiter(),
	)

	serverInst = server
	return serverInst
}

// WithAppName sets the application name to check after parsing the API Key.
func (s *Server) WithAppName(appName string) *Server {
	s.appName = appName
	return s
}

// WithAPIVersion sets the API version injected into the X-API-VERSION response header.
func (s *Server) WithAPIVersion(version string) *Server {
	s.version = version
	return s
}

// WithSecrets sets the token encryption and JWT signing secrets (both >= 32 characters).
func (s *Server) WithSecrets(apiSecret, signingKey string) *Server {
	utils.TokenUtils().WithSecrets(apiSecret, signingKey)
	return s
}

// WithLegacyCTRFallback enables or disables opt-in fallback to legacy AES-CTR API key decryption.
func (s *Server) WithLegacyCTRFallback(enabled bool) *Server {
	utils.TokenUtils().WithLegacyCTRFallback(enabled)
	return s
}

// WithApiKeyValidator sets a custom API key validator callback for ACL enforcement.
func (s *Server) WithApiKeyValidator(fn ApiKeyValidatorFunc) *Server {
	s.apiKeyValidatorFn = fn
	return s
}

// WithOAuthValidator sets a custom OAuth access token validator callback.
func (s *Server) WithOAuthValidator(fn OAuthTokenValidatorFunc) *Server {
	s.oauthValidatorFn = fn
	return s
}

// WithTokenValidator sets a custom access token validator (e.g. reject disabled subjects or revoked tokens).
func (s *Server) WithTokenValidator(fn TokenValidatorFunc) *Server {
	s.tokenValidatorFn = fn
	return s
}

// WithMaxSessionLifetime caps how long first-party tokens keep being renewed after first issue
// (default 24h). Zero disables the cap.
func (s *Server) WithMaxSessionLifetime(d time.Duration) *Server {
	s.maxSessionLifetime = d
	return s
}

// WithSkipPath registers a path prefix with skip validation flags (APIKEY, SKIP_TOKEN, TOKEN).
// A prefix of "/" or "" matches only the exact root path to prevent bypassing auth globally.
// A prefix without a trailing slash matches only at a path segment boundary ("/oauth" matches "/oauth/x", not "/oauthx").
func (s *Server) WithSkipPath(pathPrefix string, skipFlag int) *Server {
	s.skipPrefixes[strings.ToLower(pathPrefix)] = skipFlag
	return s
}

// WithPathPrefixStrip sets an optional leading path prefix (e.g. "/v1/") stripped before
// ACL validation and skip-prefix matching.
func (s *Server) WithPathPrefixStrip(prefix string) *Server {
	s.pathPrefixStrip = strings.ToLower(prefix)
	return s
}

// WithAllowedOrigins sets explicit CORS allowed origins.
// When empty, only localhost development origins (4200, 3000) are reflected.
func (s *Server) WithAllowedOrigins(origins ...string) *Server {
	s.allowedOrigins = append([]string(nil), origins...)
	return s
}

// WithTimeouts configures HTTP server ReadTimeout (default 60s), WriteTimeout, and IdleTimeout.
// A zero WriteTimeout disables the write deadline (recommended when serving SSE/WebSockets).
func (s *Server) WithTimeouts(readTimeout, writeTimeout, idleTimeout time.Duration) *Server {
	s.readTimeout = readTimeout
	s.writeTimeout = writeTimeout
	if idleTimeout > 0 {
		s.idleTimeout = idleTimeout
	}
	return s
}

// WithMaxBodyBytes caps request body size via http.MaxBytesReader (default 10 MiB). Zero or negative disables the cap.
func (s *Server) WithMaxBodyBytes(maxBytes int64) *Server {
	s.maxBodyBytes = maxBytes
	return s
}

// WithTrustedProxies configures trusted proxy CIDRs/IPs on the Gin engine.
// Invalid entries are reported as an error by Start.
func (s *Server) WithTrustedProxies(proxies []string) *Server {
	s.trustedProxies = append([]string(nil), proxies...)
	_ = s.engine.SetTrustedProxies(s.trustedProxies)
	return s
}

// WithSecurityHeaders registers common defensive HTTP response headers.
func (s *Server) WithSecurityHeaders() *Server {
	s.engine.Use(func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	})
	return s
}

// WithMiddleware registers additional global Gin middleware on the server engine.
func (s *Server) WithMiddleware(middlewares ...gin.HandlerFunc) *Server {
	s.engine.Use(middlewares...)
	return s
}

// Engine returns the underlying *gin.Engine.
func (s *Server) Engine() *gin.Engine {
	return s.engine
}

// Handler returns the underlying http.Handler.
func (s *Server) Handler() http.Handler {
	return s.engine
}

// WithHeader overrides HTTP headers for CORS manipulation.
func (s *Server) WithHeader(header, value string) *Server {
	s.headers[header] = value
	return s
}

// WithHtmlTemplates sets the global HTML templates glob pattern loaded in Start.
func (s *Server) WithHtmlTemplates(pattern string) *Server {
	s.templatesPath = pattern
	return s
}

// WithReverseProxy registers a reverse proxy route mounted when Start is called.
func (s *Server) WithReverseProxy(proxyPath string, target string, headers map[string]string) *Server {
	hdrCopy := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrCopy[k] = v
	}
	s.proxies = append(s.proxies, reverseProxyConfig{
		path:    proxyPath,
		target:  target,
		headers: hdrCopy,
	})
	return s
}

func (s *Server) recordAPIPrefix(base string) {
	cleaned := strings.TrimRight(base, "/")
	if cleaned == "" {
		return
	}
	for _, existing := range s.apiPrefixes {
		if existing == cleaned {
			return
		}
	}
	s.apiPrefixes = append(s.apiPrefixes, cleaned)
}

// normalizeRestPath lowercases rawPath and strips the configured path prefix if present.
func (s *Server) normalizeRestPath(rawPath string) string {
	restPath := strings.ToLower(rawPath)
	if len(s.pathPrefixStrip) > 0 && strings.HasPrefix(restPath, s.pathPrefixStrip) {
		restPath = strings.Replace(restPath, s.pathPrefixStrip, "/", 1)
	}
	return restPath
}

// matchSkipPrefix reports whether candidate matches prefix.
// A prefix of "/" or "" matches only the exact root path ("/" or "") so auth is never bypassed globally.
// A prefix without a trailing slash matches only the exact path or at a "/" segment boundary.
func matchSkipPrefix(candidate, prefix string) bool {
	if prefix == "/" || prefix == "" {
		return candidate == "/" || candidate == ""
	}
	if !strings.HasPrefix(candidate, prefix) {
		return false
	}
	return strings.HasSuffix(prefix, "/") || len(candidate) == len(prefix) || candidate[len(prefix)] == '/'
}

// hasDotSegment reports whether p contains "." or ".." segments, which a wrapped handler
// (e.g. http.FileServer) may resolve to a path outside the matched skip prefix.
func hasDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// lookupEntry resolves a RestEntry in O(1) using Gin's matched fullPath when available,
// falling back to linear exact/template scan when fullPath is empty.
func (s *Server) lookupEntry(method, fullPath, rawPath string) (RestEntry, bool) {
	if fullPath != "" {
		key := strings.ToLower(method + " " + fullPath)
		if entry, ok := s.entries[key]; ok {
			return entry, true
		}
	}

	lowerPath := strings.ToLower(rawPath)

	// First pass: static paths
	for k, v := range s.entries {
		if v.Method != method {
			continue
		}
		parts := strings.Fields(k)
		if len(parts) < 2 || strings.Contains(parts[1], ":") {
			continue
		}
		if s.matchExactPath(parts[1], lowerPath) {
			return v, true
		}
	}

	// Second pass: parameterized paths
	for k, v := range s.entries {
		if v.Method != method {
			continue
		}
		parts := strings.Fields(k)
		if len(parts) < 2 || !strings.Contains(parts[1], ":") {
			continue
		}
		if s.matchTemplatePath(parts[1], lowerPath) {
			return v, true
		}
	}

	return RestEntry{}, false
}

// getEntrySkipFlag returns the matched entry's Skip flag OR'd with skipList and skipPrefixes matches.
// Paths containing dot segments never skip validation.
func (s *Server) getEntrySkipFlag(method, fullPath, rawPath string) int {
	if hasDotSegment(rawPath) {
		return 0
	}

	lowerPath := strings.ToLower(rawPath)
	normalizedPath := s.normalizeRestPath(rawPath)
	lowerMethod := strings.ToLower(method)
	flag := 0

	if entry, ok := s.lookupEntry(method, fullPath, rawPath); ok {
		flag |= entry.Skip
	}

	if f, ok := s.skipList[lowerMethod+" "+lowerPath]; ok {
		flag |= f
	}
	if f, ok := s.skipList[lowerMethod+" "+normalizedPath]; ok {
		flag |= f
	}

	for prefix, f := range s.skipPrefixes {
		if matchSkipPrefix(lowerPath, prefix) || matchSkipPrefix(normalizedPath, prefix) {
			flag |= f
		}
	}

	return flag
}

// getEntryRoleFlag returns the Role bitmask for the matched route entry.
func (s *Server) getEntryRoleFlag(method, fullPath, rawPath string) int {
	if entry, ok := s.lookupEntry(method, fullPath, rawPath); ok {
		return entry.Role
	}
	return 0
}

// matchWhiteList performs exact path matching so suffixes like /v1/users/favicon.ico cannot bypass auth.
func (s *Server) matchWhiteList(reqPath string) bool {
	for _, pt := range whiteList {
		if strings.EqualFold(reqPath, pt) {
			return true
		}
	}
	return false
}

func (s *Server) matchExactPath(entryPath, actual string) bool {
	return entryPath == actual
}

func (s *Server) matchTemplatePath(template, actual string) bool {
	templates := strings.Split(template, "/")
	segments := strings.Split(actual, "/")
	if len(templates) != len(segments) {
		return false
	}
	for i := 0; i < len(templates); i++ {
		if templates[i] == segments[i] || strings.HasPrefix(templates[i], ":") {
			continue
		}
		return false
	}
	return true
}

// Start configures proxies/templates and starts listening on port until Shutdown is called.
func (s *Server) Start(port int) error {
	if err := s.engine.SetTrustedProxies(s.trustedProxies); err != nil {
		return fmt.Errorf("invalid trusted proxies: %w", err)
	}

	for _, p := range s.proxies {
		handler, err := reverseProxy(p.target, p.headers)
		if err != nil {
			return err
		}
		// Proxied routes are authenticated like any API route; use WithSkipPath to expose public upstreams.
		s.engine.Any(p.path, disableCache(), s.apiKeyValidator(), s.tokenValidator(), handler)
	}

	if len(s.templatesPath) > 0 {
		s.engine.LoadHTMLGlob(s.templatesPath)
	}

	if port == 0 {
		port = 8080
	}

	httpSrv := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           s.engine,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       s.readTimeout,
		WriteTimeout:      s.writeTimeout,
		IdleTimeout:       s.idleTimeout,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}

	s.mu.Lock()
	s.httpSrv = httpSrv
	s.mu.Unlock()

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown gracefully stops all WebSocket registries and the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.RLock()
	httpSrv := s.httpSrv
	regs := make([]IWSClientRegistry, 0, len(s.registries))
	for _, r := range s.registries {
		regs = append(regs, r)
	}
	s.mu.RUnlock()

	for _, r := range regs {
		if stopper, ok := r.(interface{ Stop() }); ok {
			stopper.Stop()
		}
	}

	if httpSrv == nil {
		return nil
	}
	return httpSrv.Shutdown(ctx)
}

// WebSocketRegistry returns the provided group's client registry.
func (s *Server) WebSocketRegistry(name string) IWSClientRegistry {
	s.mu.RLock()
	reg := s.registries[name]
	s.mu.RUnlock()
	return reg
}

// endregion

// region REST server fluent API configuration -------------------------------------------------------------------------

// AddRESTEndpoints registers REST endpoints with cache and auth middleware attached before routes.
func (s *Server) AddRESTEndpoints(endpoints ...RestEndpoint) *Server {
	for _, ep := range endpoints {
		var group *gin.RouterGroup
		if len(ep.Path()) > 0 {
			group = s.engine.Group(ep.Path())
		} else {
			group = s.engine.Group("/")
		}

		s.recordAPIPrefix(group.BasePath())

		// Apply middlewares BEFORE registering routes so Gin includes them in every route's handler chain.
		group.Use(
			disableCache(),
			s.apiKeyValidator(),
			s.tokenValidator(),
		)

		for _, entry := range ep.RestEntries() {
			group.Handle(entry.Method, entry.Path, entry.Handler)
			s.entries[strings.ToLower(entry.ID(group.BasePath()))] = entry
		}
	}
	return s
}

// AddAgentEndpoint mounts an http.Handler under /agent/<agentPath>/*any with cache and auth middleware.
func (s *Server) AddAgentEndpoint(agentPath string, handler http.Handler) *Server {
	group := s.engine.Group("/agent")
	s.recordAPIPrefix(group.BasePath())
	group.Use(
		disableCache(),
		s.apiKeyValidator(),
		s.tokenValidator(),
	)
	group.Any(path.Join("/", agentPath, "*any"), gin.WrapH(handler))
	return s
}

// AddHandler mounts an http.Handler under <basePath>/*any with cache and auth middleware.
func (s *Server) AddHandler(basePath string, handler http.Handler) *Server {
	group := s.engine.Group(basePath)
	s.recordAPIPrefix(group.BasePath())
	group.Use(
		disableCache(),
		s.apiKeyValidator(),
		s.tokenValidator(),
	)
	group.Any("/*any", gin.WrapH(handler))
	return s
}

// CorsOptions handles CORS options.
func CorsOptions(c *gin.Context) {
	c.Writer.Header().Set("Access-Control-Allow-Methods", "GET,DELETE,POST,PUT,PATCH")
	c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	c.Next()
}

// AddStaticEndpoint serves static files from folder under staticPath.
func (s *Server) AddStaticEndpoint(staticPath, folder string) *Server {
	s.engine.Static(staticPath, folder)
	return s
}

// AddNFallbackPath serves fallbackPath (e.g. SPA index.html) for unmatched non-API, non-extension GET/HEAD routes.
func (s *Server) AddNFallbackPath(fallbackPath string) *Server {
	s.engine.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path

		for _, prefix := range s.apiPrefixes {
			if p == prefix || strings.HasPrefix(p, prefix+"/") {
				c.Status(http.StatusNotFound)
				return
			}
		}

		if ext := path.Ext(p); ext != "" {
			c.Status(http.StatusNotFound)
			return
		}

		c.File(fallbackPath)
	})
	return s
}

// AddStaticFile registers a single route to serve a single file from the local filesystem.
func (s *Server) AddStaticFile(staticPath, relativePath string) *Server {
	s.engine.StaticFile(staticPath, relativePath)
	return s
}

func (s *Server) registerWSEndpoint(ep IWSEndpointConfig, authenticated bool) {
	s.mu.Lock()
	registry, ok := s.registries[ep.Group()]
	if !ok {
		registry = NewClientRegistry(ep.Group())
		s.registries[ep.Group()] = registry
		go registry.Start()
	}
	s.mu.Unlock()

	listener := NewListener(registry, ep)
	handler := func(c *gin.Context) {
		listener.ListenForWSConnections(c.Writer, c.Request)
	}

	if authenticated {
		s.engine.GET(ep.Path(), s.apiKeyValidator(), s.tokenValidator(), handler)
		return
	}

	s.skipList["get "+strings.ToLower(ep.Path())] = TOKEN
	s.engine.GET(ep.Path(), handler)
}

// AddWebSocketEndpoints registers unauthenticated WebSocket listener routes (backward compatible).
func (s *Server) AddWebSocketEndpoints(endpoints ...IWSEndpointConfig) *Server {
	for _, ep := range endpoints {
		s.registerWSEndpoint(ep, false)
	}
	return s
}

// AddAuthenticatedWebSocketEndpoints registers WebSocket listener routes guarded by API key and JWT validation.
func (s *Server) AddAuthenticatedWebSocketEndpoints(endpoints ...IWSEndpointConfig) *Server {
	for _, ep := range endpoints {
		s.registerWSEndpoint(ep, true)
	}
	return s
}

// endregion

// region Server Middlewares -------------------------------------------------------------------------------------------

// redactSensitiveQuery masks sensitive query parameters (e.g. token, api_key) before logging.
func redactSensitiveQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "[redacted]"
	}
	changed := false
	for key := range values {
		if _, sensitive := sensitiveQueryParams[strings.ToLower(key)]; sensitive {
			values.Set(key, "REDACTED")
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	return values.Encode()
}

func accessLogMiddleware() gin.HandlerFunc {
	return gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		reqPath := param.Request.URL.Path
		if q := redactSensitiveQuery(param.Request.URL.RawQuery); q != "" {
			reqPath = reqPath + "?" + q
		}
		return fmt.Sprintf("[GIN] %s | %3d | %13v | %15s | %-7s %q\n",
			param.TimeStamp.Format("2006/01/02 - 15:04:05"),
			param.StatusCode,
			param.Latency,
			param.ClientIP,
			param.Method,
			reqPath,
		)
	})
}

func writeAuthError(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, NewErrorResponseWithCode(status, errors.New(msg)))
}

// apiKeyValidator validates X-API-KEY (or OAuth access token when configured).
func (s *Server) apiKeyValidator() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}

		if s.matchWhiteList(c.Request.URL.Path) {
			c.Next()
			return
		}

		flag := s.getEntrySkipFlag(c.Request.Method, c.FullPath(), c.Request.URL.Path)
		if flag&APIKEY == APIKEY {
			c.Next()
			return
		}

		restPath := s.normalizeRestPath(c.Request.URL.Path)

		// Legacy AES-CTR decryption never fails, so without an app name/ACL check any hex string would pass.
		if s.apiKeyValidatorFn == nil && len(s.appName) == 0 && utils.TokenUtils().LegacyCTRFallbackEnabled() {
			logger.Warn("legacy CTR API key fallback requires WithAppName or WithApiKeyValidator; rejecting request")
			writeAuthError(c, http.StatusForbidden, "invalid API key")
			return
		}

		// OAuth access token path: when an OAuth validator is configured and a valid JWT
		// carries a non-empty ClientId, enforce it instead of requiring X-API-KEY.
		if s.oauthValidatorFn != nil {
			if token := TokenFromRequest(c); len(token) > 0 {
				if td, err := utils.TokenUtils().ParseToken(token); err == nil && len(td.ClientId) > 0 {
					c.Set(tokenContextKey, td)
					if err := s.oauthValidatorFn(td, restPath, c.Request.Method); err != nil {
						writeAuthError(c, http.StatusForbidden, "OAuth token unauthorized for this resource")
					} else {
						c.Next()
					}
					return
				}
			}
		}

		apiKey := c.GetHeader("X-API-KEY")
		appName, err := utils.TokenUtils().ParseApiKey(apiKey)
		if err != nil {
			writeAuthError(c, http.StatusForbidden, "invalid API key")
			return
		}

		if s.apiKeyValidatorFn != nil {
			if err := s.apiKeyValidatorFn(appName, restPath, c.Request.Method); err != nil {
				writeAuthError(c, http.StatusForbidden, "API key unauthorized for this resource")
				return
			}
		} else if len(s.appName) > 0 && s.appName != appName {
			writeAuthError(c, http.StatusForbidden, "invalid API key")
			return
		}

		c.Next()
	}
}

// tokenValidator verifies the access token, enforces Role bitmasks, and renews expiring first-party tokens.
func (s *Server) tokenValidator() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}

		if s.matchWhiteList(c.Request.URL.Path) {
			c.Next()
			return
		}

		flag := s.getEntrySkipFlag(c.Request.Method, c.FullPath(), c.Request.URL.Path)
		if flag&SKIP_TOKEN == SKIP_TOKEN {
			c.Next()
			return
		}

		var td *TokenData
		if cached, exists := c.Get(tokenContextKey); exists {
			if parsed, ok := cached.(*TokenData); ok {
				td = parsed
			}
		}
		if td == nil {
			td = getTokenData(c)
			if td == nil {
				return
			}
			c.Set(tokenContextKey, td)
		}

		if s.tokenValidatorFn != nil {
			if err := s.tokenValidatorFn(td); err != nil {
				writeAuthError(c, http.StatusUnauthorized, "invalid auth token")
				return
			}
		}

		roles := s.getEntryRoleFlag(c.Request.Method, c.FullPath(), c.Request.URL.Path)
		if roles > 0 && roles&td.SubjectRole == 0 {
			writeAuthError(c, http.StatusUnauthorized, "user role not authorized")
			return
		}

		// OAuth tokens and non-expiring tokens are not renewed.
		if len(td.ClientId) > 0 || td.ExpiresIn <= 0 {
			c.Next()
			return
		}

		// Sliding renewal, capped at IssuedAt + maxSessionLifetime so a stolen token cannot live forever.
		now := int64(entity.Now())
		renewed := *td
		if renewed.IssuedAt == 0 {
			renewed.IssuedAt = now // legacy token without issue time: start the session clock now
		}
		renewed.ExpiresIn = now + tokenRenewalWindow.Milliseconds()
		if s.maxSessionLifetime > 0 {
			renewed.ExpiresIn = min(renewed.ExpiresIn, renewed.IssuedAt+s.maxSessionLifetime.Milliseconds())
		}
		if renewed.ExpiresIn <= td.ExpiresIn {
			c.Next()
			return
		}
		token, err := utils.TokenUtils().CreateToken(&renewed)
		if err != nil {
			writeAuthError(c, http.StatusInternalServerError, "error renewing auth token")
			return
		}
		c.Header("X-ACCESS-TOKEN", token)
		c.Next()
	}
}

func getTokenData(c *gin.Context) *TokenData {
	token := TokenFromRequest(c)
	if len(token) == 0 {
		writeAuthError(c, http.StatusUnauthorized, "missing auth token")
		return nil
	}
	td, err := utils.TokenUtils().ParseToken(token)
	if err != nil {
		writeAuthError(c, http.StatusUnauthorized, "invalid auth token")
		return nil
	}
	return td
}

func (s *Server) maxBodyLimiter() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.maxBodyBytes > 0 && c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, s.maxBodyBytes)
		}
		c.Next()
	}
}

func disableCache() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache, no-store")
	}
}

// customRecovery logs recovered panics server-side without exposing internal details to clients.
func customRecovery(c *gin.Context, recovered any) {
	logger.Error("recovered from panic while handling %s %s: %v", c.Request.Method, c.Request.URL.Path, recovered)
	c.AbortWithStatusJSON(http.StatusInternalServerError, NewErrorResponseWithCode(http.StatusInternalServerError, errors.New("internal server error")))
}

// corsMiddleware reflects explicitly allowed origins (never defaulting to "*").
func (s *Server) corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		reflected := false
		if len(s.allowedOrigins) > 0 {
			for _, allowed := range s.allowedOrigins {
				if allowed == "*" {
					c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
					break
				}
				if origin != "" && origin == allowed {
					c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
					c.Writer.Header().Set("Vary", "Origin")
					reflected = true
					break
				}
			}
		} else if origin == "http://localhost:4200" || origin == "http://localhost:3000" {
			c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
			c.Writer.Header().Set("Vary", "Origin")
			reflected = true
		}

		if reflected {
			if _, ok := s.headers["Access-Control-Allow-Credentials"]; !ok {
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			}
		}

		for k, v := range s.headers {
			c.Writer.Header().Set(k, v)
		}

		defaultHeaders := map[string]string{
			"Access-Control-Allow-Methods":  "GET,POST,PUT,PATCH,DELETE,OPTIONS,HEAD",
			"Access-Control-Allow-Headers":  "Origin, Content-Type, Accept, Cache-Control, Authorization, X-API-KEY, X-ACCESS-TOKEN, X-TIMEZONE, X-TIMEZONE-OFFSET, X-Requested-With",
			"Access-Control-Expose-Headers": "X-API-KEY, X-ACCESS-TOKEN, X-TIMEZONE, X-TIMEZONE-OFFSET, Content-Disposition, Content-Filename",
			"Access-Control-Max-Age":        "86400",
		}

		for k, v := range defaultHeaders {
			if _, ok := s.headers[k]; !ok {
				c.Writer.Header().Set(k, v)
			}
		}

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func (s *Server) apiVersion() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-API-VERSION", s.version)
	}
}

func reverseProxy(target string, headers map[string]string) (gin.HandlerFunc, error) {
	remote, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("invalid reverse proxy target %q: %w", target, err)
	}
	if remote.Scheme == "" || remote.Host == "" {
		return nil, fmt.Errorf("invalid reverse proxy target %q: missing scheme or host", target)
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	transport.ResponseHeaderTimeout = 30 * time.Second

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(remote)
			pr.SetXForwarded()
			// Never leak client credentials to the upstream; configured headers may re-add them explicitly.
			for _, h := range proxyCredentialHeaders {
				pr.Out.Header.Del(h)
			}
			if q := pr.Out.URL.Query(); q.Has("token") {
				q.Del("token")
				pr.Out.URL.RawQuery = q.Encode()
			}
			for k, v := range headers {
				pr.Out.Header.Set(k, v)
			}
		},
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, proxyErr error) {
			logger.Error("reverse proxy error for %s %s: %v", r.Method, r.URL.Path, proxyErr)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"code":502,"error":"bad gateway"}`))
		},
	}

	return func(c *gin.Context) {
		proxy.ServeHTTP(c.Writer, c.Request)
	}, nil
}

// endregion
