package sessions_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/tariff"
)

// TestAuthorize_Refusals: one row per authorization check, in the ruling's
// order, each with its exact code and HTTP status. After every refusal there
// is no session, no hold, the wallet is untouched and no command was sent.
func TestAuthorize_Refusals(t *testing.T) {
	e := newEnv(t)
	rows := []struct {
		name   string
		mutate func(*setup)
		status int
		code   string
	}{
		{"1 suspended customer", func(x *setup) {
			e.exec(`UPDATE users SET suspended = true, suspended_at = now() WHERE id = $1`, x.c.id)
		}, http.StatusForbidden, "account_suspended"},
		{"2 unknown QR token", func(x *setup) { x.token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" }, http.StatusNotFound, "qr_invalid"},
		{"2 malformed QR token", func(x *setup) { x.token = "not-a-token" }, http.StatusNotFound, "qr_invalid"},
		{"2 revoked QR token", func(x *setup) { e.connectorToken(x.conn) }, http.StatusNotFound, "qr_invalid"},
		{"2 token of another connector", func(x *setup) { x.token = e.connectorToken(x.s.conn[2]) }, http.StatusConflict, "qr_mismatch"},
		{"2 token of another station", func(x *setup) { x.token = e.stationToken(e.site().stationID) }, http.StatusConflict, "qr_mismatch"},
		{"2 connector token with an unknown connector id", func(x *setup) { x.conn = uuid.New() }, http.StatusConflict, "qr_mismatch"},
		{"3 station disabled", func(x *setup) { e.exec(`UPDATE stations SET enabled = false WHERE id = $1`, x.s.stationID) },
			http.StatusConflict, "connector_unavailable"},
		{"3 organization disabled", func(x *setup) { e.exec(`UPDATE organizations SET enabled = false WHERE id = $1`, x.s.orgID) },
			http.StatusConflict, "connector_unavailable"},
		{"3 charger disabled", func(x *setup) { e.exec(`UPDATE chargers SET enabled = false WHERE id = $1`, x.s.chargerID) },
			http.StatusConflict, "connector_unavailable"},
		{"4 connector disabled", func(x *setup) { e.exec(`UPDATE connectors SET enabled = false WHERE id = $1`, x.conn) },
			http.StatusConflict, "connector_unavailable"},
		{"5 reserved", ocppStatus(e, "Reserved"), http.StatusConflict, "connector_busy"},
		{"5 charging", ocppStatus(e, "Charging"), http.StatusConflict, "connector_busy"},
		{"5 occupied (SuspendedEV)", ocppStatus(e, "SuspendedEV"), http.StatusConflict, "connector_busy"},
		{"5 finishing", ocppStatus(e, "Finishing"), http.StatusConflict, "connector_busy"},
		{"5 faulted", ocppStatus(e, "Faulted"), http.StatusConflict, "connector_unavailable"},
		{"5 unavailable", ocppStatus(e, "Unavailable"), http.StatusConflict, "connector_unavailable"},
		{"5 no status yet", func(x *setup) { e.exec(`UPDATE connectors SET ocpp_status = NULL WHERE id = $1`, x.conn) },
			http.StatusConflict, "connector_unavailable"},
		{"5 maintenance open", func(x *setup) {
			e.exec(`INSERT INTO maintenance_records (charger_id, title) VALUES ($1, 'cable')`, x.s.chargerID)
		}, http.StatusConflict, "connector_unavailable"},
		{"5 charger not connected", func(x *setup) { e.exec(`UPDATE chargers SET connected = false WHERE id = $1`, x.s.chargerID) },
			http.StatusConflict, "charger_offline"},
		{"5 charger silent too long", func(x *setup) {
			e.exec(`UPDATE chargers SET last_seen_at = $2 WHERE id = $1`, x.s.chargerID, e.clk.Now().Add(-91*time.Second))
		}, http.StatusConflict, "charger_offline"},
		{"5 another session on the connector", func(x *setup) {
			other := e.customer(5000)
			e.exec(`INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot) VALUES ($1, $2, 'charging', '{}')`,
				other.id, x.conn)
		}, http.StatusConflict, "connector_busy"},
		{"6 no PIN", func(x *setup) { e.exec(`UPDATE customer_profiles SET pin_hash = NULL WHERE user_id = $1`, x.c.id) },
			http.StatusBadRequest, "no_pin"},
		{"6 malformed PIN", func(x *setup) { x.pin = "12a4" }, http.StatusBadRequest, "invalid_pin"},
		{"6 wrong PIN", func(x *setup) { x.pin = "9999" }, http.StatusUnauthorized, "wrong_pin"},
		{"6 PIN locked", func(x *setup) {
			e.exec(`UPDATE customer_profiles SET pin_failed_attempts = 3, pin_locked_at = now() WHERE user_id = $1`, x.c.id)
		}, http.StatusLocked, "pin_locked"},
		{"7 balance at the low-balance stop", func(x *setup) { x.c = e.customer(100) }, http.StatusPaymentRequired, "balance_too_low"},
		{"7 empty wallet", func(x *setup) { x.c = e.customer(0) }, http.StatusPaymentRequired, "balance_too_low"},
		{"8 conflicting reservation", func(x *setup) { e.resv.conflict.Store(true) }, http.StatusConflict, "connector_reserved"},
		{"9 no tariff", func(x *setup) { e.exec(`UPDATE tariffs SET enabled = false WHERE organization_id = $1`, x.s.orgID) },
			http.StatusConflict, "tariff_unavailable"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			e.resv.conflict.Store(false)
			s := e.site()
			x := setup{s: s, c: e.customer(5000), conn: s.conn[1], pin: "1234"}
			x.token = e.connectorToken(x.conn)
			row.mutate(&x)
			before := e.available(x.c)
			starts := len(e.cmd.startCalls())

			r := e.start(x.c, x.conn, x.token, x.pin)
			assert.Equal(t, row.status, r.status, "%s", r.raw)
			assert.Equal(t, row.code, r.code(), "%s", r.raw)
			assert.NotEmpty(t, r.errBody()["message"])
			if row.code == "wrong_pin" {
				assert.EqualValues(t, 2, r.errBody()["attempts_left"])
			}
			e.settle()
			assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, x.c.id))
			assert.Zero(t, e.count(`SELECT count(*) FROM charging_authorizations WHERE user_id = $1`, x.c.id))
			assert.Zero(t, e.count(`SELECT count(*) FROM wallet_holds WHERE wallet_id = $1`, x.c.walletID))
			assert.Equal(t, before, e.available(x.c))
			assert.Len(t, e.cmd.startCalls(), starts, "no command after a refusal")
		})
	}
}

