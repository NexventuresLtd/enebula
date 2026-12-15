package receipts_test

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

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/receipts"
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

// noopCmd accepts every charger command.
type noopCmd struct{}

func (noopCmd) RemoteStart(context.Context, uuid.UUID, int, string) error { return nil }
func (noopCmd) RemoteStop(context.Context, uuid.UUID, int) error          { return nil }

// failingIssuer runs the real issuer and then fails, as a store that dies
// after writing would.
type failingIssuer struct{ inner sessions.ReceiptIssuer }

func (f failingIssuer) Issue(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if err := f.inner.Issue(ctx, tx, id); err != nil {
		return err
	}
	return fmt.Errorf("receipt store down")
}

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	ids  *identity.Service
	ws   *wallet.Service
	qrs  *qr.Service
	rcpt *receipts.Service
	sess *sessions.Service
	sms  *smsBox
	app  *fiber.App
	seq  int
}

// envOpt tweaks the receipts options (rcpt) and/or the sessions options (sess).
type envOpt struct {
	rcpt func(o *receipts.Options)
	sess func(e *env, o *sessions.Options)
}

// failReceipts makes the session service's issuer fail after writing.
func failReceipts() envOpt {
	return envOpt{sess: func(e *env, o *sessions.Options) { o.Receipts = failingIssuer{e.rcpt} }}
}

// vatRegistered turns VAT_REGISTERED on.
func vatRegistered() envOpt {
	return envOpt{rcpt: func(o *receipts.Options) { o.VATRegistered = true }}
}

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
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	ws, err := wallet.NewService(wallet.Options{Pool: pool, Clock: clk, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	qrs, err := qr.NewService(qr.Options{Pool: pool})
	require.NoError(t, err)
	ro := receipts.Options{Pool: pool, Clock: clk}
	for _, f := range opts {
		if f.rcpt != nil {
			f.rcpt(&ro)
		}
	}
	rs, err := receipts.NewService(ro)
	require.NoError(t, err)
	e := &env{t: t, ctx: context.Background(), pool: pool, clk: clk, ids: ids, ws: ws, qrs: qrs, rcpt: rs, sms: box}
	o := sessions.Options{Pool: pool, Wallet: ws, QR: qrs, Commander: noopCmd{}, Receipts: rs, Clock: clk,
		Cfg: cfg, Logger: &logger}
	for _, f := range opts {
		if f.sess != nil {
			f.sess(e, &o)
		}
	}
	e.sess, err = sessions.NewService(o)
	require.NoError(t, err)
	t.Cleanup(e.sess.Close)
	e.app = server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Logger: &logger},
		identity.Mount(ids), sessions.Mount(e.sess, rdb), receipts.Mount(rs))
	return e
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

type customer struct {
	id, walletID uuid.UUID
	token, phone string
}

// customer signs a new customer in, funds the wallet and sets PIN 1234.
func (e *env) customer(balance int64) customer {
	e.t.Helper()
	c := customer{phone: randomPhone()}
	e.seq++
	require.NoError(e.t, e.ids.RequestOTP(e.ctx, c.phone, fmt.Sprintf("10.%d.%d.%d", e.seq/65536%256, e.seq/256%256, e.seq%256)))
	e.sms.mu.Lock()
	code := e.sms.last[c.phone]
	e.sms.mu.Unlock()
	pair, err := e.ids.VerifyOTP(e.ctx, c.phone, code)
	require.NoError(e.t, err)
	c.token = pair.AccessToken
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT id FROM users WHERE phone = $1`, c.phone).Scan(&c.id))
	c.walletID, err = wallet.WalletFor(e.ctx, e.pool, c.id)
	require.NoError(e.t, err)
	if balance > 0 {
		require.NoError(e.t, db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error {
			_, err := e.ws.Deposit(e.ctx, tx, c.walletID, balance, "dep:"+uuid.NewString(), wallet.Ref{Note: "test"})
			return err
		}))
	}
	require.NoError(e.t, e.ws.SetPIN(e.ctx, c.id, "1234"))
	return c
}

func (e *env) staff(role identity.Role, orgID *uuid.UUID) identity.Principal {
	e.t.Helper()
	var id uuid.UUID
	e.seq++
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO users (email, role) VALUES ($1, $2) RETURNING id`,
		fmt.Sprintf("%s-%d@example.test", role, e.seq), role).Scan(&id))
	return identity.Principal{UserID: id, Role: role, OrgID: orgID}
}

type site struct {
	orgID, stationID, chargerID, conn uuid.UUID
	stationName                       string
}

