package sessions

import (
	"time"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/tariff"
)

// Session is one charging session with what the customer's view needs of
// its connector, charger and station. Money is whole RWF, energy Wh.
type Session struct {
	ID, UserID, ConnectorID uuid.UUID
	State                   State
	OCPPTxID                *int
	EnergyWh, CostRWF       int64
	UnbilledRWF, PowerW     int64
	MeterStartWh            *int64
	StopReason              string // "" while none
	Tariff                  tariff.Snapshot
	Simulated               bool

	ChargerID     uuid.UUID
	ChargerName   string // "" when unnamed; never the OCPP identity
	ConnectorNo   int
	ConnectorType string
	StationID     uuid.UUID
	StationName   string
	OrgID         uuid.UUID

	StartedAt, StoppedAt *time.Time
	CreatedAt            time.Time
	ReceiptID            *uuid.UUID // set once a receipt exists (Task 17)
}

// AuthorizeInput is a customer's request to charge on a connector. QRToken
// is optional (R111): empty means the customer started from the app without
// scanning a sticker.
type AuthorizeInput struct {
	UserID, ConnectorID          uuid.UUID
	QRToken, PIN, IdempotencyKey string
}

// startMode says how a start was proven: by a scanned QR token, or from the
// app alone. It is audited and is part of the idempotency fingerprint.
type startMode string

const (
	startByQR  startMode = "qr"
	startByApp startMode = "app"
)

// auditAuthorize is the audit action written when a session is authorized.
const auditAuthorize = "session.authorize"

func (in AuthorizeInput) byQR() bool { return in.QRToken != "" }

func (in AuthorizeInput) startMode() startMode {
	if in.byQR() {
		return startByQR
	}
	return startByApp
}

// StopReason says why a session was asked to stop.
type StopReason string

// The stop reasons a caller of Stop may give.
const (
	StopGuestRequest StopReason = "guest_request"
	StopLowBalance   StopReason = "low_balance"
	StopMaxDuration  StopReason = "max_duration"
	StopMaxEnergy    StopReason = "max_energy"
	StopChargerFault StopReason = "charger_fault"
	StopAdmin        StopReason = "admin"
	StopLostContact  StopReason = "lost_contact"
)

// Reasons a session failed before it charged (stored in stop_reason).
const (
	failRemoteStartRejected = "remote_start_rejected"
	failRemoteStartError    = "remote_start_failed"
	failChargerOffline      = "charger_offline"
	failStartTimeout        = "start_timeout"
)

func (r StopReason) valid() bool {
	switch r {
	case StopGuestRequest, StopLowBalance, StopMaxDuration, StopMaxEnergy, StopChargerFault, StopAdmin, StopLostContact:
		return true
	}
	return false
}

// Actor is who asks for a stop: the session's customer, a staff member
// holding chargers:control (scoped to their organization), or the system
// (Task 15's auto-stop).
type Actor struct {
	system    bool
	principal identity.Principal
	note      string // a staff member's reason (WithNote), written to the audit row
}

// System is the actor for automatic decisions.
var System = Actor{system: true}

// ActorOf is an authenticated caller.
func ActorOf(p identity.Principal) Actor { return Actor{principal: p} }

func (a Actor) isCustomer() bool { return !a.system && a.principal.Role == identity.RoleCustomer }
