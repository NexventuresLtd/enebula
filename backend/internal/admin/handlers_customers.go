package admin

import (
	"errors"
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
	errKeyRequired = httpx.NewError(http.StatusBadRequest, "idempotency_key_required",
		"Send an Idempotency-Key header (1 to 128 visible characters) so a retry cannot apply the change twice.")
	errInsufficientFunds = conflict("insufficient_funds", "The wallet does not hold enough to take that amount.")
	errKeyConflict       = conflict("idempotency_conflict", "This Idempotency-Key was already used for a different change.")
)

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

// handleAdjust applies a signed staff correction to a customer's wallet with
// wallet.Adjust, audited in the same transaction. The wallet row is locked
// before the key is looked up, so a retry (even a concurrent one) returns the
// original entry and writes neither a second entry nor a second audit row.
func (s *Service) handleAdjust(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	key, err := idempotencyKey(c)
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
	if body.Amount == nil || *body.Amount == 0 {
		return invalid("amount must be a non-zero whole number of RWF (negative to debit)")
	}
	reason, err := cleanReason(body.Reason)
	if err != nil {
		return err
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
		if err := tx.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM wallet_ledger_entries WHERE idempotency_key = $1)`,
			ledgerKey).Scan(&replayed); err != nil {
			return err
		}
		entry, err = s.wallet.Adjust(c.Context(), tx, walletID, amount, ledgerKey,
			wallet.Ref{Note: "Adjustment: " + redact(reason), CreatedBy: &p.UserID})
		switch {
		case errors.Is(err, wallet.ErrInsufficientFunds):
			return errInsufficientFunds
		case errors.Is(err, wallet.ErrIdempotencyConflict):
			return errKeyConflict
		case errors.Is(err, wallet.ErrBalanceOverflow), errors.Is(err, wallet.ErrInvalidAmount):
			return invalid("amount is out of range")
		case err != nil:
			return err
		}
		if replayed {
			return nil
		}
		return s.audit(c.Context(), tx, p.UserID, "wallet.adjust", "user:"+id.String(), map[string]any{
			"wallet_id": walletID.String(), "entry_id": entry.ID, "amount": amount,
			"balance_after": entry.BalanceAfter, "reason": redact(reason),
		})
	})
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	return httpx.Respond(c, status, fiber.Map{
		"entry": LedgerEntry{ID: entry.ID, Type: entry.Type, AmountRWF: entry.Amount, BalanceAfterRWF: entry.BalanceAfter,
			Note: entry.Note, CreatedBy: &p.UserID, CreatedAt: entry.CreatedAt},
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
