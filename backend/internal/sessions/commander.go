package sessions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/ocpp"
)

// Commander sends commands to chargers. *ocpp.Gateway satisfies it (use
// GatewayCommander). nil means Accepted; an error wraps one of the gateway's
// ocpp.ErrRejected, ocpp.ErrTimeout or ocpp.ErrOffline (or this package's
// mirrors of them).
type Commander interface {
	RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error
	RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error
}

// Command outcomes, as this package sees them.
var (
	// ErrCommandRejected: the charger answered, not Accepted.
	ErrCommandRejected = errors.New("sessions: charger rejected the command")
	// ErrCommandTimeout: no answer in time. The outcome is UNKNOWN (R90).
	ErrCommandTimeout = errors.New("sessions: charger did not answer in time")
	// ErrCommandOffline: the charger is not connected.
	ErrCommandOffline = errors.New("sessions: charger is not connected")
)

// outcome classifies a command result. Anything that is none of the three
// (a request the gateway refused to send) counts as not sent.
type outcome int

const (
	outcomeAccepted outcome = iota
	outcomeRejected
	outcomeTimeout
	outcomeOffline
	outcomeNotSent
)

func classify(err error) outcome {
	switch {
	case err == nil:
		return outcomeAccepted
	case errors.Is(err, ocpp.ErrTimeout), errors.Is(err, ErrCommandTimeout),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return outcomeTimeout
	case errors.Is(err, ocpp.ErrRejected), errors.Is(err, ErrCommandRejected):
		return outcomeRejected
	case errors.Is(err, ocpp.ErrOffline), errors.Is(err, ErrCommandOffline):
		return outcomeOffline
	}
	return outcomeNotSent
}

// gatewayCommands is what GatewayCommander needs of *ocpp.Gateway.
type gatewayCommands interface {
	RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error
	RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error
}

// GatewayCommander adapts the OCPP gateway, mapping its outcomes to this
// package's errors (the original stays wrapped). cmd/api wires it when the
// gateway and the sessions sink are connected (Task 15).
func GatewayCommander(g gatewayCommands) Commander { return gatewayCommander{g} }

type gatewayCommander struct{ g gatewayCommands }

func (c gatewayCommander) RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error {
	return mapGatewayErr(c.g.RemoteStart(ctx, chargerID, connectorNo, idTag))
}

func (c gatewayCommander) RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error {
	return mapGatewayErr(c.g.RemoteStop(ctx, chargerID, ocppTxID))
}

func mapGatewayErr(err error) error {
	switch classify(err) {
	case outcomeAccepted:
		return nil
	case outcomeRejected:
		return errors.Join(ErrCommandRejected, err)
	case outcomeTimeout:
		return errors.Join(ErrCommandTimeout, err)
	case outcomeOffline:
		return errors.Join(ErrCommandOffline, err)
	}
	return err
}

// ReservationChecker reports whether a reservation of someone else blocks
// userID from charging on connectorID at at. It runs inside the locked
// authorization transaction.
type ReservationChecker interface {
	Conflicts(ctx context.Context, q db.Querier, connectorID, userID uuid.UUID, at time.Time) (bool, error)
}

// NoReservations is the checker until reservations exist: nothing conflicts.
type NoReservations struct{}

// Conflicts always reports none.
func (NoReservations) Conflicts(context.Context, db.Querier, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}
