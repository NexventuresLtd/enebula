package db_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/migrations"
)

// expectedTables is the core schema (plan Task 4). goose's own version table is
// listed separately.
var expectedTables = []string{
	"audit_logs", "charger_connections", "charger_credentials", "charger_events",
	"charger_meter_values", "chargers", "charging_authorizations", "charging_sessions",
	"connectors", "customer_profiles", "maintenance_records", "notifications", "ocpp_transactions",
	"organization_members", "organizations", "otp_codes", "email_codes", "passkeys", "email_notifications", "app_settings", "partner_agreements",
	"payment_attempts", "payment_webhooks", "payments", "qr_tokens", "receipt_counters",
	"receipts", "refresh_tokens", "station_photos", "stations", "tariff_versions",
	"tariffs", "users", "wallet_holds", "wallet_ledger_entries", "wallets",
}

const gooseTable = "goose_db_version"

// --- helpers ---------------------------------------------------------------

// requirePgError asserts err is a PostgreSQL error with the given SQLSTATE and,
// when constraint is not empty, the given constraint (or index) name.
func requirePgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr, "expected the database to reject the statement")
	assert.Equal(t, code, pgErr.Code, "SQLSTATE (message: %s)", pgErr.Message)
	if constraint != "" {
		assert.Equal(t, constraint, pgErr.ConstraintName, "constraint (message: %s)", pgErr.Message)
	}
}

const (
	codeUniqueViolation = "23505"
	codeCheckViolation  = "23514"
	codeNotNull         = "23502"
	codeRaiseException  = "P0001"
)

func strings(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql, args...)
	require.NoError(t, err)
	out := []string{}
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

func publicTables(t *testing.T, pool *pgxpool.Pool) []string {
	return strings(t, pool, `SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`)
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

func randomHash() []byte {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	h := sha256.Sum256(b)
	return h[:]
}

type fixture struct {
	pool        *pgxpool.Pool
	userID      string
	walletID    string
	orgID       string
	stationID   string
	chargerID   string
	identity    string
	connectorID string
}

// newFixture inserts one customer with a wallet and one organization, station,
// charger and connector.
func newFixture(t *testing.T, pool *pgxpool.Pool) fixture {
	t.Helper()
	ctx := context.Background()
	f := fixture{pool: pool}
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id::text`, randomPhone()).Scan(&f.userID))
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO wallets (user_id) VALUES ($1) RETURNING id::text`, f.userID).Scan(&f.walletID))
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO organizations (name, kind) VALUES ($1, 'partner') RETURNING id::text`,
		"Org "+f.userID).Scan(&f.orgID))
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO stations (organization_id, name, lat, lng) VALUES ($1, 'Dove Hotel Kigali', -1.9441, 30.0619)
		 RETURNING id::text`, f.orgID).Scan(&f.stationID))
	f.identity = fmt.Sprintf("SIM-%x", randomHash()[:6])
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO chargers (station_id, identity, protocol, is_simulated, rated_kw)
		 VALUES ($1, $2, 'ocpp1.6', true, 7) RETURNING id::text`,
		f.stationID, f.identity).Scan(&f.chargerID))
	f.connectorID = f.addConnector(t, 1)
	return f
}

func (f fixture) addConnector(t *testing.T, no int) string {
	t.Helper()
	var id string
	require.NoError(t, f.pool.QueryRow(context.Background(),
		`INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, $2, 'GBT_AC') RETURNING id::text`,
		f.chargerID, no).Scan(&id))
	return id
}

func (f fixture) addSession(t *testing.T, connectorID, state string) (string, error) {
	t.Helper()
	var id string
	err := f.pool.QueryRow(context.Background(),
		`INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot)
		 VALUES ($1, $2, $3, '{}') RETURNING id::text`, f.userID, connectorID, state).Scan(&id)
	return id, err
}

func (f fixture) addPayment(t *testing.T, reference, key string) error {
	t.Helper()
	_, err := f.pool.Exec(context.Background(),
		`INSERT INTO payments (user_id, reference, provider, channel, amount, idempotency_key)
		 VALUES ($1, $2, 'nexpay', 'mtn_momo', 5000, $3)`, f.userID, reference, key)
	return err
}

func (f fixture) addEntry(t *testing.T, amount, balanceAfter int64, key string) (int64, error) {
	t.Helper()
	var id int64
	err := f.pool.QueryRow(context.Background(),
		`INSERT INTO wallet_ledger_entries (wallet_id, type, amount, balance_after, idempotency_key)
		 VALUES ($1, 'deposit', $2, $3, $4) RETURNING id`, f.walletID, amount, balanceAfter, key).Scan(&id)
	return id, err
}

// --- migrations ------------------------------------------------------------

func TestMigrationsUpAndDown(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() })

	p, err := migrations.NewProvider(sqlDB)
	require.NoError(t, err)

	version, err := p.GetDBVersion(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 18, version, "the template is migrated to the latest version")
	assert.Equal(t, sortedCopy(append(slices.Clone(expectedTables), gooseTable)), publicTables(t, pool))

	_, err = p.DownTo(ctx, 0)
	require.NoError(t, err, "every down migration runs")

	assert.Equal(t, []string{gooseTable}, publicTables(t, pool), "down drops every table")
	assert.Empty(t, strings(t, pool, `SELECT sequence_name FROM information_schema.sequences
		WHERE sequence_schema = 'public' AND sequence_name <> 'goose_db_version_id_seq'`), "down drops sequences")
	assert.Empty(t, strings(t, pool, `SELECT p.proname FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'public'`), "down drops functions")
	assert.Empty(t, strings(t, pool, `SELECT tgname FROM pg_trigger WHERE NOT tgisinternal`), "down drops triggers")
	assert.Equal(t, []string{"plpgsql"}, strings(t, pool, `SELECT extname FROM pg_extension ORDER BY 1`),
		"down drops the extensions the migrations created")

	_, err = p.Up(ctx)
	require.NoError(t, err, "migrations re-apply after a full down")
	assert.Equal(t, sortedCopy(append(slices.Clone(expectedTables), gooseTable)), publicTables(t, pool))
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

func TestEveryPlannedTableExists(t *testing.T) {
	pool := dbtest.New(t)
	got := publicTables(t, pool)
	for _, table := range expectedTables {
		assert.Contains(t, got, table)
	}
	assert.Len(t, expectedTables, 36)
}

// --- wallet ------------------------------------------------------------------

func TestLedgerIsImmutable(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	id, err := f.addEntry(t, 5000, 5000, "payment:1:credit")
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `UPDATE wallet_ledger_entries SET amount = 1 WHERE id = $1`, id)
	requirePgError(t, err, codeRaiseException, "")
	assert.ErrorContains(t, err, "append-only")

	_, err = pool.Exec(ctx, `DELETE FROM wallet_ledger_entries WHERE id = $1`, id)
	requirePgError(t, err, codeRaiseException, "")

	_, err = pool.Exec(ctx, `TRUNCATE wallet_ledger_entries CASCADE`)
	requirePgError(t, err, codeRaiseException, "")

	var amount int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT amount FROM wallet_ledger_entries WHERE id = $1`, id).Scan(&amount))
	assert.EqualValues(t, 5000, amount, "the entry is unchanged")
}

