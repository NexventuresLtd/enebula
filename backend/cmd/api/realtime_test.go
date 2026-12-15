package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/server"
)

// TestRealtimeMount: without Redis there are no tickets, so both routes
// answer 503 realtime_unavailable (clients poll); with Redis the socket
// route is live and refuses a foreign Origin before touching the ticket.
func TestRealtimeMount(t *testing.T) {
	quiet := zerolog.Nop()
	cfg, err := config.Load(func(string) string { return "" })
	require.NoError(t, err)
	hub, err := realtime.NewHub(realtime.Options{Access: realtime.DBAccess{}, Log: quiet})
	require.NoError(t, err)

	app := server.New(server.Deps{Cfg: cfg, Logger: &quiet}, realtimeMount(cfg, hub, nil, quiet))
	for _, r := range []*http.Request{httptest.NewRequest(http.MethodPost, "/api/v1/ws/ticket", nil),
		httptest.NewRequest(http.MethodGet, "/api/v1/ws?ticket=x", nil)} {
		res, err := app.Test(r)
		require.NoError(t, err)
		body, _ := io.ReadAll(res.Body)
		assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
		assert.Contains(t, string(body), "realtime_unavailable")
	}

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	app = server.New(server.Deps{Cfg: cfg, Logger: &quiet}, realtimeMount(cfg, hub, rdb, quiet))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ws?ticket=x", nil)
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==", "Origin": "https://evil.example"} {
		req.Header.Set(k, v)
	}
	res, err := app.Test(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(res.Body)
	assert.Equal(t, http.StatusForbidden, res.StatusCode)
	assert.Contains(t, string(body), "forbidden_origin")
}