// setup is one refusal row's starting point, which the row then spoils.
type setup struct {
	s     site
	c     customer
	conn  uuid.UUID
	token string
	pin   string
}

func ocppStatus(e *env, status string) func(*setup) {
	return func(x *setup) {
		e.exec(`UPDATE connectors SET ocpp_status = $2 WHERE id = $1`, x.conn, status)
	}
}

// TestAuthorize_CheckOrder: earlier checks win over later ones.
func TestAuthorize_CheckOrder(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	tok := e.connectorToken(s.conn[1])

	// A busy connector (5) is reported before a wrong PIN (6), and the PIN is
	// not even tried: no attempt is counted.
	c := e.customer(5000)
	e.exec(`UPDATE connectors SET ocpp_status = 'Charging' WHERE id = $1`, s.conn[1])
	r := e.start(c, s.conn[1], tok, "9999")
	assert.Equal(t, "connector_busy", r.code())
	assert.Zero(t, e.count(`SELECT pin_failed_attempts FROM customer_profiles WHERE user_id = $1`, c.id))

	// A wrong PIN (6) is reported before a low balance (7).
	e.exec(`UPDATE connectors SET ocpp_status = 'Available' WHERE id = $1`, s.conn[1])
	poor := e.customer(50)
	r = e.start(poor, s.conn[1], tok, "9999")
	assert.Equal(t, "wrong_pin", r.code())

	// A bad QR (2) is reported before everything after it.
	r = e.start(poor, s.conn[1], "nope", "9999")
	assert.Equal(t, "qr_invalid", r.code())
}

