package sessions

import (
	"errors"
	"net/http"
)

// Error is a refusal a customer or staff member can cause, with its API
// status and code (R85). Messages are safe to show. AttemptsLeft is set only
// on wrong_pin, ChargerEnergyWh (the energy the charger's stored final reading
// gives) only on final_energy_mismatch.
type Error struct {
	Status       int
	Code         string
	Message      string
	AttemptsLeft int

	ChargerEnergyWh *int64
}

func (e *Error) Error() string { return "sessions: " + e.Code }

// Is matches on the code, so a wrong_pin carrying its own attempts count is
// still errors.Is(err, ErrWrongPIN).
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

func newErr(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// The refusals, in the order Authorize checks them, then the others.
var (
	ErrAccountSuspended  = newErr(http.StatusForbidden, "account_suspended", "Your account is suspended. Please contact support.")
	ErrPhoneUnverified   = newErr(http.StatusForbidden, "phone_unverified", "Top up from your phone number to verify it, then start charging.")
	ErrQRInvalid         = newErr(http.StatusNotFound, "qr_invalid", "This QR code is not valid. Please scan the code on the charger.")
	ErrQRMismatch        = newErr(http.StatusConflict, "qr_mismatch", "This QR code belongs to another charger. Please scan the code on the charger you want to use.")
	ErrConnectorUnavail  = newErr(http.StatusConflict, "connector_unavailable", "This connector is not available right now.")
	ErrConnectorBusy     = newErr(http.StatusConflict, "connector_busy", "This connector is in use. Please choose another one.")
	ErrChargerOffline    = newErr(http.StatusConflict, "charger_offline", "This charger is offline right now. Please try again later.")
	ErrInvalidPIN        = newErr(http.StatusBadRequest, "invalid_pin", "Your PIN must be exactly 4 digits.")
	ErrNoPIN             = newErr(http.StatusBadRequest, "no_pin", "You have not set a wallet PIN yet.")
	ErrWrongPIN          = newErr(http.StatusUnauthorized, "wrong_pin", "That PIN is not correct.")
	ErrPINLocked         = newErr(http.StatusLocked, "pin_locked", "Your wallet is locked after 3 wrong PINs. Top up to unlock it.")
	ErrBalanceTooLow     = newErr(http.StatusPaymentRequired, "balance_too_low", "Your balance is too low to charge. Please top up first.")
	ErrConnectorReserved = newErr(http.StatusConflict, "connector_reserved", "This connector is reserved for someone else.")
	ErrTariffUnavailable = newErr(http.StatusConflict, "tariff_unavailable", "Charging is not priced at this connector yet. Please try another one.")

	ErrIdempotencyConflict = newErr(http.StatusConflict, "idempotency_conflict", "This request key was already used for a different request.")
	ErrSessionNotFound     = newErr(http.StatusNotFound, "session_not_found", "We could not find this charging session.")
	ErrNotStoppable        = newErr(http.StatusConflict, "not_stoppable", "This session cannot be stopped right now.")
	ErrForbidden           = newErr(http.StatusForbidden, "forbidden", "You do not have access to this.")
	ErrChargingUnavailable = newErr(http.StatusServiceUnavailable, "charging_unavailable", "Charging is not available right now. Please try again later.")
	ErrInvalidStopReason   = errors.New("sessions: unknown stop reason")
)

func wrongPIN(left int) error {
	e := *ErrWrongPIN
	e.AttemptsLeft = left
	return &e
}
