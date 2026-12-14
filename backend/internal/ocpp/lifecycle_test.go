package ocpp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/stations"
)

func (h *harness) connected(id uuid.UUID) bool {
	h.t.Helper()
	var ok bool
	require.NoError(h.t, h.pool.QueryRow(h.ctx, `SELECT connected FROM chargers WHERE id = $1`, id).Scan(&ok))
	return ok
}

func (h *harness) openRows(id uuid.UUID) int {
	return h.count(`SELECT count(*) FROM charger_connections WHERE charger_id = $1 AND disconnected_at IS NULL`, id)
}

// waitDisconnected waits until the gateway has recorded the charger offline.
func (h *harness) waitDisconnected(id uuid.UUID) {
	h.t.Helper()
	require.Eventually(h.t, func() bool { return h.g.reg.current(id) == nil && !h.connected(id) },
		5*time.Second, 10*time.Millisecond)
}

func TestSecondConnectionReplacesFirst(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	first := h.connect(f)
	h.boot(first)
	old := h.g.reg.current(f.id)

	second, err := h.dial(f.identity, f.identity, f.password)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		c := h.g.reg.current(f.id)
		return c != nil && c != old
	}, 5*time.Second, 5*time.Millisecond)
	<-old.finished // the old connection is closed and recorded

	assert.True(t, h.connected(f.id), "the charger stays online")
	assert.Equal(t, 1, h.openRows(f.id))
	var reason string
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT close_reason FROM charger_connections WHERE id = $1`, old.rowID).Scan(&reason))
	assert.Equal(t, "replaced", reason)
	assert.Empty(t, h.sink.of("disconnected"), "no OnDisconnected for a replaced connection")
	assert.Len(t, h.sink.of("connected"), 2)
	assert.True(t, h.mr.Exists(onlineKey(f.id)))
	require.Eventually(t, func() bool { return !first.cp.IsConnected() }, 5*time.Second, 10*time.Millisecond)

	// The new connection works, and commands go to it.
	h.boot(second)
	require.NoError(t, h.g.Reset(h.ctx, f.id, false))
	second.fake.mu.Lock()
	assert.Equal(t, []string{"Reset"}, second.fake.received)
	second.fake.mu.Unlock()

	// Its own close is a real disconnect: exactly once.
	second.stop()
	h.waitDisconnected(f.id)
	require.Eventually(t, func() bool { return len(h.sink.of("disconnected")) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.False(t, h.mr.Exists(onlineKey(f.id)))
	assert.Zero(t, h.openRows(f.id))
}

func TestCleanCloseDisconnectsOnce(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	assert.True(t, h.connected(f.id))
	assert.True(t, h.mr.Exists(onlineKey(f.id)))
	assert.Equal(t, h.cfg.OfflineAfter, h.mr.TTL(onlineKey(f.id)), "the online key lives OfflineAfter")

	c.stop()
	h.waitDisconnected(f.id)
	require.Eventually(t, func() bool { return len(h.sink.of("disconnected")) == 1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, h.sink.of("disconnected"), 1)
	assert.False(t, h.mr.Exists(onlineKey(f.id)))
	var reason string
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT close_reason FROM charger_connections WHERE charger_id = $1`, f.id).Scan(&reason))
	assert.Equal(t, "closed_by_charger", reason)
}

func TestHeartbeatMonitor_Offline90s(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	h.clk.Advance(90 * time.Second) // exactly the limit: still online
	h.tick <- time.Now()
	h.tick <- time.Now() // the first scan is done once the second tick is taken
	assert.NotNil(t, h.g.reg.current(f.id))

	h.clk.Advance(time.Second)
	h.tick <- time.Now()
	h.waitDisconnected(f.id)
	require.Eventually(t, func() bool { return len(h.sink.of("disconnected")) == 1 }, 5*time.Second, 10*time.Millisecond)
	h.tick <- time.Now()
	h.tick <- time.Now()
	assert.Len(t, h.sink.of("disconnected"), 1, "once")
	assert.False(t, h.mr.Exists(onlineKey(f.id)))
	var reason string
	var at time.Time
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT close_reason, disconnected_at FROM charger_connections
		WHERE charger_id = $1`, f.id).Scan(&reason, &at))
	assert.Equal(t, "heartbeat_timeout", reason)
	assert.True(t, at.Equal(t0.Add(91*time.Second)))
	require.Eventually(t, func() bool { return !c.cp.IsConnected() }, 5*time.Second, 10*time.Millisecond)
}

func TestHeartbeatMonitor_ResumedChargerStaysOnline(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	h.clk.Advance(60 * time.Second)
	_, err := c.cp.Heartbeat()
	require.NoError(t, err)
	h.clk.Advance(60 * time.Second) // 120 s since connecting, 60 s since the heartbeat
	h.tick <- time.Now()
	h.tick <- time.Now()
	assert.NotNil(t, h.g.reg.current(f.id))
	assert.True(t, h.connected(f.id))
	assert.Empty(t, h.sink.of("disconnected"))

	var seen time.Time
	h.flush()
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT last_seen_at FROM chargers WHERE id = $1`, f.id).Scan(&seen))
	assert.True(t, seen.Equal(t0.Add(60*time.Second)), "last_seen_at follows inbound messages: %v", seen)
}

