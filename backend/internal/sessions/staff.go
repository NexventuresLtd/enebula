package sessions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/money"
)

// Staff actions from the admin console (Task 18): an admin remote start of
// an authorized session and the resolution of a reconciliation_pending
// session. Both are audited in the transaction of the change, with the
// staff member's note (Actor.WithNote).

// Resolution actions for a reconciliation_pending session.
const (
	// ResolveSettle completes the session from a final meter reading staff
	// provide, through the normal settlement (capped by the kept hold).
	ResolveSettle = "settle"
	// ResolveRelease completes the session with nothing more charged: the
	// ticks already billed stay, the hold is released.
	ResolveRelease = "release"
)

// Stop reasons recorded by a staff resolution.
const (
	stopReasonAdminSettled  = "admin_settled"
	stopReasonAdminReleased = "admin_released"
)

// MaxResolveEnergyWh bounds a final reading staff may type (1 MWh): far above
// any session, low enough to catch a typo in the wrong unit.
const MaxResolveEnergyWh = 1_000_000

// Staff action refusals.
var (
	ErrNotStartable = newErr(http.StatusConflict, "not_startable",
		"Only an authorized session that has not been started yet can be started from the console.")
	// Not account_suspended: that is about the caller's own account.
	ErrCustomerSuspended = newErr(http.StatusConflict, "customer_suspended",
		"This customer is suspended, so their session cannot be started.")
	ErrNotPending = newErr(http.StatusConflict, "not_reconciliation_pending",
		"Only a session waiting for reconciliation can be resolved.")
	ErrNoHold = newErr(http.StatusConflict, "no_hold",
		"This session has no open wallet hold, so it cannot be settled safely; release it instead and adjust the wallet if needed.")
	ErrFinalEnergyBelowRecorded = newErr(http.StatusUnprocessableEntity, "final_energy_below_recorded",
		"The final reading cannot be below the energy already recorded for the session.")
	ErrFinalEnergyRequired = newErr(http.StatusUnprocessableEntity, "final_energy_required",
		"Settling needs final_energy_wh (0 to 1000000 Wh).")
	ErrFinalEnergyMismatch = newErr(http.StatusConflict, "final_energy_mismatch",
		"The charger already reported its final reading, and it differs from the one given.")
	ErrInvalidResolution = newErr(http.StatusUnprocessableEntity, "invalid_action", "action must be settle or release.")
)

func energyMismatch(charger, typed int64) error {
	e := *ErrFinalEnergyMismatch
	e.Message = fmt.Sprintf("The charger already reported its final reading: %d Wh for this session, not %d Wh. "+
		"Settle with the charger's figure.", charger, typed)
	e.ChargerEnergyWh = &charger
	return &e
}

// WithNote returns the actor carrying a staff note (the console's reason),
// written to the audit row of the action. The note must not hold secrets or
// phone numbers; the caller cleans it.
func (a Actor) WithNote(note string) Actor {
	a.note = note
	return a
}

// staffAudit writes a staff action's audit row in tx, with the actor's note.
func (s *Service) staffAudit(ctx context.Context, tx pgx.Tx, a Actor, action string, sessionID uuid.UUID,
	detail map[string]any) error {
	if a.note != "" {
		detail["reason"] = a.note
	}
	if err := audit.Write(ctx, tx, a.principal.UserID, action, sessionSubject(sessionID), detail); err != nil {
		return err
	}
	if s.afterStaffAudit != nil {
		return s.afterStaffAudit(action)
	}
	return nil
}

// staffMay checks a staff actor: not the system, not a customer, holding
// perm.
func staffMay(a Actor, perm identity.Permission) error {
	if a.system || a.isCustomer() || !identity.Can(a.principal.Role, perm) {
		return ErrForbidden
	}
	return nil
}

