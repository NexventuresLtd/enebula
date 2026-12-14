package ocpp

import "errors"

// Command outcomes. A command error wraps exactly one of them (errors.Is).
var (
	// ErrRejected: the charger answered, but not Accepted (Rejected,
	// NotSupported, Scheduled, ... or a CALLERROR). The wrapped message
	// carries the status.
	ErrRejected = errors.New("ocpp: charger rejected the command")

	// ErrTimeout: no answer within Cfg.OCPPCommandTimeout (or the caller's
	// context ended first). The outcome is UNKNOWN: the charger may still
	// carry the command out (it may have received it and the answer was lost).
	ErrTimeout = errors.New("ocpp: charger did not answer in time")

	// ErrOffline: the charger is not connected, or the connection dropped
	// before it answered.
	ErrOffline = errors.New("ocpp: charger is not connected")
)
