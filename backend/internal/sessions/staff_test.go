package sessions_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/sessions"
)

// staffActor creates a staff user with role and returns it as a sessions
// actor carrying note.
func (e *env) staffActor(role identity.Role, org *uuid.UUID, note string) sessions.Actor {
	e.t.Helper()
	e.seq++
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, $2, 'x')
		RETURNING id`, fmt.Sprintf("staff-%d@example.test", e.seq), role).Scan(&id))
	return sessions.ActorOf(identity.Principal{UserID: id, Role: role, OrgID: org}).WithNote(note)
}

// pending takes a fresh charging session to reconciliation_pending: billed
// up to registerWh, then the charger goes silent past the grace.
func (e *env) pendingSession(s site, c customer, txID int, registerWh int64) uuid.UUID {
	e.t.Helper()
	id := e.charging(s, c, txID)
	if registerWh > 1000 {
		e.meter(s, txID, registerWh)
	}
	e.disconnect(s)
	e.clk.Advance(e.cfg.InterruptedGrace)
	_, err := e.svc.ReconcileInterrupted(e.ctx)
	require.NoError(e.t, err)
	e.settle()
	require.Equal(e.t, sessions.StateReconciliationPending, e.state(id))
	return id
}

type resolveAudit struct {
	actor  uuid.UUID
	detail map[string]any
}

func (e *env) resolveAudits(id uuid.UUID) []resolveAudit {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT actor_id, detail FROM audit_logs WHERE action = 'session.resolve'
		AND target = $1 ORDER BY id`, subject(id))
	require.NoError(e.t, err)
	defer rows.Close()
	var out []resolveAudit
	for rows.Next() {
		var (
			a resolveAudit
			b []byte
		)
		require.NoError(e.t, rows.Scan(&a.actor, &b))
		require.NoError(e.t, json.Unmarshal(b, &a.detail))
		out = append(out, a)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func (e *env) sessionMoney(id uuid.UUID) (energy, cost, unbilled int64, reason string) {
	e.t.Helper()
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT energy_wh, cost_rwf, unbilled_rwf, coalesce(stop_reason, '')
		FROM charging_sessions WHERE id = $1`, id).Scan(&energy, &cost, &unbilled, &reason))
	return
}

// Settling from the final reading staff read off the charger goes through
// the normal settlement: the cost is taken from the kept hold, the hold is
// released, the receipt issued, and the audit row commits with it.
func TestResolve_SettleFromFinalReading(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 701, 2000) // 1000 Wh billed: 350
	require.Equal(t, int64(350), e.billed(id))
	actor := e.staffActor(identity.RoleEnebulaAdmin, nil, "Read the meter on site")

	final := int64(1234)
	sess, err := e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &final})
	require.NoError(t, err)
	assert.Equal(t, sessions.StateCompleted, sess.State)
	energy, cost, unbilled, reason := e.sessionMoney(id)
	assert.Equal(t, int64(1234), energy)
	assert.Equal(t, int64(432), cost)
	assert.Zero(t, unbilled)
	assert.Equal(t, "admin_settled", reason)
	assert.Equal(t, int64(432), e.billed(id))
	assert.True(t, e.holdReleased(id))
	assert.Equal(t, int64(5000-432), e.balance(c).Total)
	assert.Equal(t, 1, spy.count(), "the receipt is issued")
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))

	audits := e.resolveAudits(id)
	require.Len(t, audits, 1)
	d := audits[0].detail
	assert.Equal(t, "settle", d["action"])
	assert.Equal(t, "Read the meter on site", d["reason"])
	assert.EqualValues(t, 1234, d["final_energy_wh"])
	assert.EqualValues(t, 350, d["billed_before_rwf"])
	assert.EqualValues(t, 432, d["billed_after_rwf"])

	// Resolved once: a second resolution is refused, nothing more billed.
	_, err = e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrNotPending)
	assert.Equal(t, int64(432), e.billed(id))

	// The charger's StopTransaction arriving later bills nothing and raises
	// late_stop_transaction when it reports more energy.
	e.connected(s, true)
	e.stopTx(s, 701, 1000+1500, "PowerLoss")
	assert.Equal(t, int64(432), e.billed(id))
	assert.Equal(t, 1, e.alerts("late_stop_transaction", subject(id)))
	assert.Equal(t, 1, spy.count())
}

// The settlement is capped by the kept hold: the wallet never goes negative
// and the shortfall is recorded as unbilled.
func TestResolve_SettleCappedByHold(t *testing.T) {
	e := newEnv(t, func(o *sessions.Options) { o.Cfg.MaxHoldRWF = 500 })
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 702, 1000)
	final := int64(10_000) // 3500 RWF, the hold is 500
	_, err := e.svc.Resolve(e.ctx, e.staffActor(identity.RoleSuperAdmin, nil, "meter read"), id,
		sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &final})
	require.NoError(t, err)
	_, cost, unbilled, _ := e.sessionMoney(id)
	assert.Equal(t, int64(3500), cost)
	assert.Equal(t, int64(3000), unbilled)
	assert.Equal(t, int64(500), e.billed(id))
	assert.Equal(t, int64(4500), e.balance(c).Total)
	assert.Equal(t, 1, e.alerts("unbilled_shortfall", subject(id)))
	assert.EqualValues(t, 3000, e.resolveAudits(id)[0].detail["unbilled_rwf"])
}

// Releasing charges nothing more: the ticks already billed stay.
func TestResolve_ReleaseChargesNothingMore(t *testing.T) {
	spy := &receiptsSpy{}
	e := newEnv(t, withReceipts(spy))
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 703, 2000)
	_, err := e.svc.Resolve(e.ctx, e.staffActor(identity.RoleEnebulaAdmin, nil, "customer left, no reading"), id,
		sessions.ResolveInput{Action: sessions.ResolveRelease})
	require.NoError(t, err)
	energy, cost, unbilled, reason := e.sessionMoney(id)
	assert.Equal(t, int64(1000), energy)
	assert.Equal(t, int64(350), cost, "what was billed, nothing more")
	assert.Zero(t, unbilled)
	assert.Equal(t, "admin_released", reason)
	assert.Equal(t, int64(350), e.billed(id))
	assert.True(t, e.holdReleased(id))
	assert.Equal(t, int64(5000-350), e.balance(c).Available)
	assert.Equal(t, 1, spy.count())
	require.NoError(t, e.ws.Verify(e.ctx, c.walletID))
}

// A session without an open hold cannot be settled (its ticks were not
// billed and nothing could be taken safely): refused with a clear error;
// releasing it still works.
func TestResolve_SettleWithoutHoldRefused(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 704, 2000)
	require.NoError(t, db.WithTx(e.ctx, e.pool, func(tx pgx.Tx) error {
		var hold uuid.UUID
		if err := tx.QueryRow(e.ctx, `SELECT id FROM wallet_holds WHERE session_id = $1`, id).Scan(&hold); err != nil {
			return err
		}
		return e.ws.ReleaseHold(e.ctx, tx, hold)
	}))
	actor := e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read")
	final := int64(2000)
	_, err := e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &final})
	assert.ErrorIs(t, err, sessions.ErrNoHold)
	assert.Equal(t, sessions.StateReconciliationPending, e.state(id))
	assert.Empty(t, e.resolveAudits(id))

	_, err = e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveRelease})
	require.NoError(t, err)
	assert.Equal(t, sessions.StateCompleted, e.state(id))
	assert.Equal(t, int64(350), e.billed(id))
}

func TestResolve_Refusals(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 705, 2000)
	admin := e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read")
	below, huge, neg := int64(999), int64(sessions.MaxResolveEnergyWh+1), int64(-1)

	for _, tc := range []struct {
		in   sessions.ResolveInput
		want error
	}{
		{sessions.ResolveInput{Action: "refund"}, sessions.ErrInvalidResolution},
		{sessions.ResolveInput{Action: sessions.ResolveSettle}, sessions.ErrFinalEnergyRequired},
		{sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &neg}, sessions.ErrFinalEnergyRequired},
		{sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &huge}, sessions.ErrFinalEnergyRequired},
		{sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &below}, sessions.ErrFinalEnergyBelowRecorded},
	} {
		_, err := e.svc.Resolve(e.ctx, admin, id, tc.in)
		assert.ErrorIs(t, err, tc.want, "%+v", tc.in)
	}
	// wallet:adjust is needed: operations managers and customers cannot.
	_, err := e.svc.Resolve(e.ctx, e.staffActor(identity.RoleOperationsManager, nil, "x"), id,
		sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrForbidden)
	_, err = e.svc.Resolve(e.ctx, sessions.ActorOf(identity.Principal{UserID: c.id, Role: identity.RoleCustomer}), id,
		sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrForbidden)
	_, err = e.svc.Resolve(e.ctx, sessions.System, id, sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrForbidden)
	// Unknown session; a session that is not pending.
	_, err = e.svc.Resolve(e.ctx, admin, uuid.New(), sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrSessionNotFound)
	other := e.customer(5000)
	s2 := e.site()
	charging := e.charging(s2, other, 706)
	_, err = e.svc.Resolve(e.ctx, admin, charging, sessions.ResolveInput{Action: sessions.ResolveRelease})
	assert.ErrorIs(t, err, sessions.ErrNotPending)
	assert.Equal(t, sessions.StateReconciliationPending, e.state(id))
	assert.Empty(t, e.resolveAudits(id))
}

// The resolution and its audit row commit together: a failing audit rolls
// the settlement back.
func TestResolve_AuditInSameTransaction(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 707, 2000)
	sessions.SetAfterStaffAudit(e.svc, func(string) error { return errors.New("audit store down") })
	final := int64(1500)
	_, err := e.svc.Resolve(e.ctx, e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read"), id,
		sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &final})
	require.Error(t, err)
	assert.Equal(t, sessions.StateReconciliationPending, e.state(id))
	assert.Equal(t, int64(350), e.billed(id))
	assert.False(t, e.holdReleased(id))
	assert.Empty(t, e.resolveAudits(id))
}

// A staff start needs chargers:control and the scope of the session's
// organization; its audit row and the move to start_requested commit
// together.
func TestStaffStart_ScopeAndAudit(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c2 := e.customer(5000)
	sess, err := e.svc.Authorize(e.ctx, sessions.AuthorizeInput{UserID: c2.id, ConnectorID: s.conn[2], PIN: "1234",
		IdempotencyKey: uuid.NewString()})
	require.NoError(t, err)
	otherOrg := uuid.New()
	_, err = e.svc.StaffStart(e.ctx, e.staffActor(identity.RoleStationManager, &otherOrg, "x"), uuid.Nil, sess.ID)
	assert.ErrorIs(t, err, sessions.ErrSessionNotFound, "another organization's session does not exist")
	_, err = e.svc.StaffStart(e.ctx, e.staffActor(identity.RoleSupportAgent, nil, "x"), uuid.Nil, sess.ID)
	assert.ErrorIs(t, err, sessions.ErrForbidden)

	sessions.SetAfterStaffAudit(e.svc, func(string) error { return errors.New("audit store down") })
	_, err = e.svc.StaffStart(e.ctx, e.staffActor(identity.RoleStationManager, &s.orgID, "x"), uuid.Nil, sess.ID)
	require.Error(t, err)
	assert.Equal(t, sessions.StateAuthorized, e.state(sess.ID), "rolled back with its audit row")
	sessions.SetAfterStaffAudit(e.svc, nil)

	before := len(e.cmd.startCalls())
	_, err = e.svc.StaffStart(e.ctx, e.staffActor(identity.RoleStationManager, &s.orgID, "app crashed"), s.chargerID, sess.ID)
	require.NoError(t, err)
	e.settle()
	assert.Len(t, e.cmd.startCalls(), before+1)
	assert.Equal(t, sessions.StateStarting, e.state(sess.ID))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM audit_logs WHERE action = 'session.remote_start' AND target = $1
		AND detail->>'reason' = 'app crashed'`, subject(sess.ID)))
}

