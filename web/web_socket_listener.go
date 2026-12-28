package web

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/go-yaaf/yaaf-common/logger"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const defaultMaxWSClients = 10000

type wsClientIDContextKey struct{}

// WithWSClientID returns a copy of ctx carrying the WebSocket client ID used by WSListener.
func WithWSClientID(ctx context.Context, clientID string) context.Context {
	return context.WithValue(ctx, wsClientIDContextKey{}, clientID)
}

// WSClientIDFromContext extracts the WebSocket client ID set by WithWSClientID.
func WSClientIDFromContext(ctx context.Context) (string, bool) {
	val, ok := ctx.Value(wsClientIDContextKey{}).(string)
	return val, ok && val != ""
}

// allowedWSOrigins is the package-level fallback allowlist of browser Origins permitted to open
// a WebSocket connection for listeners created without per-server or per-listener origins.
// Prefer Server.WithAllowedWSOrigins or NewListenerWithAllowedOrigins for isolated configuration.
var (
	allowedWSOriginsMu sync.RWMutex
	allowedWSOrigins   []string
)

// SetAllowedWSOrigins configures the fallback WebSocket Origin allowlist (exact matches,
// e.g. "https://app.example.com"). This prevents Cross-Site WebSocket Hijacking.
func SetAllowedWSOrigins(origins ...string) {
	allowedWSOriginsMu.Lock()
	allowedWSOrigins = append([]string(nil), origins...)
	allowedWSOriginsMu.Unlock()
}

// checkWSOrigin enforces the fallback package-level WebSocket Origin policy.
func checkWSOrigin(r *http.Request) bool {
	return checkWSOriginWith(r, nil)
}

// checkWSOriginWith enforces the WebSocket Origin policy using originsFn when it returns
// a non-empty allowlist, falling back to the package-level allowlist otherwise.
func checkWSOriginWith(r *http.Request, originsFn func() []string) bool {
	origin := r.Header.Get("Origin")

	// Non-browser clients (native apps, server-to-server) send no Origin header.
	if origin == "" {
		return true
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Same-host requests are always allowed when the origin has a valid scheme and non-empty host.
	if u.Scheme != "" && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}

	if originsFn != nil {
		if list := originsFn(); len(list) > 0 {
			for _, allowed := range list {
				if strings.EqualFold(origin, allowed) {
					return true
				}
			}
			return false
		}
	}

	// Otherwise the Origin must be explicitly allowlisted in the package-level fallback.
	allowedWSOriginsMu.RLock()
	defer allowedWSOriginsMu.RUnlock()
	for _, allowed := range allowedWSOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	return false
}

// WSListener accepts HTTP upgrade requests and creates WSClient instances backed by a registry.
type WSListener struct {
	registry IWSClientRegistry
	decoder  IMessageDecoder
	handlers map[int]WSEntry
	upgrader websocket.Upgrader
}

// NewListener creates a WSListener and indexes endpoint handlers by OpCode.
func NewListener(registry IWSClientRegistry, cfg IWSEndpointConfig) *WSListener {
	return newListenerWithOriginProvider(registry, cfg, nil)
}

// NewListenerWithAllowedOrigins creates a WSListener with an explicit, listener-scoped Origin allowlist.
func NewListenerWithAllowedOrigins(registry IWSClientRegistry, cfg IWSEndpointConfig, origins ...string) *WSListener {
	copied := append([]string(nil), origins...)
	return newListenerWithOriginProvider(registry, cfg, func() []string {
		return copied
	})
}

func newListenerWithOriginProvider(registry IWSClientRegistry, cfg IWSEndpointConfig, originsFn func() []string) *WSListener {
	entries := cfg.WSEntries()
	wsh := &WSListener{
		registry: registry,
		decoder:  NewJsonDecoder(),
		handlers: make(map[int]WSEntry, len(entries)),
		upgrader: websocket.Upgrader{
			ReadBufferSize:    4096,
			WriteBufferSize:   4096,
			EnableCompression: false, // gorilla's read limit applies to compressed bytes, enabling decompression bombs
			CheckOrigin: func(r *http.Request) bool {
				return checkWSOriginWith(r, originsFn)
			},
		},
	}

	for _, handlerEntry := range entries {
		wsh.handlers[handlerEntry.OpCode] = handlerEntry
		if handlerEntry.Message != nil {
			AddMessageFactory(handlerEntry.OpCode, handlerEntry.Message)
		}
	}
	return wsh
}

// ListenForWSConnections upgrades incoming HTTP requests to WebSocket connections and registers them.
func (h *WSListener) ListenForWSConnections(w http.ResponseWriter, r *http.Request) {
	if h.registry.ConnectedClients() >= defaultMaxWSClients {
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("error upgrading connection from %s to WebSocket: %s", r.RemoteAddr, err.Error())
		return
	}

	clientId, ok := WSClientIDFromContext(r.Context())
	if !ok {
		clientId = uuid.New().String()
	}

	conn.EnableWriteCompression(false)

	if tcpConn, ok := conn.NetConn().(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}

	wsClient := NewWsClientWithConfig(WSClientConfig{
		Id:           clientId,
		WsConn:       conn,
		Handlers:     h.handlers,
		OnDisconnect: h.onDisconnected,
		Decoder:      h.decoder,
	})

	if reg, ok := h.registry.(*DefaultClientRegistry); ok {
		if !reg.TryRegisterClient(wsClient, defaultMaxWSClients) {
			_ = wsClient.Close()
			return
		}
	} else {
		h.registry.RegisterClient(wsClient)
	}
}

func (h *WSListener) onDisconnected(ws IWSClient) {
	h.registry.UnregisterClient(ws)
}
