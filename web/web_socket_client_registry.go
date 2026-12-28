package web

import (
	"sync"
)

// DefaultClientRegistry is the basic implementation of a WebSocket client registry.
// It is used by the WebSocket server to track connected clients safely across goroutines.
type DefaultClientRegistry struct {
	sync.RWMutex
	Connections map[string]IWSClient
	stop        chan struct{}
	stopOnce    sync.Once
}

// NewClientRegistry creates a new DefaultClientRegistry.
func NewClientRegistry(group string) IWSClientRegistry {
	return &DefaultClientRegistry{
		Connections: make(map[string]IWSClient),
		stop:        make(chan struct{}),
	}
}

// Start blocks until Stop is called.
func (r *DefaultClientRegistry) Start() {
	<-r.stop
}

// Stop halts the registry and closes all connected clients outside the registry lock.
func (r *DefaultClientRegistry) Stop() {
	r.stopOnce.Do(func() {
		if r.stop != nil {
			close(r.stop)
		}

		r.Lock()
		clients := make([]IWSClient, 0, len(r.Connections))
		for id, c := range r.Connections {
			clients = append(clients, c)
			delete(r.Connections, id)
		}
		r.Unlock()

		for _, c := range clients {
			_ = c.Close()
		}
	})
}

// RegisterClient registers a newly connected client, closing any replaced client with the same ID outside the lock.
func (r *DefaultClientRegistry) RegisterClient(wsc IWSClient) {
	if wsc == nil {
		return
	}

	r.Lock()
	if r.Connections == nil {
		r.Connections = make(map[string]IWSClient)
	}
	id := wsc.ID()
	old := r.Connections[id]
	r.Connections[id] = wsc
	r.Unlock()

	if old != nil && old != wsc {
		_ = old.Close()
	}
}

// TryRegisterClient atomically checks maxClients and registers wsc if under capacity.
// Any replaced client with the same ID is closed outside the lock.
func (r *DefaultClientRegistry) TryRegisterClient(wsc IWSClient, maxClients int) bool {
	if wsc == nil {
		return false
	}

	r.Lock()
	if r.Connections == nil {
		r.Connections = make(map[string]IWSClient)
	}
	id := wsc.ID()
	old := r.Connections[id]
	if old == nil && maxClients > 0 && len(r.Connections) >= maxClients {
		r.Unlock()
		return false
	}
	r.Connections[id] = wsc
	r.Unlock()

	if old != nil && old != wsc {
		_ = old.Close()
	}
	return true
}

// UnregisterClient removes a disconnected client and closes it outside the registry lock.
func (r *DefaultClientRegistry) UnregisterClient(wsc IWSClient) {
	if wsc == nil {
		return
	}

	r.Lock()
	conn, ok := r.Connections[wsc.ID()]
	if ok && conn == wsc {
		delete(r.Connections, wsc.ID())
	} else {
		conn = nil
	}
	r.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
}

// ConnectedClients returns the number of currently connected clients.
func (r *DefaultClientRegistry) ConnectedClients() int {
	r.RLock()
	n := len(r.Connections)
	r.RUnlock()
	return n
}

// Client returns a WebSocket client by ID, or nil if not found.
func (r *DefaultClientRegistry) Client(id string) IWSClient {
	r.RLock()
	conn := r.Connections[id]
	r.RUnlock()
	return conn
}

// Broadcast queues a single shared copy of msg to all connected clients without holding the registry lock during sends.
func (r *DefaultClientRegistry) Broadcast(msg []byte) {
	r.RLock()
	if len(r.Connections) == 0 {
		r.RUnlock()
		return
	}
	clients := make([]IWSClient, 0, len(r.Connections))
	for _, c := range r.Connections {
		clients = append(clients, c)
	}
	r.RUnlock()

	payload := append([]byte(nil), msg...)
	for _, c := range clients {
		if ws, ok := c.(*WSClient); ok {
			_ = ws.sendOwned(payload)
		} else {
			_ = c.SendRaw(payload)
		}
	}
}
