package admin_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/wallet"
)

func adjustPath(id uuid.UUID) string {
	return "/api/v1/admin/customers/" + id.String() + "/wallet/adjust"
}

func (e *env) balanceOf(walletID uuid.UUID) int64 {
	e.t.Helper()
	var b int64
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT balance FROM wallets WHERE id = $1`, walletID).Scan(&b))
	return b
}

func TestWalletAdjust_AuditedAndIdempotent(t *testing.T) {
	e := newEnv(t)
	u, w, _ := e.customer()
	actor, tok := e.staff(identity.RoleEnebulaAdmin, nil)
	body := map[string]any{"amount": 1500, "reason": "Goodwill credit after a failed session"}

	r := e.do(http.MethodPost, adjustPath(u), tok, body)
	assert.Equal(t, http.StatusUnprocessableEntity, r.status, "an Idempotency-Key is required")
	assert.Equal(t, "idempotency_key_required", r.code())

	key := header("Idempotency-Key", "adj-0001")
	r = e.do(http.MethodPost, adjustPath(u), tok, body, key)
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.EqualValues(t, 1500, r.data()["balance_rwf"])
	assert.Equal(t, false, r.data()["replayed"])

	// The same key again: the original answer, no second entry, no second audit row.
	r = e.do(http.MethodPost, adjustPath(u), tok, body, key)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, true, r.data()["replayed"])
	assert.EqualValues(t, 1500, e.balanceOf(w))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1`, w))
	rows := e.auditRows("wallet.adjust")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "user:"+u.String(), rows[0]["target"])
	d := rows[0]["detail"].(map[string]any)
	assert.EqualValues(t, 1500, d["amount"])
	assert.EqualValues(t, 1500, d["balance_after"])
	assert.Equal(t, "Goodwill credit after a failed session", d["reason"])
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1 AND created_by = $2
		AND type = 'adjustment' AND idempotency_key = $3 AND note = 'Adjustment by Enebula support'`,
		w, actor, "admin-adjust:"+u.String()+":adj-0001"), "deterministic key; the staff reason stays in the audit trail")

	// The same key with another body (amount or reason) is a conflict.
	for _, b := range []map[string]any{{"amount": 99, "reason": "Goodwill credit after a failed session"},
		{"amount": 1500, "reason": "A different reason"}} {
		r = e.do(http.MethodPost, adjustPath(u), tok, b, key)
		assert.Equal(t, http.StatusConflict, r.status, "%v: %s", b, r.raw)
		assert.Equal(t, "idempotency_conflict", r.code())
	}
	assert.Len(t, e.auditRows("wallet.adjust"), 1)

	// A debit that would go below zero.
	r = e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": -1501, "reason": "Too much"},
		header("Idempotency-Key", "adj-0002"))
	assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "insufficient_funds", r.code())
	r = e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": -1500, "reason": "Reverse goodwill"},
		header("Idempotency-Key", "adj-0003"))
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.EqualValues(t, 0, e.balanceOf(w))
	require.NoError(t, e.ws.Verify(e.ctx, w))

	// Validation.
	for _, b := range []any{
		map[string]any{"amount": 0, "reason": "zero"},
		map[string]any{"amount": 10, "reason": "no"},
		map[string]any{"amount": 10},
	} {
		r := e.do(http.MethodPost, adjustPath(u), tok, b, header("Idempotency-Key", uuid.NewString()))
		assert.Equal(t, http.StatusUnprocessableEntity, r.status, "%v: %s", b, r.raw)
	}
	for _, b := range []any{
		map[string]any{"amount": 1.5, "reason": "fraction"},
		`{"amount": 10, "reason": "fine reason", "note": "x"}`,
	} {
		r := e.do(http.MethodPost, adjustPath(u), tok, b, header("Idempotency-Key", uuid.NewString()))
		assert.Equal(t, http.StatusBadRequest, r.status, "%v: %s", b, r.raw)
	}
	assert.EqualValues(t, 0, e.balanceOf(w))
	// Unknown customers and staff accounts are not found.
	r = e.do(http.MethodPost, adjustPath(uuid.New()), tok, body, header("Idempotency-Key", uuid.NewString()))
	assert.Equal(t, http.StatusNotFound, r.status)
	r = e.do(http.MethodPost, adjustPath(actor), tok, body, header("Idempotency-Key", uuid.NewString()))
	assert.Equal(t, http.StatusNotFound, r.status)
	// operations_manager reads customers but cannot adjust.
	r = e.do(http.MethodPost, adjustPath(u), e.token(identity.RoleOperationsManager, nil), body,
		header("Idempotency-Key", uuid.NewString()))
	assert.Equal(t, http.StatusForbidden, r.status)
}

// The audit row commits with the change or not at all.
func TestAdminWrites_AuditInSameTransaction(t *testing.T) {
	e := newEnv(t)
	u, w, _ := e.customer()
	tok := e.admin()
	admin.FailAfterAudit(e.svc, func(action string) error { return errors.New("injected after " + action) })

	r := e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": 500, "reason": "rolled back"},
		header("Idempotency-Key", "rb-1"))
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.EqualValues(t, 0, e.balanceOf(w))
	assert.Zero(t, e.count(`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1`, w))

	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/suspend", tok, map[string]any{"reason": "rolled back"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	assert.Zero(t, e.count(`SELECT count(*) FROM users WHERE id = $1 AND suspended`, u))

	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/pin/reset", tok, map[string]any{"reason": "rolled back"})
	assert.Equal(t, http.StatusInternalServerError, r.status)
	st, err := e.ws.PINStatus(e.ctx, u)
	require.NoError(t, err)
	assert.True(t, st.HasPIN)

	assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE action NOT LIKE 'auth.%'`), "no audit row survives a rolled-back change")
}

