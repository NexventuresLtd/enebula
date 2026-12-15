package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// captured is a ScopedPublisher that records what it is given.
type captured struct {
	mu     sync.Mutex
	events []event
}

type event struct {
	topic, typ    string
	full, limited json.RawMessage
}

func (c *captured) Publish(_ context.Context, topic, typ string, data any) error {
	return c.PublishScoped(context.Background(), topic, typ, data, data)
}

func (c *captured) PublishScoped(_ context.Context, topic, typ string, full, limited any) error {
	f, err := json.Marshal(full)
	if err != nil {
		return err
	}
	l, err := json.Marshal(limited)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, event{topic: topic, typ: typ, full: f, limited: l})
	return nil
}

func (c *captured) take() []event {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.events
	c.events = nil
	return out
}

// recordingSink records the calls the bridge passes on.
type recordingSink struct {
	ocpp.NoopSink
	mu    sync.Mutex
	calls []string
	err   error
}

func (s *recordingSink) note(call string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
	return s.err
}

func (s *recordingSink) OnConnected(context.Context, uuid.UUID) error { return s.note("connected") }
func (s *recordingSink) OnDisconnected(context.Context, uuid.UUID) error {
	return s.note("disconnected")
}
func (s *recordingSink) OnStatus(_ context.Context, _ uuid.UUID, _ int, status, _ string, _ time.Time) error {
	return s.note("status:" + status)
}

type bridgeEnv struct {
	t       *testing.T
	pub     *captured
	bridge  *realtime.Bridge
	jobs    chan string
	station uuid.UUID
	charger uuid.UUID
	conn    [3]uuid.UUID
	exec    func(sql string, args ...any)
}

func newBridgeEnv(t *testing.T, ss realtime.SessionSource) *bridgeEnv {
	t.Helper()
	pool := dbtest.New(t)
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	st, err := stations.NewService(stations.Options{Pool: pool, Clock: clk})
	require.NoError(t, err)
	b := &bridgeEnv{t: t, pub: &captured{}, jobs: make(chan string, 64)}
	b.exec = func(sql string, args ...any) {
		_, err := pool.Exec(context.Background(), sql, args...)
		require.NoError(t, err)
	}
	ctx := context.Background()
	var org uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO organizations (name, kind) VALUES ('Dove', 'partner') RETURNING id`).Scan(&org))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO stations (organization_id, name, lat, lng)
		VALUES ($1, 'Dove Hotel', -1.9441, 30.0619) RETURNING id`, org).Scan(&b.station))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO chargers (station_id, identity, rated_kw, is_simulated, connected, last_seen_at)
		VALUES ($1, 'SIM-1', 7, true, true, $2) RETURNING id`, b.station, clk.Now()).Scan(&b.charger))
	for no, typ := range map[int]string{1: "GBT_AC", 2: "TYPE2"} {
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO connectors (charger_id, connector_no, type, ocpp_status)
			VALUES ($1, $2, $3, 'Available') RETURNING id`, b.charger, no, typ).Scan(&b.conn[no]))
	}
	relay := realtime.NewRelay(zerolog.New(io.Discard), 0)
	realtime.SetAfterJob(relay, func(key string, err error) {
		assert.NoError(t, err)
		b.jobs <- key
	})
	rctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); relay.Run(rctx) }()
	t.Cleanup(func() { cancel(); <-done })
	b.bridge = realtime.NewBridge(b.pub, relay, ss,
		realtime.StationConnectors{Pool: pool, Stations: st, OfflineAfter: 90 * time.Second})
	return b
}

func (b *bridgeEnv) waitJob() {
	b.t.Helper()
	select {
	case <-b.jobs:
	case <-time.After(waitFor):
		b.t.Fatal("the relay job did not run")
	}
}

func (b *bridgeEnv) statuses() map[uuid.UUID]realtime.ConnectorStatus {
	b.t.Helper()
	out := map[uuid.UUID]realtime.ConnectorStatus{}
	for _, ev := range b.pub.take() {
		require.Equal(b.t, realtime.StationTopic(b.station), ev.topic)
		require.Equal(b.t, realtime.TypeConnectorStatus, ev.typ)
		var cs realtime.ConnectorStatus
		require.NoError(b.t, json.Unmarshal(ev.full, &cs))
		var raw map[string]any
		require.NoError(b.t, json.Unmarshal(ev.full, &raw))
		for _, private := range []string{"identity", "charger_id", "ocpp_status", "user_id", "id_tag"} {
			assert.NotContains(b.t, raw, private)
		}
		out[cs.ConnectorID] = cs
	}
	return out
}