// StaffStart sends RemoteStart for an authorized session whose start was
// never asked (the customer's app went away between authorizing and
// starting), on behalf of a staff member holding chargers:control within
// their organization scope (out of scope: ErrSessionNotFound). Nothing about
// the customer's authorization is bypassed: the session already holds its
// tariff snapshot, wallet hold and one-use id_tag; a customer suspended since
// then is refused (ErrCustomerSuspended). The move to
// start_requested and its audit row (session.remote_start) commit together;
// RemoteStart then goes out from the service's own goroutine (R97) with
// Start's outcome rules (a timeout leaves the outcome unknown, R90).
// chargerID, when set, must be the session's charger.
func (s *Service) StaffStart(ctx context.Context, actor Actor, chargerID, sessionID uuid.UUID) (Session, error) {
	if s.cmd == nil {
		return Session{}, ErrChargingUnavailable
	}
	if err := staffMay(actor, identity.PermChargersControl); err != nil {
		return Session{}, err
	}
	var (
		chID   uuid.UUID
		connNo int
		tag    string
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			state State
			owner uuid.UUID
			org   uuid.UUID
		)
		err := tx.QueryRow(ctx, `SELECT cs.state, cs.user_id, s.organization_id, ch.id, cn.connector_no
			FROM charging_sessions cs
			JOIN connectors cn ON cn.id = cs.connector_id
			JOIN chargers ch ON ch.id = cn.charger_id
			JOIN stations s ON s.id = ch.station_id
			WHERE cs.id = $1 FOR UPDATE OF cs`, sessionID).Scan(&state, &owner, &org, &chID, &connNo)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionNotFound
		}
		if err != nil {
			return fmt.Errorf("sessions: locking session: %w", err)
		}
		if !actor.may(owner, org) || (chargerID != uuid.Nil && chargerID != chID) {
			return ErrSessionNotFound
		}
		if state != StateAuthorized {
			return ErrNotStartable
		}
		// The share lock makes this and a suspension queue: whichever commits
		// first is seen by the other.
		var suspended bool
		if err := tx.QueryRow(ctx, `SELECT suspended FROM users WHERE id = $1 FOR SHARE`, owner).Scan(&suspended); err != nil {
			return fmt.Errorf("sessions: reading the customer: %w", err)
		}
		if suspended {
			return ErrCustomerSuspended
		}
		if err := tx.QueryRow(ctx, `SELECT id_tag FROM charging_authorizations WHERE session_id = $1`,
			sessionID).Scan(&tag); err != nil {
			return fmt.Errorf("sessions: reading authorization: %w", err)
		}
		moved, err := move(ctx, tx, sessionID, StateAuthorized, StateStartRequested, s.clock.Now(), "")
		if err != nil {
			return err
		}
		if !moved {
			return ErrNotStartable
		}
		return s.staffAudit(ctx, tx, actor, "session.remote_start", sessionID,
			map[string]any{"charger_id": chID.String(), "connector_no": connNo})
	})
	if err != nil {
		return Session{}, err
	}
	s.changed(sessionID)
	if !s.spawn(sessionID, func() { s.remoteStart(sessionID, chID, connNo, tag) }) {
		s.log.Warn().Str("session_id", sessionID.String()).Msg("sessions: shutting down, RemoteStart not sent")
	}
	return s.load(ctx, s.pool, sessionID)
}

// ResolveInput is a staff resolution of a reconciliation_pending session.
type ResolveInput struct {
	Action string // ResolveSettle or ResolveRelease
	// FinalEnergyWh (settle only) is the charger's final energy for the
	// session, in Wh. It may be nil when the charger's own final reading is
	// already stored, and must equal it when given.
	FinalEnergyWh *int64
}