func TestSuspendedCustomerCannotAuthorize(t *testing.T) {
	e := newEnv(t)
	u, _, custTok := e.customer()
	// The customer's token works on a protected customer route before.
	r := e.do(http.MethodGet, "/api/v1/auth/me", custTok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	var families int
	families = e.count(`SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL`, u)
	require.Equal(t, 1, families)

	actor, tok := e.staff(identity.RoleSuperAdmin, nil)
	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/suspend", tok, map[string]any{"reason": "Chargeback fraud"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, true, r.data()["suspended"])

	r = e.do(http.MethodGet, "/api/v1/auth/me", custTok, nil)
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "account_suspended", r.code(), "identity rejects the suspended customer on every request")
	assert.Zero(t, e.count(`SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL`, u),
		"refresh tokens are revoked")
	rows := e.auditRows("customer.suspend")
	require.Len(t, rows, 1)
	assert.Equal(t, actor.String(), rows[0]["actor_id"])
	assert.Equal(t, "Chargeback fraud", rows[0]["detail"].(map[string]any)["reason"])

	// The sessions service refuses to authorize a charge for the suspended
	// customer (the per-request check covers the HTTP route too).
	s := e.site("Suspended Hotel")
	e.online(s.charger, 0, "Available")
	_, err := e.ss.Authorize(e.ctx, sessions.AuthorizeInput{UserID: u, ConnectorID: s.connectors[0].ID, PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	assert.ErrorIs(t, err, sessions.ErrAccountSuspended)
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, u))

	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/suspend", tok, map[string]any{"reason": "again"})
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "already_suspended", r.code())

	r = e.do(http.MethodPost, "/api/v1/admin/customers/"+u.String()+"/unsuspend", tok, map[string]any{"reason": "Resolved with bank"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, false, r.data()["suspended"])
	assert.Len(t, e.auditRows("customer.unsuspend"), 1)
	r = e.do(http.MethodGet, "/api/v1/auth/me", custTok, nil)
	assert.Equal(t, http.StatusOK, r.status, "the access token works again once unsuspended")
}

