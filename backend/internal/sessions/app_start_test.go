package sessions_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startRaw posts a start with an exact JSON body (so a missing or null
// qr_token can be sent).
func (e *env) startRaw(c customer, key, body string) resp {
	e.t.Helper()
	return e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": key}, body)
}

func appBody(connector uuid.UUID, tokenField string) string {
	return fmt.Sprintf(`{"connector_id":%q,%s"pin":"1234"}`, connector.String(), tokenField)
}

// startMode is the "start" field of the session.authorize audit row.
func (e *env) startMode(sessionID uuid.UUID) string {
	e.t.Helper()
	var raw []byte
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT detail FROM audit_logs
		WHERE action = 'session.authorize' AND target = $1`, "session:"+sessionID.String()).Scan(&raw))
	var d map[string]any
	require.NoError(e.t, json.Unmarshal(raw, &d))
	s, _ := d["start"].(string)
	return s
}

// R111: a start without qr_token is allowed; with one it is checked as ever.
func TestAppStart_WithoutToken(t *testing.T) {
	forms := map[string]string{"missing": "", "null": `"qr_token":null,`, "empty string": `"qr_token":"",`}
	for name, field := range forms {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			r := e.startRaw(c, uuid.NewString(), appBody(s.conn[1], field))
			require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
			e.settle()
			assert.Equal(t, "app", e.startMode(r.id()))
			assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_authorizations WHERE session_id = $1`, r.id()))
			assert.Zero(t, e.available(c), "the hold is placed as usual")
			assert.Len(t, e.cmd.startCalls(), 1)
		})
	}
}

func TestAppStart_AuditRecordsQR(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	tok := e.connectorToken(s.conn[1])
	r := e.start(c, s.conn[1], tok, "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, "qr", e.startMode(r.id()))
	var raw []byte
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT detail::text FROM audit_logs WHERE action = 'session.authorize'`).Scan(&raw))
	assert.NotContains(t, string(raw), tok, "the token is never audited")
}

func TestAppStart_TokenStillChecked(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)

	r := e.start(c, s.conn[1], e.connectorToken(s.conn[2]), "1234")
	assert.Equal(t, "qr_mismatch", r.code())

	r = e.start(c, s.conn[1], "not-a-token", "1234")
	assert.Equal(t, "qr_invalid", r.code())

	old := e.connectorToken(s.conn[1])
	e.connectorToken(s.conn[1]) // regenerates: old is revoked
	r = e.start(c, s.conn[1], old, "1234")
	assert.Equal(t, "qr_invalid", r.code(), "a revoked token is refused when sent")
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions`))
}

// Every other check refuses a tokenless start exactly as a tokened one.
func TestAppStart_RefusalsMatchQRStart(t *testing.T) {
	e := newEnv(t)
	rows := []struct {
		name   string
		mutate func(*setup)
		status int
		code   string
	}{
		{"suspended", func(x *setup) {
			e.exec(`UPDATE users SET suspended = true, suspended_at = now() WHERE id = $1`, x.c.id)
		}, http.StatusForbidden, "account_suspended"},
		{"station disabled", func(x *setup) { e.exec(`UPDATE stations SET enabled = false WHERE id = $1`, x.s.stationID) },
			http.StatusConflict, "connector_unavailable"},
		{"unknown connector", func(x *setup) { x.conn = uuid.New() }, http.StatusConflict, "connector_unavailable"},
		{"charging", ocppStatus(e, "Charging"), http.StatusConflict, "connector_busy"},
		{"faulted", ocppStatus(e, "Faulted"), http.StatusConflict, "connector_unavailable"},
		{"offline", func(x *setup) { e.exec(`UPDATE chargers SET connected = false WHERE id = $1`, x.s.chargerID) },
			http.StatusConflict, "charger_offline"},
		{"open session", func(x *setup) {
			other := e.customer(5000)
			e.exec(`INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot) VALUES ($1, $2, 'charging', '{}')`,
				other.id, x.conn)
		}, http.StatusConflict, "connector_busy"},
		{"no PIN", func(x *setup) { e.exec(`UPDATE customer_profiles SET pin_hash = NULL WHERE user_id = $1`, x.c.id) },
			http.StatusBadRequest, "no_pin"},
		{"wrong PIN", func(x *setup) { x.pin = "9999" }, http.StatusUnauthorized, "wrong_pin"},
		{"PIN locked", func(x *setup) {
			e.exec(`UPDATE customer_profiles SET pin_failed_attempts = 3, pin_locked_at = now() WHERE user_id = $1`, x.c.id)
		}, http.StatusLocked, "pin_locked"},
		{"low balance", func(x *setup) { x.c = e.customer(100) }, http.StatusPaymentRequired, "balance_too_low"},
		{"no tariff", func(x *setup) { e.exec(`UPDATE tariffs SET enabled = false WHERE organization_id = $1`, x.s.orgID) },
			http.StatusConflict, "tariff_unavailable"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			e.resv.conflict.Store(false)
			s := e.site()
			x := setup{s: s, c: e.customer(5000), conn: s.conn[1], pin: "1234"}
			row.mutate(&x)
			before := e.available(x.c)
			body := fmt.Sprintf(`{"connector_id":%q,"pin":%q}`, x.conn.String(), x.pin)
			r := e.startRaw(x.c, uuid.NewString(), body)
			assert.Equal(t, row.status, r.status, "%s", r.raw)
			assert.Equal(t, row.code, r.code(), "%s", r.raw)
			if row.code == "wrong_pin" {
				assert.EqualValues(t, 2, r.errBody()["attempts_left"])
			}
			e.settle()
			assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, x.c.id))
			assert.Zero(t, e.count(`SELECT count(*) FROM wallet_holds WHERE wallet_id = $1`, x.c.walletID))
			assert.Equal(t, before, e.available(x.c))
			assert.Zero(t, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.authorize'`), "nothing audited for a refusal")
		})
	}
}