func TestStartResetsStaleState(t *testing.T) {
	h := newHarness(t)
	f := h.charger(chargerOpt{simulated: true})
	_, err := h.pool.Exec(h.ctx, `UPDATE chargers SET connected = true WHERE id = $1`, f.id)
	require.NoError(t, err)
	_, err = h.pool.Exec(h.ctx, `INSERT INTO charger_connections (charger_id, connected_at) VALUES ($1, $2)`, f.id, t0.Add(time.Hour))
	require.NoError(t, err)
	h.start()
	assert.False(t, h.connected(f.id))
	assert.Zero(t, h.openRows(f.id))
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_connections WHERE close_reason = 'server_restart'
		AND disconnected_at >= connected_at`))
}

func TestRotateCredentialsDisconnects(t *testing.T) {
	h := newHarness(t).start()
	h.svc.SetOnCredentialsRotated(func(ctx context.Context, id uuid.UUID) {
		assert.NoError(t, h.g.Disconnect(ctx, id))
	})
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	newPassword, err := h.svc.RotateCredentials(h.ctx, stations.ScopeAll(), f.id)
	require.NoError(t, err)
	// Disconnect waited for the teardown: already offline.
	assert.Nil(t, h.g.reg.current(f.id))
	assert.False(t, h.connected(f.id))
	require.Eventually(t, func() bool { return !c.cp.IsConnected() }, 5*time.Second, 10*time.Millisecond)

	_, err = h.dial(f.identity, f.identity, f.password)
	require.Error(t, err, "the old password no longer works")
	var he ocppws.HttpConnectionError
	require.True(t, errors.As(err, &he), "%v", err)
	assert.Equal(t, http.StatusUnauthorized, he.HttpCode)

	f.password = newPassword
	h.boot(h.connect(f))
	require.NoError(t, h.g.Disconnect(h.ctx, uuid.New()), "a charger that is not connected is fine")
}

func TestGracefulShutdown(t *testing.T) {
	h := newHarness(t).start()
	a, b := h.charger(chargerOpt{simulated: true}), h.charger(chargerOpt{simulated: true})
	ca, cb := h.connect(a), h.connect(b)
	h.boot(ca)
	h.boot(cb)

	begin := time.Now()
	h.stop()
	assert.Less(t, time.Since(begin), 5*time.Second)
	assert.False(t, h.connected(a.id))
	assert.False(t, h.connected(b.id))
	assert.Zero(t, h.count(`SELECT count(*) FROM charger_connections WHERE disconnected_at IS NULL`))
	assert.Equal(t, 2, h.count(`SELECT count(*) FROM charger_connections WHERE close_reason = 'server_shutdown'`))
	assert.Len(t, h.sink.of("disconnected"), 2)
	require.Eventually(t, func() bool { return !ca.cp.IsConnected() && !cb.cp.IsConnected() }, 5*time.Second, 10*time.Millisecond)
	assert.ErrorIs(t, h.g.RemoteStart(h.ctx, a.id, 1, tagA), ErrOffline)
	require.Error(t, h.g.Start(context.Background()), "a gateway starts once")
}

func TestMalformedMessageDoesNotCrash(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	ws := h.rawConnect(f)

	for _, junk := range []string{"not json", "{}", "[]", `[2]`, `["2","x","Heartbeat",{}]`, `[9,"x9",{}]`, "\x00\xff"} {
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(junk)))
	}
	ans := call(t, ws, "m1", "NoSuchAction", map[string]any{})
	assert.Equal(t, 4, int(mustInt(t, ans[0])))
	assert.Equal(t, "NotImplemented", str(t, ans[2]), "an unknown action")

	ans = call(t, ws, "m2", "BootNotification", map[string]any{"chargePointVendor": "V"})
	assert.Equal(t, 4, int(mustInt(t, ans[0])))
	// OCPP 1.6 spells it OccurenceConstraintViolation; the library only
	// accepts (and sends) the corrected spelling.
	assert.Equal(t, "OccurrenceConstraintViolation", str(t, ans[2]), "a missing required field")

	ans = call(t, ws, "m3", "StatusNotification", map[string]any{"connectorId": "one", "errorCode": "NoError", "status": "Available"})
	assert.Equal(t, 4, int(mustInt(t, ans[0])))
	assert.Equal(t, "FormationViolation", str(t, ans[2]), "a wrongly typed field")

	ans = call(t, ws, "m4", "StatusNotification", map[string]any{"connectorId": 1, "errorCode": "NoError", "status": "Sleeping"})
	assert.Equal(t, 4, int(mustInt(t, ans[0])))
	assert.Equal(t, "PropertyConstraintViolation", str(t, ans[2]), "a value outside the enumeration")

	ans = call(t, ws, "m5", "Heartbeat", map[string]any{})
	assert.Equal(t, 3, int(mustInt(t, ans[0])), "the connection is still up and served")

	h.flush()
	assert.Equal(t, 7, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'malformed'
		AND payload ? 'bytes'`, f.id), "unparsable frames are recorded by size only")
}

