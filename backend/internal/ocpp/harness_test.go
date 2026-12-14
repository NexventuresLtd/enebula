package ocpp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	ocpp16 "github.com/lorenzodonini/ocpp-go/ocpp1.6"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/stations"
)

// t0 is the fake clock's start.
var t0 = time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

// syncBuffer captures logs safely from many goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// sinkCall is one recorded SessionSink call.
type sinkCall struct {
	kind      string
	chargerID uuid.UUID
	connector int
	status    string
	errCode   string
	start     StartTx
	meter     MeterSample
	stop      StopTx
}

// recSink records calls and can be told to fail, panic or be slow.
type recSink struct {
	mu    sync.Mutex
	calls []sinkCall
	fail  map[string]bool
	panic map[string]bool
	delay map[string]time.Duration // sleep BEFORE recording the call
	// slowCharger: every call for this charger sleeps slowBy first.
	slowCharger uuid.UUID
	slowBy      time.Duration
	// onEnter is called when a call starts (before any delay).
	onEnter func(kind string, id uuid.UUID)
}

func (s *recSink) slowFor(id uuid.UUID, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slowCharger, s.slowBy = id, d
}

func (s *recSink) add(c sinkCall) error {
	s.mu.Lock()
	d, p, enter := s.delay[c.kind], s.panic[c.kind], s.onEnter
	if c.chargerID == s.slowCharger {
		d += s.slowBy
	}
	s.mu.Unlock()
	if enter != nil {
		enter(c.kind, c.chargerID)
	}
	if d > 0 {
		time.Sleep(d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, c)
	if p {
		panic("sink " + c.kind + " panicked (test)")
	}
	if s.fail[c.kind] {
		return fmt.Errorf("sink %s failed (test)", c.kind)
	}
	return nil
}

func (s *recSink) panicOn(kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.panic == nil {
		s.panic = map[string]bool{}
	}
	s.panic[kind] = true
}

func (s *recSink) slow(kind string, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.delay == nil {
		s.delay = map[string]time.Duration{}
	}
	s.delay[kind] = d
}

// connectionLog is the ordered list of connected/disconnected calls.
func (s *recSink) connectionLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.calls {
		if c.kind == "connected" || c.kind == "disconnected" {
			out = append(out, c.kind)
		}
	}
	return out
}

func (s *recSink) failOn(kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail == nil {
		s.fail = map[string]bool{}
	}
	s.fail[kind] = true
}

func (s *recSink) of(kind string) []sinkCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []sinkCall
	for _, c := range s.calls {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

func (s *recSink) OnConnected(_ context.Context, id uuid.UUID) error {
	return s.add(sinkCall{kind: "connected", chargerID: id})
}
func (s *recSink) OnDisconnected(_ context.Context, id uuid.UUID) error {
	return s.add(sinkCall{kind: "disconnected", chargerID: id})
}
func (s *recSink) OnStatus(_ context.Context, id uuid.UUID, n int, status, code string, _ time.Time) error {
	return s.add(sinkCall{kind: "status", chargerID: id, connector: n, status: status, errCode: code})
}
func (s *recSink) OnTransactionStarted(_ context.Context, st StartTx) error {
	return s.add(sinkCall{kind: "started", chargerID: st.ChargerID, start: st})
}
func (s *recSink) OnMeter(_ context.Context, m MeterSample) error {
	return s.add(sinkCall{kind: "meter", chargerID: m.ChargerID, meter: m})
}
func (s *recSink) OnTransactionStopped(_ context.Context, st StopTx) error {
	return s.add(sinkCall{kind: "stopped", chargerID: st.ChargerID, stop: st})
}

// countingVerifier counts password checks (to prove the limiter skips them
// and that unknown and known identities cost the same).
type countingVerifier struct {
	inner PasswordVerifier
	n     atomic.Int64
}

func (v *countingVerifier) VerifyChargerPassword(ctx context.Context, identity, password string) (bool, error) {
	v.n.Add(1)
	return v.inner.VerifyChargerPassword(ctx, identity, password)
}

type harness struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	svc    *stations.Service
	mr     *miniredis.Miniredis
	rdb    *redis.Client
	clk    *clock.Fake
	sink   *recSink
	logs   *syncBuffer
	cfg    config.Config
	ver    *countingVerifier
	g      *Gateway
	tick   chan time.Time
	cancel context.CancelFunc
	done   chan error
	seq    int
}