// TestBridge_ConnectorStatusAfterTheGatewayCommitted: the wrapped sink
// passes every call on, then announces the public (mapped) status of the
// connector(s) on station:<id>.
func TestBridge_ConnectorStatusAfterTheGatewayCommitted(t *testing.T) {
	b := newBridgeEnv(t, nil)
	next := &recordingSink{err: errors.New("sink failed")}
	sink := b.bridge.Sink(next)

	// The gateway stores the status, then calls its sink.
	b.exec(`UPDATE connectors SET ocpp_status = 'Charging' WHERE id = $1`, b.conn[1])
	err := sink.OnStatus(context.Background(), b.charger, 1, "Charging", "NoError", time.Now())
	assert.EqualError(t, err, "sink failed", "the wrapped sink's answer is kept")
	next.mu.Lock()
	next.err = nil
	next.mu.Unlock()
	b.waitJob()
	got := b.statuses()
	require.Len(t, got, 1)
	cs := got[b.conn[1]]
	assert.Equal(t, stations.StatusCharging, cs.Status)
	assert.Equal(t, b.station, cs.StationID)
	assert.Equal(t, 1, cs.Number)
	assert.Equal(t, stations.ConnectorType("GBT_AC"), cs.Type)
	assert.True(t, cs.StatusVerified)
	assert.True(t, cs.Simulated)

	// The charger goes away: every connector is announced offline.
	b.exec(`UPDATE chargers SET connected = false WHERE id = $1`, b.charger)
	require.NoError(t, sink.OnDisconnected(context.Background(), b.charger))
	b.waitJob()
	got = b.statuses()
	require.Len(t, got, 2)
	for _, cs := range got {
		assert.Equal(t, stations.StatusOffline, cs.Status)
		assert.False(t, cs.StatusVerified)
	}

	// A disabled connector is not public and is never announced.
	b.exec(`UPDATE chargers SET connected = true WHERE id = $1`, b.charger)
	b.exec(`UPDATE connectors SET enabled = false WHERE id = $1`, b.conn[2])
	require.NoError(t, sink.OnConnected(context.Background(), b.charger))
	b.waitJob()
	got = b.statuses()
	assert.Len(t, got, 1)
	assert.Contains(t, got, b.conn[1])

	next.mu.Lock()
	assert.Equal(t, []string{"status:Charging", "disconnected", "connected"}, next.calls)
	next.mu.Unlock()

	// An unknown charger announces nothing.
	require.NoError(t, b.bridge.Sink(nil).OnStatus(context.Background(), uuid.New(), 0, "Available", "", time.Now()))
	b.waitJob()
	assert.Empty(t, b.pub.take())
}

// fakeSessions is a SessionSource.
type fakeSessions struct{ missing bool }

func (f fakeSessions) Resource(_ context.Context, id uuid.UUID) (any, any, error) {
	if f.missing {
		return nil, nil, sessions.ErrSessionNotFound
	}
	return map[string]any{"id": id, "wallet": map[string]int{"available_rwf": 5}}, map[string]any{"id": id}, nil
}

func TestBridge_SessionAndPaymentEvents(t *testing.T) {
	b := newBridgeEnv(t, fakeSessions{})
	id := uuid.New()
	b.bridge.SessionChanged(id)
	b.waitJob()
	evs := b.pub.take()
	require.Len(t, evs, 1)
	assert.Equal(t, realtime.SessionTopic(id), evs[0].topic)
	assert.Equal(t, realtime.TypeSessionUpdated, evs[0].typ)
	assert.Contains(t, string(evs[0].full), "wallet")
	assert.NotContains(t, string(evs[0].limited), "wallet")

	user := uuid.New()
	p := payments.Payment{ID: uuid.New(), UserID: user, Reference: "EBC-1", AmountRWF: 5000, Status: payments.StatusSuccessful,
		Phone: "+250788123456", ProviderRef: "np-secret-ref"}
	b.bridge.PaymentChanged(p)
	evs = b.pub.take()
	require.Len(t, evs, 1)
	assert.Equal(t, realtime.UserTopic(user), evs[0].topic, "a payment goes to its owner only")
	assert.Equal(t, realtime.TypePaymentUpdated, evs[0].typ)
	assert.NotContains(t, string(evs[0].full), "np-secret-ref")
	assert.NotContains(t, string(evs[0].full), "788123456")

	gone := newBridgeEnv(t, fakeSessions{missing: true})
	gone.bridge.SessionChanged(id)
	gone.waitJob()
	assert.Empty(t, gone.pub.take(), "a session that does not exist announces nothing")
}
