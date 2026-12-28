package test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
	"github.com/go-yaaf/yaaf-common-net/web"
	"github.com/go-yaaf/yaaf-common/entity"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const testWSOpEcho = 101

type testEchoMessage struct {
	web.WSMessageHeader
	Text string `json:"text"`
}

func newTestEchoMessage() web.IWSMessage {
	return &testEchoMessage{WSMessageHeader: web.WSMessageHeader{OpCode: testWSOpEcho}}
}

func (m *testEchoMessage) Payload() any { return m.Text }

type testEchoWSEndpoint struct {
	group string
	path  string
}

func (e *testEchoWSEndpoint) Group() string { return e.group }
func (e *testEchoWSEndpoint) Path() string  { return e.path }
func (e *testEchoWSEndpoint) WSEntries() []web.WSEntry {
	return []web.WSEntry{
		{
			OpCode:  testWSOpEcho,
			Message: newTestEchoMessage,
			Handler: func(m web.IWSMessage, c web.IWSClient) error {
				return c.Send(m)
			},
		},
	}
}

func wsURL(httpURL, p string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + p
}

func dialWS(t *testing.T, urlStr string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	return dialer.Dial(urlStr, headers)
}

func TestWebSocketMultiMessageAndBroadcastAfterDisconnect(t *testing.T) {
	srv := web.NewWebServer().
		WithAPIVersion("1.0.0").
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-echo", path: "/ws/echo"})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	c1, _, err := dialWS(t, wsURL(ts.URL, "/ws/echo"), nil)
	require.NoError(t, err)
	defer c1.Close()

	c2, _, err := dialWS(t, wsURL(ts.URL, "/ws/echo"), nil)
	require.NoError(t, err)

	reg := srv.WebSocketRegistry("ws-echo")
	require.Eventually(t, func() bool {
		return reg.ConnectedClients() == 2
	}, 2*time.Second, 10*time.Millisecond)

	// Send multiple messages on c1 to prove readPump continues past the first message
	for _, text := range []string{"first", "second", "third"} {
		err = c1.WriteJSON(&testEchoMessage{
			WSMessageHeader: web.WSMessageHeader{OpCode: testWSOpEcho},
			Text:            text,
		})
		require.NoError(t, err)

		_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
		var reply testEchoMessage
		require.NoError(t, c1.ReadJSON(&reply))
		require.Equal(t, text, reply.Text)
	}

	// Abruptly close c2, wait for cleanup, and confirm Broadcast works without deadlock/panic
	require.NoError(t, c2.Close())
	require.Eventually(t, func() bool {
		return reg.ConnectedClients() == 1
	}, 2*time.Second, 10*time.Millisecond)

	broadcastPayload, err := json.Marshal(map[string]string{"type": "broadcast", "msg": "alive"})
	require.NoError(t, err)
	reg.Broadcast(broadcastPayload)

	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, got, err := c1.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, string(broadcastPayload), string(got))
}

func TestWebSocketConcurrentBroadcastAndEchoRaceFree(t *testing.T) {
	srv := web.NewWebServer().
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-race", path: "/ws/race"})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	conn, _, err := dialWS(t, wsURL(ts.URL, "/ws/race"), nil)
	require.NoError(t, err)
	defer conn.Close()

	reg := srv.WebSocketRegistry("ws-race")
	require.Eventually(t, func() bool {
		return reg.ConnectedClients() == 1
	}, 2*time.Second, 10*time.Millisecond)

	doneReading := make(chan struct{})
	go func() {
		defer close(doneReading)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, _, readErr := conn.ReadMessage(); readErr != nil {
				return
			}
		}
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			reg.Broadcast([]byte(`{"type":"tick"}`))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_ = conn.WriteJSON(&testEchoMessage{
				WSMessageHeader: web.WSMessageHeader{OpCode: testWSOpEcho},
				Text:            "echo",
			})
		}
	}()
	wg.Wait()
	_ = conn.Close()
	<-doneReading
}

func TestWebSocketOriginPolicy(t *testing.T) {
	web.SetAllowedWSOrigins("https://allowed.example.com")
	defer web.SetAllowedWSOrigins()

	srv := web.NewWebServer().
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-origin", path: "/ws/origin"})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	// Disallowed cross-origin -> 403
	badHeaders := http.Header{}
	badHeaders.Set("Origin", "https://evil.example.com")
	conn, resp, err := dialWS(t, wsURL(ts.URL, "/ws/origin"), badHeaders)
	require.Error(t, err)
	require.Nil(t, conn)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Allowlisted origin -> 101 Switching Protocols
	okHeaders := http.Header{}
	okHeaders.Set("Origin", "https://allowed.example.com")
	conn, resp, err = dialWS(t, wsURL(ts.URL, "/ws/origin"), okHeaders)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	_ = conn.Close()
}

