package ocpp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
)

// --- R95(a): panics never end the process -----------------------------------

func TestSinkPanicIsRecovered(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	h.sink.panicOn("started")
	h.sink.panicOn("status")
	h.sink.panicOn("connected")
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	conf := startTx(t, c, 1, tagA, 0, t0)
	assert.Equal(t, types.AuthorizationStatusAccepted, conf.IdTagInfo.Status, "stored, so still confirmed")
	_, err := c.cp.StatusNotification(1, core.NoError, core.ChargePointStatusCharging)
	require.NoError(t, err)
	_, err = c.cp.Heartbeat()
	require.NoError(t, err, "the process and the connection survive")
	logs := h.logs.String()
	assert.Contains(t, logs, "panic")
	assert.NotContains(t, logs, tagA, "no id tags in the panic log")
}

func TestHandlerPanicAnswersInternalError(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.g.testHookHandler.Store(ptr(func(action string) {
		if action == "MeterValues" {
			panic("handler panicked (test)")
		}
	}))
	_, err := c.cp.MeterValues(1, []types.MeterValue{meterValue(t0, types.SampledValue{Value: "1"})})
	require.Error(t, err)
	assert.Equal(t, ocppj.InternalError, ocppCode(t, err))
	_, err = c.cp.Heartbeat()
	require.NoError(t, err, "the next message is served")
}

// --- R95(b)(c): connection sink calls in order ------------------------------

func TestConnectionSinkCallsInOrder(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	h.sink.slow("disconnected", 300*time.Millisecond)
	a := h.connect(f)
	a.stop()
	// As soon as A is no longer current, B connects.
	require.Eventually(t, func() bool { return h.g.reg.current(f.id) == nil }, 5*time.Second, time.Millisecond)
	b, err := h.dial(f.identity, f.identity, f.password)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(h.sink.connectionLog()) == 3 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"connected", "disconnected", "connected"}, h.sink.connectionLog())
	h.waitConnected(f.id)
	assert.True(t, h.connected(f.id), "online at the end")
	_ = b
}

func TestNoDisconnectForUnannouncedConnection(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	_, err := h.pool.Exec(h.ctx, `ALTER TABLE charger_connections RENAME TO charger_connections_away`)
	require.NoError(t, err)
	_, _ = h.dial(f.identity, f.identity, f.password)
	require.Eventually(t, func() bool { return strings.Contains(h.logs.String(), "could not record a connection") },
		5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool { return h.g.reg.current(f.id) == nil }, 5*time.Second, 10*time.Millisecond)
	_, err = h.pool.Exec(h.ctx, `ALTER TABLE charger_connections_away RENAME TO charger_connections`)
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, h.sink.connectionLog(), "the sink never heard of it, so no OnDisconnected")
}

// --- R95(d): one handler at a time per connection ----------------------------

func TestPipelinedStartsAreSerialised(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	ws := h.rawConnect(f)
	const n = 8
	for i := range n {
		require.NoError(t, ws.WriteJSON([]any{2, fmt.Sprintf("s%d", i), "StartTransaction", map[string]any{
			"connectorId": 1, "idTag": tagA, "meterStart": i, "timestamp": t0.Add(time.Duration(i) * time.Second).Format(time.RFC3339)}}))
	}
	accepted := 0
	for i := range n {
		ans := readAnswer(t, ws, fmt.Sprintf("s%d", i)) // answers come back in order
		require.Equal(t, 3, int(mustInt(t, ans[0])))
		if strings.Contains(string(ans[2]), `"Accepted"`) {
			accepted++
		}
	}
	assert.Equal(t, 1, accepted, "the rest are ConcurrentTx")
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Len(t, h.sink.of("started"), 1)
}

// --- R95(e): connection cap --------------------------------------------------

func TestMaxConnections(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.OCPPMaxConnections = 2 }).start()
	a, b, c := h.charger(chargerOpt{simulated: true}), h.charger(chargerOpt{simulated: true}), h.charger(chargerOpt{simulated: true})
	ca := h.connect(a)
	h.connect(b)
	status, _, hdr := h.refusedWith("/ocpp/"+c.identity, basic(c.identity, c.password))
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.NotEmpty(t, hdr.Get("Retry-After"))
	ca.stop()
	h.waitDisconnected(a.id)
	h.connect(c)
}