func TestAppStart_IdempotentReplay(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	key := "tap-" + uuid.NewString()
	body := appBody(s.conn[1], "")

	r1 := e.startRaw(c, key, body)
	require.Equal(t, http.StatusCreated, r1.status, "%s", r1.raw)
	e.settle()
	r2 := e.startRaw(c, key, body)
	require.Equal(t, http.StatusCreated, r2.status, "%s", r2.raw)
	e.settle()
	assert.Equal(t, r1.id(), r2.id())
	// null and "" are the same intent as a missing token.
	r3 := e.startRaw(c, key, appBody(s.conn[1], `"qr_token":"",`))
	require.Equal(t, http.StatusCreated, r3.status, "%s", r3.raw)
	assert.Equal(t, r1.id(), r3.id())
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, c.id))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_holds WHERE wallet_id = $1`, c.walletID))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.authorize'`))
	assert.Len(t, e.cmd.startCalls(), 1)
}

// Absent and present are different intents, both ways round.
func TestAppStart_IdempotencyFingerprintSeparatesIntents(t *testing.T) {
	t.Run("app then qr", func(t *testing.T) {
		e := newEnv(t)
		s := e.site()
		c := e.customer(5000)
		key := uuid.NewString()
		r1 := e.startRaw(c, key, appBody(s.conn[1], ""))
		require.Equal(t, http.StatusCreated, r1.status, "%s", r1.raw)
		e.settle()
		r2 := e.startKey(c, key, s.conn[1], e.connectorToken(s.conn[1]), "1234")
		assert.Equal(t, http.StatusConflict, r2.status, "%s", r2.raw)
		assert.Equal(t, "idempotency_conflict", r2.code())
		assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, c.id))
	})
	t.Run("qr then app", func(t *testing.T) {
		e := newEnv(t)
		s := e.site()
		c := e.customer(5000)
		key := uuid.NewString()
		r1 := e.startKey(c, key, s.conn[1], e.connectorToken(s.conn[1]), "1234")
		require.Equal(t, http.StatusCreated, r1.status, "%s", r1.raw)
		e.settle()
		r2 := e.startRaw(c, key, appBody(s.conn[1], ""))
		assert.Equal(t, http.StatusConflict, r2.status, "%s", r2.raw)
		assert.Equal(t, "idempotency_conflict", r2.code())
		assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, c.id))
	})
	t.Run("a session from before the audit row replays as qr", func(t *testing.T) {
		e := newEnv(t)
		s := e.site()
		c := e.customer(5000)
		key := uuid.NewString()
		tok := e.connectorToken(s.conn[1])
		r1 := e.startKey(c, key, s.conn[1], tok, "1234")
		require.Equal(t, http.StatusCreated, r1.status, "%s", r1.raw)
		e.exec(`DELETE FROM audit_logs WHERE action = 'session.authorize'`)
		r2 := e.startKey(c, key, s.conn[1], tok, "1234")
		assert.Equal(t, http.StatusCreated, r2.status, "%s", r2.raw)
		assert.Equal(t, r1.id(), r2.id())
	})
}