func TestNegativeBalanceRejected(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	_, err := pool.Exec(ctx, `UPDATE wallets SET balance = -1 WHERE id = $1`, f.walletID)
	requirePgError(t, err, codeCheckViolation, "wallets_balance_nonnegative")

	_, err = pool.Exec(ctx, `UPDATE wallets SET balance = 0 WHERE id = $1`, f.walletID)
	require.NoError(t, err, "zero is allowed")

	_, err = f.addEntry(t, 100, -5, "neg-after")
	requirePgError(t, err, codeCheckViolation, "wallet_ledger_entries_balance_after_nonnegative")
}

func TestLedgerEntrySignMatchesType(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	_, err := pool.Exec(ctx, `INSERT INTO wallet_ledger_entries (wallet_id, type, amount, balance_after, idempotency_key)
		VALUES ($1, 'deposit', -10, 0, 'bad-deposit')`, f.walletID)
	requirePgError(t, err, codeCheckViolation, "wallet_ledger_entries_amount_sign")

	_, err = pool.Exec(ctx, `INSERT INTO wallet_ledger_entries (wallet_id, type, amount, balance_after, idempotency_key)
		VALUES ($1, 'charge', 10, 0, 'bad-charge')`, f.walletID)
	requirePgError(t, err, codeCheckViolation, "wallet_ledger_entries_amount_sign")

	_, err = pool.Exec(ctx, `INSERT INTO wallet_ledger_entries (wallet_id, type, amount, balance_after, idempotency_key)
		VALUES ($1, 'bonus', 10, 10, 'bad-type')`, f.walletID)
	// An unknown type fails both the type and the sign check; either may report.
	requirePgError(t, err, codeCheckViolation, "")

	_, err = pool.Exec(ctx, `INSERT INTO wallet_ledger_entries (wallet_id, type, amount, balance_after, idempotency_key)
		VALUES ($1, 'reversal', -10, 0, 'reversal-without-target')`, f.walletID)
	requirePgError(t, err, codeCheckViolation, "wallet_ledger_entries_reversal_target")
}

func TestLedgerIdempotencyKeyUnique(t *testing.T) {
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	g := newFixture(t, pool)

	_, err := f.addEntry(t, 5000, 5000, "payment:42:credit")
	require.NoError(t, err)
	_, err = f.addEntry(t, 5000, 10000, "payment:42:credit")
	requirePgError(t, err, codeUniqueViolation, "wallet_ledger_entries_idempotency_key_key")

	// Keys are global, not per wallet: a payment-level key cannot credit two wallets.
	_, err = g.addEntry(t, 5000, 5000, "payment:42:credit")
	requirePgError(t, err, codeUniqueViolation, "wallet_ledger_entries_idempotency_key_key")
}

