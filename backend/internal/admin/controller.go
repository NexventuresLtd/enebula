package admin

import (
	"context"

	"github.com/google/uuid"
)

// ChargerCommander sends the console's direct charger commands. The OCPP
// gateway (*ocpp.Gateway) satisfies it; its errors wrap ocpp.ErrRejected,
// ocpp.ErrTimeout (R90: the outcome is unknown) and ocpp.ErrOffline. Remote
// start and stop are not here: they go through the sessions service, which
// owns the session state machine and sends them from its own goroutine.
//
// The admin handlers call these from a request, never from a gateway sink
// callback (R97).
type ChargerCommander interface {
	Reset(ctx context.Context, chargerID uuid.UUID, hard bool) error
	ChangeAvailability(ctx context.Context, chargerID uuid.UUID, connectorNo int, available bool) error
}
