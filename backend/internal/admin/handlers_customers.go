package admin

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/wallet"
)

var (
	errKeyRequired = httpx.NewError(http.StatusUnprocessableEntity, "idempotency_key_required",
		"Send an Idempotency-Key header (1 to 128 visible characters) so a retry cannot apply the change twice.")
	errKeyConflict = conflict("idempotency_conflict", "This Idempotency-Key was already used for a different change.")
)

// errNotAvailable refuses a debit above the available balance, with the
// wallet's amounts at that moment.
type errNotAvailable struct{ held, available int64 }

func (errNotAvailable) Error() string { return "admin: debit above the available balance" }

// idempotencyKey reads the Idempotency-Key header: 1 to 128 visible ASCII characters.
func idempotencyKey(c fiber.Ctx) (string, error) {
	k := c.Get("Idempotency-Key")
	if k == "" || len(k) > 128 {
		return "", errKeyRequired
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return "", errKeyRequired
		}
	}
	return k, nil
}

// adjustNote is the ledger note of a staff adjustment, as the customer sees
// it in their wallet history. The staff reason stays in the audit trail.
const adjustNote = "Adjustment by Enebula support"

// handleAdjust applies a signed staff correction to a customer's wallet with
// wallet.Adjust (an adjustment entry under the deterministic key
// admin-adjust:<customer>:<Idempotency-Key>), audited in the same
// transaction. A debit takes at most the available balance, never money held
// for a session (409 insufficient_funds with held_rwf and available_rwf);
// there is no override. The wallet row is locked before the key is looked up,
// so a retry (even a concurrent one) returns the original entry and writes
// neither a second entry nor a second audit row; the same key with another
// amount or reason is 409 idempotency_conflict.
func (s *Service) handleAdjust(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Amount *int64 `json:"amount"`
		Reason string `json:"reason"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	reason, err := cleanReason(body.Reason)
	if err != nil {
		return err
	}
	reason = redact(reason)
	key, err := idempotencyKey(c)
	if err != nil {
		return err
	}
	if body.Amount == nil || *body.Amount == 0 {
		return httpx.NewError(http.StatusUnprocessableEntity, "validation_error",
			"amount must be a non-zero whole number of RWF (negative to debit)")
	}
	amount := *body.Amount
	ledgerKey := "admin-adjust:" + id.String() + ":" + key

	var (
		entry    wallet.Entry
		replayed bool
	)
	err = db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		if _, err := lockCustomer(c.Context(), tx, id); err != nil {
			return err
		}
		walletID, err := wallet.WalletFor(c.Context(), tx, id)
		if errors.Is(err, wallet.ErrWalletNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c.Context(), `SELECT 1 FROM wallets WHERE id = $1 FOR UPDATE`, walletID); err != nil {
			return err
		}
		var prevReason *string
		if err := tx.QueryRow(c.Context(), `SELECT a.detail->>'reason' FROM wallet_ledger_entries e
			LEFT JOIN audit_logs a ON a.action = 'wallet.adjust' AND a.target = $2
			     AND a.detail->>'entry_id' = e.id::text
			WHERE e.idempotency_key = $1`, ledgerKey, "user:"+id.String()).Scan(&prevReason); err == nil {
			replayed = true
			if prevReason == nil || *prevReason != reason {
				return errKeyConflict
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		entry, err = s.wallet.Adjust(c.Context(), tx, walletID, amount, ledgerKey,
			wallet.Ref{Note: adjustNote, CreatedBy: &p.UserID})
		switch {
		case errors.Is(err, wallet.ErrInsufficientFunds):
			// Under the wallet lock, so these are the amounts that refused it.
			var total, held int64
			if err := tx.QueryRow(c.Context(), `SELECT w.balance, (SELECT coalesce(sum(h.amount - h.consumed), 0)::bigint
				FROM wallet_holds h WHERE h.wallet_id = w.id AND h.released_at IS NULL) FROM wallets w WHERE w.id = $1`,
				walletID).Scan(&total, &held); err != nil {
				return err
			}
			return errNotAvailable{held: held, available: max(total-held, 0)}
		case errors.Is(err, wallet.ErrIdempotencyConflict):
			return errKeyConflict
		case errors.Is(err, wallet.ErrBalanceOverflow), errors.Is(err, wallet.ErrInvalidAmount):
			return httpx.NewError(http.StatusUnprocessableEntity, "validation_error", "amount is out of range")
		case err != nil:
			return err
		}
		if replayed {
			return nil
		}
		return s.audit(c.Context(), tx, p.UserID, "wallet.adjust", "user:"+id.String(), map[string]any{
			"wallet_id": walletID.String(), "entry_id": entry.ID, "amount": amount,
			"balance_after": entry.BalanceAfter, "reason": reason,
		})
	})
	var short errNotAvailable
	if errors.As(err, &short) {
		return failWith(c, http.StatusConflict, "insufficient_funds", fmt.Sprintf(
			"Only %d RWF is available to take; %d RWF is held for a charging session.", short.available, short.held),
			fiber.Map{"held_rwf": short.held, "available_rwf": short.available})
	}
	if err != nil {
		return err
	}
	status, createdBy := http.StatusCreated, &p.UserID
	if replayed {
		status, createdBy = http.StatusOK, nil
	}
	return httpx.Respond(c, status, fiber.Map{
		"entry": LedgerEntry{ID: entry.ID, Type: entry.Type, AmountRWF: entry.Amount, BalanceAfterRWF: entry.BalanceAfter,
			Note: entry.Note, CreatedBy: createdBy, CreatedAt: entry.CreatedAt},
		"balance_rwf": entry.BalanceAfter,
		"replayed":    replayed,
	})
}

// handleSuspend suspends (or lifts the suspension of) a customer, audited.
// Suspending also revokes every refresh token in the same transaction; the
// customer's access tokens stop working at once because identity rejects a
// suspended user on every request.
func (s *Service) handleSuspend(suspend bool) fiber.Handler {
	action, already := "customer.unsuspend", conflict("not_suspended", "This customer is not suspended.")
	if suspend {
		action, already = "customer.suspend", conflict("already_suspended", "This customer is already suspended.")
	}
	return func(c fiber.Ctx) error {
		p, err := principal(c)
		if err != nil {
			return err
		}
		id, err := pathID(c)
		if err != nil {
			return err
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if err := httpx.BindJSON(c, &body); err != nil {
			return err
		}
		reason, err := cleanReason(body.Reason)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		err = db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
			cur, err := lockCustomer(c.Context(), tx, id)
			if err != nil {
				return err
			}
			if cur == suspend {
				return already
			}
			var at *time.Time
			if suspend {
				at = &now
			}
			if _, err := tx.Exec(c.Context(), `UPDATE users SET suspended = $2, suspended_at = $3 WHERE id = $1`,
				id, suspend, at); err != nil {
				return err
			}
			detail := map[string]any{"reason": redact(reason)}
			if suspend {
				n, err := identity.RevokeAllRefreshTokens(c.Context(), tx, id, now)
				if err != nil {
					return err
				}
				detail["refresh_tokens_revoked"] = n
			}
			return s.audit(c.Context(), tx, p.UserID, action, "user:"+id.String(), detail)
		})
		if err != nil {
			return err
		}
		return httpx.OK(c, fiber.Map{"id": id, "suspended": suspend})
	}
}

// handlePINReset clears a customer's wallet PIN (hash, attempts, lock) so
// they can set a new one, audited.
func (s *Service) handlePINReset(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	reason, err := cleanReason(body.Reason)
	if err != nil {
		return err
	}
	err = db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		if _, err := lockCustomer(c.Context(), tx, id); err != nil {
			return err
		}
		if err := s.wallet.ClearPIN(c.Context(), tx, id); errors.Is(err, wallet.ErrNoProfile) {
			return errNotFound
		} else if err != nil {
			return err
		}
		return s.audit(c.Context(), tx, p.UserID, "customer.pin_reset", "user:"+id.String(),
			map[string]any{"reason": redact(reason)})
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, fiber.Map{"id": id, "pin": fiber.Map{"has_pin": false, "locked": false}})
}
