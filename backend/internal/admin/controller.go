package admin

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// ChargerController sends commands to a connected charger. The OCPP gateway
// satisfies it through a small adapter in cmd/api that turns the gateway's
// ErrRejected, ErrTimeout and ErrOffline into the errors below.
type ChargerController interface {
	RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error
	RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error
	ChangeAvailability(ctx context.Context, chargerID uuid.UUID, connectorNo int, available bool) error
	Reset(ctx context.Context, chargerID uuid.UUID, hard bool) error
	Disconnect(ctx context.Context, chargerID uuid.UUID) error
}

// Controller outcomes other than success. The API answers 409
// charger_rejected, 504 charger_timeout and 409 charger_offline.
var (
	ErrControllerRejected = errors.New("admin: the charger rejected the command")
	ErrControllerTimeout  = errors.New("admin: the charger did not answer in time")
	ErrControllerOffline  = errors.New("admin: the charger is not connected")
)