func TestAuthenticatedWebSocketAndShutdown(t *testing.T) {
	tu, err := utils.NewTokenUtils(secret, signing)
	require.NoError(t, err)
	apiKey, err := tu.CreateApiKey("ws-auth-app")
	require.NoError(t, err)

	tok, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "ws-user",
		SubjectType: 1,
		SubjectRole: 1,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)

	srv := web.NewWebServer().
		WithSecrets(secret, signing).
		WithAppName("ws-auth-app").
		AddAuthenticatedWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-auth", path: "/ws/auth"})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Missing API key -> 403
	conn, resp, err := dialWS(t, wsURL(ts.URL, "/ws/auth"), nil)
	require.Error(t, err)
	require.Nil(t, conn)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	// API key only (missing token) -> 401
	headers := http.Header{}
	headers.Set("X-API-KEY", apiKey)
	conn, resp, err = dialWS(t, wsURL(ts.URL, "/ws/auth"), headers)
	require.Error(t, err)
	require.Nil(t, conn)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Valid API key + ?token= -> connected
	conn, resp, err = dialWS(t, wsURL(ts.URL, "/ws/auth?token="+tok), headers)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	defer conn.Close()

	reg := srv.WebSocketRegistry("ws-auth")
	require.Eventually(t, func() bool {
		return reg.ConnectedClients() == 1
	}, 2*time.Second, 10*time.Millisecond)

	// Shutdown clears registry and closes client
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))
	require.Equal(t, 0, reg.ConnectedClients())
}

func TestWebSocketNullOriginRejected(t *testing.T) {
	srv := web.NewWebServer().
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-null-origin", path: "/ws/null"})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	headers := http.Header{}
	headers.Set("Origin", "null")
	conn, resp, err := dialWS(t, wsURL(ts.URL, "/ws/null"), headers)
	require.Error(t, err)
	require.Nil(t, conn)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestWebSocketDuplicateClientIDClosesOldConnection(t *testing.T) {
	reg := web.NewClientRegistry("ws-dup")
	listener := web.NewListener(reg, &testEchoWSEndpoint{group: "ws-dup", path: "/ws/dup"})
	if stopper, ok := reg.(interface{ Stop() }); ok {
		defer stopper.Stop()
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := web.WithWSClientID(r.Context(), "fixed-client-id")
		listener.ListenForWSConnections(w, r.WithContext(ctx))
	}))
	defer ts.Close()

	c1, _, err := dialWS(t, wsURL(ts.URL, "/ws/dup"), nil)
	require.NoError(t, err)
	defer c1.Close()

	require.Eventually(t, func() bool {
		return reg.ConnectedClients() == 1
	}, 2*time.Second, 10*time.Millisecond)

	c2, _, err := dialWS(t, wsURL(ts.URL, "/ws/dup"), nil)
	require.NoError(t, err)
	defer c2.Close()

	// The first connection must be closed when replaced by the second with the same client ID
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr := c1.ReadMessage()
	require.Error(t, readErr)
	require.Equal(t, 1, reg.ConnectedClients())
}

func TestWebSocketPerServerAllowedOrigins(t *testing.T) {
	srvA := web.NewWebServer().
		WithAllowedWSOrigins("https://a.example.com").
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-iso-a", path: "/ws/a"})
	srvB := web.NewWebServer().
		WithAllowedWSOrigins("https://b.example.com").
		AddWebSocketEndpoints(&testEchoWSEndpoint{group: "ws-iso-b", path: "/ws/b"})

	tsA := httptest.NewServer(srvA.Handler())
	defer tsA.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srvA.Shutdown(ctx)
	}()

	tsB := httptest.NewServer(srvB.Handler())
	defer tsB.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srvB.Shutdown(ctx)
	}()

	headersA := http.Header{"Origin": []string{"https://a.example.com"}}
	headersB := http.Header{"Origin": []string{"https://b.example.com"}}

	conn, resp, err := dialWS(t, wsURL(tsA.URL, "/ws/a"), headersA)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	_ = conn.Close()

	conn, resp, err = dialWS(t, wsURL(tsA.URL, "/ws/a"), headersB)
	require.Error(t, err)
	require.Nil(t, conn)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	conn, resp, err = dialWS(t, wsURL(tsB.URL, "/ws/b"), headersB)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	_ = conn.Close()

	conn, resp, err = dialWS(t, wsURL(tsB.URL, "/ws/b"), headersA)
	require.Error(t, err)
	require.Nil(t, conn)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}
