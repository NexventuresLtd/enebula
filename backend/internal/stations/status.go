package stations

import "time"

// ConnectorStatus is what a customer is told about a connector. It is
// derived (EffectiveStatus), never stored, and never the raw OCPP string.
type ConnectorStatus string

// The connector statuses.
const (
	StatusAvailable   ConnectorStatus = "available"
	StatusOccupied    ConnectorStatus = "occupied"
	StatusReserved    ConnectorStatus = "reserved"
	StatusPreparing   ConnectorStatus = "preparing"
	StatusCharging    ConnectorStatus = "charging"
	StatusFinishing   ConnectorStatus = "finishing"
	StatusOffline     ConnectorStatus = "offline"
	StatusFaulted     ConnectorStatus = "faulted"
	StatusUnavailable ConnectorStatus = "unavailable"
)

// ConnectorState is what EffectiveStatus needs of a connector. OCPPStatus is
// the last StatusNotification ("" when none). Enabled is false when the
// connector, its charger or its station is disabled; MaintenanceOpen is true
// when an open maintenance record covers the connector or its charger.
type ConnectorState struct {
	OCPPStatus               string
	Enabled, MaintenanceOpen bool
}

// ChargerState is the charger's link: Connected (an open WebSocket) and
// LastSeen (any message; zero when never).
type ChargerState struct {
	Connected bool
	LastSeen  time.Time
}

// ocppStatuses maps OCPP 1.6 ChargePointStatus values. Anything else,
// including the empty string, is unavailable.
var ocppStatuses = map[string]ConnectorStatus{
	"Available":     StatusAvailable,
	"Preparing":     StatusPreparing,
	"Charging":      StatusCharging,
	"SuspendedEV":   StatusOccupied,
	"SuspendedEVSE": StatusOccupied,
	"Finishing":     StatusFinishing,
	"Reserved":      StatusReserved,
	"Unavailable":   StatusUnavailable,
	"Faulted":       StatusFaulted,
}

// EffectiveStatus is the status a customer sees. In order:
//
//  1. disabled (connector, charger or station) or open maintenance: unavailable;
//  2. the charger is not connected, was never seen, or was last seen more
//     than offlineAfter ago: offline;
//  3. the OCPP 1.6 status, mapped; an empty or unknown status is unavailable.
//
// So a connector is available only when its charger is verified live and
// says Available.
func EffectiveStatus(c ConnectorState, ch ChargerState, now time.Time, offlineAfter time.Duration) ConnectorStatus {
	if !c.Enabled || c.MaintenanceOpen {
		return StatusUnavailable
	}
	if !chargerFresh(ch, now, offlineAfter) {
		return StatusOffline
	}
	if s, ok := ocppStatuses[c.OCPPStatus]; ok {
		return s
	}
	return StatusUnavailable
}

// chargerFresh: connected and heard from within offlineAfter.
func chargerFresh(ch ChargerState, now time.Time, offlineAfter time.Duration) bool {
	return ch.Connected && !ch.LastSeen.IsZero() && now.Sub(ch.LastSeen) <= offlineAfter
}