// stoppedInGateway records the charger's StopTransaction as the gateway
// stores it, without the sessions service having settled from it (its
// callback failed or has not run yet).
func (e *env) stoppedInGateway(txID int, meterStopWh int64) {
	e.t.Helper()
	tag, err := e.pool.Exec(e.ctx, `UPDATE ocpp_transactions SET stopped_at = $2, meter_stop_wh = $3, stop_reason = 'Local'
		WHERE ocpp_tx_id = $1`, txID, e.clk.Now(), meterStopWh)
	require.NoError(e.t, err)
	require.EqualValues(e.t, 1, tag.RowsAffected())
}

// backOnline connects the charger and marks it heard from now, so another
// session can be authorized on it.
func (e *env) backOnline(s site) {
	e.t.Helper()
	e.exec(`UPDATE chargers SET connected = true, last_seen_at = $2 WHERE id = $1`, s.chargerID, e.clk.Now())
}

func (e *env) alertText(kind string, id uuid.UUID) string {
	e.t.Helper()
	var msg string
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `SELECT message FROM notifications WHERE code = $1 AND data->>'subject_id' = $2`,
		kind, subject(id)).Scan(&msg))
	return msg
}

// When the charger's final reading is already stored, it decides: a typed
// value that differs (an extra digit) is refused and charges nothing; the
// same value, or none, settles from the charger's reading.
func TestResolve_SettleUsesStoredChargerReading(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	actor := e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read")
	for i, typed := range []*int64{new(int64), nil} {
		c := e.customer(5000)
		tx := 720 + i
		id := e.pendingSession(s, c, tx, 2000)
		e.stoppedInGateway(tx, 1000+1234)

		wrong := int64(12340)
		_, err := e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &wrong})
		require.ErrorIs(t, err, sessions.ErrFinalEnergyMismatch)
		var refusal *sessions.Error
		require.ErrorAs(t, err, &refusal)
		require.NotNil(t, refusal.ChargerEnergyWh)
		assert.Equal(t, int64(1234), *refusal.ChargerEnergyWh)
		assert.Contains(t, refusal.Message, "1234 Wh")
		assert.Equal(t, sessions.StateReconciliationPending, e.state(id))
		assert.Equal(t, int64(350), e.billed(id), "nothing more charged")
		assert.Empty(t, e.resolveAudits(id))

		if typed != nil {
			*typed = 1234
		}
		_, err = e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: typed})
		require.NoError(t, err)
		energy, cost, _, reason := e.sessionMoney(id)
		assert.Equal(t, int64(1234), energy)
		assert.Equal(t, int64(432), cost)
		assert.Equal(t, "admin_settled", reason)
		assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions WHERE id = $1 AND meter_stop_wh = 2234`, id))
		assert.Equal(t, "charger", e.resolveAudits(id)[0].detail["reading"])
		e.backOnline(s)
	}
}

// A stored reading below the energy already recorded (a meter reset) settles
// from the recorded energy, exactly as the charger's own StopTransaction
// would, and records the anomaly.
func TestResolve_StoredReadingBelowRecorded(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	id := e.pendingSession(s, c, 730, 2000)
	e.stoppedInGateway(730, 1400)
	_, err := e.svc.Resolve(e.ctx, e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read"), id,
		sessions.ResolveInput{Action: sessions.ResolveSettle})
	require.NoError(t, err)
	energy, cost, _, _ := e.sessionMoney(id)
	assert.Equal(t, int64(1000), energy)
	assert.Equal(t, int64(350), cost)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM charger_events WHERE action = 'meter_anomaly' AND session_id = $1`, id))
}