// newHarness builds (but does not start) a gateway on a fresh database.
// mutate adjusts the configuration first.
func newHarness(t *testing.T, mutate ...func(*config.Config)) *harness {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	svc, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	cfg := config.Config{
		Env: "development", OCPPAddr: "127.0.0.1:0", OfflineAfter: 90 * time.Second, HeartbeatInterval: 30 * time.Second,
		AllowSimulatedChargers: true, OCPPCommandTimeout: 1500 * time.Millisecond,
	}
	cfg.OCPPTrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")}
	for _, m := range mutate {
		m(&cfg)
	}
	h := &harness{t: t, ctx: context.Background(), pool: pool, svc: svc, mr: mr, rdb: rdb,
		clk: clock.NewFake(t0), sink: &recSink{}, logs: &syncBuffer{}, cfg: cfg, tick: make(chan time.Time)}
	h.ver = &countingVerifier{inner: svc}
	h.g = New(Deps{Pool: pool, Cfg: cfg, Clock: h.clk, Sink: h.sink, Redis: rdb,
		Log: zerolog.New(h.logs).Level(zerolog.DebugLevel), Verifier: h.ver})
	h.g.newTicker = func(time.Duration) (<-chan time.Time, func()) { return h.tick, func() {} }
	return h
}

// start runs the gateway until the test ends.
func (h *harness) start() *harness {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan error, 1)
	go func() { h.done <- h.g.Start(ctx) }()
	select {
	case <-h.g.Ready():
	case err := <-h.done:
		h.t.Fatalf("gateway did not start: %v", err)
	case <-time.After(10 * time.Second):
		h.t.Fatal("gateway did not start in time")
	}
	h.t.Cleanup(h.stop)
	return h
}

// stop shuts the gateway down and waits for Start to return.
func (h *harness) stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	select {
	case err := <-h.done:
		require.NoError(h.t, err)
	case <-time.After(20 * time.Second):
		h.t.Error("gateway did not stop in time")
	}
	h.cancel = nil
}

func (h *harness) url() string { return "ws://" + h.g.Addr() + "/ocpp" }

// fixture is a charger created through the stations service.
type fixture struct {
	id         uuid.UUID
	identity   string
	password   string
	org        uuid.UUID
	connectors map[int]uuid.UUID
}

type chargerOpt struct {
	simulated  bool
	disabled   bool
	connectors []int
}

func (h *harness) charger(opt chargerOpt) fixture {
	h.t.Helper()
	h.seq++
	name := fmt.Sprintf("Hotel %d %s", h.seq, uuid.NewString()[:8])
	org, err := h.svc.CreateOrganization(h.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(h.t, err)
	lat, lng := -1.9441, 30.0619
	st, err := h.svc.CreateStation(h.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org.ID, Name: name + " Station", Lat: &lat, Lng: &lng})
	require.NoError(h.t, err)
	if opt.connectors == nil {
		opt.connectors = []int{1}
	}
	var cins []stations.ConnectorInput
	for _, n := range opt.connectors {
		cins = append(cins, stations.ConnectorInput{ConnectorNo: n, Type: stations.ConnectorGBTAC})
	}
	enabled := !opt.disabled
	identity := fmt.Sprintf("CP-%d-%s", h.seq, strings.ToUpper(uuid.NewString()[:6]))
	ch, pw, err := h.svc.CreateCharger(h.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: identity, Protocol: "ocpp1.6", IsSimulated: opt.simulated, RatedKW: 7,
		Enabled: &enabled, Connectors: cins})
	require.NoError(h.t, err)
	f := fixture{id: ch.ID, identity: identity, password: pw, org: org.ID, connectors: map[int]uuid.UUID{}}
	for _, c := range ch.Connectors {
		f.connectors[c.ConnectorNo] = c.ID
	}
	return f
}

// fakeCP answers CSMS commands as the test tells it.
type fakeCP struct {
	mu       sync.Mutex
	status   map[string]string        // action -> status to answer
	delay    map[string]time.Duration // action -> delay before answering
	onCall   func(action string)      // called when a command arrives
	received []string
	active   atomic.Int32
	maxSeen  atomic.Int32
}

func newFakeCP() *fakeCP {
	return &fakeCP{status: map[string]string{}, delay: map[string]time.Duration{}}
}

func (f *fakeCP) set(action, status string, delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[action], f.delay[action] = status, delay
}

