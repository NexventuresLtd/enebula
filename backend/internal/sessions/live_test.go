package sessions_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// changeLog records OnChange calls with the session's state and energy as a
// separate connection reads them at that moment (a listener must not do
// I/O; this one does, to prove the change had committed).
type changeLog struct {
	mu   sync.Mutex
	seen []string // "<state>/<energy>"
	ids  []uuid.UUID
}

func (l *changeLog) all() ([]uuid.UUID, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]uuid.UUID(nil), l.ids...), append([]string(nil), l.seen...)
}

// TestOnChange_AfterEveryCommittedChange: the hook hears every state change
// and billed tick, and only once it is visible to other connections.
func TestOnChange_AfterEveryCommittedChange(t *testing.T) {
	log := &changeLog{}
	var e *env
	e = newEnv(t, func(o *sessions.Options) {
		pool := o.Pool
		o.OnChange = func(id uuid.UUID) {
			var (
				state  string
				energy int64
			)
			_ = pool.QueryRow(context.Background(), `SELECT state, energy_wh FROM charging_sessions WHERE id = $1`, id).
				Scan(&state, &energy)
			log.mu.Lock()
			defer log.mu.Unlock()
			log.ids = append(log.ids, id)
			log.seen = append(log.seen, state+"/"+itoa(energy))
		}
	})
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 71)
	e.meter(s, 71, 1000+1500)
	r := e.stop(c.token, id)
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	e.settle()
	e.stopTx(s, 71, 1000+2000, "Remote")

	ids, seen := log.all()
	for _, got := range ids {
		assert.Equal(t, id, got)
	}
	for _, want := range []string{"authorized/0", "start_requested/0", "starting/0", "charging/0", "charging/1500",
		"stop_requested/1500", "stopping/1500", "completed/2000"} {
		assert.Contains(t, seen, want, "every committed change is announced, after its commit")
	}
}

func TestOnChange_PanickingListenerIsHarmless(t *testing.T) {
	e := newEnv(t, func(o *sessions.Options) { o.OnChange = func(uuid.UUID) { panic("listener boom") } })
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 72)
	e.meter(s, 72, 1000+1000)
	assert.Equal(t, sessions.StateCharging, e.state(id))
}

// live is the realtime stack over the sessions env: hub, relay, bridge and
// the HTTP routes on a real listener.
type live struct {
	e    *env
	hub  *realtime.Hub
	addr string
}

func newLive(t *testing.T) *live {
	t.Helper()
	var bridge *realtime.Bridge
	e := newEnv(t, func(o *sessions.Options) { o.OnChange = func(id uuid.UUID) { bridge.SessionChanged(id) } })
	st, err := stations.NewService(stations.Options{Pool: e.pool, Clock: e.clk})
	require.NoError(t, err)
	logger := zerolog.New(io.Discard)
	hub, err := realtime.NewHub(realtime.Options{Clock: e.clk, Log: logger,
		Access: realtime.DBAccess{Identity: e.ids, Sessions: e.svc, Stations: st, OfflineAfter: e.cfg.OfflineAfter}})
	require.NoError(t, err)
	relay := realtime.NewRelay(logger, 0)
	bridge = realtime.NewBridge(hub, relay, e.svc,
		realtime.StationConnectors{Pool: e.pool, Stations: st, OfflineAfter: e.cfg.OfflineAfter})
	ctx, cancel := context.WithCancel(context.Background())
	relayDone := make(chan struct{})
	go func() { defer close(relayDone); relay.Run(ctx) }()

	rdb := redis.NewClient(&redis.Options{Addr: e.mr.Addr()})
	tickets, err := realtime.NewTickets(rdb, 0)
	require.NoError(t, err)
	app := server.New(server.Deps{Cfg: e.cfg, Pool: e.pool, Redis: rdb, Clock: e.clk, Logger: &logger},
		identity.Mount(e.ids), sessions.Mount(e.svc, rdb),
		realtime.Mount(realtime.MountOptions{Hub: hub, Tickets: tickets, Origins: []string{"http://localhost:5173"}, Limiter: rdb}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		assert.NoError(t, hub.Close(sctx))
		assert.NoError(t, app.ShutdownWithContext(sctx))
		cancel()
		<-relayDone
		_ = rdb.Close()
	})
	// The REST requests of these tests go to the same app.
	e.app = app
	return &live{e: e, hub: hub, addr: ln.Addr().String()}
}

// ticket asks POST /ws/ticket with token.
func (l *live) ticket(t *testing.T, token string) resp {
	t.Helper()
	return l.e.request(http.MethodPost, "/api/v1/ws/ticket", token, nil, nil)
}

type liveFrame struct {
	Topic string          `json:"topic"`
	Type  string          `json:"type"`
	Seq   int64           `json:"seq"`
	Data  json.RawMessage `json:"data"`
}

func (f liveFrame) data() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(f.Data, &m)
	return m
}

type liveConn struct {
	t       *testing.T
	c       *websocket.Conn
	lastSeq int64
}

func (l *live) dial(t *testing.T, token string) *liveConn {
	t.Helper()
	r := l.ticket(t, token)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	tk, _ := r.data()["ticket"].(string)
	require.NotEmpty(t, tk)
	c, res, err := websocket.DefaultDialer.Dial("ws://"+l.addr+"/api/v1/ws?ticket="+tk,
		http.Header{"Origin": {"http://localhost:5173"}})
	require.NoError(t, err)
	_ = res.Body.Close()
	t.Cleanup(func() { _ = c.Close() })
	return &liveConn{t: t, c: c}
}