// Resolve ends a reconciliation_pending session (its charger went silent and
// never sent StopTransaction), on behalf of a staff member holding
// wallet:adjust (money moves) within their organization scope:
//
//   - settle: completes it through the normal settlement from the final
//     energy staff read off the charger, or from the charger's own final
//     reading when the gateway already stored its StopTransaction: that
//     reading decides, and a different typed value is refused
//     (ErrFinalEnergyMismatch). The energy can only grow (below the
//     recorded energy is refused); the cost is taken from the kept hold,
//     never more than the hold's rest or the balance (any shortfall becomes
//     unbilled_rwf with an unbilled_shortfall alert), the hold is released
//     and the receipt issued. A session without an open hold is refused
//     (ErrNoHold): its ticks were not billed and nothing could be taken
//     safely, so staff release it and correct the wallet with an audited
//     adjustment if needed.
//   - release: completes it with nothing more charged: the ticks already
//     billed stay (cost_rwf is what was billed, unbilled_rwf 0), the hold is
//     released and the receipt issued.
//
// The change and its audit row (session.resolve) commit together. A
// StopTransaction that arrives later bills nothing and raises
// late_stop_transaction when it reports more energy, or less than staff
// settled (a mistyped reading).
func (s *Service) Resolve(ctx context.Context, actor Actor, sessionID uuid.UUID, in ResolveInput) (Session, error) {
	switch in.Action {
	case ResolveSettle:
		// A missing value is decided below: the charger's may be stored.
		if in.FinalEnergyWh != nil && (*in.FinalEnergyWh < 0 || *in.FinalEnergyWh > MaxResolveEnergyWh) {
			return Session{}, ErrFinalEnergyRequired
		}
	case ResolveRelease:
	default:
		return Session{}, ErrInvalidResolution
	}
	if err := staffMay(actor, identity.PermWalletAdjust); err != nil {
		return Session{}, err
	}
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			owner uuid.UUID
			org   uuid.UUID
		)
		err := tx.QueryRow(ctx, `SELECT cs.user_id, s.organization_id FROM charging_sessions cs
			JOIN connectors cn ON cn.id = cs.connector_id
			JOIN chargers ch ON ch.id = cn.charger_id
			JOIN stations s ON s.id = ch.station_id
			WHERE cs.id = $1 FOR UPDATE OF cs`, sessionID).Scan(&owner, &org)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionNotFound
		}
		if err != nil {
			return fmt.Errorf("sessions: locking session: %w", err)
		}
		if !actor.may(owner, org) {
			return ErrSessionNotFound
		}
		l, ok, err := lockLive(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrSessionNotFound
		}
		if l.state != StateReconciliationPending {
			return ErrNotPending
		}
		billed, err := billedRWF(ctx, tx, l.id)
		if err != nil {
			return err
		}
		detail := map[string]any{"action": in.Action, "recorded_energy_wh": l.energy, "billed_before_rwf": billed}
		switch in.Action {
		case ResolveSettle:
			stop, at, err := storedStop(ctx, tx, l)
			if err != nil {
				return err
			}
			var (
				final   int64
				problem string
			)
			detail["reading"] = "staff"
			switch {
			case stop != nil:
				detail["reading"] = "charger"
				final, problem = finalEnergy(l, *stop)
				if in.FinalEnergyWh != nil && *in.FinalEnergyWh != final {
					return energyMismatch(final, *in.FinalEnergyWh)
				}
			case in.FinalEnergyWh == nil:
				return ErrFinalEnergyRequired
			case *in.FinalEnergyWh < l.energy:
				return ErrFinalEnergyBelowRecorded
			default:
				final, at = *in.FinalEnergyWh, s.clock.Now()
			}
			if l.holdID == nil {
				return ErrNoHold
			}
			if problem != "" {
				if err := s.meterAnomaly(ctx, tx, l, problem, *stop); err != nil {
					return err
				}
			}
			if stop != nil && *stop < 0 {
				stop = nil // not a register value; the column refuses it
			}
			if err := s.settle(ctx, tx, l, final, stop, stopReasonAdminSettled, true, at); err != nil {
				return err
			}
			detail["final_energy_wh"] = final
			detail["cost_rwf"] = money.CostRoundRWF(final, l.snap.SellPerKWh)
		case ResolveRelease:
			if err := s.release(ctx, tx, l, billed); err != nil {
				return err
			}
			detail["final_energy_wh"] = l.energy
			detail["cost_rwf"] = billed
		}
		var after, unbilled int64
		if err := tx.QueryRow(ctx, `SELECT cost_rwf, unbilled_rwf FROM charging_sessions WHERE id = $1`,
			sessionID).Scan(&after, &unbilled); err != nil {
			return fmt.Errorf("sessions: reading the resolved session: %w", err)
		}
		detail["billed_after_rwf"] = after - unbilled
		detail["unbilled_rwf"] = unbilled
		return s.staffAudit(ctx, tx, actor, "session.resolve", sessionID, detail)
	})
	if err != nil {
		return Session{}, err
	}
	s.changed(sessionID)
	return s.load(ctx, s.pool, sessionID)
}

// storedStop reads the charger's final register and stop time for session l
// from the gateway's record. It is set while the session is still pending when
// the sink could not settle from it, or has not yet. nil: no stop was received.
func storedStop(ctx context.Context, tx pgx.Tx, l live) (stop *int64, at time.Time, err error) {
	if l.txID == nil || l.meterStart == nil {
		return nil, time.Time{}, nil
	}
	err = tx.QueryRow(ctx, `SELECT meter_stop_wh, stopped_at FROM ocpp_transactions
		WHERE ocpp_tx_id = $1 AND charger_id = $2 AND meter_stop_wh IS NOT NULL AND stopped_at IS NOT NULL`,
		*l.txID, l.chargerID).Scan(&stop, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("sessions: reading the charger's final reading: %w", err)
	}
	return stop, at, nil
}

// release completes the locked reconciliation_pending session l with what is
// already billed and nothing more, releases its hold and issues its receipt.
func (s *Service) release(ctx context.Context, tx pgx.Tx, l live, billed int64) error {
	now := s.clock.Now()
	stoppedAt := now
	if l.startedAt != nil && stoppedAt.Before(*l.startedAt) {
		stoppedAt = *l.startedAt
	}
	var entryID *int64
	if err := tx.QueryRow(ctx, `SELECT max(id) FROM wallet_ledger_entries WHERE session_id = $1 AND type = 'charge'`,
		l.id).Scan(&entryID); err != nil {
		return fmt.Errorf("sessions: finding the last charge: %w", err)
	}
	moved, err := move(ctx, tx, l.id, l.state, StateCompleted, now, `, cost_rwf = $5, unbilled_rwf = 0,
		stopped_at = $6, stop_reason = $7, power_w = 0, settlement_entry_id = $8`,
		billed, stoppedAt, stopReasonAdminReleased, entryID)
	if err != nil {
		return err
	}
	if !moved {
		return fmt.Errorf("sessions: session %s left %s under its lock", l.id, l.state)
	}
	if err := s.releaseHold(ctx, tx, l.id); err != nil {
		return err
	}
	if err := s.rcpt.Issue(ctx, tx, l.id); err != nil {
		return fmt.Errorf("sessions: issuing receipt: %w", err)
	}
	s.log.Info().Str("session_id", l.id.String()).Int64("energy_wh", l.energy).Int64("cost_rwf", billed).
		Msg("sessions: reconciliation_pending session released by staff")
	return nil
}
