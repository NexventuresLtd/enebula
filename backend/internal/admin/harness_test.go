package admin_test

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

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
	"github.com/enebula/charge/internal/wallet"
)

// now is the fake clock's time: 12:00 in Kigali (UTC+2) on 14 December 2026.
// The Kigali day runs from 2026-12-13T22:00Z to 2026-12-14T22:00Z.
var now = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

const offlineAfter = 90 * time.Second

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

// syncBuffer is a goroutine-safe log sink.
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

// call is one command the fake controller received.
type call struct {
	Op          string
	ChargerID   uuid.UUID
	ConnectorNo int
	TxID        int
	Hard        bool
	Available   bool
}

// fakeController records commands and answers err.
type fakeController struct {
	mu    sync.Mutex
	calls []call
	err   error
}

func (f *fakeController) record(c call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	return f.err
}

func (f *fakeController) RemoteStart(_ context.Context, id uuid.UUID, connectorNo int, _ string) error {
	return f.record(call{Op: "start", ChargerID: id, ConnectorNo: connectorNo})
}
func (f *fakeController) RemoteStop(_ context.Context, id uuid.UUID, txID int) error {
	return f.record(call{Op: "stop", ChargerID: id, TxID: txID})
}
func (f *fakeController) ChangeAvailability(_ context.Context, id uuid.UUID, connectorNo int, available bool) error {
	return f.record(call{Op: "availability", ChargerID: id, ConnectorNo: connectorNo, Available: available})
}
func (f *fakeController) Reset(_ context.Context, id uuid.UUID, hard bool) error {
	return f.record(call{Op: "reset", ChargerID: id, Hard: hard})
}
func (f *fakeController) Disconnect(_ context.Context, id uuid.UUID) error {
	return f.record(call{Op: "disconnect", ChargerID: id})
}

func (f *fakeController) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeController) recorded() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	ids  *identity.Service
	st   *stations.Service
	ws   *wallet.Service
	svc  *admin.Service
	ctl  *fakeController
	sms  *smsBox
	app  *fiber.App
	logs *syncBuffer
	seq  int
}

type envOpt func(*admin.Options)

// withoutController builds the service with no charger controller, as main
// does until the OCPP gateway is wired.
func withoutController() envOpt { return func(o *admin.Options) { o.Controller = nil } }

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	logs := &syncBuffer{}
	logger := zerolog.New(logs).Level(zerolog.DebugLevel)
	clk := clock.NewFake(now)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789",
		OfflineAfter: offlineAfter, PublicBaseURL: "https://charge.example.test"}
	box := &smsBox{last: map[string]string{}}
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Sender: box, Logger: &logger, BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	st, err := stations.NewService(stations.Options{Pool: pool, Clock: clk, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	tf, err := tariff.NewService(tariff.Options{Pool: pool, Clock: clk})
	require.NoError(t, err)
	qs, err := qr.NewService(qr.Options{Pool: pool})
	require.NoError(t, err)
	ws, err := wallet.NewService(wallet.Options{Pool: pool, Clock: clk, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	ctl := &fakeController{}
	o := admin.Options{
		Pool: pool, Clock: clk, OfflineAfter: offlineAfter, Identity: ids, Wallet: ws, Stations: st,
		Controller: ctl, Logger: &logger,
	}
	for _, fn := range opts {
		fn(&o)
	}
	svc, err := admin.NewService(o)
	require.NoError(t, err)
	// The same /admin mounts as cmd/api.
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Logger: &logger},
		identity.Mount(ids), stations.Mount(st), tariff.Mount(tf), qr.Mount(qs, st, rdb), admin.Mount(svc))
	return &env{t: t, ctx: context.Background(), pool: pool, clk: clk, ids: ids, st: st, ws: ws, svc: svc,
		ctl: ctl, sms: box, app: app, logs: logs}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

// customer signs a new customer in by OTP: user id, wallet id, access token.
func (e *env) customer() (uuid.UUID, uuid.UUID, string) {
	e.t.Helper()
	return e.customerWithPhone(randomPhone())
}

func (e *env) customerWithPhone(e164 string) (uuid.UUID, uuid.UUID, string) {
	e.t.Helper()
	require.NoError(e.t, e.ids.RequestOTP(e.ctx, e164, "192.0.2.10"))
	e.sms.mu.Lock()
	code := e.sms.last[e164]
	e.sms.mu.Unlock()
	pair, err := e.ids.VerifyOTP(e.ctx, e164, code)
	require.NoError(e.t, err)
	var userID, walletID uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`SELECT u.id, w.id FROM users u JOIN wallets w ON w.user_id = u.id WHERE u.phone = $1`, e164).Scan(&userID, &walletID))
	return userID, walletID, pair.AccessToken
}

