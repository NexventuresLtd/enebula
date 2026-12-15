package receipts_test

import (
	"fmt"
	"net/http"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

var numberFormat = regexp.MustCompile(`^ENB-\d{4}-\d{6}$`)

func TestSplitVAT(t *testing.T) {
	for _, tc := range []struct {
		total         int64
		bps           int
		subtotal, vat int64
		name          string
	}{
		{432, 1800, 366, 66, "the brief's 432 RWF at 18 percent"},
		{432, 0, 432, 0, "no VAT in the snapshot"},
		{0, 1800, 0, 0, "nothing charged"},
		{1, 1800, 1, 0, "one RWF carries no VAT"},
		{100, 1800, 85, 15, "100/1.18 = 84.75 rounds up"},
		{1000, 500, 952, 48, "1000/1.05 = 952.38 rounds down"},
		{3, 10000, 2, 1, "an exact half rounds up (3/2 = 1.5)"},
		{432, 2100, 357, 75, "a non-default rate (432/1.21 = 357.02)"},
	} {
		sub, vat, err := receipts.SplitVAT(tc.total, tc.bps)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.subtotal, sub, tc.name)
		assert.Equal(t, tc.vat, vat, tc.name)
		assert.Equal(t, tc.total, sub+vat, tc.name)
	}
	for _, bad := range []struct {
		total int64
		bps   int
	}{{-1, 1800}, {432, -1}, {432, 10001}, {1 << 62, 1800}} {
		_, _, err := receipts.SplitVAT(bad.total, bad.bps)
		assert.Error(t, err, "%+v", bad)
	}
}

func (e *env) receiptOf(sessionID uuid.UUID) (receipts.Receipt, bool) {
	e.t.Helper()
	var id uuid.UUID
	var owner uuid.UUID
	err := e.pool.QueryRow(e.ctx, `SELECT id, user_id FROM receipts WHERE session_id = $1`, sessionID).Scan(&id, &owner)
	if err == pgx.ErrNoRows {
		return receipts.Receipt{}, false
	}
	require.NoError(e.t, err)
	r, err := e.rcpt.Get(e.ctx, owner, id)
	require.NoError(e.t, err)
	return r, true
}

// TestReceipt_TotalsEqualTheLedger: 350 RWF/kWh and 1234 Wh bill 431 RWF in
// ticks and 1 RWF at settlement; the receipt shows the 432 RWF the wallet was
// charged, split 366 + 66 at 1800 bps, and is linked from the session.
func TestReceipt_TotalsEqualTheLedger(t *testing.T) {
	e := newEnv(t)
	s := e.site("Dove Hotel Kigali", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 101)
	require.NoError(t, err)

	r, ok := e.receiptOf(id)
	require.True(t, ok, "settlement issued the receipt")
	assert.Regexp(t, numberFormat, r.Number)
	assert.Equal(t, fmt.Sprintf("ENB-%d-000001", e.clk.Now().In(time.FixedZone("CAT", 7200)).Year()), r.Number)
	assert.Equal(t, int64(432), r.TotalRWF)
	assert.Equal(t, int64(366), r.SubtotalRWF)
	assert.Equal(t, int64(66), r.VATRWF)
	assert.Equal(t, 1800, r.VATBps)
	assert.Equal(t, int64(1234), r.EnergyWh)
	assert.Equal(t, int64(350), r.UnitPriceRWFKWh)
	assert.Equal(t, "Dove Hotel Kigali", r.Station.Name)
	assert.Equal(t, "KG 7 Ave, Kigali", r.Station.Address)
	assert.Equal(t, 1, r.Connector.Number)
	assert.Equal(t, int64(4*60), r.DurationS, "start to stop on the fake clock")
	assert.True(t, r.Simulated)
	assert.Equal(t, receipts.FiscalStatus, r.FiscalStatus)
	assert.Equal(t, "not_ebm", r.FiscalStatus)
	assert.Equal(t, "Prepaid wallet", r.PaymentMethod)
	assert.NotContains(t, r.Customer.PhoneMasked, c.phone, "the full number is never kept")
	assert.Contains(t, r.Customer.PhoneMasked, "*")

	var billed, settleEntry int64
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT -sum(amount) FROM wallet_ledger_entries WHERE session_id = $1`, id).Scan(&billed))
	assert.Equal(t, billed, r.TotalRWF, "the total is what the ledger charged, not a recomputation")
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT settlement_entry_id FROM charging_sessions WHERE id = $1`, id).Scan(&settleEntry))
	assert.Equal(t, fmt.Sprintf("WLT-%d", settleEntry), r.PaymentReference)

	g := e.request(http.MethodGet, "/api/v1/charging/sessions/"+id.String(), c.token, nil, nil)
	require.Equal(t, http.StatusOK, g.status, "%s", g.raw)
	assert.Equal(t, r.ID.String(), g.data()["receipt_id"], "the session links to its receipt")
}