func TestWalletHoldBounds(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	sessionID, err := f.addSession(t, f.connectorID, "authorized")
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, 0, 'hold-zero')`, f.walletID, sessionID)
	requirePgError(t, err, codeCheckViolation, "wallet_holds_amount_positive")

	var holdID string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, 1000, 'hold-ok') RETURNING id::text`, f.walletID, sessionID).Scan(&holdID))

	_, err = pool.Exec(ctx, `UPDATE wallet_holds SET consumed = 1001 WHERE id = $1`, holdID)
	requirePgError(t, err, codeCheckViolation, "wallet_holds_consumed_bounds")
	// A negative consumed is caught by the bounds check on insert; on update
	// the 0003 guard refuses any decrease first (TestWalletHoldGuard).
	other0, err := f.addSession(t, f.addConnector(t, 9), "authorized")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, consumed, idempotency_key)
		VALUES ($1, $2, 1000, -1, 'hold-negative')`, f.walletID, other0)
	requirePgError(t, err, codeCheckViolation, "wallet_holds_consumed_bounds")
	_, err = pool.Exec(ctx, `UPDATE wallet_holds SET consumed = 1000, released_at = now() WHERE id = $1`, holdID)
	require.NoError(t, err, "consuming the whole hold is allowed")

	_, err = pool.Exec(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, 500, 'hold-second')`, f.walletID, sessionID)
	requirePgError(t, err, codeUniqueViolation, "wallet_holds_session_id_key")

	other, err := f.addSession(t, f.addConnector(t, 2), "authorized")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, 500, 'hold-ok')`, f.walletID, other)
	requirePgError(t, err, codeUniqueViolation, "wallet_holds_idempotency_key_key")
}

// TestWalletHoldGuard checks the 0003_wallet_guards trigger: consumed only
// rises, released_at is set once, the identifying columns never change and
// rows are never deleted.
func TestWalletHoldGuard(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	sessionID, err := f.addSession(t, f.connectorID, "authorized")
	require.NoError(t, err)
	var holdID string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, 1000, 'guard-hold') RETURNING id::text`, f.walletID, sessionID).Scan(&holdID))

	refused := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, append([]any{holdID}, args...)...)
		requirePgError(t, err, codeRaiseException, "")
	}

	_, err = pool.Exec(ctx, `UPDATE wallet_holds SET consumed = 300 WHERE id = $1`, holdID)
	require.NoError(t, err, "raising consumed is allowed")
	refused(`UPDATE wallet_holds SET consumed = 299 WHERE id = $1`)
	refused(`UPDATE wallet_holds SET consumed = 0 WHERE id = $1`)

	refused(`UPDATE wallet_holds SET amount = 2000 WHERE id = $1`)
	refused(`UPDATE wallet_holds SET idempotency_key = 'other' WHERE id = $1`)
	otherWallet := newFixture(t, pool).walletID
	refused(`UPDATE wallet_holds SET wallet_id = $2 WHERE id = $1`, otherWallet)
	otherSession, err := f.addSession(t, f.addConnector(t, 2), "authorized")
	require.NoError(t, err)
	refused(`UPDATE wallet_holds SET session_id = $2 WHERE id = $1`, otherSession)
	refused(`UPDATE wallet_holds SET created_at = created_at - interval '1 day' WHERE id = $1`)
	refused(`DELETE FROM wallet_holds WHERE id = $1`)

	_, err = pool.Exec(ctx, `UPDATE wallet_holds SET released_at = now() WHERE id = $1`, holdID)
	require.NoError(t, err, "releasing once is allowed")
	refused(`UPDATE wallet_holds SET released_at = NULL WHERE id = $1`)
	refused(`UPDATE wallet_holds SET released_at = now() + interval '1 hour' WHERE id = $1`)
	refused(`UPDATE wallet_holds SET consumed = 400 WHERE id = $1`) // nothing is consumed after release

	_, err = pool.Exec(ctx, `TRUNCATE wallet_holds CASCADE`)
	requirePgError(t, err, codeRaiseException, "")

	var consumed int64
	var released bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT consumed, released_at IS NOT NULL FROM wallet_holds WHERE id = $1`,
		holdID).Scan(&consumed, &released))
	assert.Equal(t, int64(300), consumed)
	assert.True(t, released)
}

// --- payments ----------------------------------------------------------------

func TestPaymentReferenceAndIdempotencyKeyUnique(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	require.NoError(t, f.addPayment(t, "EBC-ABCDEFGH23", "topup-1"))
	requirePgError(t, f.addPayment(t, "EBC-ABCDEFGH23", "topup-2"), codeUniqueViolation, "payments_reference_key")
	requirePgError(t, f.addPayment(t, "EBC-ZZZZZZZZ77", "topup-1"), codeUniqueViolation, "payments_idempotency_key_key")
	requirePgError(t, f.addPayment(t, "PAY-1", "topup-3"), codeCheckViolation, "payments_reference_format")

	var paymentID string
	require.NoError(t, pool.QueryRow(ctx, `SELECT id::text FROM payments WHERE reference = 'EBC-ABCDEFGH23'`).Scan(&paymentID))
	insertAttempt := func(key string) error {
		_, err := pool.Exec(ctx, `INSERT INTO payment_attempts (payment_id, provider, idempotency_key)
			VALUES ($1, 'nexpay', $2)`, paymentID, key)
		return err
	}
	require.NoError(t, insertAttempt("attempt-1"))
	requirePgError(t, insertAttempt("attempt-1"), codeUniqueViolation, "payment_attempts_idempotency_key_key")
}

func TestPaymentStatusChecked(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	require.NoError(t, f.addPayment(t, "EBC-STATUS0001", "status-1"))

	for _, s := range []string{"pending", "successful", "failed", "cancelled", "expired", "reversed", "refunded"} {
		_, err := pool.Exec(ctx, `UPDATE payments SET status = $1 WHERE reference = 'EBC-STATUS0001'`, s)
		assert.NoError(t, err, s)
	}
	_, err := pool.Exec(ctx, `UPDATE payments SET status = 'paid' WHERE reference = 'EBC-STATUS0001'`)
	requirePgError(t, err, codeCheckViolation, "payments_status_valid")

	_, err = pool.Exec(ctx, `INSERT INTO payments (user_id, reference, provider, channel, amount, idempotency_key)
		VALUES ($1, 'EBC-STATUS0002', 'nexpay', 'mtn_momo', 0, 'status-2')`, f.userID)
	requirePgError(t, err, codeCheckViolation, "payments_amount_positive")

	_, err = pool.Exec(ctx, `INSERT INTO payments (user_id, reference, provider, channel, amount, idempotency_key)
		VALUES ($1, 'EBC-STATUS0003', 'nexpay', 'paypal', 5000, 'status-3')`, f.userID)
	requirePgError(t, err, codeCheckViolation, "payments_channel_valid")
}

func TestWebhookEventIdUnique(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	insert := func() error {
		_, err := pool.Exec(ctx, `INSERT INTO payment_webhooks (provider, event_id, payload)
			VALUES ('nexpay', 'evt_123', '{}')`)
		return err
	}
	require.NoError(t, insert())
	requirePgError(t, insert(), codeUniqueViolation, "payment_webhooks_event_id_key")
}

// --- charging ----------------------------------------------------------------

var sessionStates = []string{
	"created", "payment_pending", "authorized", "start_requested", "starting", "charging",
	"stop_requested", "stopping", "completed", "failed", "interrupted", "reconciliation_pending",
}

func TestOneActiveSessionPerConnector(t *testing.T) {
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	_, err := f.addSession(t, f.connectorID, "authorized")
	require.NoError(t, err)
	_, err = f.addSession(t, f.connectorID, "authorized")
	requirePgError(t, err, codeUniqueViolation, "charging_sessions_one_active_per_connector")

	// Every non-terminal state occupies the connector, including interrupted and
	// reconciliation_pending; completed and failed do not.
	for _, occupying := range []string{"charging", "interrupted", "reconciliation_pending", "stop_requested"} {
		c := f.addConnector(t, 10+slices.Index(sessionStates, occupying))
		_, err := f.addSession(t, c, occupying)
		require.NoError(t, err)
		_, err = f.addSession(t, c, "authorized")
		requirePgError(t, err, codeUniqueViolation, "charging_sessions_one_active_per_connector")
	}

	free := f.addConnector(t, 2)
	for i := 0; i < 3; i++ {
		_, err := f.addSession(t, free, "completed")
		require.NoError(t, err)
		_, err = f.addSession(t, free, "failed")
		require.NoError(t, err)
	}
	_, err = f.addSession(t, free, "created")
	require.NoError(t, err, "a connector with only finished sessions is free")
}

func TestSessionStateChecked(t *testing.T) {
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	for i, s := range sessionStates {
		c := f.addConnector(t, 100+i)
		_, err := f.addSession(t, c, s)
		assert.NoError(t, err, s)
	}
	_, err := f.addSession(t, f.addConnector(t, 200), "paused")
	requirePgError(t, err, codeCheckViolation, "charging_sessions_state_valid")

	_, err = pool.Exec(context.Background(), `INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot, energy_wh)
		VALUES ($1, $2, 'charging', '{}', -1)`, f.userID, f.addConnector(t, 201))
	requirePgError(t, err, codeCheckViolation, "charging_sessions_energy_nonnegative")
}

func TestChargingAuthorizationUniques(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	s1, err := f.addSession(t, f.connectorID, "authorized")
	require.NoError(t, err)
	s2, err := f.addSession(t, f.addConnector(t, 2), "authorized")
	require.NoError(t, err)

	insert := func(sessionID, idTag, key string) error {
		_, err := pool.Exec(ctx, `INSERT INTO charging_authorizations
			(session_id, user_id, connector_id, charger_id, id_tag, idempotency_key, expires_at, tariff_snapshot, hold_amount)
			VALUES ($1, $2, (SELECT connector_id FROM charging_sessions WHERE id = $1), $3, $4, $5,
			        now() + interval '2 minutes', '{}', 1000)`,
			sessionID, f.userID, f.chargerID, idTag, key)
		return err
	}
	require.NoError(t, insert(s1, "0123456789abcdef", "auth-key-1"))
	requirePgError(t, insert(s2, "0123456789abcdef", "auth-key-2"), codeUniqueViolation, "charging_authorizations_id_tag_key")
	requirePgError(t, insert(s2, "fedcba9876543210", "auth-key-1"), codeUniqueViolation,
		"charging_authorizations_user_id_idempotency_key_key")
	requirePgError(t, insert(s2, "NOT-HEX-TAG-0000", "auth-key-3"), codeCheckViolation, "charging_authorizations_id_tag_format")
}

func TestOCPPTransactionSequence(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	var a, b int32
	require.NoError(t, pool.QueryRow(ctx, `SELECT nextval('ocpp_transaction_seq')`).Scan(&a))
	require.NoError(t, pool.QueryRow(ctx, `SELECT nextval('ocpp_transaction_seq')`).Scan(&b))
	assert.Greater(t, a, int32(0))
	assert.Equal(t, a+1, b)
}

// TestOCPPTransactions: ids come from ocpp_transaction_seq, a replayed start
// collides on the start key, and the checks hold (R82).
func TestOCPPTransactions(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	insert := func(connector int, tag string, meterStart int64, startedAt string) (int32, error) {
		var id int32
		err := pool.QueryRow(ctx, `INSERT INTO ocpp_transactions (charger_id, connector_no, id_tag, meter_start_wh, started_at)
			VALUES ($1, $2, $3, $4, $5::timestamptz) RETURNING ocpp_tx_id`, f.chargerID, connector, tag, meterStart, startedAt).Scan(&id)
		return id, err
	}
	var before int32
	require.NoError(t, pool.QueryRow(ctx, `SELECT nextval('ocpp_transaction_seq')`).Scan(&before))
	id, err := insert(1, "0123456789abcdef", 1000, "2026-12-14T08:00:00Z")
	require.NoError(t, err)
	assert.Equal(t, before+1, id, "the id comes from ocpp_transaction_seq")

	_, err = insert(1, "0123456789abcdef", 1000, "2026-12-14T08:00:00Z")
	requirePgError(t, err, codeUniqueViolation, "ocpp_transactions_start_key")
	_, err = insert(1, "0123456789abcdef", -1, "2026-12-14T08:00:01Z")
	requirePgError(t, err, codeCheckViolation, "ocpp_transactions_meter_start_nonnegative")
	_, err = insert(-1, "0123456789abcdef", 0, "2026-12-14T08:00:02Z")
	requirePgError(t, err, codeCheckViolation, "ocpp_transactions_connector_no_nonnegative")

	_, err = pool.Exec(ctx, `UPDATE ocpp_transactions SET stopped_at = started_at - interval '1 second' WHERE ocpp_tx_id = $1`, id)
	requirePgError(t, err, codeCheckViolation, "ocpp_transactions_times_ordered")

	var deleteRule string
	require.NoError(t, pool.QueryRow(ctx, `SELECT confdeltype::text FROM pg_constraint
		WHERE conrelid = 'ocpp_transactions'::regclass AND contype = 'f'`).Scan(&deleteRule))
	assert.Equal(t, "r", deleteRule, "RESTRICT")
	var indexed bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes
		WHERE indexname = 'ocpp_transactions_active_idx' AND indexdef LIKE '%WHERE (stopped_at IS NULL)%')`).Scan(&indexed))
	assert.True(t, indexed)
}

