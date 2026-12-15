//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/wallet"
)

// customer is a signed-up customer with a PIN and a funded wallet.
type customer struct {
	token  string
	userID uuid.UUID
}

func (s *stack) signUp(phone, pin string) customer {
	t := s.t
	code, body := s.call("POST", "/api/v1/auth/otp/request", "", map[string]string{"phone": phone})
	require.Equal(t, 200, code, "%v", body)
	otp := str(dig(body, "data", "dev_code"))
	require.NotEmpty(t, otp, "OTP_DEV_ECHO must return the code")
	code, body = s.call("POST", "/api/v1/auth/otp/verify", "", map[string]string{"phone": phone, "code": otp})
	require.Equal(t, 200, code, "%v", body)
	tok := str(dig(body, "data", "access_token"))
	require.NotEmpty(t, tok)
	uid, err := uuid.Parse(str(dig(body, "data", "user", "id")))
	require.NoError(t, err)
	code, body = s.call("POST", "/api/v1/wallet/pin", tok, map[string]string{"pin": pin})
	require.Equal(t, 200, code, "%v", body)
	return customer{token: tok, userID: uid}
}

// topUp pays amount through fake NexPay (sandbox number ...01: succeeds) and
// waits for the webhook to credit the wallet.
func (s *stack) topUp(c customer, amount int64) {
	t := s.t
	code, body := s.call("POST", "/api/v1/payments/topups", c.token,
		map[string]any{"amount": amount, "channel": "mtn_momo", "phone": "250780000001"},
		"Idempotency-Key", "e2e-"+randHex(8))
	require.Equal(t, 201, code, "%v", body)
	id := str(dig(body, "data", "id"))
	eventually(t, "the top-up to be confirmed by the webhook", 40*time.Second, func() bool {
		_, b := s.call("GET", "/api/v1/payments/"+id, c.token, nil)
		return str(dig(b, "data", "status")) == "successful"
	})
}

func (s *stack) walletView(c customer) map[string]any {
	code, b := s.call("GET", "/api/v1/wallet", c.token, nil)
	require.Equal(s.t, 200, code, "%v", b)
	return b
}

// connector looks up a seeded charger's connector and issues its QR token as
// the ops admin.
func (s *stack) connectorQR(identity string) (connectorID uuid.UUID, qrToken string) {
	t := s.t
	require.NoError(t, s.pool.QueryRow(context.Background(), `
		SELECT k.id FROM connectors k JOIN chargers c ON c.id = k.charger_id
		 WHERE c.identity = $1 AND k.connector_no = 1`, identity).Scan(&connectorID))
	code, body := s.call("POST", "/api/v1/auth/staff/login", "", map[string]string{"email": s.adminEmail, "password": s.adminPass})
	require.Equal(t, 200, code, "%v", body)
	admin := str(dig(body, "data", "access_token"))
	code, body = s.call("POST", "/api/v1/admin/connectors/"+connectorID.String()+"/qr?format=json", admin, nil)
	require.Equal(t, 200, code, "%v", body)
	qrToken = str(dig(body, "data", "token"))
	require.NotEmpty(t, qrToken)
	return connectorID, qrToken
}

// waitAvailable waits until the QR resolves to an available connector (the
// simulator has booted and reported its status).
func (s *stack) waitAvailable(connectorID uuid.UUID) {
	eventually(s.t, "the charger to connect and report Available", 40*time.Second, func() bool {
		var n int
		_ = s.pool.QueryRow(context.Background(), `SELECT count(*) FROM connectors k
			JOIN chargers c ON c.id = k.charger_id
			WHERE c.id = (SELECT charger_id FROM connectors WHERE id = $1)
			  AND k.ocpp_status = 'Available'`, connectorID).Scan(&n)
		return n > 0
	})
}

func (s *stack) startSession(c customer, connectorID uuid.UUID, qr, pin string) string {
	code, b := s.call("POST", "/api/v1/charging/sessions", c.token,
		map[string]string{"connector_id": connectorID.String(), "qr_token": qr, "pin": pin},
		"Idempotency-Key", "e2e-"+randHex(8))
	require.Equal(s.t, http.StatusCreated, code, "%v", b)
	return str(dig(b, "data", "id"))
}

func (s *stack) waitSession(c customer, id string, states ...string) map[string]any {
	var got map[string]any
	lastState := ""
	eventually(s.t, "the session to reach "+states[0], 90*time.Second, func() bool {
		_, b := s.call("GET", "/api/v1/charging/sessions/"+id, c.token, nil)
		got = b
		if cur := str(dig(b, "data", "state")); cur != lastState {
			s.t.Logf("session %s", cur)
			lastState = cur
		}
		for _, st := range states {
			if str(dig(b, "data", "state")) == st {
				return true
			}
		}
		return false
	})
	return got
}

