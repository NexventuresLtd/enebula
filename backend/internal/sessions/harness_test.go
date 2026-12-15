package sessions_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/wallet"
)

var sixDigits = regexp.MustCompile(`\b(\d{6})\b`)

type smsBox struct {
	mu   sync.Mutex
	last map[string]string
}

func (b *smsBox) Send(_ context.Context, e164, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last[e164] = sixDigits.FindString(text)
	return nil
}

// fakeCmd is a Commander that records every command. A non-nil gate makes
// each command wait until the gate is closed (or the context ends).
type fakeCmd struct {
	mu       sync.Mutex
	starts   []startCall
	stops    []stopCall
	startErr error
	stopErr  error
	gate     chan struct{}
	entered  chan struct{}
	inFlight atomic.Int32
	panics   atomic.Bool // the next commands panic
}

type startCall struct {
	ChargerID   uuid.UUID
	ConnectorNo int
	IDTag       string
}

type stopCall struct {
	ChargerID uuid.UUID
	TxID      int
}

func (f *fakeCmd) wait(ctx context.Context) {
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
		}
	}
}

func (f *fakeCmd) RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error {
	f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	f.mu.Lock()
	f.starts = append(f.starts, startCall{chargerID, connectorNo, idTag})
	f.mu.Unlock()
	f.wait(ctx)
	if f.panics.Load() {
		panic("commander exploded with id_tag " + idTag)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startErr
}

func (f *fakeCmd) RemoteStop(ctx context.Context, chargerID uuid.UUID, txID int) error {
	f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	f.mu.Lock()
	f.stops = append(f.stops, stopCall{chargerID, txID})
	f.mu.Unlock()
	f.wait(ctx)
	if f.panics.Load() {
		panic("commander exploded")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopErr
}

func (f *fakeCmd) setStartErr(err error) { f.mu.Lock(); f.startErr = err; f.mu.Unlock() }
func (f *fakeCmd) setStopErr(err error)  { f.mu.Lock(); f.stopErr = err; f.mu.Unlock() }
func (f *fakeCmd) startCalls() []startCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]startCall(nil), f.starts...)
}
func (f *fakeCmd) stopCalls() []stopCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stopCall(nil), f.stops...)
}

// reservations is a ReservationChecker whose answer a test sets.
type reservations struct{ conflict atomic.Bool }

func (r *reservations) Conflicts(context.Context, db.Querier, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return r.conflict.Load(), nil
}

type env struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	clk   *clock.Fake
	cfg   config.Config
	ids   *identity.Service
	ws    *wallet.Service
	qrs   *qr.Service
	svc   *sessions.Service
	cmd   *fakeCmd
	resv  *reservations
	sms   *smsBox
	app   *fiber.App
	seq   int
	mr    *miniredis.Miniredis
	epoch time.Time
	waits *retryWaits
}

type envOpt func(*sessions.Options)

func withoutCommander() envOpt { return func(o *sessions.Options) { o.Commander = nil } }

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	logger := zerolog.New(io.Discard)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789",
		OfflineAfter: 90 * time.Second, LowBalanceStopRWF: 100, AuthLifetime: 5 * time.Minute,
		StartTimeout: 120 * time.Second, OCPPCommandTimeout: 5 * time.Second, InterruptedGrace: 10 * time.Minute,
		ReconcileInterval: 5 * time.Minute}
	box := &smsBox{last: map[string]string{}}
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Sender: box, Logger: &logger, BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	epoch := time.Now().UTC().Truncate(time.Second)
	clk := clock.NewFake(epoch)
	ws, err := wallet.NewService(wallet.Options{Pool: pool, Clock: clk, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	qrs, err := qr.NewService(qr.Options{Pool: pool})
	require.NoError(t, err)
	cmd := &fakeCmd{}
	resv := &reservations{}
	o := sessions.Options{Pool: pool, Wallet: ws, QR: qrs, Commander: cmd, Reservations: resv, Clock: clk,
		Cfg: cfg, Logger: &logger}
	for _, f := range opts {
		f(&o)
	}
	svc, err := sessions.NewService(o)
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	waits := &retryWaits{}
	sessions.SetStopRetryWait(svc, waits.wait)
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Logger: &logger},
		identity.Mount(ids), sessions.Mount(svc, rdb))
	return &env{t: t, ctx: context.Background(), pool: pool, clk: clk, cfg: cfg, ids: ids, ws: ws, qrs: qrs,
		svc: svc, cmd: cmd, resv: resv, sms: box, app: app, mr: mr, epoch: epoch, waits: waits}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