// --- network -----------------------------------------------------------------

func TestStationCoordinatesChecked(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	insert := func(lat, lng float64) error {
		_, err := pool.Exec(ctx, `INSERT INTO stations (organization_id, name, lat, lng) VALUES ($1, $2, $3, $4)`,
			f.orgID, fmt.Sprintf("S %v %v", lat, lng), lat, lng)
		return err
	}
	require.NoError(t, insert(90, 180))
	require.NoError(t, insert(-90, -180))
	requirePgError(t, insert(91, 30), codeCheckViolation, "stations_lat_range")
	requirePgError(t, insert(-90.0001, 30), codeCheckViolation, "stations_lat_range")
	requirePgError(t, insert(-1.9, 180.5), codeCheckViolation, "stations_lng_range")
	requirePgError(t, insert(-1.9, -181), codeCheckViolation, "stations_lng_range")

	_, err := pool.Exec(ctx, `INSERT INTO stations (organization_id, name, lat, lng) VALUES ($1, 'NaN', 'NaN', 30)`, f.orgID)
	requirePgError(t, err, codeCheckViolation, "stations_lat_range")
	_, err = pool.Exec(ctx, `INSERT INTO stations (organization_id, name, lat) VALUES ($1, 'no lng', 1)`, f.orgID)
	requirePgError(t, err, codeNotNull, "")
}

