package admin_test

import (
	"encoding/csv"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/identity"
)

// TestRevenueNotConfusedWithPaymentVolume: a 5000 RWF top-up and a 432 RWF
// charge are 5000 of payment volume, 432 of recognized revenue and 4568 owed
// to the customer (wallet liability).
func TestRevenueNotConfusedWithPaymentVolume(t *testing.T) {
	e := newEnv(t)
	s := e.site("Finance Hotel")
	u, w, _ := e.customer()
	p := e.payment(u, 5000, "successful", now.Add(-2*time.Hour))
	e.credit(p, w, 5000)
	sess := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "completed", energyWh: 1234, costRWF: 432,
		startedAt: ptr(now.Add(-time.Hour)), stoppedAt: ptr(now.Add(-30 * time.Minute))})
	e.charge(w, sess, 432)
	// Noise that must not count: a pending and a failed payment, an active session's running cost.
	e.payment(u, 9000, "pending", now)
	e.payment(u, 7000, "failed", now)
	refunded := e.payment(u, 6000, "refunded", now)
	_ = refunded

	r := e.do(http.MethodGet, "/api/v1/admin/finance/summary", e.admin(), nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.EqualValues(t, 5000, d["payment_volume_rwf"])
	assert.EqualValues(t, 1, d["successful_payments"])
	assert.EqualValues(t, 432, d["recognized_revenue_rwf"])
	assert.EqualValues(t, 1, d["completed_sessions"])
	assert.EqualValues(t, 4568, d["wallet_liabilities_rwf"])
	assert.EqualValues(t, 6000, d["refunds_rwf"])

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
	assert.Equal(t, "8000", got["payment_volume_rwf"])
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
		"plain":      "plain",
		"":           "",
		"a=b":        "a=b",
		"Dove Hotel": "Dove Hotel",
	} {
		assert.Equal(t, want, admin.CSVText(in), "%q", in)
	}
}