func (c *liveConn) next() liveFrame {
	c.t.Helper()
	require.NoError(c.t, c.c.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, raw, err := c.c.ReadMessage()
	require.NoError(c.t, err)
	var f liveFrame
	require.NoError(c.t, json.Unmarshal(raw, &f))
	require.Greater(c.t, f.Seq, c.lastSeq, "seq grows on every frame")
	c.lastSeq = f.Seq
	return f
}

func (c *liveConn) send(op, topic string) liveFrame {
	c.t.Helper()
	require.NoError(c.t, c.c.WriteJSON(map[string]string{"op": op, "topic": topic}))
	return c.next()
}

// until reads session.updated events until one equals want (the REST
// resource read after the change), and checks each is a whole resource.
func (c *liveConn) until(topic string, want map[string]any) {
	c.t.Helper()
	for {
		f := c.next()
		require.Equal(c.t, topic, f.Topic)
		require.Equal(c.t, "session.updated", f.Type)
		got := f.data()
		require.Len(c.t, got, len(want), "a session event is the whole REST resource: %s", f.Data)
		if assert.ObjectsAreEqual(want, got) {
			return
		}
	}
}

// TestLive_SessionUpdatedIsTheRESTResource: after each change visible over
// REST, the subscriber receives session.updated carrying exactly what GET
// /charging/sessions/:id returns.
func TestLive_SessionUpdatedIsTheRESTResource(t *testing.T) {
	l := newLive(t)
	e := l.e
	s := e.site()
	c := e.customer(5000)
	id := e.charging(s, c, 81)
	topic := realtime.SessionTopic(id)

	ws := l.dial(t, c.token)
	ack := ws.send("subscribe", topic)
	require.Equal(t, "subscribed", ack.Type, "%s", ack.Data)

	e.meter(s, 81, 1000+1200)
	g := e.get(c.token, id)
	require.Equal(t, http.StatusOK, g.status)
	require.EqualValues(t, 1200, g.data()["energy_wh"])
	ws.until(topic, g.data())

	r := e.stop(c.token, id)
	require.Equal(t, http.StatusAccepted, r.status, "%s", r.raw)
	e.settle()
	g = e.get(c.token, id)
	require.Equal(t, "stopping", g.data()["state"])
	ws.until(topic, g.data())

	e.stopTx(s, 81, 1000+1500, "Remote")
	g = e.get(c.token, id)
	require.Equal(t, "completed", g.data()["state"])
	ws.until(topic, g.data())
}

// TestLive_TopicAuthorisation: a customer cannot follow another customer's
// session or user topic; in-scope staff get the session without its owner's
// wallet; any signed-in user may follow a public station.
func TestLive_TopicAuthorisation(t *testing.T) {
	l := newLive(t)
	e := l.e
	s := e.site()
	alice, bob := e.customer(5000), e.customer(5000)
	id := e.charging(s, alice, 82)

	ws := l.dial(t, bob.token)
	for _, topic := range []string{realtime.SessionTopic(id), realtime.UserTopic(alice.id)} {
		f := ws.send("subscribe", topic)
		require.Equal(t, "error", f.Type, topic)
		assert.Equal(t, "forbidden_topic", f.data()["code"])
	}
	f := ws.send("subscribe", realtime.StationTopic(s.stationID))
	assert.Equal(t, "subscribed", f.Type, "station status is public")
	f = ws.send("subscribe", realtime.StationTopic(uuid.New()))
	assert.Equal(t, "forbidden_topic", f.data()["code"], "an unknown station")

	// Operations staff (chargers:read, every organization) get the limited form.
	support := l.dial(t, e.staff(identity.RoleOperationsManager))
	require.Equal(t, "subscribed", support.send("subscribe", realtime.SessionTopic(id)).Type)
	owner := l.dial(t, alice.token)
	require.Equal(t, "subscribed", owner.send("subscribe", realtime.SessionTopic(id)).Type)
	e.meter(s, 82, 1000+700)
	g := e.get(alice.token, id)
	owner.until(realtime.SessionTopic(id), g.data())
	for {
		sf := support.next()
		require.Equal(t, "session.updated", sf.Type)
		assert.NotContains(t, sf.data(), "wallet", "staff never see the customer's wallet")
		if sf.data()["energy_wh"] == float64(700) {
			break
		}
	}

	// A partner of another organization is out of scope.
	other := e.staff(identity.RolePartnerAdmin)
	pw := l.dial(t, other)
	assert.Equal(t, "forbidden_topic", pw.send("subscribe", realtime.SessionTopic(id)).data()["code"])
}

func TestLive_TicketNeedsAnActiveSignedInUser(t *testing.T) {
	l := newLive(t)
	e := l.e
	r := l.ticket(t, "")
	assert.Equal(t, http.StatusUnauthorized, r.status)
	r = l.ticket(t, "not-a-token")
	assert.Equal(t, http.StatusUnauthorized, r.status)

	c := e.customer(0)
	r = l.ticket(t, c.token)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Len(t, r.data(), 1, "the reply is {ticket} only")
	tk, _ := r.data()["ticket"].(string)
	for _, key := range e.mr.Keys() {
		assert.NotContains(t, key, tk, "Redis never holds the ticket itself")
	}

	e.exec(`UPDATE users SET suspended = true, suspended_at = now() WHERE id = $1`, c.id)
	r = l.ticket(t, c.token)
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "account_suspended", r.code())

	// A ticket obtained before the suspension no longer opens a socket.
	_, res, err := websocket.DefaultDialer.Dial("ws://"+l.addr+"/api/v1/ws?ticket="+tk, nil)
	require.Error(t, err)
	require.NotNil(t, res)
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusForbidden, res.StatusCode)
	assert.True(t, strings.Contains(string(body), "account_suspended"), "%s", body)
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