func TestSpatialIndexExists(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	indexes := strings(t, pool, `SELECT indexname FROM pg_indexes
		WHERE tablename = 'stations' AND indexname IN ('stations_geog_gist', 'stations_earth_gist')`)
	require.Len(t, indexes, 1, "exactly one spatial index on stations")

	var method string
	require.NoError(t, pool.QueryRow(ctx, `SELECT am.amname FROM pg_class c JOIN pg_am am ON am.oid = c.relam
		WHERE c.relname = $1`, indexes[0]).Scan(&method))
	assert.Equal(t, "gist", method)

	f := newFixture(t, pool)
	switch indexes[0] {
	case "stations_geog_gist":
		t.Log("spatial branch: postgis (stations.geog geography(Point,4326) + GiST)")
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM stations
			WHERE ST_DWithin(geog, ST_SetSRID(ST_MakePoint(30.06, -1.944), 4326)::geography, 1000)
			AND id = $1`, f.stationID).Scan(&n))
		assert.Equal(t, 1, n)
	case "stations_earth_gist":
		t.Log("spatial branch: earthdistance (cube + earthdistance, GiST on ll_to_earth(lat, lng))")
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM stations
			WHERE earth_box(ll_to_earth(-1.944, 30.06), 1000) @> ll_to_earth(lat, lng)
			AND earth_distance(ll_to_earth(-1.944, 30.06), ll_to_earth(lat, lng)) < 1000
			AND id = $1`, f.stationID).Scan(&n))
		assert.Equal(t, 1, n)
	}
}