func TestReceipt_NoVATInSnapshot(t *testing.T) {
	e := newEnv(t)
	s := e.site("Plain", 0)
	c := e.customer(5000)
	id, err := e.charge(s, c, 102)
	require.NoError(t, err)
	r, ok := e.receiptOf(id)
	require.True(t, ok)
	assert.Equal(t, 0, r.VATBps)
	assert.Equal(t, int64(0), r.VATRWF)
	assert.Equal(t, int64(432), r.SubtotalRWF)
	assert.Equal(t, int64(432), r.TotalRWF)
}

func TestReceipt_NonZeroVATRounding(t *testing.T) {
	e := newEnv(t)
	s := e.site("Five percent", 500)
	c := e.customer(5000)
	id, err := e.charge(s, c, 103)
	require.NoError(t, err)
	r, _ := e.receiptOf(id)
	assert.Equal(t, int64(411), r.SubtotalRWF, "432/1.05 = 411.43")
	assert.Equal(t, int64(21), r.VATRWF)
	assert.Equal(t, 500, r.VATBps)
}

// TestReceipt_IdempotentPerSession: issuing twice yields one receipt and
// spends one number.
func TestReceipt_IdempotentPerSession(t *testing.T) {
	e := newEnv(t)
	s := e.site("Idem", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 104)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, id) }))
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM receipts WHERE session_id = $1`, id))
	assert.Equal(t, 1, e.count(`SELECT sum(last_value) FROM receipt_counters`), "the second call spent no number")
}

// TestReceipt_RolledBackWithTheSettlement: the receipt is written in the
// settlement's transaction, so when issuing fails nothing of the settlement
// (nor the receipt, nor its number) is kept and the session stays open for the
// watchdog to retry.
func TestReceipt_RolledBackWithTheSettlement(t *testing.T) {
	e := newEnv(t, failReceipts())
	s := e.site("Rollback", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 105)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "issuing receipt")
	var state string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT state FROM charging_sessions WHERE id = $1`, id).Scan(&state))
	assert.NotEqual(t, "completed", state, "the settlement rolled back")
	assert.Zero(t, e.count(`SELECT count(*) FROM receipts`))
	assert.Zero(t, e.count(`SELECT count(*) FROM receipt_counters`), "the number was never spent")
}

func TestIssue_RefusesWhatIsNotCompleted(t *testing.T) {
	e := newEnv(t)
	err := db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, uuid.New()) })
	require.Error(t, err, "no such session")

	s := e.site("Open", 1800)
	c := e.customer(5000)
	tok, err := e.qrs.Regenerate(e.ctx, "connector", s.conn)
	require.NoError(t, err)
	r := e.request(http.MethodPost, "/api/v1/charging/sessions", c.token, map[string]string{"Idempotency-Key": uuid.NewString()},
		map[string]string{"connector_id": s.conn.String(), "qr_token": tok, "pin": "1234"})
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	open, err := uuid.Parse(r.data()["id"].(string))
	require.NoError(t, err)
	err = db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, open) })
	require.Error(t, err, "a session that is not completed has no receipt")
	assert.Zero(t, e.count(`SELECT count(*) FROM receipts`))
}