// customer is a signed-in customer with a wallet.
type customer struct {
	id       uuid.UUID
	walletID uuid.UUID
	token    string
}

// customer signs a new customer in, funds the wallet with balance RWF and
// sets PIN 1234 (pass balance < 0 for no deposit and no PIN).
func (e *env) customer(balance int64) customer {
	e.t.Helper()
	e164 := randomPhone()
	e.seq++
	require.NoError(e.t, e.ids.RequestOTP(e.ctx, e164, fmt.Sprintf("10.%d.%d.%d", e.seq/65536%256, e.seq/256%256, e.seq%256)))
	e.sms.mu.Lock()
	code := e.sms.last[e164]
	e.sms.mu.Unlock()
	pair, err := e.ids.VerifyOTP(e.ctx, e164, code)
	require.NoError(e.t, err)
	var c customer
	c.token = pair.AccessToken
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT id FROM users WHERE phone = $1`, e164).Scan(&c.id))
	c.walletID, err = wallet.WalletFor(e.ctx, e.pool, c.id)
	require.NoError(e.t, err)
	if balance > 0 {
		e.deposit(c, balance)
	}
	if balance >= 0 {
		require.NoError(e.t, e.ws.SetPIN(e.ctx, c.id, "1234"))
	}
	return c
}

func (e *env) deposit(c customer, amount int64) {
	e.t.Helper()
	require.NoError(e.t, db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error {
		_, err := e.ws.Deposit(e.ctx, tx, c.walletID, amount, "dep:"+uuid.NewString(), wallet.Ref{Note: "test"})
		return err
	}))
}

func (e *env) available(c customer) int64 {
	e.t.Helper()
	b, err := e.ws.Balance(e.ctx, c.walletID)
	require.NoError(e.t, err)
	return b.Available
}

func (e *env) staff(role identity.Role) string {
	e.t.Helper()
	e.seq++
	email := fmt.Sprintf("%s-%d@example.test", role, e.seq)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(e.t, err)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)`, email, role, string(hash))
	require.NoError(e.t, err)
	pair, err := e.ids.StaffLogin(e.ctx, email, "correct horse battery")
	require.NoError(e.t, err)
	return pair.AccessToken
}

// site is an organization with one station, one live simulated charger
// (connectors 1 and 2, both Available) and an organization tariff of 350
// RWF/kWh.
type site struct {
	orgID, stationID, chargerID uuid.UUID
	conn                        [3]uuid.UUID // conn[1], conn[2]
	stationName                 string
}