// staff creates a password user with role (a member of org when not nil):
// its id and access token.
func (e *env) staff(role identity.Role, org *uuid.UUID) (uuid.UUID, string) {
	e.t.Helper()
	if role == identity.RoleCustomer {
		id, _, tok := e.customer()
		return id, tok
	}
	e.seq++
	email := fmt.Sprintf("%s-%d@example.test", role, e.seq)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(e.t, err)
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3) RETURNING id`, email, role, string(hash)).Scan(&id))
	if org != nil {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, $3)`,
			*org, id, role)
		require.NoError(e.t, err)
	}
	pair, err := e.ids.StaffLogin(e.ctx, email, "correct horse battery")
	require.NoError(e.t, err)
	return id, pair.AccessToken
}

func (e *env) token(role identity.Role, org *uuid.UUID) string {
	e.t.Helper()
	_, tok := e.staff(role, org)
	return tok
}

func (e *env) admin() string { return e.token(identity.RoleSuperAdmin, nil) }

type resp struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) list() []any          { d, _ := r.body["data"].([]any); return d }
func (r resp) meta() map[string]any { d, _ := r.body["meta"].(map[string]any); return d }
func (r resp) code() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

type reqOpt func(*http.Request)

func header(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

func (e *env) do(method, path, token string, body any, opts ...reqOpt) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		var b []byte
		if s, ok := body.(string); ok {
			b = []byte(s)
		} else {
			var err error
			b, err = json.Marshal(body)
			require.NoError(e.t, err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, o := range opts {
		o(req)
	}
	res, err := e.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	require.NoError(e.t, err)
	raw, err := io.ReadAll(res.Body)
	require.NoError(e.t, err)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(e.t, json.Unmarshal(raw, &out.body), "%s", raw)
	}
	return out
}

func (e *env) tx(fn func(pgx.Tx) error) error { return db.WithTx(e.ctx, e.pool, fn) }

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, sql, args...)
	require.NoError(e.t, err)
}