func (f *fakeCP) answer(action string) string {
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		m := f.maxSeen.Load()
		if n <= m || f.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	f.mu.Lock()
	f.received = append(f.received, action)
	st, d, cb := f.status[action], f.delay[action], f.onCall
	f.mu.Unlock()
	if cb != nil {
		cb(action)
	}
	if d > 0 {
		time.Sleep(d)
	}
	if st == "" {
		st = "Accepted"
	}
	return st
}

func (f *fakeCP) OnChangeAvailability(*core.ChangeAvailabilityRequest) (*core.ChangeAvailabilityConfirmation, error) {
	return core.NewChangeAvailabilityConfirmation(core.AvailabilityStatus(f.answer("ChangeAvailability"))), nil
}
func (f *fakeCP) OnChangeConfiguration(*core.ChangeConfigurationRequest) (*core.ChangeConfigurationConfirmation, error) {
	return core.NewChangeConfigurationConfirmation(core.ConfigurationStatusRejected), nil
}
func (f *fakeCP) OnClearCache(*core.ClearCacheRequest) (*core.ClearCacheConfirmation, error) {
	return core.NewClearCacheConfirmation(core.ClearCacheStatusRejected), nil
}
func (f *fakeCP) OnDataTransfer(*core.DataTransferRequest) (*core.DataTransferConfirmation, error) {
	return core.NewDataTransferConfirmation(core.DataTransferStatusRejected), nil
}
func (f *fakeCP) OnGetConfiguration(*core.GetConfigurationRequest) (*core.GetConfigurationConfirmation, error) {
	return core.NewGetConfigurationConfirmation(nil), nil
}
func (f *fakeCP) OnRemoteStartTransaction(*core.RemoteStartTransactionRequest) (*core.RemoteStartTransactionConfirmation, error) {
	return core.NewRemoteStartTransactionConfirmation(types.RemoteStartStopStatus(f.answer("RemoteStartTransaction"))), nil
}
func (f *fakeCP) OnRemoteStopTransaction(*core.RemoteStopTransactionRequest) (*core.RemoteStopTransactionConfirmation, error) {
	return core.NewRemoteStopTransactionConfirmation(types.RemoteStartStopStatus(f.answer("RemoteStopTransaction"))), nil
}
func (f *fakeCP) OnReset(*core.ResetRequest) (*core.ResetConfirmation, error) {
	return core.NewResetConfirmation(core.ResetStatus(f.answer("Reset"))), nil
}
func (f *fakeCP) OnUnlockConnector(*core.UnlockConnectorRequest) (*core.UnlockConnectorConfirmation, error) {
	return core.NewUnlockConnectorConfirmation(core.UnlockStatusNotSupported), nil
}

// client is an in-process ocpp-go charge point.
type client struct {
	cp   ocpp16.ChargePoint
	fake *fakeCP
	once sync.Once
}

func (c *client) stop() { c.once.Do(c.cp.Stop) }

// dial connects a charge point with Basic credentials (user, password).
func (h *harness) dial(identity, user, password string) (*client, error) {
	wsc := ocppws.NewClient()
	wsc.SetBasicAuth(user, password)
	tc := ocppws.NewClientTimeoutConfig()
	tc.RetryBackOffWaitMinimum = time.Hour // never reconnect on its own in a test
	tc.RetryBackOffRandomRange = 1
	wsc.SetTimeoutConfig(tc)
	cp := ocpp16.NewChargePoint(identity, nil, wsc)
	fake := newFakeCP()
	cp.SetCoreHandler(fake)
	if err := cp.Start(h.url()); err != nil {
		return nil, err
	}
	c := &client{cp: cp, fake: fake}
	h.t.Cleanup(c.stop)
	return c, nil
}

// connect dials as f and waits until the gateway has registered it.
func (h *harness) connect(f fixture) *client {
	h.t.Helper()
	c, err := h.dial(f.identity, f.identity, f.password)
	require.NoError(h.t, err)
	h.waitConnected(f.id)
	return c
}

func (h *harness) waitConnected(id uuid.UUID) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		c := h.g.reg.current(id)
		if c == nil {
			return false
		}
		select {
		case <-c.opened:
			return true
		default:
			return false
		}
	}, 5*time.Second, 5*time.Millisecond)
}

