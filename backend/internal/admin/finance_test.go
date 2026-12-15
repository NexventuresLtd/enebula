package admin_test

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
)

// TestRevenueNotConfusedWithPaymentVolume: a 5000 RWF top-up and a 432 RWF
// charge (1234 Wh at 350 RWF/kWh, through the real session path) are 5000 of
// payment volume, 432 of recognized revenue and 4568 owed to the customer
// (wallet liability).
func TestRevenueNotConfusedWithPaymentVolume(t *testing.T) {
	e := newEnv(t)
	s := e.site("Finance Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 5000)
	e.completed(s, u, 1234)
	require.EqualValues(t, 4568, e.balance(w).Total)
	// Noise that must not count: a pending and a failed payment, a running
	// session's ticks.
	e.payment(u, 9000, "pending", now)
	e.payment(u, 7000, "failed", now)

	r := e.do(http.MethodGet, "/api/v1/admin/finance/summary", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.EqualValues(t, 5000, d["payment_volume_rwf"])
	assert.EqualValues(t, 1, d["successful_payments"])
	assert.EqualValues(t, 432, d["recognized_revenue_rwf"])
	assert.EqualValues(t, 1, d["completed_sessions"])
	assert.EqualValues(t, 1234, d["energy_wh"])
	assert.EqualValues(t, 4568, d["wallet_liabilities_rwf"])
	assert.EqualValues(t, 0, d["refunds_rwf"])

	// The dashboard agrees: revenue is recognized, not paid in.
	r = e.do(http.MethodGet, "/api/v1/admin/dashboard", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 432, r.data()["revenue_today_rwf"])
	assert.EqualValues(t, 432, r.data()["revenue_month_rwf"])

	// A date range narrows the flows (not the liability, a point-in-time figure).
	r = e.do(http.MethodGet, "/api/v1/admin/finance/summary?from=2026-12-15&to=2026-12-20", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.EqualValues(t, 0, r.data()["payment_volume_rwf"])
	assert.EqualValues(t, 0, r.data()["recognized_revenue_rwf"])
	assert.EqualValues(t, 4568, r.data()["wallet_liabilities_rwf"])
	r = e.do(http.MethodGet, "/api/v1/admin/finance/summary?from=2026-12-14&to=2026-12-14", e.admin(), nil)
	assert.EqualValues(t, 5000, r.data()["payment_volume_rwf"])
	assert.EqualValues(t, 432, r.data()["recognized_revenue_rwf"])
	r = e.do(http.MethodGet, "/api/v1/admin/finance/summary?from=yesterday", e.admin(), nil)
	assert.Equal(t, http.StatusBadRequest, r.status)

	r = e.do(http.MethodGet, "/api/v1/admin/finance/summary", e.token(identity.RoleSupportAgent, nil), nil)
	assert.Equal(t, http.StatusForbidden, r.status, "support agents do not see finance")
}

// A shortfall the wallet could not cover is not revenue; a refund of a
// top-up already spent (R67: the credit is not reversed, the wallet is never
// driven negative) is shown as a refund and a refund shortfall, and flagged
// by the reconciliation.
func TestFinance_UnbilledAndRefundAfterSpend(t *testing.T) {
	e := newEnv(t)
	s := e.site("Refund Hotel")
	u, w, _ := e.customer()
	p := e.topUp(u, w, 5000)
	e.completed(s, u, 1234)
	e.session(sessionRow{user: u, connector: s.connectors[1].ID, state: "completed", energyWh: 2000, costRWF: 700,
		stoppedAt: ptr(now)})
	e.exec(`UPDATE charging_sessions SET unbilled_rwf = 700 WHERE energy_wh = 2000`)
	// The provider refunded the collection after the customer spent part of it.
	e.exec(`UPDATE payments SET status = 'refunded', status_changed_at = $2 WHERE id = $1`, p, now)

	r := e.do(http.MethodGet, "/api/v1/admin/finance/summary", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.EqualValues(t, 432, d["recognized_revenue_rwf"], "the unbilled 700 is not revenue")
	assert.EqualValues(t, 700, d["unbilled_rwf"])
	assert.EqualValues(t, 5000, d["payment_volume_rwf"], "the money came in; the refund is its own figure")
	assert.EqualValues(t, 0, d["refunds_rwf"], "nothing was taken back out of the wallet")
	assert.EqualValues(t, 5000, d["refunds_not_reversed_rwf"])
	assert.EqualValues(t, 4568, d["wallet_liabilities_rwf"])

	r = e.do(http.MethodGet, "/api/v1/admin/finance/reconciliation", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, map[string]int{"refund_not_reversed": 1}, reasons(r))
}

func reasons(r resp) map[string]int {
	out := map[string]int{}
	for _, it := range r.list() {
		out[it.(map[string]any)["reason"].(string)]++
	}
	return out
}

func TestReconciliation_FlagsSuccessfulPaymentWithoutLedgerDeposit(t *testing.T) {
	e := newEnv(t)
	u, w, _ := e.customer()
	ok := e.payment(u, 5000, "successful", now)
	e.credit(ok, w, 5000)
	r := e.do(http.MethodGet, "/api/v1/admin/finance/reconciliation", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Empty(t, r.list(), "a clean ledger has nothing to report")

	missing := e.payment(u, 7000, "successful", now) // never credited
	r = e.do(http.MethodGet, "/api/v1/admin/finance/reconciliation", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	require.Len(t, r.list(), 1)
	row := r.list()[0].(map[string]any)
	assert.Equal(t, "payment_without_credit", row["reason"])
	assert.Equal(t, missing.String(), row["payment_id"])
	assert.EqualValues(t, 7000, row["expected_rwf"])
	assert.EqualValues(t, 0, row["actual_rwf"])

	// A wallet whose balance no longer matches its ledger.
	_, w2, _ := e.customer()
	e.exec(`UPDATE wallets SET balance = 123 WHERE id = $1`, w2)
	// A credit recorded with a different amount than the deposit.
	odd := e.payment(u, 8000, "successful", now)
	e.credit(odd, w, 8000)
	e.exec(`UPDATE payments SET credited_amount = 7999 WHERE id = $1`, odd)
	// A credit on a payment that is not successful.
	stray := e.payment(u, 6000, "failed", now)
	e.credit(stray, w, 6000)
	e.exec(`UPDATE payments SET credited_amount = NULL WHERE id = $1`, stray)

	r = e.do(http.MethodGet, "/api/v1/admin/finance/reconciliation", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, map[string]int{
		"payment_without_credit":            1,
		"ledger_balance_mismatch":           1,
		"credited_amount_mismatch":          1,
		"credit_without_successful_payment": 1,
	}, reasons(r))
	assert.EqualValues(t, 4, r.meta()["total"])
}

func readCSV(t *testing.T, r resp) [][]string {
	t.Helper()
	assert.Contains(t, r.header.Get("Content-Type"), "text/csv")
	assert.Contains(t, r.header.Get("Content-Disposition"), "attachment")
	assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
	rows, err := csv.NewReader(strings.NewReader(string(r.raw))).ReadAll()
	require.NoError(t, err, "%s", r.raw)
	return rows
}

func TestCSVExport(t *testing.T) {
	e := newEnv(t)
	s := e.site("CSV Hotel")
	u, w, _ := e.customer()
	p := e.payment(u, 5000, "successful", now)
	e.credit(p, w, 5000)
	e.payment(u, 3000, "successful", now) // uncredited: one reconciliation row
	sess := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "completed", energyWh: 1500, costRWF: 525,
		startedAt: ptr(now.Add(-time.Hour)), stoppedAt: ptr(now.Add(-time.Minute)),
		stopReason: `=HYPERLINK("http://evil.example","x"), "quoted"` + "\nnext line"})
	e.charge(w, sess, 525)
	tok := e.admin()

	// Sessions.
	r := e.do(http.MethodGet, "/api/v1/admin/sessions?format=csv", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	rows := readCSV(t, r)
	require.Len(t, rows, 2)
	header := rows[0]
	assert.Contains(t, header, "id")
	assert.Contains(t, header, "cost_rwf")
	col := map[string]int{}
	for i, h := range header {
		col[h] = i
	}
	assert.Equal(t, sess.String(), rows[1][col["id"]])
	assert.Equal(t, "525", rows[1][col["cost_rwf"]])
	assert.Equal(t, "1500", rows[1][col["energy_wh"]])
	assert.Equal(t, `'=HYPERLINK("http://evil.example","x"), "quoted"`+"\nnext line", rows[1][col["stop_reason"]],
		"a formula is neutralised and quotes/newlines survive the round trip")
	assert.NotRegexp(t, `\+?2507\d{8}`, string(r.raw), "no full phone number in the export")
	assert.Equal(t, "'+25078", rows[1][col["customer_phone"]][:7], "the masked phone, formula-guarded")

	// Finance summary.
	r = e.do(http.MethodGet, "/api/v1/admin/finance/summary?format=csv", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	rows = readCSV(t, r)
	got := map[string]string{}
	for _, row := range rows[1:] {
		got[row[0]] = row[1]
	}
	assert.Equal(t, "5000", got["payment_volume_rwf"], "only what reached a wallet; the other is a discrepancy")
	assert.Equal(t, "0", got["simulated_payment_volume_rwf"])
	assert.Equal(t, "525", got["recognized_revenue_rwf"])
	assert.Equal(t, "4475", got["wallet_liabilities_rwf"])

	// Reconciliation.
	r = e.do(http.MethodGet, "/api/v1/admin/finance/reconciliation?format=csv", tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	rows = readCSV(t, r)
	require.Len(t, rows, 2)
	assert.Equal(t, "payment_without_credit", rows[1][0])

	// An unknown format is refused, not silently JSON.
	r = e.do(http.MethodGet, "/api/v1/admin/sessions?format=xlsx", tok, nil)
	assert.Equal(t, http.StatusBadRequest, r.status)
}

func TestCSVCell_FormulaGuard(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1":       "'=1+1",
		"+250788":    "'+250788",
		"-2+3":       "'-2+3",
		"@SUM(A1)":   "'@SUM(A1)",
		"\t=cmd":     "'\t=cmd",
		"\r=cmd":     "'\r=cmd",
		"\n=cmd":     "'\n=cmd",
		"plain":      "plain",
		"":           "",
		"a=b":        "a=b",
		"Dove Hotel": "Dove Hotel",
	} {
		assert.Equal(t, want, admin.CSVText(in), "%q", in)
	}
}

// summary reads the finance summary for a query such as "?from=2026-11-01"
// with a fresh token (the clock moves in these tests).
func (e *env) summary(query string) map[string]any {
	e.t.Helper()
	r := e.do(http.MethodGet, "/api/v1/admin/finance/summary"+query, e.admin(), nil)
	require.Equal(e.t, http.StatusOK, r.status, "%s", r.raw)
	return r.data()
}

// requireReconciles checks the documented sum: opening liability plus every
// movement is exactly the closing liability.
func requireReconciles(t *testing.T, d map[string]any) {
	t.Helper()
	n := func(k string) int64 { return int64(d[k].(float64)) }
	sim := int64(d["simulated"].(map[string]any)["net_wallet_rwf"].(float64))
	got := n("opening_liability_rwf") + n("payment_volume_rwf") - n("refunds_rwf") - n("recognized_revenue_rwf") -
		(n("billed_unfinished_rwf") - n("opening_billed_unfinished_rwf")) +
		n("adjustment_credits_rwf") - n("adjustment_debits_rwf") + n("other_movements_rwf") + sim
	require.Equal(t, n("closing_liability_rwf"), got, "%v", d)
}

// A closed month never changes, and every figure reconciles to the RWF with
// what the wallets hold. November: three top-ups, one settled session and one
// still charging at midnight. December: that session settles, one November
// top-up is refunded and taken back, another is refunded after it was spent,
// staff adjust twice, and there is simulated traffic.
func TestFinance_ClosedMonthStaysClosedAndReconciles(t *testing.T) {
	e := newEnv(t)
	const november, december = "?from=2026-11-01&to=2026-11-30", "?from=2026-12-01&to=2026-12-31"
	a, b, sim := e.site("Closed Hotel"), e.site("Open Hotel"), e.site("Simulated Hotel")
	e.simulate(sim)

	e.clk.Set(time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC))
	u1, w1, _ := e.customer()
	u2, w2, _ := e.customer()
	u3, w3, _ := e.customer()
	e.topUp(u1, w1, 5000)
	unspent := e.topUp(u2, w2, 3000)
	spent := e.topUp(u3, w3, 1000)
	e.completed(a, u3, 1234)                                   // 432
	e.clk.Set(time.Date(2026, 11, 30, 21, 50, 0, 0, time.UTC)) // 23:50 in Kigali
	crossing, crossingTx := e.charging(b, u1)
	e.meter(b, crossingTx, 1000+1000) // 350 billed before midnight

	e.clk.Set(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))
	before := e.summary(november)
	assert.EqualValues(t, 9000, before["payment_volume_rwf"])
	assert.EqualValues(t, 3, before["successful_payments"])
	assert.EqualValues(t, 0, before["refunds_rwf"])
	assert.EqualValues(t, 432, before["recognized_revenue_rwf"])
	assert.EqualValues(t, 350, before["billed_unfinished_rwf"])
	assert.EqualValues(t, 9000-432-350, before["closing_liability_rwf"])
	requireReconciles(t, before)

	// The charger was offline: its stop carries a November time.
	e.exec(`UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = 4000 WHERE ocpp_tx_id = $1`, crossingTx,
		time.Date(2026, 11, 30, 21, 55, 0, 0, time.UTC))
	require.NoError(t, e.ss.OnTransactionStopped(e.ctx, ocpp.StopTx{ChargerID: b.charger.ID, OCPPTxID: crossingTx,
		MeterStopWh: 4000, Reason: "Local", At: time.Date(2026, 11, 30, 21, 55, 0, 0, time.UTC)}))
	require.Equal(t, "completed", e.state(crossing))
	e.refund(unspent)
	e.refund(spent)
	tok := e.admin()
	for i, amount := range []int64{700, -200} {
		r := e.do(http.MethodPost, adjustPath(u1), tok, map[string]any{"amount": amount, "reason": "correction"},
			header("Idempotency-Key", fmt.Sprintf("fin-%d", i)))
		require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	}
	su, sw, _ := e.customer()
	p := e.topUp(su, sw, 2000)
	e.exec(`UPDATE payments SET provider = 'simulator' WHERE id = $1`, p)
	e.completed(sim, su, 1000) // 350

	after := e.summary(november)
	for _, now := range []string{"wallet_liabilities_rwf", "wallets"} { // point-in-time, not November's
		delete(before, now)
		delete(after, now)
	}
	assert.Equal(t, before, after, "November is closed")

	d := e.summary(december)
	assert.EqualValues(t, 0, d["payment_volume_rwf"])
	assert.EqualValues(t, 3000, d["refunds_rwf"], "a December refund of a November top-up")
	assert.EqualValues(t, 1, d["refunded_payments"])
	assert.EqualValues(t, 1000, d["refunds_not_reversed_rwf"])
	assert.EqualValues(t, 1050, d["recognized_revenue_rwf"], "3000 Wh, recognized when settled")
	assert.EqualValues(t, 1, d["completed_sessions"])
	assert.EqualValues(t, 350, d["opening_billed_unfinished_rwf"])
	assert.EqualValues(t, 0, d["billed_unfinished_rwf"])
	assert.EqualValues(t, 700, d["adjustment_credits_rwf"])
	assert.EqualValues(t, 200, d["adjustment_debits_rwf"])
	assert.Equal(t, after["closing_liability_rwf"], d["opening_liability_rwf"])
	requireReconciles(t, d)

	// Simulated traffic is only in its own block.
	s := d["simulated"].(map[string]any)
	assert.EqualValues(t, 2000, s["payment_volume_rwf"])
	assert.EqualValues(t, 1, s["successful_payments"])
	assert.EqualValues(t, 350, s["recognized_revenue_rwf"])
	assert.EqualValues(t, 1, s["completed_sessions"])
	assert.EqualValues(t, 1000, s["energy_wh"])
	assert.EqualValues(t, 1650, s["net_wallet_rwf"])

	// Without a period, the sum is what the wallets hold now.
	all := e.summary("")
	requireReconciles(t, all)
	var held int64
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT sum(balance)::bigint FROM wallets`).Scan(&held))
	assert.EqualValues(t, held, all["wallet_liabilities_rwf"])
	assert.EqualValues(t, held, all["closing_liability_rwf"])
	assert.EqualValues(t, 0, all["opening_liability_rwf"])
	assert.EqualValues(t, 9000, all["payment_volume_rwf"])
	assert.EqualValues(t, 0, all["other_movements_rwf"])
}

// An export or a reconciliation that stops at its cap says so: in the
// response headers or meta, and in the file itself.
func TestTruncatedListsSaySo(t *testing.T) {
	e := newEnv(t)
	admin.SetRowCaps(e.svc, 2, 2)
	s := e.site("Cap Hotel")
	u, _, _ := e.customer()
	tok := e.admin()
	add := func() {
		e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "completed", stoppedAt: ptr(now)})
		e.payment(u, 1000, "successful", now) // never credited: one discrepancy
	}
	add()
	add()
	const sessionsCSV = "/api/v1/admin/sessions?format=csv"
	const recon = "/api/v1/admin/finance/reconciliation"
	for _, path := range []string{sessionsCSV, recon + "?format=csv"} {
		r := e.do(http.MethodGet, path, tok, nil)
		assert.Equal(t, "false", r.header.Get("X-Truncated"), path)
		assert.Len(t, readCSV(t, r), 1+2, "%s: exactly at the cap is complete", path)
	}
	assert.Equal(t, false, e.do(http.MethodGet, recon, tok, nil).meta()["truncated"])

	add()
	for _, path := range []string{sessionsCSV, recon + "?format=csv"} {
		r := e.do(http.MethodGet, path, tok, nil)
		assert.Equal(t, "true", r.header.Get("X-Truncated"), path)
		rows := readCSV(t, r)
		require.Len(t, rows, 1+2+1, path)
		assert.Contains(t, rows[3][0], "TRUNCATED", path)
	}
	r := e.do(http.MethodGet, recon, tok, nil)
	assert.Len(t, r.list(), 2)
	assert.Equal(t, true, r.meta()["truncated"])
	// The next export starts where the first stopped.
	r = e.do(http.MethodGet, sessionsCSV+"&offset=2", tok, nil)
	assert.Equal(t, "false", r.header.Get("X-Truncated"))
	assert.Len(t, readCSV(t, r), 1+1)
}

func TestRedact_PhoneSpellings(t *testing.T) {
	for _, in := range []string{"0788123456", "+250788123456", "250788123456", "0788 123 456", "788123456", "788 123 456",
		"+250 788 123 456", "+250 788-123-456", "0788.123.456", "078 812 34 56", "(+250) 788 123 456"} {
		got := admin.Redact("Called " + in + ", agreed")
		assert.Contains(t, got, "[phone]", in)
		assert.NotRegexp(t, `\d{2}`, got, in)
		assert.Contains(t, got, "agreed", in)
	}
	for _, in := range []string{"Refund 5000 RWF of 2026-12-14", "Meter 1234567 Wh", "WLT-42", "Ticket 12788123456",
		"session 019b2c00-7881-7234-9567-788123456abc"} {
		assert.Equal(t, in, admin.Redact(in))
	}
}