// --- R94: the auth-failure limiter -------------------------------------------

func TestAuthLimiter_SiblingChargerAtSameIPNotBlocked(t *testing.T) {
	h := newHarness(t).start()
	bad, sibling := h.charger(chargerOpt{simulated: true}), h.charger(chargerOpt{simulated: true})
	for range authFailLimit {
		status, _, _ := h.refusedWith("/ocpp/"+bad.identity, basic(bad.identity, "old-password"))
		require.Equal(t, http.StatusUnauthorized, status)
	}
	status, _, _ := h.refusedWith("/ocpp/"+bad.identity, basic(bad.identity, bad.password))
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.True(t, h.mr.Exists(authFailPrefix+"127.0.0.1:"+bad.id.String()))
	h.connect(sibling) // same IP, other charger
}

func TestAuthLimiter_UnknownIdentitiesShareOneBucket(t *testing.T) {
	h := newHarness(t).start()
	known := h.charger(chargerOpt{simulated: true})
	for i := range authFailLimit {
		id := fmt.Sprintf("GHOST-%02d", i)
		status, _, _ := h.refusedWith("/ocpp/"+id, basic(id, "x"))
		require.Equal(t, http.StatusUnauthorized, status)
	}
	status, _, _ := h.refusedWith("/ocpp/GHOST-99", basic("GHOST-99", "x"))
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.True(t, h.mr.Exists(authFailPrefix+"127.0.0.1:unknown"))
	for _, k := range h.mr.Keys() {
		assert.NotContains(t, k, "GHOST", "an unknown identity is never stored")
	}
	h.connect(known)
}

func TestAuthLimiter_InsecureTransportCounted(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.Env = "production"; c.AllowSimulatedChargers = false }).start()
	f := h.charger(chargerOpt{})
	for range authFailLimit {
		status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password))
		require.Equal(t, http.StatusForbidden, status)
	}
	status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password))
	assert.Equal(t, http.StatusTooManyRequests, status)
	h.flush()
	assert.Equal(t, authFailLimit, h.count(`SELECT count(*) FROM charger_events WHERE action = 'insecure_transport_refused'`),
		"refused requests stop growing charger_events")
}

// failExpire makes every EXPIRE-family command fail, as a broken Redis would.
type failExpire struct{}

func (failExpire) DialHook(next redis.DialHook) redis.DialHook { return next }
func (failExpire) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.Contains(strings.ToLower(cmd.Name()), "expire") {
			return errors.New("expire failed (test)")
		}
		return next(ctx, cmd)
	}
}
func (failExpire) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, c := range cmds {
			if strings.Contains(strings.ToLower(c.Name()), "expire") {
				return errors.New("expire failed (test)")
			}
		}
		return next(ctx, cmds)
	}
}

func TestAuthLimiter_NeverPermanentWhenExpireFails(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	key := authFailPrefix + "127.0.0.1:" + f.id.String()

	// A counter left without a TTL (as a failed PEXPIRE after INCR used to leave).
	h.mr.Set(key, "99")
	status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password))
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.Positive(t, h.mr.TTL(key), "repaired: it expires")
	h.mr.FastForward(authFailWindow + time.Second)
	h.connect(f)

	// With EXPIRE failing, failures are not counted rather than counted forever.
	h.rdb.AddHook(failExpire{})
	g := h.charger(chargerOpt{simulated: true})
	for range authFailLimit + 2 {
		status, _, _ := h.refusedWith("/ocpp/"+g.identity, basic(g.identity, "wrong"))
		require.Equal(t, http.StatusUnauthorized, status)
	}
	for _, k := range h.mr.Keys() {
		if strings.HasPrefix(k, authFailPrefix) {
			assert.Positive(t, h.mr.TTL(k), "%s has no TTL", k)
		}
	}
	h.connect(g)
}
