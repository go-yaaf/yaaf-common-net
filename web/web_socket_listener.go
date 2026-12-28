package web

import (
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

// allowedWSOrigins is the explicit allowlist of browser Origins permitted to open
// a WebSocket connection. When empty, only same-host and non-browser (no Origin
// header) connections are accepted. Use SetAllowedWSOrigins to configure it.
var (
	allowedWSOriginsMu sync.RWMutex
	allowedWSOrigins   []string
)

// SetAllowedWSOrigins configures the WebSocket Origin allowlist (exact matches,
// e.g. "https://app.example.com"). This prevents Cross-Site WebSocket Hijacking.
func SetAllowedWSOrigins(origins ...string) {
	allowedWSOriginsMu.Lock()
	allowedWSOrigins = append([]string(nil), origins...)
	allowedWSOriginsMu.Unlock()
}

// checkWSOrigin enforces the WebSocket Origin policy.
func checkWSOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")

	// Non-browser clients (native apps, server-to-server) send no Origin header.
	if origin == "" {
		return true
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Same-host requests are always allowed.
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}

	// Otherwise the Origin must be explicitly allowlisted.
	allowedWSOriginsMu.RLock()
	defer allowedWSOriginsMu.RUnlock()
	for _, allowed := range allowedWSOrigins {
		if strings.EqualFold(origin, allowed) {
			return true
		}
	}
	return false
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:    4096,
	WriteBufferSize:   4096,
	EnableCompression: false, // gorilla's read limit applies to compressed bytes, enabling decompression bombs
	CheckOrigin:       checkWSOrigin,
}

// WSListener accepts HTTP upgrade requests and creates WSClient instances backed by a registry.
type WSListener struct {
	registry IWSClientRegistry
	decoder  IMessageDecoder
	handlers map[int]WSEntry
}

// NewListener creates a WSListener and indexes endpoint handlers by OpCode.
func NewListener(registry IWSClientRegistry, cfg IWSEndpointConfig) *WSListener {
	entries := cfg.WSEntries()
	wsh := &WSListener{
		registry: registry,
		decoder:  NewJsonDecoder(),
		handlers: make(map[int]WSEntry, len(entries)),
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

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("error upgrading connection from %s to WebSocket: %s", r.RemoteAddr, err.Error())
		return
	}

	clientId := uuid.New().String()
	if val, ok := r.Context().Value("clientId").(string); ok && val != "" {
		clientId = val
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
