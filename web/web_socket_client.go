package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-yaaf/yaaf-common/logger"
	"github.com/gorilla/websocket"
)

const (
	wsWriteWait      = 10 * time.Second
	wsPongWait       = 60 * time.Second
	wsPingPeriod     = 54 * time.Second // Must be strictly less than wsPongWait
	wsMaxMessageSize = 1 << 20          // 1 MiB
	wsSendBufferSize = 256
	wsMaxHandlers    = 16 // Max concurrent message handlers per client; the read loop blocks beyond this
)

// region Web Socket client structure and factory methods ---------------------------------------------------------------

// WSClient represents a single WebSocket client connection with dedicated read and write pumps.
type WSClient struct {
	id             string          // WebSocket client unique ID
	conn           *websocket.Conn // Underlying WebSocket connection
	decoder        IMessageDecoder // Message decoder (defaults to JSON decoder)
	handlers       map[int]WSEntry // OpCode -> handler entry map
	onDisconnected DisconnectedCb  // Client disconnect callback
	send           chan []byte     // Outbound message queue (never closed; gated by done)
	done           chan struct{}   // Closed once when the client is shutting down
	handlerSlots   chan struct{}   // Semaphore bounding concurrent message handlers
	disconnecting  atomic.Bool     // Guards spawning at most one async disconnect goroutine
	closeOnce      sync.Once
	disconnectOnce sync.Once
}

// WSClientConfig is the configuration for a WebSocket client.
type WSClientConfig struct {
	Id           string
	WsConn       *websocket.Conn
	Handlers     map[int]WSEntry
	OnDisconnect DisconnectedCb
	Decoder      IMessageDecoder
}

// NewWsClient creates a new WebSocket client with default JSON decoding and starts its pumps.
func NewWsClient(clientId string, conn *websocket.Conn, onDisconnect DisconnectedCb) IWSClient {
	return NewWsClientWithConfig(WSClientConfig{
		Id:           clientId,
		WsConn:       conn,
		OnDisconnect: onDisconnect,
	})
}

// NewWsClientWithConfig creates a WebSocket client configured with handlers, decoder, and callbacks.
func NewWsClientWithConfig(cfg WSClientConfig) IWSClient {
	handlersCopy := make(map[int]WSEntry, len(cfg.Handlers))
	for k, v := range cfg.Handlers {
		handlersCopy[k] = v
	}

	decoder := cfg.Decoder
	if decoder == nil {
		decoder = NewJsonDecoder()
	}

	ws := &WSClient{
		id:             cfg.Id,
		conn:           cfg.WsConn,
		decoder:        decoder,
		handlers:       handlersCopy,
		onDisconnected: cfg.OnDisconnect,
		send:           make(chan []byte, wsSendBufferSize),
		done:           make(chan struct{}),
		handlerSlots:   make(chan struct{}, wsMaxHandlers),
	}

	if ws.conn != nil {
		go ws.writePump()
		go ws.readPump()
	}
	return ws
}

// ID returns the client ID.
func (c *WSClient) ID() string {
	return c.id
}

// Send marshals and queues a typed message for transmission by the write pump.
func (c *WSClient) Send(msg IWSMessage) error {
	var (
		buffer []byte
		err    error
	)
	if c.decoder != nil {
		buffer, err = c.decoder.Encode(msg)
	} else {
		buffer, err = json.Marshal(msg)
	}
	if err != nil {
		return fmt.Errorf("websocket client [%s]: message marshal failed: %w", c.id, err)
	}
	return c.sendOwned(buffer)
}

// SendRaw queues a raw message payload for transmission without blocking or writing concurrently.
// If the outbound buffer is full, the client is disconnected asynchronously.
func (c *WSClient) SendRaw(buffer []byte) error {
	if c.conn == nil {
		return errors.New("websocket client connection is nil")
	}

	select {
	case <-c.done:
		return fmt.Errorf("websocket client [%s]: connection closed", c.id)
	default:
	}

	payload := append([]byte(nil), buffer...)
	return c.sendOwned(payload)
}

func (c *WSClient) sendOwned(payload []byte) error {
	if c.conn == nil {
		return errors.New("websocket client connection is nil")
	}

	select {
	case <-c.done:
		return fmt.Errorf("websocket client [%s]: connection closed", c.id)
	default:
	}

	select {
	case c.send <- payload:
		return nil
	case <-c.done:
		return fmt.Errorf("websocket client [%s]: connection closed", c.id)
	default:
		if c.disconnecting.CompareAndSwap(false, true) {
			go c.triggerDisconnect()
		}
		return fmt.Errorf("websocket client [%s]: send buffer full", c.id)
	}
}

// Close idempotently stops the pumps and closes the underlying connection.
func (c *WSClient) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		close(c.done)
		if c.conn != nil {
			closeErr = c.conn.Close()
		}
	})
	return closeErr
}

// RemoteAddress returns the remote address of the client.
func (c *WSClient) RemoteAddress() string {
	if c.conn != nil && c.conn.RemoteAddr() != nil {
		return c.conn.RemoteAddr().String()
	}
	return ""
}

func (c *WSClient) triggerDisconnect() {
	c.disconnectOnce.Do(func() {
		_ = c.Close()
		if c.onDisconnected != nil {
			c.onDisconnected(c)
		}
	})
}

func (c *WSClient) readPump() {
	defer c.triggerDisconnect()
	defer func() {
		if rec := recover(); rec != nil {
			logger.Error("WSClient::readPump panic for [%s]: %v", c.id, rec)
		}
	}()

	c.conn.SetReadLimit(wsMaxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(wsPongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})

	for {
		_, rawMessage, err := c.conn.ReadMessage()
		if err != nil {
			return
		}

		msg, decErr := c.decoder.Decode(rawMessage)
		if decErr != nil {
			logger.Error("error decoding message from [%s]: %s", c.id, decErr.Error())
			continue
		}

		if mh, ok := c.handlers[msg.MessageCode()]; ok && mh.Handler != nil {
			select {
			case c.handlerSlots <- struct{}{}:
			case <-c.done:
				return
			}
			go func(handler WSMessageHandler, message IWSMessage) {
				defer func() {
					<-c.handlerSlots
					if rec := recover(); rec != nil {
						logger.Error("WSClient handler panic for [%s] opcode %d: %v", c.id, message.MessageCode(), rec)
					}
				}()
				if err := handler(message, c); err != nil {
					logger.Error("WSClient handler error for [%s] opcode %d: %v", c.id, message.MessageCode(), err)
				}
			}(mh.Handler, msg)
		}
	}
}

func (c *WSClient) writePump() {
	ticker := time.NewTicker(wsPingPeriod)
	defer func() {
		ticker.Stop()
		c.triggerDisconnect()
		if rec := recover(); rec != nil {
			logger.Error("WSClient::writePump panic for [%s]: %v", c.id, rec)
		}
	}()

	for {
		select {
		case <-c.done:
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			_ = c.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// endregion