// Staff typed ten times the energy; the charger's reading arrives later and
// is lower. Nothing moves by itself, but staff are told, with both figures.
func TestResolve_LaterLowerReadingRaisesAlert(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	actor := e.staffActor(identity.RoleEnebulaAdmin, nil, "meter read")
	settle := func(tx int, typed, meterStop int64) uuid.UUID {
		id := e.pendingSession(s, e.customer(5000), tx, 2000)
		_, err := e.svc.Resolve(e.ctx, actor, id, sessions.ResolveInput{Action: sessions.ResolveSettle, FinalEnergyWh: &typed})
		require.NoError(t, err)
		e.backOnline(s)
		e.stopTx(s, tx, meterStop, "PowerLoss")
		return id
	}
	id := settle(740, 12340, 1000+1234)
	assert.Equal(t, int64(4319), e.billed(id), "the correction is a staff decision")
	require.Equal(t, 1, e.alerts("late_stop_transaction", subject(id)))
	msg := e.alertText("late_stop_transaction", id)
	assert.Contains(t, msg, "12340 Wh")
	assert.Contains(t, msg, "1234 Wh")

	id = settle(741, 1234, 1000+1234)
	assert.Zero(t, e.alerts("late_stop_transaction", subject(id)), "the same reading raises nothing")
}