// TestReceipt_UsesSnapshotNotCurrentData: renaming the station afterwards does
// not change the receipt.
func TestReceipt_UsesSnapshotNotCurrentData(t *testing.T) {
	e := newEnv(t)
	s := e.site("Old Name", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 106)
	require.NoError(t, err)
	e.exec(`UPDATE stations SET name = 'New Name', address = 'Elsewhere' WHERE id = $1`, s.stationID)
	e.exec(`UPDATE connectors SET connector_no = 7 WHERE id = $1`, s.conn)
	r, _ := e.receiptOf(id)
	assert.Equal(t, "Old Name", r.Station.Name)
	assert.Equal(t, "KG 7 Ave, Kigali", r.Station.Address)
	assert.Equal(t, 1, r.Connector.Number)
	assert.Equal(t, int64(350), r.UnitPriceRWFKWh, "from the session's tariff snapshot")
}

func TestReceipt_ImmutableOnceIssued(t *testing.T) {
	e := newEnv(t)
	s := e.site("Frozen", 1800)
	c := e.customer(5000)
	_, err := e.charge(s, c, 107)
	require.NoError(t, err)
	_, err = e.pool.Exec(e.ctx, `UPDATE receipts SET total_rwf = 1, subtotal_rwf = 1, vat_rwf = 0`)
	require.Error(t, err)
}

// seedCompleted inserts a completed session with no ledger entries.
func (e *env) seedCompleted(s site, c customer) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO charging_sessions
		(user_id, connector_id, state, energy_wh, tariff_snapshot, simulated, started_at, stopped_at)
		VALUES ($1, $2, 'completed', 0, '{"sell_per_kwh":350,"vat_bps":1800,"tax_inclusive":true}', true, now() - interval '1 minute', now())
		RETURNING id`, c.id, s.conn).Scan(&id))
	return id
}

// TestReceiptNumber_SequentialNoGapsUnderConcurrency: parallel settlements get
// the numbers 1..n, each once.
func TestReceiptNumber_SequentialNoGapsUnderConcurrency(t *testing.T) {
	e := newEnv(t)
	s := e.site("Busy", 1800)
	c := e.customer(0)
	const n = 8
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = e.seedCompleted(s, c)
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range ids {
		wg.Go(func() {
			errs[i] = db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, ids[i]) })
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	rows, err := e.pool.Query(e.ctx, `SELECT number FROM receipts`)
	require.NoError(t, err)
	got := map[string]bool{}
	for rows.Next() {
		var num string
		require.NoError(t, rows.Scan(&num))
		got[num] = true
	}
	require.NoError(t, rows.Err())
	year := e.clk.Now().In(time.FixedZone("CAT", 7200)).Year()
	require.Len(t, got, n)
	for i := 1; i <= n; i++ {
		assert.True(t, got[fmt.Sprintf("ENB-%d-%06d", year, i)], "number %d issued", i)
	}
	r, ok := e.receiptOf(ids[0])
	require.True(t, ok)
	assert.Equal(t, "WLT-NONE", r.PaymentReference, "nothing was charged, so no ledger entry")
	assert.Equal(t, int64(0), r.TotalRWF)
}

func TestReceipt_StaffScope(t *testing.T) {
	e := newEnv(t)
	s := e.site("Scoped", 1800)
	other := e.site("Other org", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 108)
	require.NoError(t, err)
	r, _ := e.receiptOf(id)

	got, err := e.rcpt.GetInScope(e.ctx, stations.ScopeAll(), r.ID)
	require.NoError(t, err)
	assert.Equal(t, r.ID, got.ID)
	got, err = e.rcpt.GetInScope(e.ctx, stations.ScopeFor(e.staff(identity.RolePartnerAdmin, &s.orgID)), r.ID)
	require.NoError(t, err)
	assert.Equal(t, r.ID, got.ID)
	_, err = e.rcpt.GetInScope(e.ctx, stations.ScopeFor(e.staff(identity.RolePartnerAdmin, &other.orgID)), r.ID)
	assert.ErrorIs(t, err, receipts.ErrNotFound, "another organization's staff")
	_, err = e.rcpt.GetInScope(e.ctx, stations.Scope{}, r.ID)
	assert.ErrorIs(t, err, receipts.ErrNotFound, "the zero scope sees nothing")
	_, err = e.rcpt.Get(e.ctx, e.customer(0).id, r.ID)
	assert.ErrorIs(t, err, receipts.ErrNotFound, "another customer")
}

var _ sessions.ReceiptIssuer = (*receipts.Service)(nil)