// TestSpatialDownKeepsPreexistingExtensions: 0002's down drops only the
// extensions 0002 itself created (the dev database installs them up front).
func TestSpatialDownKeepsPreexistingExtensions(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	var postgis bool
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'postgis')`).Scan(&postgis))
	if postgis {
		t.Skip("postgis is installed: this test covers the earthdistance branch only")
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	p, err := migrations.NewProvider(sqlDB)
	require.NoError(t, err)

	extensions := func() []string {
		return strings(t, pool, `SELECT extname FROM pg_extension WHERE extname IN ('cube','earthdistance') ORDER BY 1`)
	}
	_, err = p.DownTo(ctx, 1)
	require.NoError(t, err)
	assert.Empty(t, extensions(), "extensions created by 0002 are dropped by its down")

	_, err = pool.Exec(ctx, `CREATE EXTENSION cube; CREATE EXTENSION earthdistance`)
	require.NoError(t, err)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	_, err = p.DownTo(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"cube", "earthdistance"}, extensions(), "pre-existing extensions survive down")
	assert.Empty(t, strings(t, pool, `SELECT indexname FROM pg_indexes WHERE indexname = 'stations_earth_gist'`))
}

func TestChargerFlagsSimulated(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	var simulated bool
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO chargers (station_id, identity, rated_kw)
		VALUES ($1, 'HW-0001', 22) RETURNING is_simulated`, f.stationID).Scan(&simulated))
	assert.False(t, simulated, "a charger is real hardware unless marked simulated")

	_, err := pool.Exec(ctx, `INSERT INTO chargers (station_id, identity, rated_kw, is_simulated)
		VALUES ($1, 'HW-0002', 22, NULL)`, f.stationID)
	requirePgError(t, err, codeNotNull, "")

	var nullable string
	require.NoError(t, pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name = 'chargers' AND column_name = 'is_simulated'`).Scan(&nullable))
	assert.Equal(t, "NO", nullable)

	_, err = pool.Exec(ctx, `INSERT INTO charger_events (charger_id, charger_identity, direction, action, message_id, payload)
		VALUES ($1, 'SIM', 'in', 'Heartbeat', 'm1', '{}')`, f.chargerID)
	require.NoError(t, err)
	var eventSimulated bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT simulated FROM charger_events WHERE message_id = 'm1'`).Scan(&eventSimulated))
	assert.False(t, eventSimulated)
	_, err = pool.Exec(ctx, `INSERT INTO charger_events (charger_identity, direction, action, payload)
		VALUES ('UNKNOWN', 'sideways', 'Heartbeat', '{}')`)
	requirePgError(t, err, codeCheckViolation, "charger_events_direction_valid")
}

func TestChargerAndConnectorVocabulary(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)

	for i, p := range []string{"ocpp1.6", "ocpp2.0.1", "simulator"} {
		_, err := pool.Exec(ctx, `INSERT INTO chargers (station_id, identity, protocol, rated_kw) VALUES ($1, $2, $3, 7)`,
			f.stationID, fmt.Sprintf("P-%d", i), p)
		assert.NoError(t, err, p)
	}
	_, err := pool.Exec(ctx, `INSERT INTO chargers (station_id, identity, protocol, rated_kw) VALUES ($1, 'P-x', 'ocpp1.5', 7)`, f.stationID)
	requirePgError(t, err, codeCheckViolation, "chargers_protocol_valid")
	_, err = pool.Exec(ctx, `INSERT INTO chargers (station_id, identity, rated_kw) VALUES ($1, $2, 7)`,
		f.stationID, f.identity)
	requirePgError(t, err, codeUniqueViolation, "chargers_identity_key")

	for i, ty := range []string{"GBT_AC", "GBT_DC", "CCS2", "TYPE2", "CHADEMO"} {
		_, err := pool.Exec(ctx, `INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, $2, $3)`,
			f.chargerID, 2+i, ty)
		assert.NoError(t, err, ty)
	}
	_, err = pool.Exec(ctx, `INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, 50, 'TYPE1')`, f.chargerID)
	requirePgError(t, err, codeCheckViolation, "connectors_type_valid")
	_, err = pool.Exec(ctx, `INSERT INTO connectors (charger_id, connector_no, type) VALUES ($1, 1, 'CCS2')`, f.chargerID)
	requirePgError(t, err, codeUniqueViolation, "connectors_charger_id_connector_no_key")
}

func TestMeterValuesDeduplicated(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	insert := func(txID any) error {
		_, err := pool.Exec(ctx, `INSERT INTO charger_meter_values
			(charger_id, connector_no, ocpp_tx_id, sampled_at, measurand, value, unit)
			VALUES ($1, 1, $2, '2026-12-14T10:00:00Z', 'Energy.Active.Import.Register', 1234, 'Wh')`, f.chargerID, txID)
		return err
	}
	require.NoError(t, insert(7))
	requirePgError(t, insert(7), codeUniqueViolation, "charger_meter_values_dedupe")
	require.NoError(t, insert(nil), "a sample outside a transaction is stored")
	requirePgError(t, insert(nil), codeUniqueViolation, "charger_meter_values_dedupe")
}

