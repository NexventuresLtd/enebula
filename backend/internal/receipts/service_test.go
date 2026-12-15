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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/wallet"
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
	e := newEnv(t, vatRegistered())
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

// The partner agreement's VAT is the hotel's, never the customer's.
func TestReceipt_VATIgnoresPartnerAgreement(t *testing.T) {
	for _, agreementVAT := range []int{0, 500} {
		e := newEnv(t, vatRegistered())
		s := e.site("Dove", 1800)
		e.exec(`INSERT INTO partner_agreements (organization_id, buy_per_kwh, host_fee_per_session, revenue_share_bps, vat_bps, valid_from)
			VALUES ($1, 150, 0, 3000, $2, $3)`, s.orgID, agreementVAT, e.clk.Now().Add(-time.Hour))
		id, err := e.charge(s, e.customer(5000), 104)
		require.NoError(t, err)
		var got int
		require.NoError(t, e.pool.QueryRow(e.ctx,
			`SELECT (tariff_snapshot->>'utility_vat_bps')::int FROM charging_sessions WHERE id = $1`, id).Scan(&got))
		require.Equal(t, agreementVAT, got)
		r, ok := e.receiptOf(id)
		require.True(t, ok)
		assert.Equal(t, 1800, r.VATBps)
		assert.Equal(t, int64(66), r.VATRWF)
		assert.Equal(t, int64(366), r.SubtotalRWF)
		assert.Equal(t, int64(432), r.TotalRWF)
	}
}

func TestReceipt_NoVATInSnapshot(t *testing.T) {
	e := newEnv(t, vatRegistered())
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
	e := newEnv(t, vatRegistered())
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
	id, err := e.charge(s, c, 107)
	require.NoError(t, err)
	before, _ := e.receiptOf(id)
	sqlstate := func(err error) string {
		var pe *pgconn.PgError
		require.ErrorAs(t, err, &pe)
		return pe.Code
	}
	_, err = e.pool.Exec(e.ctx, `UPDATE receipts SET total_rwf = 1, subtotal_rwf = 1, vat_rwf = 0`)
	assert.Equal(t, "23000", sqlstate(err), "UPDATE refused")
	_, err = e.pool.Exec(e.ctx, `DELETE FROM receipts`)
	assert.Equal(t, "23000", sqlstate(err), "DELETE refused")
	_, err = e.pool.Exec(e.ctx, `TRUNCATE receipts`)
	assert.Equal(t, "23000", sqlstate(err), "TRUNCATE refused")
	after, ok := e.receiptOf(id)
	require.True(t, ok, "the row is still there")
	assert.Equal(t, before, after, "and unchanged")

	// INSERT ... ON CONFLICT DO NOTHING (what Issue does) still works.
	tag, err := e.pool.Exec(e.ctx, `INSERT INTO receipts (number, session_id, user_id, station_id, connector_id,
		station_name, connector_label, connector_no, started_at, stopped_at, energy_wh, duration_seconds,
		unit_price_per_kwh, vat_bps, vat_rwf, subtotal_rwf, total_rwf, payment_reference)
		SELECT 'ENB-2026-999999', session_id, user_id, station_id, connector_id, station_name, connector_label, 1,
		started_at, stopped_at, 0, 0, 0, 0, 0, 0, 0, 'x' FROM receipts
		ON CONFLICT (session_id) DO NOTHING`)
	require.NoError(t, err)
	assert.Zero(t, tag.RowsAffected())
}

// seedOpts shapes a seeded completed session.
type seedOpts struct {
	snapshot     string // tariff snapshot JSON; default 350/kWh, 1800 bps, tax-inclusive
	noTimes      bool   // started_at and stopped_at NULL
	cost, unbill int64
}

const defaultSnapshot = `{"sell_per_kwh":350,"vat_bps":1800,"tax_inclusive":true}`

