package payments

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

// Status is a payment's state. Only successful means paid.
type Status string

// Statuses (payments.status).
const (
	StatusPending    Status = "pending"
	StatusSuccessful Status = "successful"
	StatusFailed     Status = "failed"
	StatusCancelled  Status = "cancelled"
	StatusExpired    Status = "expired"
	StatusReversed   Status = "reversed"
	StatusRefunded   Status = "refunded"
)

func (s Status) valid() bool {
	switch s {
	case StatusPending, StatusSuccessful, StatusFailed, StatusCancelled, StatusExpired, StatusReversed, StatusRefunded:
		return true
	}
	return false
}

// unsuccessful: final states without money (a late approval may still turn
// them successful within LateApprovalWindow).
func (s Status) unsuccessful() bool {
	return s == StatusFailed || s == StatusCancelled || s == StatusExpired
}

// Channel is how the customer pays.
type Channel string

// Channels (payments.channel).
const (
	ChannelMTNMoMo     Channel = "mtn_momo"
	ChannelAirtelMoney Channel = "airtel_money"
)

func (c Channel) valid() bool { return c == ChannelMTNMoMo || c == ChannelAirtelMoney }

// Payment is one top-up. Phone is personal data: never log it, show it masked.
type Payment struct {
	ID, UserID    uuid.UUID
	Reference     string
	Provider      string
	ProviderRef   string
	AmountRWF     int64
	CreditedRWF   int64 // what the wallet was credited (0 until successful)
	Channel       Channel
	Status        Status
	FailureCode   string
	Phone         string `json:"-"` // E.164, personal data: never serialised as is
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LastCheckedAt *time.Time
}

// CollectRequest asks a provider to collect AmountRWF from Phone (E.164; the
// provider writes it its own way). Reference is ours; IdempotencyKey is sent
// as the provider's idempotency key (the reference itself for NexPay).
// Resubmission marks the reconciler re-sending a request whose first
// submission may have reached the provider: a provider without idempotent
// replay (IntouchPay) must find out before sending it again.
type CollectRequest struct {
	Reference, IdempotencyKey string
	AmountRWF                 int64
	Phone, Description        string
	Resubmission              bool
	Attempt                   int // payment_attempts number of this call (1 = first submission)
}

// Resubmitter is an optional Provider capability. Resubmittable false: an
// ambiguous submission without a provider reference is never re-sent by the
// reconciler; it expires unconfirmed after UnansweredExpiry (a confirmed late
// webhook can still credit it).
type Resubmitter interface {
	Resubmittable() bool
}

// SubmissionLimiter is an optional Provider capability: at most
// MaxSubmissions payment_attempts per payment. Past it the reconciler neither
// calls Collect nor records another attempt; the payment expires unconfirmed.
type SubmissionLimiter interface {
	MaxSubmissions() int
}

// CollectResult is the provider's answer: its transaction id and status
// (usually pending; already final when refused at submission).
type CollectResult struct {
	ProviderRef string
	Status      Status
	AmountRWF   int64
	FailureCode string
}

// StatusResult is a re-read of a provider transaction.
type StatusResult struct {
	Status      Status
	AmountRWF   int64
	FailureCode string
}

// WebhookEvent is a verified provider event. Ignore marks an authentic event
// that is not about a collection (a ping, a payout): acknowledged, not applied.
// NeedsConfirmation marks a delivery that is authenticated but not signed
// (IntouchPay's callback): its status is applied only after the provider's
// own Status read reports the same status, and never otherwise.
type WebhookEvent struct {
	EventID, EventType     string
	Reference, ProviderRef string
	Status                 Status
	AmountRWF              int64
	FailureCode            string
	Ignore                 bool
	NeedsConfirmation      bool
}

// PollIntervaler is an optional Provider capability: how often GET
// /payments/:id may re-read a pending payment (default PollEvery).
type PollIntervaler interface {
	PollInterval() time.Duration
}

// Provider collects money. Errors should be *ProviderError; any other error
// is treated as ambiguous (the payment may exist).
type Provider interface {
	Name() string
	Collect(ctx context.Context, r CollectRequest) (CollectResult, error)
	Status(ctx context.Context, providerRef, reference string) (StatusResult, error)
}

// WebhookProvider is a Provider that pushes events. ParseWebhook verifies the
// delivery (ErrWebhookUnauthorized) before parsing it (ErrWebhookMalformed).
type WebhookProvider interface {
	Provider
	ParseWebhook(ctx context.Context, h http.Header, q url.Values, raw []byte) (WebhookEvent, error)
}