func TestQRTokenConstraints(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	hash := randomHash()

	_, err := pool.Exec(ctx, `INSERT INTO qr_tokens (kind, connector_id, token_hash) VALUES ('connector', $1, $2)`,
		f.connectorID, hash)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO qr_tokens (kind, station_id, token_hash) VALUES ('station', $1, $2)`,
		f.stationID, hash)
	requirePgError(t, err, codeUniqueViolation, "qr_tokens_token_hash_key")

	_, err = pool.Exec(ctx, `INSERT INTO qr_tokens (kind, connector_id, token_hash) VALUES ('charger', $1, $2)`,
		f.connectorID, randomHash())
	requirePgError(t, err, codeCheckViolation, "qr_tokens_kind_valid")
	_, err = pool.Exec(ctx, `INSERT INTO qr_tokens (kind, station_id, token_hash) VALUES ('connector', $1, $2)`,
		f.stationID, randomHash())
	requirePgError(t, err, codeCheckViolation, "qr_tokens_target_matches_kind")

	// Only one live token per target; a revoked one does not count.
	_, err = pool.Exec(ctx, `INSERT INTO qr_tokens (kind, connector_id, token_hash) VALUES ('connector', $1, $2)`,
		f.connectorID, randomHash())
	requirePgError(t, err, codeUniqueViolation, "qr_tokens_one_live_per_connector")
	_, err = pool.Exec(ctx, `UPDATE qr_tokens SET revoked_at = now() WHERE connector_id = $1`, f.connectorID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO qr_tokens (kind, connector_id, token_hash) VALUES ('connector', $1, $2)`,
		f.connectorID, randomHash())
	require.NoError(t, err)
}

// --- identity ----------------------------------------------------------------

func TestUserConstraints(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	roles := []string{"super_admin", "enebula_admin", "operations_manager", "station_manager",
		"partner_admin", "partner_staff", "customer", "support_agent"}
	for _, r := range roles {
		_, err := pool.Exec(ctx, `INSERT INTO users (phone, role) VALUES ($1, $2)`, randomPhone(), r)
		assert.NoError(t, err, r)
	}
	_, err := pool.Exec(ctx, `INSERT INTO users (phone, role) VALUES ($1, 'partner_support')`, randomPhone())
	requirePgError(t, err, codeCheckViolation, "users_role_valid")

	_, err = pool.Exec(ctx, `INSERT INTO users (phone) VALUES ('+250788123456')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO users (phone) VALUES ('+250788123456')`)
	requirePgError(t, err, codeUniqueViolation, "users_phone_key")
	_, err = pool.Exec(ctx, `INSERT INTO users (phone) VALUES ('0788123456')`)
	requirePgError(t, err, codeCheckViolation, "users_phone_e164")

	_, err = pool.Exec(ctx, `INSERT INTO users (email, role) VALUES ('Ops@Enebula.rw', 'enebula_admin')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO users (email, role) VALUES ('ops@enebula.rw', 'enebula_admin')`)
	requirePgError(t, err, codeUniqueViolation, "users_email_key")

	_, err = pool.Exec(ctx, `INSERT INTO users (role) VALUES ('customer')`)
	requirePgError(t, err, codeCheckViolation, "users_phone_or_email")
}

// --- documents ---------------------------------------------------------------

func TestReceiptUniques(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	s1, err := f.addSession(t, f.connectorID, "completed")
	require.NoError(t, err)
	s2, err := f.addSession(t, f.connectorID, "completed")
	require.NoError(t, err)

	insert := func(number, sessionID string) error {
		_, err := pool.Exec(ctx, `INSERT INTO receipts (number, session_id, user_id, station_id, connector_id,
			station_name, connector_label, connector_no, started_at, stopped_at, energy_wh, duration_seconds,
			unit_price_per_kwh, vat_bps, vat_rwf, subtotal_rwf, total_rwf, payment_reference)
			VALUES ($1, $2, $3, $4, $5, 'Dove Hotel Kigali', 'SIM #1', 1, now() - interval '1 hour', now(),
			        1234, 3600, 350, 1800, 66, 366, 432, 'WLT-1')`,
			number, sessionID, f.userID, f.stationID, f.connectorID)
		return err
	}
	require.NoError(t, insert("ENB-2026-000001", s1))
	requirePgError(t, insert("ENB-2026-000002", s1), codeUniqueViolation, "receipts_session_id_key")
	requirePgError(t, insert("ENB-2026-000001", s2), codeUniqueViolation, "receipts_number_key")
	requirePgError(t, insert("2026-1", s2), codeCheckViolation, "receipts_number_format")

	_, err = pool.Exec(ctx, `INSERT INTO receipt_counters (year, last_value) VALUES (2026, 1)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO receipt_counters (year, last_value) VALUES (2026, 2)`)
	requirePgError(t, err, codeUniqueViolation, "receipt_counters_pkey")
}