// seed inserts a completed session (no ledger entries yet).
func (e *env) seed(s site, c customer, o seedOpts) uuid.UUID {
	e.t.Helper()
	if o.snapshot == "" {
		o.snapshot = defaultSnapshot
	}
	started, stopped := "now() - interval '1 minute'", "now()"
	if o.noTimes {
		started, stopped = "NULL", "NULL"
	}
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO charging_sessions
		(user_id, connector_id, state, energy_wh, cost_rwf, unbilled_rwf, tariff_snapshot, simulated, started_at, stopped_at)
		VALUES ($1, $2, 'completed', 0, $3, $4, $5::jsonb, true, `+started+`, `+stopped+`) RETURNING id`,
		c.id, s.conn, o.cost, o.unbill, o.snapshot).Scan(&id))
	return id
}

func (e *env) seedCompleted(s site, c customer) uuid.UUID { return e.seed(s, c, seedOpts{}) }

// post runs fn in a transaction against the wallet service.
func (e *env) post(fn func(tx pgx.Tx) error) {
	e.t.Helper()
	require.NoError(e.t, db.WithTx(e.ctx, e.pool, fn))
}

func (e *env) charged(c customer, sid uuid.UUID, amount int64, key string) int64 {
	e.t.Helper()
	var id int64
	e.post(func(tx pgx.Tx) error {
		en, err := e.ws.Deduct(e.ctx, tx, c.walletID, amount, key+":"+sid.String(), wallet.Ref{SessionID: &sid})
		id = en.ID
		return err
	})
	return id
}

func (e *env) issue(sid uuid.UUID) {
	e.t.Helper()
	e.post(func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, sid) })
}

func (e *env) anomalies(sid uuid.UUID) int {
	return e.count(`SELECT count(*) FROM notifications WHERE kind = 'alert' AND code = 'receipt_total_anomaly'
		AND data->>'subject_id' = $1`, "session:"+sid.String())
}

// TestReceipt_TotalCountsOnlyChargesAndTheirReversals: refunds, positive
// adjustments and deposits tagged with the session never push the total
// below zero or block the settlement; a reversed charge nets out.
func TestReceipt_TotalCountsOnlyChargesAndTheirReversals(t *testing.T) {
	e := newEnv(t, vatRegistered())
	s := e.site("Ledger", 1800)
	c := e.customer(10000)
	t.Run("charges only", func(t *testing.T) {
		sid := e.seed(s, c, seedOpts{cost: 432})
		e.charged(c, sid, 431, "tick")
		e.charged(c, sid, 1, "settle")
		e.issue(sid)
		r, _ := e.receiptOf(sid)
		assert.Equal(t, int64(432), r.TotalRWF)
		assert.Zero(t, e.anomalies(sid))
	})
	t.Run("reversal before settlement", func(t *testing.T) {
		sid := e.seed(s, c, seedOpts{cost: 132})
		first := e.charged(c, sid, 300, "tick")
		e.post(func(tx pgx.Tx) error { _, err := e.ws.Reverse(e.ctx, tx, first, "rev:"+sid.String()); return err })
		e.charged(c, sid, 132, "settle")
		e.issue(sid)
		r, _ := e.receiptOf(sid)
		assert.Equal(t, int64(132), r.TotalRWF, "the reversed charge nets out")
		assert.Zero(t, e.anomalies(sid))
	})
	t.Run("refund tagged to the session", func(t *testing.T) {
		sid := e.seed(s, c, seedOpts{cost: 432})
		e.charged(c, sid, 432, "settle")
		e.post(func(tx pgx.Tx) error {
			_, err := e.ws.Refund(e.ctx, tx, c.walletID, 50, "refund:"+sid.String(), wallet.Ref{SessionID: &sid})
			return err
		})
		e.issue(sid)
		r, _ := e.receiptOf(sid)
		assert.Equal(t, int64(432), r.TotalRWF, "a refund is not a charge")
	})
	t.Run("positive adjustment and nothing charged", func(t *testing.T) {
		sid := e.seed(s, c, seedOpts{})
		e.post(func(tx pgx.Tx) error {
			_, err := e.ws.Adjust(e.ctx, tx, c.walletID, 100, "adj:"+sid.String(), wallet.Ref{SessionID: &sid})
			return err
		})
		e.issue(sid) // must not error: the settlement would never complete
		r, ok := e.receiptOf(sid)
		require.True(t, ok)
		assert.Equal(t, int64(0), r.TotalRWF)
		assert.Equal(t, "WLT-NONE", r.PaymentReference)
	})
	t.Run("charged more than the session cost raises an alert", func(t *testing.T) {
		sid := e.seed(s, c, seedOpts{cost: 100})
		e.charged(c, sid, 432, "settle")
		e.issue(sid)
		r, ok := e.receiptOf(sid)
		require.True(t, ok, "the receipt is still issued")
		assert.Equal(t, int64(432), r.TotalRWF)
		assert.Equal(t, 1, e.anomalies(sid))
	})
}

// TestReceipt_MissingTimesDoNotBlockSettlement: started_at/stopped_at NULL
// fall back to created_at / the settle time and raise an alert.
func TestReceipt_MissingTimesDoNotBlockSettlement(t *testing.T) {
	e := newEnv(t)
	s := e.site("Times", 1800)
	c := e.customer(0)
	sid := e.seed(s, c, seedOpts{noTimes: true})
	// created_at defaults to the database's time, which may be ahead of the
	// fake clock; date the session by the same clock as its receipt.
	created := e.clk.Now().Add(-time.Hour)
	_, err := e.pool.Exec(e.ctx, `UPDATE charging_sessions SET created_at = $2 WHERE id = $1`, sid, created)
	require.NoError(t, err)
	e.issue(sid)
	r, ok := e.receiptOf(sid)
	require.True(t, ok)
	assert.WithinDuration(t, created, r.StartedAt, 0, "the creation time")
	assert.WithinDuration(t, e.clk.Now(), r.EndedAt, 0, "the settle time")
	assert.Equal(t, 1, e.anomalies(sid))
}

// TestReceipt_UnbilledShortfallKept: the unbilled amount is stored and
// printed in the PDF, not in the JSON contract.
func TestReceipt_UnbilledShortfallKept(t *testing.T) {
	e := newEnv(t)
	s := e.site("Short", 1800)
	c := e.customer(10000)
	sid := e.seed(s, c, seedOpts{cost: 482, unbill: 50})
	e.charged(c, sid, 432, "settle")
	e.issue(sid)
	var stored int64
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT unbilled_rwf FROM receipts WHERE session_id = $1`, sid).Scan(&stored))
	assert.Equal(t, int64(50), stored)
	r, _ := e.receiptOf(sid)
	assert.Equal(t, int64(50), r.UnbilledRWF)
	assert.Equal(t, int64(432), r.TotalRWF)
	assert.Contains(t, string(receipts.RenderPDF(r)), "(Unbilled shortfall \\(not charged\\))")
	assert.Contains(t, string(receipts.RenderPDF(r)), "(50 RWF)")
	clean := sample()
	assert.NotContains(t, string(receipts.RenderPDF(clean)), "Unbilled")
}

