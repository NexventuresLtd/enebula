package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
)

// Webhook outcomes (payment_webhooks.outcome).
const (
	webhookApplied     = "applied"
	webhookNoChange    = "no_change"
	webhookUnknownRef  = "unknown_reference"
	webhookRefMismatch = "provider_ref_mismatch"
	webhookUnconfirmed = "unconfirmed" // not recorded: the claim was not confirmed
)

// webhookResult is what HandleWebhook did, for the handler's log line.
type webhookResult struct {
	Duplicate bool
	EventID   string
	Reference string
	PaymentID uuid.UUID
	Status    Status
	Outcome   string
}

// HandleWebhook verifies and applies one delivery from provider (by name).
// The event id is claimed in payment_webhooks and the status applied in the
// same transaction: a duplicate id is acknowledged (duplicate true) without
// applying anything, and a failed apply rolls the claim back so the
// provider's redelivery is processed. An unknown reference is acknowledged
// and recorded with no effect. An event that NeedsConfirmation is first
// confirmed with the provider's Status read, outside any transaction;
// unconfirmed, it is acknowledged with no effect and not claimed (the
// reconciler or a redelivery settles it later).
// Errors: ErrNotFound (no such provider),
// ErrWebhookUnauthorized, ErrWebhookMalformed, or an internal error (the
// provider should retry).
func (s *Service) HandleWebhook(ctx context.Context, provider string, h http.Header, q url.Values, raw []byte) (bool, error) {
	r, err := s.handleWebhook(ctx, provider, h, q, raw)
	return r.Duplicate, err
}

func (s *Service) handleWebhook(ctx context.Context, provider string, h http.Header, q url.Values, raw []byte) (webhookResult, error) {
	wp, ok := s.byName[provider].(WebhookProvider)
	if !ok {
		return webhookResult{}, ErrNotFound
	}
	ev, err := wp.ParseWebhook(ctx, h, q, raw)
	if err != nil {
		return webhookResult{}, err
	}
	res := webhookResult{EventID: ev.EventID, Reference: ev.Reference, Status: ev.Status}
	if ev.Ignore {
		res.Outcome = "ignored"
		return res, nil
	}
	if ev.NeedsConfirmation {
		confirmed, err := s.confirmByPolling(ctx, wp, &ev)
		if err != nil {
			return webhookResult{EventID: ev.EventID, Reference: ev.Reference}, err
		}
		if !confirmed {
			res.Outcome = webhookUnconfirmed
			return res, nil
		}
	}
	// The stored payload is reduced to what we act on: never the raw body
	// (it may carry the payer's phone).
	payload, err := json.Marshal(map[string]any{
		"type": ev.EventType, "provider_ref": ev.ProviderRef, "status": ev.Status,
		"amount": ev.AmountRWF, "failure_code": ev.FailureCode,
	})
	if err != nil {
		return webhookResult{}, err
	}
	var (
		applied Payment
		changed bool
	)
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		applied, changed = Payment{}, false
		var claimID int64
		err := tx.QueryRow(ctx, `INSERT INTO payment_webhooks (provider, event_id, event_type, reference, payload, received_at)
			VALUES ($1, $2, $3, $4, $5::jsonb, $6) ON CONFLICT (event_id) DO NOTHING RETURNING id`,
			provider, ev.EventID, ev.EventType, ev.Reference, string(payload), s.clock.Now()).Scan(&claimID)
		if errors.Is(err, pgx.ErrNoRows) {
			res.Duplicate = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("payments: claiming webhook: %w", err)
		}
		p, ch, err := s.applyTx(ctx, tx, ev.Reference, ev.Status, ApplyEvidence{
			Source: SourceWebhook, Provider: provider, ProviderRef: ev.ProviderRef,
			AmountRWF: ev.AmountRWF, FailureCode: ev.FailureCode,
		})
		var paymentID *uuid.UUID
		switch {
		case errors.Is(err, ErrNotFound):
			res.Outcome = webhookUnknownRef
		case errors.Is(err, errProviderRefMismatch):
			res.Outcome, paymentID, res.PaymentID = webhookRefMismatch, &p.ID, p.ID
			if err := s.refMismatch(ctx, tx, p, ApplyEvidence{Source: SourceWebhook}); err != nil {
				return err
			}
		case err != nil:
			return err // rolls the claim back: the redelivery will be processed
		default:
			res.Outcome, paymentID, res.PaymentID, res.Status = webhookNoChange, &p.ID, p.ID, p.Status
			if ch {
				res.Outcome = webhookApplied
				applied, changed = p, true
			}
		}
		_, err = tx.Exec(ctx, `UPDATE payment_webhooks SET payment_id = $2, outcome = $3, processed_at = $4 WHERE id = $1`,
			claimID, paymentID, res.Outcome, s.clock.Now())
		return err
	})
	if err != nil {
		return webhookResult{EventID: ev.EventID}, err
	}
	if changed {
		s.statusChanged(applied)
	}
	return res, nil
}