func TestTariffVersionsImmutable(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	f := newFixture(t, pool)
	var tariffID, versionID string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO tariffs (name, scope, organization_id)
		VALUES ('Default', 'organization', $1) RETURNING id::text`, f.orgID).Scan(&tariffID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO tariff_versions
		(tariff_id, sell_per_kwh, vat_bps, tax_inclusive, max_session_minutes, max_session_wh, valid_from)
		VALUES ($1, 350, 1800, true, 240, 60000, now()) RETURNING id::text`, tariffID).Scan(&versionID))

	_, err := pool.Exec(ctx, `UPDATE tariff_versions SET sell_per_kwh = 400 WHERE id = $1`, versionID)
	requirePgError(t, err, codeRaiseException, "")
	_, err = pool.Exec(ctx, `DELETE FROM tariff_versions WHERE id = $1`, versionID)
	requirePgError(t, err, codeRaiseException, "")
	_, err = pool.Exec(ctx, `UPDATE tariff_versions SET valid_to = now() + interval '1 day' WHERE id = $1`, versionID)
	require.NoError(t, err, "closing a version (valid_to) is the one allowed change")

	_, err = pool.Exec(ctx, `INSERT INTO tariffs (name, scope, organization_id, station_id)
		VALUES ('Bad', 'organization', $1, $2)`, f.orgID, f.stationID)
	requirePgError(t, err, codeCheckViolation, "tariffs_target_matches_scope")
}

// --- column types ------------------------------------------------------------

// TestMoneyAndEnergyColumnsAreBigint: money is whole RWF and energy is Wh, both
// int64; no float or numeric type holds either.
func TestMoneyAndEnergyColumnsAreBigint(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	rows, err := pool.Query(ctx, `SELECT table_name, column_name, data_type FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name <> 'goose_db_version'
		AND (column_name ~ '(_rwf|_wh|_w|_per_kwh|_per_session)$'
		     OR column_name IN ('amount', 'balance', 'balance_after', 'consumed', 'hold_amount'))`)
	require.NoError(t, err)
	n := 0
	for rows.Next() {
		var table, column, typ string
		require.NoError(t, rows.Scan(&table, &column, &typ))
		assert.Equal(t, "bigint", typ, "%s.%s", table, column)
		n++
	}
	require.NoError(t, rows.Err())
	assert.Greater(t, n, 15, "the query found the money and energy columns")

	floats := strings(t, pool, `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND data_type IN ('real', 'double precision', 'numeric') ORDER BY 1`)
	assert.Equal(t, []string{"chargers.rated_kw", "connectors.max_power_kw", "stations.lat", "stations.lng"}, floats,
		"only coordinates and the rated powers are non-integer")

	notTZ := strings(t, pool, `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name ~ '_at$' AND data_type <> 'timestamp with time zone'`)
	assert.Empty(t, notTZ, "every *_at column is timestamptz")
}

// TestFinancialForeignKeysRestrict: rows that explain money never disappear
// through a cascading delete.
func TestFinancialForeignKeysRestrict(t *testing.T) {
	pool := dbtest.New(t)
	cascading := strings(t, pool, `SELECT conrelid::regclass::text || ' -> ' || confrelid::regclass::text
		FROM pg_constraint WHERE contype = 'f' AND confdeltype IN ('c', 'n', 'd')
		AND conrelid::regclass::text IN ('wallets', 'wallet_ledger_entries', 'wallet_holds', 'payments',
		    'payment_attempts', 'payment_webhooks', 'charging_sessions', 'charging_authorizations', 'receipts')
		ORDER BY 1`)
	assert.Empty(t, cascading)
}

// TestCustomerPasswordsBackfill: 0016 marks every existing customer's phone as
// verified (they all signed in with a one-time code) and leaves staff alone.
func TestCustomerPasswordsBackfill(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	p, err := migrations.NewProvider(sqlDB)
	require.NoError(t, err)

	_, err = p.DownTo(ctx, 15)
	require.NoError(t, err)
	var customer, staff string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users (phone, role, created_at)
		VALUES ($1, 'customer', '2026-01-02T03:04:05Z') RETURNING id::text`, randomPhone()).Scan(&customer))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO users (phone, email, role, password_hash)
		VALUES ($1, 'staff@example.test', 'operations_manager', 'x') RETURNING id::text`, randomPhone()).Scan(&staff))
	_, err = p.Up(ctx)
	require.NoError(t, err)

	var verified *string
	var mustChange bool
	var failed int
	require.NoError(t, pool.QueryRow(ctx, `SELECT phone_verified_at::text, must_change_password, password_failed_attempts
		FROM users WHERE id = $1`, customer).Scan(&verified, &mustChange, &failed))
	require.NotNil(t, verified, "existing customers are verified")
	assert.Contains(t, *verified, "2026-01-02", "as of their creation")
	assert.False(t, mustChange)
	assert.Zero(t, failed)

	require.NoError(t, pool.QueryRow(ctx, `SELECT phone_verified_at::text FROM users WHERE id = $1`, staff).Scan(&verified))
	assert.Nil(t, verified, "staff rows untouched")

	_, err = pool.Exec(ctx, `UPDATE users SET password_failed_attempts = -1 WHERE id = $1`, customer)
	requirePgError(t, err, "23514", "users_password_failed_attempts_nonnegative")
	var tv int
	require.NoError(t, pool.QueryRow(ctx, `SELECT token_version FROM users WHERE id = $1`, customer).Scan(&tv))
	assert.Zero(t, tv, "existing access tokens (no tv claim = 0) stay valid")
	_, err = pool.Exec(ctx, `UPDATE users SET token_version = -1 WHERE id = $1`, customer)
	requirePgError(t, err, "23514", "users_token_version_nonnegative")
}
