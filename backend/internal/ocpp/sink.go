package ocpp

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// SessionSink is how the gateway tells the rest of the system what chargers
// do. The gateway never imports the sessions package; sessions implements
// this interface (Tasks 14 and 15).
//
// Calls happen after the gateway has committed its own record of the event
// (charger_events, connectors, ocpp_transactions, charger_meter_values), so
// a sink can always re-read it. Sink error policy: a sink error is logged and
// the charger still gets its normal confirmation, because the data is safe in
// the gateway's tables and refusing would only make the charger resend the
// same message forever. Only a failure of the gateway's OWN persistence is
// answered with a CALLERROR (InternalError), so the charger retries.
//
// Duplicates are filtered before the sink: a replayed StartTransaction,
// StopTransaction or meter sample is never passed on twice.
//
// Calls are made on the gateway's goroutines with a context that ends after
// a timeout; a panic is recovered and logged. Commands from a sink:
//
//   - Never wait synchronously on a command (RemoteStart, RemoteStop,
//     ChangeAvailability, Reset) to the SAME charger from OnStatus,
//     OnTransactionStarted, OnMeter or OnTransactionStopped: the gateway
//     handles one inbound call per connection at a time, so while the sink
//     waits the charger's next call is not processed and the command can
//     only end in ErrTimeout.
//   - Never call a command synchronously from OnConnected or OnDisconnected:
//     they run before the connection's read and write loops start (or after
//     they ended), under that charger's lock, so the command only times out
//     (and its frame may still go out later: outcome unknown).
//
// Send commands from your own goroutine, after the callback has returned.
type SessionSink interface {
	OnConnected(ctx context.Context, chargerID uuid.UUID) error
	// OnDisconnected is called once per live connection that ends (clean
	// close, network loss, heartbeat silence, Disconnect). It is not called
	// for a connection replaced by a newer one from the same charger.
	OnDisconnected(ctx context.Context, chargerID uuid.UUID) error
	// OnStatus: connectorNo 0 is the charger as a whole.
	OnStatus(ctx context.Context, chargerID uuid.UUID, connectorNo int, status, errCode string, at time.Time) error
	// OnTransactionStarted: the gateway allocated s.OCPPTxID (and deduplicated).
	OnTransactionStarted(ctx context.Context, s StartTx) error
	OnMeter(ctx context.Context, m MeterSample) error
	OnTransactionStopped(ctx context.Context, s StopTx) error
}

// StartTx is an accepted StartTransaction. At is the charger's timestamp.
type StartTx struct {
	ChargerID    uuid.UUID
	ConnectorNo  int
	IDTag        string
	MeterStartWh int64
	At           time.Time
	OCPPTxID     int
}

// MeterSample is one meterValue entry with an energy register reading, for a
// known transaction. PowerW is 0 when the entry had no Power.Active.Import.
type MeterSample struct {
	ChargerID             uuid.UUID
	ConnectorNo, OCPPTxID int
	EnergyWh, PowerW      int64
	At                    time.Time
}

// StopTx is the first StopTransaction of a known transaction. MeterStopWh is
// as reported (it can be lower than the start after a meter reset).
type StopTx struct {
	ChargerID   uuid.UUID
	OCPPTxID    int
	MeterStopWh int64
	Reason      string
	At          time.Time
}

// NoopSink ignores everything. cmd/api uses it until the sessions package
// implements SessionSink (Tasks 14 and 15).
type NoopSink struct{}

var _ SessionSink = NoopSink{}

func (NoopSink) OnConnected(context.Context, uuid.UUID) error    { return nil }
func (NoopSink) OnDisconnected(context.Context, uuid.UUID) error { return nil }
func (NoopSink) OnStatus(context.Context, uuid.UUID, int, string, string, time.Time) error {
	return nil
}
func (NoopSink) OnTransactionStarted(context.Context, StartTx) error { return nil }
func (NoopSink) OnMeter(context.Context, MeterSample) error          { return nil }
func (NoopSink) OnTransactionStopped(context.Context, StopTx) error  { return nil }