// TestReceipt_VATRegisteredMode: by default no VAT is recorded or printed;
// when VAT_REGISTERED is on, the snapshot's rate is split out.
func TestReceipt_VATRegisteredMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		opts     []envOpt
		snapshot string
		wantSub  int64
		wantVAT  int64
		wantBps  int
		wantRows bool
	}{
		{"default is unregistered", nil, defaultSnapshot, 432, 0, 0, false},
		{"registered", []envOpt{vatRegistered()}, defaultSnapshot, 366, 66, 1800, true},
		{"registered but prices not tax-inclusive", []envOpt{vatRegistered()},
			`{"sell_per_kwh":350,"vat_bps":1800,"tax_inclusive":false}`, 432, 0, 0, false},
		{"registered, no VAT in the snapshot", []envOpt{vatRegistered()},
			`{"sell_per_kwh":350,"vat_bps":0,"tax_inclusive":true}`, 432, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, tc.opts...)
			s := e.site("Vat", 1800)
			c := e.customer(10000)
			sid := e.seed(s, c, seedOpts{cost: 432, snapshot: tc.snapshot})
			e.charged(c, sid, 432, "settle")
			e.issue(sid)
			r, _ := e.receiptOf(sid)
			assert.Equal(t, int64(432), r.TotalRWF)
			assert.Equal(t, tc.wantSub, r.SubtotalRWF)
			assert.Equal(t, tc.wantVAT, r.VATRWF)
			assert.Equal(t, tc.wantBps, r.VATBps)
			pdf := string(receipts.RenderPDF(r))
			assert.Contains(t, pdf, "(432 RWF)")
			assert.Contains(t, pdf, "NOT an EBM")
			if tc.wantRows {
				assert.Contains(t, pdf, "(Subtotal \\(before VAT\\))")
				assert.Contains(t, pdf, "(VAT \\(18%, included\\))")
			} else {
				assert.NotContains(t, pdf, "VAT")
				assert.NotContains(t, pdf, "Subtotal")
			}
		})
	}
}

// TestReceipt_SameSessionRaceIssuesOnce: two settlements of one session
// racing produce one receipt and spend one number.
func TestReceipt_SameSessionRaceIssuesOnce(t *testing.T) {
	e := newEnv(t)
	s := e.site("Race", 1800)
	c := e.customer(0)
	sid := e.seedCompleted(s, c)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() {
			errs[i] = db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error { return e.rcpt.Issue(e.ctx, tx, sid) })
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM receipts WHERE session_id = $1`, sid))
	assert.Equal(t, 1, e.count(`SELECT sum(last_value) FROM receipt_counters`), "one number consumed")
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