func (e *env) site() site {
	e.t.Helper()
	e.seq++
	var s site
	s.stationName = fmt.Sprintf("Dove Station %d", e.seq)
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO organizations (name, kind) VALUES ($1, 'partner') RETURNING id`,
		fmt.Sprintf("Dove %d", e.seq)).Scan(&s.orgID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO stations (organization_id, name, lat, lng)
		VALUES ($1, $2, -1.9441, 30.0619) RETURNING id`, s.orgID, s.stationName).Scan(&s.stationID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO chargers (station_id, identity, name, rated_kw, is_simulated, connected, last_seen_at)
		VALUES ($1, $2, 'Parking charger', 7, true, true, $3) RETURNING id`, s.stationID, fmt.Sprintf("SIM-%d", e.seq), e.clk.Now()).Scan(&s.chargerID))
	for no, typ := range map[int]string{1: "GBT_AC", 2: "TYPE2"} {
		require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO connectors (charger_id, connector_no, type, ocpp_status)
			VALUES ($1, $2, $3, 'Available') RETURNING id`, s.chargerID, no, typ).Scan(&s.conn[no]))
	}
	var tariffID uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO tariffs (name, scope, organization_id)
		VALUES ('Standard', 'organization', $1) RETURNING id`, s.orgID).Scan(&tariffID))
	_, err := e.pool.Exec(e.ctx, `INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, max_session_minutes, max_session_wh, valid_from)
		VALUES ($1, 350, 1800, 240, 60000, $2)`, tariffID, e.clk.Now().Add(-time.Hour))
	require.NoError(e.t, err)
	return s
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, sql, args...)
	require.NoError(e.t, err)
}

func (e *env) connectorToken(id uuid.UUID) string {
	e.t.Helper()
	tok, err := e.qrs.Regenerate(e.ctx, qr.KindConnector, id)
	require.NoError(e.t, err)
	return tok
}

func (e *env) stationToken(id uuid.UUID) string {
	e.t.Helper()
	tok, err := e.qrs.Regenerate(e.ctx, qr.KindStation, id)
	require.NoError(e.t, err)
	return tok
}

type resp struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) errBody() map[string]any {
	e, _ := r.body["error"].(map[string]any)
	return e
}
func (r resp) code() string { s, _ := r.errBody()["code"].(string); return s }
func (r resp) id() uuid.UUID {
	s, _ := r.data()["id"].(string)
	id, _ := uuid.Parse(s)
	return id
}

func (e *env) request(method, path, token string, header map[string]string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			raw, err := json.Marshal(b)
			require.NoError(e.t, err)
			rd = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := e.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	require.NoError(e.t, err)
	raw, err := io.ReadAll(res.Body)
	require.NoError(e.t, err)
	_ = res.Body.Close()
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(e.t, json.Unmarshal(bytes.TrimSpace(raw), &out.body), "%s", raw)
	}
	return out
}

const sessionsPath = "/api/v1/charging/sessions"

type startBody struct {
	ConnectorID string `json:"connector_id"`
	QRToken     string `json:"qr_token"`
	PIN         string `json:"pin"`
}

// start posts a start request with a fresh idempotency key.
func (e *env) start(c customer, connectorID uuid.UUID, token, pin string) resp {
	e.t.Helper()
	return e.startKey(c, uuid.NewString(), connectorID, token, pin)
}

func (e *env) startKey(c customer, key string, connectorID uuid.UUID, token, pin string) resp {
	e.t.Helper()
	return e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": key},
		startBody{ConnectorID: connectorID.String(), QRToken: token, PIN: pin})
}

func (e *env) stop(token string, id uuid.UUID) resp {
	e.t.Helper()
	return e.request(http.MethodPost, sessionsPath+"/"+id.String()+"/stop", token, nil, nil)
}

func (e *env) get(token string, id uuid.UUID) resp {
	e.t.Helper()
	return e.request(http.MethodGet, sessionsPath+"/"+id.String(), token, nil, nil)
}

// settle waits for the service's command goroutines to finish.
func (e *env) settle() { e.svc.Wait() }

func (e *env) state(id uuid.UUID) sessions.State {
	e.t.Helper()
	var s string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT state FROM charging_sessions WHERE id = $1`, id).Scan(&s))
	return sessions.State(s)
}

func (e *env) stopReason(id uuid.UUID) string {
	e.t.Helper()
	var s *string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT stop_reason FROM charging_sessions WHERE id = $1`, id).Scan(&s))
	if s == nil {
		return ""
	}
	return *s
}

func (e *env) idTag(sessionID uuid.UUID) string {
	e.t.Helper()
	var tag string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT id_tag FROM charging_authorizations WHERE session_id = $1`,
		sessionID).Scan(&tag))
	return tag
}

func (e *env) balance(c customer) wallet.Balance {
	e.t.Helper()
	b, err := e.ws.Balance(e.ctx, c.walletID)
	require.NoError(e.t, err)
	return b
}

func (e *env) holdReleased(sessionID uuid.UUID) bool {
	e.t.Helper()
	var released bool
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT released_at IS NOT NULL FROM wallet_holds WHERE session_id = $1`,
		sessionID).Scan(&released))
	return released
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

// startTx is the StartTransaction the gateway would pass on for sessionID.
func (e *env) startTx(s site, connectorNo int, sessionID uuid.UUID, txID int) ocpp.StartTx {
	return ocpp.StartTx{ChargerID: s.chargerID, ConnectorNo: connectorNo, IDTag: e.idTag(sessionID),
		MeterStartWh: 1000, At: e.clk.Now(), OCPPTxID: txID}
}

// charging takes a fresh customer through authorize -> RemoteStart ->
// StartTransaction on connector 1 of s and returns the charging session.
func (e *env) charging(s site, c customer, txID int) uuid.UUID {
	e.t.Helper()
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(e.t, http.StatusCreated, r.status, "%s", r.raw)
	id := r.id()
	e.settle()
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES ($1, $2, 1, $3, 1000, $4)`, txID, s.chargerID, e.idTag(id), e.clk.Now())
	require.NoError(e.t, e.svc.OnTransactionStarted(e.ctx, e.startTx(s, 1, id, txID)))
	require.Equal(e.t, sessions.StateCharging, e.state(id))
	return id
}