func TestPINReset(t *testing.T) {
	e := newEnv(t)
	u, _, _ := e.customer()
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	for range wallet.MaxPINAttempts {
		_, _ = e.ws.VerifyPIN(e.ctx, u, "0000")
	}
	path := "/api/v1/admin/customers/" + u.String() + "/pin/reset"

	// support_agent reads customers but lacks wallet:adjust.
	r := e.do(http.MethodPost, path, e.token(identity.RoleSupportAgent, nil), map[string]any{"reason": "forgot PIN"})
	assert.Equal(t, http.StatusForbidden, r.status)

	r = e.do(http.MethodPost, path, e.admin(), map[string]any{"reason": "Customer forgot PIN, ID checked"})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	st, err := e.ws.PINStatus(e.ctx, u)
	require.NoError(t, err)
	assert.Equal(t, wallet.PINStatus{}, st)
	rows := e.auditRows("customer.pin_reset")
	require.Len(t, rows, 1)
	assert.NotContains(t, rows[0]["detail"], "pin_hash")
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "4321"))
}

func TestCustomers_SearchAndDetail(t *testing.T) {
	e := newEnv(t)
	u, w, _ := e.customerWithPhone("+250780000001")
	e.exec(`UPDATE customer_profiles SET full_name = 'Alice 100%_Real' WHERE user_id = $1`, u)
	other, _, _ := e.customerWithPhone("+250780000002")
	e.exec(`UPDATE customer_profiles SET full_name = 'Bob Plain' WHERE user_id = $1`, other)
	require.NoError(t, e.ws.SetPIN(e.ctx, u, "1234"))
	s := e.site("Detail Hotel")
	p := e.payment(u, 5000, "successful", now)
	e.credit(p, w, 5000)
	sess := e.session(sessionRow{user: u, connector: s.connectors[0].ID, state: "completed", costRWF: 200,
		stoppedAt: ptr(now)})
	e.charge(w, sess, 200)
	tok := e.token(identity.RoleSupportAgent, nil)

	search := func(q string) []string {
		t.Helper()
		r := e.do(http.MethodGet, "/api/v1/admin/customers?q="+q, tok, nil)
		require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
		out := []string{}
		for _, it := range r.list() {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return out
	}
	assert.Equal(t, []string{u.String()}, search("0780000001"), "a full phone in any spelling")
	assert.Equal(t, []string{u.String()}, search("%2B250%20780%20000%20001"))
	assert.ElementsMatch(t, []string{u.String(), other.String()}, search("078000"), "a phone prefix")
	assert.Equal(t, []string{u.String()}, search("alice"), "a name, case-insensitive")
	assert.Equal(t, []string{u.String()}, search("100%25_"), "wildcards are literal")
	assert.Empty(t, search("A%25e"), "% is not a wildcard (it would match Alice)")
	assert.Empty(t, search("B_b"), "_ is not a wildcard (it would match Bob)")
	assert.ElementsMatch(t, []string{u.String(), other.String()}, search(""), "no query lists recent customers")

	r := e.do(http.MethodGet, "/api/v1/admin/customers?q=alice", tok, nil)
	item := r.list()[0].(map[string]any)
	assert.Equal(t, "+25078*****01", item["phone"])
	assert.NotContains(t, string(r.raw), "+250780000001")

	r = e.do(http.MethodGet, "/api/v1/admin/customers/"+u.String(), tok, nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	c := d["customer"].(map[string]any)
	assert.Equal(t, "+25078*****01", c["phone"])
	assert.Equal(t, true, c["pin"].(map[string]any)["has_pin"])
	wl := d["wallet"].(map[string]any)
	assert.EqualValues(t, 4800, wl["balance_rwf"])
	assert.Len(t, d["ledger"], 2)
	assert.Len(t, d["sessions"], 1)
	pays := d["payments"].([]any)
	require.Len(t, pays, 1)
	assert.Equal(t, "+25078*****01", pays[0].(map[string]any)["phone"])
	for _, secret := range []string{"pin_hash", "password_hash", "idempotency_key", "+250780000001", "$2a$"} {
		assert.NotContains(t, string(r.raw), secret)
	}

	r = e.do(http.MethodGet, "/api/v1/admin/customers/"+uuid.NewString(), tok, nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	r = e.do(http.MethodGet, "/api/v1/admin/customers?q=x", e.token(identity.RolePartnerAdmin, &s.org.ID), nil)
	assert.Equal(t, http.StatusForbidden, r.status)
}

// The service scopes customers too (R54): an organization sees only the
// customers who charged at its stations, without their wallet, ledger or
// payments.
func TestCustomers_ServiceScope(t *testing.T) {
	e := newEnv(t)
	a := e.site("Scope A Hotel")
	b := e.site("Scope B Hotel")
	ua, wa, _ := e.customer()
	ub, _, _ := e.customer()
	e.topUp(ua, wa, 5000)
	e.session(sessionRow{user: ua, connector: a.connectors[0].ID, state: "completed", stoppedAt: ptr(now)})
	e.session(sessionRow{user: ub, connector: b.connectors[0].ID, state: "completed", stoppedAt: ptr(now)})

	list, err := e.svc.SearchCustomers(e.ctx, stations.ScopeOrg(a.org.ID), "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, ua, list[0].ID)
	assert.Nil(t, list[0].BalanceRWF)
	_, err = e.svc.Customer(e.ctx, stations.ScopeOrg(a.org.ID), ub)
	assert.Error(t, err, "another organization's customer is not found")
	d, err := e.svc.Customer(e.ctx, stations.ScopeOrg(a.org.ID), ua)
	require.NoError(t, err)
	assert.Nil(t, d.Wallet)
	assert.Empty(t, d.Ledger)
	assert.Empty(t, d.Payments)
	assert.Len(t, d.Sessions, 1)
	_, err = e.svc.Customer(e.ctx, stations.Scope{}, ua)
	assert.Error(t, err, "the zero scope sees nothing")
	d, err = e.svc.Customer(e.ctx, stations.ScopeAll(), ua)
	require.NoError(t, err)
	require.NotNil(t, d.Wallet)
	assert.EqualValues(t, 5000, d.Wallet.BalanceRWF)
}

// Money held for a charging session cannot be debited by staff: the refusal
// says how much is held and how much is available.
func TestWalletAdjust_DebitRefusedAboveAvailable(t *testing.T) {
	e := newEnv(t)
	s := e.site("Held Hotel")
	u, w, _ := e.customer()
	e.topUp(u, w, 3000)
	e.charging(s, u) // holds the whole 3000
	e.topUp(u, w, 2000)
	require.Equal(t, wallet.Balance{Total: 5000, Held: 3000, Available: 2000}, e.balance(w))
	tok := e.admin()

	r := e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": -2001, "reason": "Duplicate credit"},
		header("Idempotency-Key", "held-1"))
	require.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
	assert.Equal(t, "insufficient_funds", r.code())
	er := r.body["error"].(map[string]any)
	assert.EqualValues(t, 3000, er["held_rwf"])
	assert.EqualValues(t, 2000, er["available_rwf"])
	assert.NotEmpty(t, er["request_id"])
	assert.Empty(t, e.auditRows("wallet.adjust"))

	r = e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": -2001, "reason": "Duplicate credit", "force": true},
		header("Idempotency-Key", "held-2"))
	assert.Equal(t, http.StatusBadRequest, r.status, "there is no override")
	r = e.do(http.MethodPost, adjustPath(u), tok, map[string]any{"amount": -2000, "reason": "Duplicate credit"},
		header("Idempotency-Key", "held-3"))
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, wallet.Balance{Total: 3000, Held: 3000, Available: 0}, e.balance(w))
}