// boot sends an accepted BootNotification.
func (h *harness) boot(c *client) {
	h.t.Helper()
	conf, err := c.cp.BootNotification("Model-X", "WeGood")
	require.NoError(h.t, err)
	require.Equal(h.t, core.RegistrationStatusAccepted, conf.Status)
}

// raw dials a plain WebSocket (for malformed frames, floods, headers).
func (h *harness) raw(path string, header http.Header, protocols ...string) (*websocket.Conn, *http.Response, error) {
	if protocols == nil {
		protocols = []string{"ocpp1.6"}
	}
	d := websocket.Dialer{Subprotocols: protocols, HandshakeTimeout: 5 * time.Second}
	return d.Dial("ws://"+h.g.Addr()+path, header)
}

func basic(user, password string) http.Header {
	hd := http.Header{}
	hd.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+password)))
	return hd
}

// rawConnect dials f as a raw WebSocket.
func (h *harness) rawConnect(f fixture) *websocket.Conn {
	h.t.Helper()
	ws, resp, err := h.raw("/ocpp/"+f.identity, basic(f.identity, f.password))
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(h.t, err)
	h.t.Cleanup(func() { _ = ws.Close() })
	h.waitConnected(f.id)
	return ws
}

// call sends a CALL on a raw connection and reads frames until its answer.
func call(t *testing.T, ws *websocket.Conn, id, action string, payload any) []json.RawMessage {
	t.Helper()
	require.NoError(t, ws.WriteJSON([]any{2, id, action, payload}))
	return readAnswer(t, ws, id)
}

func readAnswer(t *testing.T, ws *websocket.Conn, id string) []json.RawMessage {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, data, err := ws.ReadMessage()
		require.NoError(t, err)
		var arr []json.RawMessage
		require.NoError(t, json.Unmarshal(data, &arr))
		var got string
		_ = json.Unmarshal(arr[1], &got)
		if got == id {
			return arr
		}
	}
}

func str(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	require.NoError(t, json.Unmarshal(raw, &s))
	return s
}

// authorize inserts a charging authorization (with the user and the session
// it needs) for tag on the connector, expiring at expires.
func (h *harness) authorize(f fixture, connectorNo int, tag string, expires time.Time) {
	h.t.Helper()
	var userID, sessionID uuid.UUID
	require.NoError(h.t, h.pool.QueryRow(h.ctx, `INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id`,
		fmt.Sprintf("+25078%07d", time.Now().UnixNano()%10000000)).Scan(&userID))
	connID := f.connectors[connectorNo]
	require.NotEqual(h.t, uuid.Nil, connID)
	require.NoError(h.t, h.pool.QueryRow(h.ctx, `INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot)
		VALUES ($1, $2, 'completed', '{}') RETURNING id`, userID, connID).Scan(&sessionID))
	_, err := h.pool.Exec(h.ctx, `INSERT INTO charging_authorizations
		(session_id, user_id, connector_id, charger_id, id_tag, idempotency_key, expires_at, tariff_snapshot, hold_amount)
		VALUES ($1, $2, $3, $4, $5, $6, $7, '{}', 1000)`, sessionID, userID, connID, f.id, tag, uuid.NewString(), expires)
	require.NoError(h.t, err)
}

func (h *harness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	require.NoError(h.t, h.pool.QueryRow(h.ctx, sql, args...).Scan(&n))
	return n
}

// flush waits until every queued charger event is stored.
func (h *harness) flush() { h.g.events.flush() }

func dt(t time.Time) *types.DateTime { return types.NewDateTime(t) }

// serverGoroutines lists live goroutines running gateway or dispatcher code
// (test goroutines and charge-point clients excluded).
func serverGoroutines() []string {
	buf := make([]byte, 8<<20)
	buf = buf[:runtime.Stack(buf, true)]
	var out []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		for _, marker := range []string{"internal/ocpp.(*wsServer)", "internal/ocpp.(*dispatcher)",
			"internal/ocpp.(*eventWriter)", "internal/ocpp.(*Gateway)", "ocppj.(*DefaultServerDispatcher)"} {
			if strings.Contains(g, marker) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// requireNoServerGoroutines waits until no gateway goroutine is left.
func requireNoServerGoroutines(t *testing.T) {
	t.Helper()
	var left []string
	require.Eventually(t, func() bool { left = serverGoroutines(); return len(left) == 0 }, 10*time.Second,
		20*time.Millisecond, "leaked: %v", left)
}

func ptr[T any](v T) *T { return &v }