// verifyWallet runs the ledger check (balance = sum of entries = last
// balance_after) and the reconciliation sum: money in minus money billed
// equals the balance, and nothing stays held.
func (s *stack) verifyWallet(c customer, wantTopups int64) (billed int64) {
	t := s.t
	ctx := context.Background()
	var walletID uuid.UUID
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT id FROM wallets WHERE user_id = $1`, c.userID).Scan(&walletID))
	ws, err := wallet.NewService(wallet.Options{Pool: s.pool, Clock: clock.Real})
	require.NoError(t, err)
	require.NoError(t, ws.Verify(ctx, walletID), "wallet.Verify")

	var deposits, charges, balance int64
	require.NoError(t, s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(amount) FILTER (WHERE type = 'deposit'), 0)::bigint,
		       coalesce(-sum(amount) FILTER (WHERE type = 'charge'), 0)::bigint,
		       (SELECT balance FROM wallets WHERE id = $1)
		  FROM wallet_ledger_entries WHERE wallet_id = $1`, walletID).Scan(&deposits, &charges, &balance))
	assert.Equal(t, wantTopups, deposits, "money in")
	assert.Equal(t, int64(0), deposits-charges-balance, "reconciliation difference")
	b := s.walletView(c)
	assert.Equal(t, int64(0), num(dig(b, "data", "balance", "held")), "nothing stays held")
	return charges
}

func TestChargeFlow_EndToEnd(t *testing.T) {
	s := newStack(t, stackOpts{extraAPIEnv: []string{"MIN_TOPUP_RWF=500"}})
	s.startCharger("DOVE-01", "--power-kw", "350", "--meter-interval", "500ms")
	cn, qr := s.connectorQR("DOVE-01")

	c := s.signUp("0781234567", "4827")
	s.topUp(c, 500)
	assert.Equal(t, int64(500), num(dig(s.walletView(c), "data", "balance", "available")))

	s.waitAvailable(cn)
	id := s.startSession(c, cn, qr, "4827")

	// The simulator meters; the low-balance threshold (100 RWF) stops it.
	final := s.waitSession(c, id, "completed")
	assert.Equal(t, "low_balance", str(dig(final, "data", "stop_reason")))
	assert.Positive(t, num(dig(final, "data", "energy_wh")))
	cost := num(dig(final, "data", "cost_rwf"))
	assert.Positive(t, cost)
	assert.LessOrEqual(t, cost, int64(500), "never billed more than the balance")

	// The receipt is issued and readable by the customer.
	rid := str(dig(final, "data", "receipt_id"))
	require.NotEmpty(t, rid, "a receipt is issued with the session")
	code, rec := s.call("GET", "/api/v1/receipts/"+rid, c.token, nil)
	require.Equal(t, 200, code, "%v", rec)
	assert.Equal(t, id, str(dig(rec, "data", "session_id")))

	billed := s.verifyWallet(c, 500)
	assert.Equal(t, cost, billed, "the wallet was charged exactly the session cost")
}

// A charger that loses its connection mid-session must not leave a session
// open, money held or a customer billed twice.
func TestChargeFlow_SimulatorDrop_ReconcilesSession(t *testing.T) {
	s := newStack(t, stackOpts{extraAPIEnv: []string{
		"MIN_TOPUP_RWF=500", "INTERRUPTED_GRACE=4s", "RECONCILE_INTERVAL=2s", "OFFLINE_AFTER=6s", "HEARTBEAT_INTERVAL=2s"}})
	s.startCharger("DOVE-02", "--scenario", "drop", "--drop-after", "3s", "--power-kw", "350", "--meter-interval", "500ms")
	cn, qr := s.connectorQR("DOVE-02")

	c := s.signUp("0782345678", "5931")
	s.topUp(c, 500)
	s.waitAvailable(cn)
	id := s.startSession(c, cn, qr, "5931")

	// The socket is cut 3 s in; the simulator reconnects, the session is
	// marked interrupted and then resumes, and ends on low balance.
	final := s.waitSession(c, id, "completed")
	assert.Equal(t, "low_balance", str(dig(final, "data", "stop_reason")))
	cost := num(dig(final, "data", "cost_rwf"))
	assert.Positive(t, cost)
	assert.Equal(t, cost, s.verifyWallet(c, 500), "billed once, and the ledger balances")
}
