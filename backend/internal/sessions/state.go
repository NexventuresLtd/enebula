// Package sessions runs charging sessions: the state machine, the charging
// authorization (QR token, connector, PIN, wallet hold, tariff snapshot), the
// RemoteStart/RemoteStop commands, and, as the OCPP gateway's SessionSink,
// metering, automatic stop, settlement and reconciliation
// (docs/safety-policy.md).
//
// Every state change is one SQL UPDATE guarded by the state it leaves
// (`… WHERE id = $1 AND state = $from`), checked against CanTransition first,
// so two actors racing on one session cannot both win.
//
// Lock order (every transaction that takes more than one of these takes them
// in this order): connector row, session row, wallet row (then its holds,
// inside the wallet package). The authorization transaction locks the
// connector, then the wallet, then inserts the new session; failure paths
// lock the session, then release the hold (which locks the wallet).
//
// Commands to chargers are sent from the service's own goroutines, after the
// transaction that decided them committed: never from inside a transaction,
// a request handler's wait or a gateway callback (R97).
package sessions

import "errors"

// State is a charging session's state (charging_sessions.state).
type State string

// The states.
const (
	StateCreated               State = "created"
	StatePaymentPending        State = "payment_pending"
	StateAuthorized            State = "authorized"
	StateStartRequested        State = "start_requested"
	StateStarting              State = "starting"
	StateCharging              State = "charging"
	StateStopRequested         State = "stop_requested"
	StateStopping              State = "stopping"
	StateCompleted             State = "completed"
	StateFailed                State = "failed"
	StateInterrupted           State = "interrupted"
	StateReconciliationPending State = "reconciliation_pending"
)

// ErrInvalidTransition: the table does not allow the change.
var ErrInvalidTransition = errors.New("sessions: invalid state transition")

// transitions is the whole table; anything not listed is refused.
var transitions = map[State][]State{
	StateCreated:               {StatePaymentPending, StateAuthorized, StateFailed},
	StatePaymentPending:        {StateAuthorized, StateFailed},
	StateAuthorized:            {StateStartRequested, StateFailed},
	StateStartRequested:        {StateStarting, StateFailed},
	StateStarting:              {StateCharging, StateFailed},
	StateCharging:              {StateStopRequested, StateInterrupted, StateCompleted},
	StateStopRequested:         {StateStopping, StateCharging, StateCompleted, StateInterrupted},
	StateStopping:              {StateCompleted, StateInterrupted},
	StateInterrupted:           {StateCharging, StateReconciliationPending, StateCompleted},
	StateReconciliationPending: {StateCompleted, StateFailed},
	StateCompleted:             nil,
	StateFailed:                nil,
}

// AllStates lists the twelve states.
func AllStates() []State {
	return []State{StateCreated, StatePaymentPending, StateAuthorized, StateStartRequested, StateStarting,
		StateCharging, StateStopRequested, StateStopping, StateCompleted, StateFailed, StateInterrupted,
		StateReconciliationPending}
}

// CanTransition reports whether a session may move from one state to another.
func CanTransition(from, to State) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Terminal reports whether no transition leaves s.
func (s State) Terminal() bool { return s == StateCompleted || s == StateFailed }

// Stoppable reports whether a customer may ask to stop a session in s.
func (s State) Stoppable() bool { return s == StateCharging || s == StateStopRequested }
