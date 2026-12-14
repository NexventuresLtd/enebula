package intouchpay

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/enebula/charge/internal/payments"
)

// IntouchPay response codes (spec "HTTP Interface to IntouchPay Payments
// Gateway"; legacy/app/services/intouchpay.py).
const (
	codePending      = "1000"
	codeNotFound     = "3100" // transaction does not exist
	codePaid         = "01"
	codeDepositPaid  = "2001"
	timestampLayout  = "20060102150405" // yyyymmddhhmmss
	referenceSep     = "|"
	maxReferenceSize = 64
)

// failures are the documented failure codes: our failure code and legacy's
// message. Any code that is not success, pending or listed here is unknown.
var failures = map[string]struct{ code, message string }{
	"1002": {"payer_not_found", "This number is not registered for mobile money."},
	"1005": {"insufficient_funds", "Insufficient funds."},
	"1100": {"unsupported_network", "Number not supported on this mobile money network."},
	"1200": {"invalid_phone", "Invalid number."},
	"2200": {"amount_too_low", "Amount below the allowed minimum."},
	"2300": {"amount_too_high", "Amount above the allowed maximum."},
	"2400": {"duplicate_transaction", "Duplicate transaction."},
	"0005": {"provider_auth_failed", "Invalid merchant password (check IntouchPay credentials)."},
	"0008": {"provider_auth_failed", "Failed to authenticate with IntouchPay."},
	"3100": {"transaction_not_found", "Transaction does not exist."},
}

// transactionFailures are failure codes about the payment itself (the payer
// or the amount), as opposed to our request (auth, duplicate id, lookup).
var transactionFailures = map[string]bool{"1002": true, "1005": true, "1100": true, "1200": true, "2200": true, "2300": true}

// ClassifyCode maps a response code like legacy classify_code: 01 and 2001
// are successful, 1000 pending, the documented failure codes failed.
// Deliberate change: an empty or unknown code is pending (legacy: failed), so
// it is never successful by accident and never a refusal hiding a payment.
func ClassifyCode(code string) payments.Status {
	code = strings.TrimSpace(code)
	switch {
	case code == codePaid || code == codeDepositPaid:
		return payments.StatusSuccessful
	case code == codePending:
		return payments.StatusPending
	}
	if _, ok := failures[code]; ok {
		return payments.StatusFailed
	}
	return payments.StatusPending
}

// failureCode is our stored failure code for an IntouchPay code.
func failureCode(code string) string {
	if f, ok := failures[strings.TrimSpace(code)]; ok {
		return f.code
	}
	return "intouchpay_error"
}

// MessageForCode is legacy message_for_code: a friendly message for a
// failure code, else fallback.
func MessageForCode(code, fallback string) string {
	if f, ok := failures[strings.TrimSpace(code)]; ok {
		return f.message
	}
	return fallback
}

// PackReference stores our request transaction id and the gateway's
// transaction id in one provider reference ("<request>|<gateway>").
func PackReference(requestTxnID, gatewayTxnID string) string {
	return requestTxnID + referenceSep + gatewayTxnID
}

// UnpackReference splits PackReference's result; a reference without the
// separator is a request id with no gateway id.
func UnpackReference(ref string) (requestTxnID, gatewayTxnID string) {
	requestTxnID, gatewayTxnID, _ = strings.Cut(ref, referenceSep)
	return requestTxnID, gatewayTxnID
}

// Timestamp is t in the gateway's format, UTC, yyyymmddhhmmss.
func Timestamp(t time.Time) string { return t.UTC().Format(timestampLayout) }

// Password is the per-request auth hash:
// hex(sha256(username + accountno + partnerpassword + timestamp)).
func Password(username, accountNo, partnerPassword, timestamp string) string {
	sum := sha256.Sum256([]byte(username + accountNo + partnerPassword + timestamp))
	return hex.EncodeToString(sum[:])
}