func mustInt(t *testing.T, raw json.RawMessage) float64 {
	t.Helper()
	var n float64
	require.NoError(t, json.Unmarshal(raw, &n))
	return n
}

func TestMessageSizeLimit(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	other := h.charger(chargerOpt{simulated: true})
	oc := h.connect(other)
	ws := h.rawConnect(f)

	big := fmt.Sprintf(`[2,"big","DataTransfer",{"vendorId":"x","data":"%s"}]`, strings.Repeat("y", maxMessageBytes))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(big)))
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err := ws.ReadMessage()
	require.Error(t, err)
	var ce *websocket.CloseError
	require.True(t, errors.As(err, &ce), "%v", err)
	assert.Equal(t, websocket.CloseMessageTooBig, ce.Code)
	h.waitDisconnected(f.id)

	_, err = oc.cp.Heartbeat()
	require.NoError(t, err, "other chargers are unaffected")
}

func TestPayloadTruncatedInEvents(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	ws := h.rawConnect(f)
	ans := call(t, ws, "dt1", "DataTransfer", map[string]any{"vendorId": "x", "data": strings.Repeat("z", 20<<10)})
	assert.Equal(t, 3, int(mustInt(t, ans[0])))
	h.flush()
	var truncated bool
	var size int
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT (payload->>'_truncated')::boolean, octet_length(payload::text)
		FROM charger_events WHERE charger_id = $1 AND action = 'DataTransfer' AND direction = 'in'`, f.id).Scan(&truncated, &size))
	assert.True(t, truncated)
	assert.Less(t, size, 200)
}

func TestInboundFloodLimited(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	other := h.charger(chargerOpt{simulated: true})
	oc := h.connect(other)
	ws := h.rawConnect(f)

	const n = 400
	go func() {
		for i := range n {
			if ws.WriteJSON([]any{2, fmt.Sprintf("f%d", i), "Heartbeat", map[string]any{}}) != nil {
				return
			}
		}
	}()
	limited := 0
	var closeErr *websocket.CloseError
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			errors.As(err, &closeErr)
			break
		}
		if strings.Contains(string(data), "Rate limit exceeded") {
			limited++
		}
	}
	assert.Positive(t, limited, "calls over the rate get a CALLERROR")
	require.NotNil(t, closeErr, "sustained abuse closes the connection")
	assert.Equal(t, websocket.ClosePolicyViolation, closeErr.Code)
	h.waitDisconnected(f.id)
	h.flush()
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'message_flood'`, f.id))
	assert.Less(t, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'Heartbeat'
		AND direction = 'in'`, f.id), n/2, "refused frames are not stored one by one")

	_, err := oc.cp.Heartbeat()
	require.NoError(t, err, "the flood did not starve other chargers")
}

func TestManyChargersConcurrently(t *testing.T) {
	h := newHarness(t).start()
	const n = 20
	fs := make([]fixture, n)
	for i := range fs {
		fs[i] = h.charger(chargerOpt{simulated: true})
	}
	var wg sync.WaitGroup
	for _, f := range fs {
		wg.Go(func() {
			c, err := h.dial(f.identity, f.identity, f.password)
			if !assert.NoError(t, err) {
				return
			}
			_, err = c.cp.BootNotification("M", "V")
			assert.NoError(t, err)
			_, err = c.cp.Heartbeat()
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	require.Eventually(t, func() bool { return h.count(`SELECT count(*) FROM chargers WHERE connected`) == n },
		5*time.Second, 10*time.Millisecond)
	assert.Len(t, h.g.reg.currentAll(), n)
}

func TestNoSecretsInLogsOrEvents(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	h.refusedWith("/ocpp/"+f.identity, basic(f.identity, "Wr0ng-Secret-Pw"))
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	_, err := c.cp.Authorize(tagA)
	require.NoError(t, err)
	tx := startTx(t, c, 1, tagA, 0, t0).TransactionId
	require.NoError(t, h.g.RemoteStart(h.ctx, f.id, 1, tagB))
	_, err = c.cp.StopTransaction(10, dt(t0.Add(time.Minute)), tx)
	require.NoError(t, err)
	c.stop()
	h.waitDisconnected(f.id)
	h.flush()

	logs := h.logs.String()
	for _, secret := range []string{f.password, "Wr0ng-Secret-Pw", tagA, tagB,
		"Basic " + strings.TrimPrefix(basic(f.identity, f.password).Get("Authorization"), "Basic ")} {
		assert.NotContains(t, logs, secret)
		assert.Zero(t, h.count(`SELECT count(*) FROM charger_events WHERE payload::text LIKE '%' || $1 || '%'`, secret))
	}
}