// TestAuthorize_RecheckedUnderLock: checks 3-5 and 10 run again inside the
// locked transaction, after the PIN; a change in between is caught.
func TestAuthorize_RecheckedUnderLock(t *testing.T) {
	cases := map[string]struct {
		change string
		code   string
	}{
		"10 charger went offline": {`UPDATE chargers SET connected = false WHERE id = $1`, "charger_offline"},
		"10 maintenance opened":   {`INSERT INTO maintenance_records (charger_id, title) VALUES ($1, 'x')`, "connector_unavailable"},
		"3 charger disabled":      {`UPDATE chargers SET enabled = false WHERE id = $1`, "connector_unavailable"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.site()
			c := e.customer(5000)
			sessions.SetBeforeLock(e.svc, func() { e.exec(tc.change, s.chargerID) })
			r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
			assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
			assert.Equal(t, tc.code, r.code())
			assert.Equal(t, int64(5000), e.available(c))
			assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions`))
		})
	}
}

func TestAuthorize_PreparingConnectorAccepted(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	e.exec(`UPDATE connectors SET ocpp_status = 'Preparing' WHERE id = $1`, s.conn[1])
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	assert.Len(t, e.cmd.startCalls(), 1)
}

func TestAuthorize_BalanceJustAboveLowBalanceStop(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(101)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Zero(t, e.available(c), "the whole available balance is held")
}

func TestAuthorize_MaxHoldCaps(t *testing.T) {
	e := newEnv(t, func(o *sessions.Options) { o.Cfg.MaxHoldRWF = 2000 })
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	assert.Equal(t, int64(3000), e.available(c))
	assert.Equal(t, 2000, e.count(`SELECT hold_amount FROM charging_authorizations WHERE session_id = $1`, r.id()))
}

// TestQRForOtherConnectorRejected: a connector token works only for its own
// connector; a station token for any connector of its station (R13).
func TestQRForOtherConnectorRejected(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	other := e.site()
	c := e.customer(5000)

	r := e.start(c, s.conn[1], e.connectorToken(s.conn[2]), "1234")
	assert.Equal(t, http.StatusConflict, r.status)
	assert.Equal(t, "qr_mismatch", r.code())

	r = e.start(c, s.conn[1], e.stationToken(other.stationID), "1234")
	assert.Equal(t, "qr_mismatch", r.code())

	// The station token is good for connector 2 of its own station.
	r = e.start(c, s.conn[2], e.stationToken(s.stationID), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	e.settle()
	calls := e.cmd.startCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, 2, calls[0].ConnectorNo)
	assert.Equal(t, s.chargerID, calls[0].ChargerID)
}

func TestAuthorize_IdempotentSameKeySameSession(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	tok := e.connectorToken(s.conn[1])
	key := "tap-" + uuid.NewString()

	r1 := e.startKey(c, key, s.conn[1], tok, "1234")
	require.Equal(t, http.StatusCreated, r1.status, "%s", r1.raw)
	e.settle()
	r2 := e.startKey(c, key, s.conn[1], tok, "1234")
	require.Equal(t, http.StatusCreated, r2.status, "%s", r2.raw)
	e.settle()
	assert.Equal(t, r1.id(), r2.id())
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions WHERE user_id = $1`, c.id))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_holds WHERE wallet_id = $1`, c.walletID))
	assert.Len(t, e.cmd.startCalls(), 1, "no second RemoteStart")

	// The same key with a different body is a conflict.
	r3 := e.startKey(c, key, s.conn[2], e.connectorToken(s.conn[2]), "1234")
	assert.Equal(t, http.StatusConflict, r3.status)
	assert.Equal(t, "idempotency_conflict", r3.code())

	// Keys are per user: another customer may use the same key.
	c2 := e.customer(5000)
	r4 := e.startKey(c2, key, s.conn[2], e.connectorToken(s.conn[2]), "1234")
	assert.Equal(t, http.StatusCreated, r4.status, "%s", r4.raw)
	assert.NotEqual(t, r1.id(), r4.id())
}

func TestAuthorize_IdempotencyKeyRequired(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	body := startBody{ConnectorID: s.conn[1].String(), QRToken: e.connectorToken(s.conn[1]), PIN: "1234"}
	r := e.request(http.MethodPost, sessionsPath, c.token, nil, body)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "idempotency_key_required", r.code())
	long := make([]byte, 129)
	for i := range long {
		long[i] = 'k'
	}
	r = e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": string(long)}, body)
	assert.Equal(t, http.StatusBadRequest, r.status)
	assert.Equal(t, "invalid_idempotency_key", r.code())
	assert.Zero(t, e.count(`SELECT count(*) FROM charging_sessions`))
}

func TestAuthorize_StrictBody(t *testing.T) {
	e := newEnv(t)
	c := e.customer(5000)
	for _, body := range []string{`{}x`, `{"connector_id":"x","qr_token":"t","pin":"1234"}`,
		`{"connector_id":"` + uuid.NewString() + `","qr_token":"t","pin":"1234","user_id":"x"}`, ``} {
		r := e.request(http.MethodPost, sessionsPath, c.token, map[string]string{"Idempotency-Key": uuid.NewString()}, body)
		assert.Equal(t, http.StatusBadRequest, r.status, body)
	}
}

// TestTariffSnapshotFrozenAtAuthorization (P6): the session keeps the price
// of the moment it was authorized; a later tariff version changes nothing.
func TestTariffSnapshotFrozenAtAuthorization(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	e.exec(`INSERT INTO partner_agreements (organization_id, buy_per_kwh, host_fee_per_session, revenue_share_bps, vat_bps, valid_from)
		VALUES ($1, 150, 0, 3000, 500, $2)`, s.orgID, e.clk.Now().Add(-time.Hour))
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	id := r.id()
	assert.EqualValues(t, 350, r.data()["price_per_kwh_rwf"])

	// The price changes after authorization.
	e.exec(`UPDATE tariff_versions SET valid_to = $2 WHERE tariff_id IN (SELECT id FROM tariffs WHERE organization_id = $1)`,
		s.orgID, e.clk.Now().Add(time.Second))
	var tariffID uuid.UUID
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id FROM tariffs WHERE organization_id = $1`, s.orgID).Scan(&tariffID))
	e.exec(`INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, max_session_minutes, max_session_wh, valid_from)
		VALUES ($1, 900, 1800, 240, 60000, $2)`, tariffID, e.clk.Now().Add(time.Second))
	e.exec(`INSERT INTO partner_agreements (organization_id, buy_per_kwh, host_fee_per_session, revenue_share_bps, vat_bps, valid_from)
		VALUES ($1, 150, 0, 3000, 900, $2)`, s.orgID, e.clk.Now().Add(time.Second))
	e.clk.Advance(time.Minute)

	got, err := e.svc.Get(e.ctx, c.id, id)
	require.NoError(t, err)
	assert.Equal(t, int64(350), got.Tariff.SellPerKWh)
	assert.Equal(t, int64(150), got.Tariff.BuyPerKWh)
	assert.Equal(t, int32(3000), got.Tariff.RevenueShareBps)
	assert.Equal(t, int32(1800), got.Tariff.VATBps)

	for _, table := range []string{"charging_sessions WHERE id = $1", "charging_authorizations WHERE session_id = $1"} {
		var raw []byte
		require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT tariff_snapshot FROM `+table, id).Scan(&raw))
		var snap tariff.Snapshot
		require.NoError(t, json.Unmarshal(raw, &snap))
		assert.Equal(t, int64(350), snap.SellPerKWh, table)
		require.NotNil(t, snap.UtilityVATBps, table)
		assert.Equal(t, int32(500), *snap.UtilityVATBps, table)
	}
	assert.EqualValues(t, 350, e.get(c.token, id).data()["price_per_kwh_rwf"])
	now, err := tariff.Resolve(e.ctx, e.pool, s.conn[1], e.clk.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(900), now.SellPerKWh, "the current price did change")
	assert.Equal(t, int32(900), now.UtilityVAT(), "the current agreement did change")
}

// TestAuthorize_WritesAuthorization: the one-use id_tag (16 hex, expiring
// after AUTH_LIFETIME by the injected clock) and the hold.
func TestAuthorize_WritesAuthorization(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	r := e.start(c, s.conn[1], e.connectorToken(s.conn[1]), "1234")
	require.Equal(t, http.StatusCreated, r.status, "%s", r.raw)
	var (
		tag     string
		expires time.Time
		hold    int64
		charger uuid.UUID
	)
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT id_tag, expires_at, hold_amount, charger_id FROM charging_authorizations
		WHERE session_id = $1`, r.id()).Scan(&tag, &expires, &hold, &charger))
	assert.Regexp(t, `^[0-9a-f]{16}$`, tag)
	assert.True(t, e.clk.Now().Add(5*time.Minute).Equal(expires), "%s", expires)
	assert.Equal(t, int64(5000), hold)
	assert.Equal(t, s.chargerID, charger)
	assert.False(t, e.holdReleased(r.id()))
	e.settle()
	assert.Equal(t, tag, e.cmd.startCalls()[0].IDTag)
}
