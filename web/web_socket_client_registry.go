package web

import (
	"sync"
)

// DefaultClientRegistry is the basic implementation of a WebSocket client registry.
// It is used by the WebSocket server to track connected clients safely across goroutines.
type DefaultClientRegistry struct {
	sync.RWMutex
	Connections map[string]IWSClient
	register    chan IWSClient
	unregister  chan IWSClient
	broadcast   chan []byte
	stop        chan struct{}
	stopOnce    sync.Once
}

// NewClientRegistry creates a new DefaultClientRegistry with initialized channels.
func NewClientRegistry(group string) IWSClientRegistry {
	return &DefaultClientRegistry{
		Connections: make(map[string]IWSClient),
		register:    make(chan IWSClient, 64),
		unregister:  make(chan IWSClient, 64),
		broadcast:   make(chan []byte, 64),
		stop:        make(chan struct{}),
	}
}

// Start runs the registry event loop until Stop is called.
func (r *DefaultClientRegistry) Start() {
	for {
		select {
		case <-r.stop:
			return
		case c := <-r.register:
			r.RegisterClient(c)
		case c := <-r.unregister:
			r.UnregisterClient(c)
		case msg := <-r.broadcast:
			r.Broadcast(msg)
		}
	}
}

// Stop halts the event loop and closes all connected clients outside the registry lock.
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

// RegisterClient registers a newly connected client.
func (r *DefaultClientRegistry) RegisterClient(wsc IWSClient) {
	if wsc == nil {
		return
	}

	r.Lock()
	if r.Connections == nil {
		r.Connections = make(map[string]IWSClient)
	}
	r.Connections[wsc.ID()] = wsc
	r.Unlock()
}

// TryRegisterClient atomically checks maxClients and registers wsc if under capacity.
func (r *DefaultClientRegistry) TryRegisterClient(wsc IWSClient, maxClients int) bool {
	if wsc == nil {
		return false
	}

	r.Lock()
	if r.Connections == nil {
		r.Connections = make(map[string]IWSClient)
	}
	if maxClients > 0 && len(r.Connections) >= maxClients {
		r.Unlock()
		return false
	}
	r.Connections[wsc.ID()] = wsc
	r.Unlock()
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

// Broadcast queues a message to all connected clients without holding the registry lock during sends.
func (r *DefaultClientRegistry) Broadcast(msg []byte) {
	r.RLock()
	clients := make([]IWSClient, 0, len(r.Connections))
	for _, c := range r.Connections {
		clients = append(clients, c)
	}
	r.RUnlock()

	for _, c := range clients {
		_ = c.SendRaw(msg)
	}
}