// site is an organization with one station, one simulated charger with one
// connector, and an organization tariff of 350 RWF/kWh at vatBps.
func (e *env) site(stationName string, vatBps int) site {
	e.t.Helper()
	e.seq++
	s := site{stationName: stationName}
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO organizations (name, kind) VALUES ($1, 'partner') RETURNING id`,
		fmt.Sprintf("Dove %d", e.seq)).Scan(&s.orgID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO stations (organization_id, name, address, lat, lng)
		VALUES ($1, $2, 'KG 7 Ave, Kigali', -1.9441, 30.0619) RETURNING id`, s.orgID, stationName).Scan(&s.stationID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO chargers (station_id, identity, rated_kw, is_simulated, connected, last_seen_at)
		VALUES ($1, $2, 7, true, true, $3) RETURNING id`, s.stationID, fmt.Sprintf("SIM-%d", e.seq), e.clk.Now()).Scan(&s.chargerID))
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO connectors (charger_id, connector_no, type, ocpp_status)
		VALUES ($1, 1, 'GBT_AC', 'Available') RETURNING id`, s.chargerID).Scan(&s.conn))
	var tariffID uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO tariffs (name, scope, organization_id)
		VALUES ('Standard', 'organization', $1) RETURNING id`, s.orgID).Scan(&tariffID))
	e.exec(`INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, max_session_minutes, max_session_wh, valid_from)
		VALUES ($1, 350, $2, 240, 60000, $3)`, tariffID, vatBps, e.clk.Now().Add(-time.Hour))
	return s
}

// staffToken signs in a staff member of role.
func (e *env) staffToken(role identity.Role) string {
	e.t.Helper()
	e.seq++
	email := fmt.Sprintf("%s-tok-%d@example.test", role, e.seq)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(e.t, err)
	e.exec(`INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)`, email, role, string(hash))
	pair, err := e.ids.StaffLogin(e.ctx, email, "correct horse battery")
	require.NoError(e.t, err)
	return pair.AccessToken
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, sql, args...)
	require.NoError(e.t, err)
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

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

func (e *env) request(method, path, token string, header map[string]string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(e.t, err)
		rd = bytes.NewReader(raw)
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
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(e.t, json.Unmarshal(bytes.TrimSpace(raw), &out.body), "%s", raw)
	}
	return out
}

// charge takes c through authorize, start, metering and stop on s, at 350
// RWF/kWh, ending with 1234 Wh delivered (ticks 431 RWF, settlement 1 RWF).
// It returns the session id; the settlement's outcome is the caller's to check.
func (e *env) charge(s site, c customer, txID int) (sessionID uuid.UUID, stopErr error) {
	e.t.Helper()
	e.exec(`UPDATE chargers SET last_seen_at = $2 WHERE id = $1`, s.chargerID, e.clk.Now())
	tok, err := e.qrs.Regenerate(e.ctx, qr.KindConnector, s.conn)
	require.NoError(e.t, err)
	r := e.request(http.MethodPost, "/api/v1/charging/sessions", c.token, map[string]string{"Idempotency-Key": uuid.NewString()},
		map[string]string{"connector_id": s.conn.String(), "qr_token": tok, "pin": "1234"})
	require.Equal(e.t, http.StatusCreated, r.status, "%s", r.raw)
	id, err := uuid.Parse(r.data()["id"].(string))
	require.NoError(e.t, err)
	e.sess.Wait()
	var tag string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT id_tag FROM charging_authorizations WHERE session_id = $1`, id).Scan(&tag))
	e.exec(`INSERT INTO ocpp_transactions (ocpp_tx_id, charger_id, connector_no, id_tag, meter_start_wh, started_at)
		VALUES ($1, $2, 1, $3, 1000, $4)`, txID, s.chargerID, tag, e.clk.Now())
	require.NoError(e.t, e.sess.OnTransactionStarted(e.ctx, ocpp.StartTx{ChargerID: s.chargerID, ConnectorNo: 1,
		IDTag: tag, MeterStartWh: 1000, At: e.clk.Now(), OCPPTxID: txID}))
	for _, reg := range []int64{1500, 2000, 2234} {
		e.clk.Advance(time.Minute)
		require.NoError(e.t, e.sess.OnMeter(e.ctx, ocpp.MeterSample{ChargerID: s.chargerID, ConnectorNo: 1,
			OCPPTxID: txID, EnergyWh: reg, PowerW: 7000, At: e.clk.Now()}))
	}
	e.clk.Advance(time.Minute)
	e.exec(`UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = 2234, stop_reason = 'Local'
		WHERE ocpp_tx_id = $1 AND stopped_at IS NULL`, txID, e.clk.Now())
	stopErr = e.sess.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: s.chargerID, OCPPTxID: txID,
		MeterStopWh: 2234, Reason: "Local", At: e.clk.Now()})
	return id, stopErr
}