// auditRows returns the audit rows of action (oldest first) as maps.
func (e *env) auditRows(action string) []map[string]any {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT actor_id, actor_role, target, detail FROM audit_logs
		WHERE action = $1 ORDER BY id`, action)
	require.NoError(e.t, err)
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var (
			actor       *uuid.UUID
			role        *string
			target      string
			detailBytes []byte
		)
		require.NoError(e.t, rows.Scan(&actor, &role, &target, &detailBytes))
		m := map[string]any{"target": target}
		if actor != nil {
			m["actor_id"] = actor.String()
		}
		if role != nil {
			m["actor_role"] = *role
		}
		var d map[string]any
		require.NoError(e.t, json.Unmarshal(detailBytes, &d))
		m["detail"] = d
		out = append(out, m)
	}
	require.NoError(e.t, rows.Err())
	return out
}

// site is one organization with a station, a charger and two connectors.
type site struct {
	org        stations.Organization
	station    stations.Station
	charger    stations.Charger
	connectors []stations.Connector
}

func (e *env) site(name string) site {
	e.t.Helper()
	org, err := e.st.CreateOrganization(e.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(e.t, err)
	st, err := e.st.CreateStation(e.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org.ID, Name: name + " Station", Lat: ptr(-1.9441), Lng: ptr(30.0619),
	})
	require.NoError(e.t, err)
	ch, _, err := e.st.CreateCharger(e.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: strings.ToUpper(strings.ReplaceAll(name, " ", "-")) + "-01", Protocol: "ocpp1.6",
		IsSimulated: true, RatedKW: 7, Connectors: []stations.ConnectorInput{
			{ConnectorNo: 1, Type: stations.ConnectorGBTAC}, {ConnectorNo: 2, Type: stations.ConnectorGBTAC}},
	})
	require.NoError(e.t, err)
	return site{org: org, station: st, charger: ch, connectors: ch.Connectors}
}

// online marks the charger connected and heard from at the fake now - ago,
// with every connector reporting status.
func (e *env) online(ch stations.Charger, ago time.Duration, status string) {
	e.t.Helper()
	e.exec(`UPDATE chargers SET connected = true, last_seen_at = $2 WHERE id = $1`, ch.ID, now.Add(-ago))
	e.exec(`UPDATE connectors SET ocpp_status = $2 WHERE charger_id = $1`, ch.ID, status)
}

// session inserts a charging session row.
type sessionRow struct {
	user        uuid.UUID
	connector   uuid.UUID
	state       string
	txID        *int
	energyWh    int64
	costRWF     int64
	startedAt   *time.Time
	stoppedAt   *time.Time
	stopReason  string
	createdAtAt time.Time
}

func (e *env) session(s sessionRow) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	var reason *string
	if s.stopReason != "" {
		reason = &s.stopReason
	}
	created := s.createdAtAt
	if created.IsZero() {
		created = now.Add(-time.Hour)
	}
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `
		INSERT INTO charging_sessions (user_id, connector_id, state, ocpp_tx_id, energy_wh, cost_rwf,
			tariff_snapshot, started_at, stopped_at, stop_reason, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, '{"sell_per_kwh": 350}', $7, $8, $9, $10) RETURNING id`,
		s.user, s.connector, s.state, s.txID, s.energyWh, s.costRWF, s.startedAt, s.stoppedAt, reason, created).Scan(&id))
	return id
}

// payment inserts a payment row (status at changedAt).
func (e *env) payment(user uuid.UUID, amount int64, status string, changedAt time.Time) uuid.UUID {
	e.t.Helper()
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	ref := strings.ToUpper(fmt.Sprintf("EBC-%010X", b))[:14]
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `
		INSERT INTO payments (user_id, reference, provider, channel, amount, status, idempotency_key, status_changed_at, phone)
		VALUES ($1, $2, 'simulator', 'mtn_momo', $3, $4, $5, $6, (SELECT phone FROM users WHERE id = $1)) RETURNING id`,
		user, ref, amount, status, uuid.NewString(), changedAt).Scan(&id))
	return id
}

// credit deposits a successful payment into the wallet the way payments do.
func (e *env) credit(paymentID, walletID uuid.UUID, amount int64) {
	e.t.Helper()
	require.NoError(e.t, e.tx(func(tx pgx.Tx) error {
		if _, err := e.ws.Deposit(e.ctx, tx, walletID, amount, "payment:"+paymentID.String()+":credit",
			wallet.Ref{PaymentID: &paymentID}); err != nil {
			return err
		}
		_, err := tx.Exec(e.ctx, `UPDATE payments SET credited_amount = $2 WHERE id = $1`, paymentID, amount)
		return err
	}))
}

// charge debits a session's cost from the wallet.
func (e *env) charge(walletID, sessionID uuid.UUID, amount int64) {
	e.t.Helper()
	require.NoError(e.t, e.tx(func(tx pgx.Tx) error {
		_, err := e.ws.Deduct(e.ctx, tx, walletID, amount, "session:"+sessionID.String()+":settle",
			wallet.Ref{SessionID: &sessionID})
		return err
	}))
}

func ptr[T any](v T) *T { return &v }
