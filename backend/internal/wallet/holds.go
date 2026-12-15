package wallet

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const holdColumns = `id, wallet_id, session_id, amount, consumed`

func scanHold(row pgx.Row) (Hold, string, error) {
	var (
		h   Hold
		key string
	)
	err := row.Scan(&h.ID, &h.WalletID, &h.SessionID, &h.Amount, &h.Consumed, &key)
	return h, key, err
}

// PlaceHold reserves amount (> 0, at most what is available) of the wallet for
// sessionID, which must belong to the wallet's owner. The schema allows one
// hold per session and keys are unique, so the hold is idempotent on its key:
// the same key, wallet, session and amount return the original hold (even if
// it has since been released or consumed); any other use of the key, or a
// second key for the same session, is ErrIdempotencyConflict.
func (s *Service) PlaceHold(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, amount int64, sessionID uuid.UUID, key string) (Hold, error) {
	if err := checkKey(key); err != nil {
		return Hold{}, err
	}
	if amount <= 0 {
		return Hold{}, ErrInvalidAmount
	}
	b, err := lockWallet(ctx, tx, walletID)
	if err != nil {
		return Hold{}, err
	}
	same := func(h Hold, k string) bool {
		return k == key && h.WalletID == walletID && h.SessionID == sessionID && h.Amount == amount
	}
	if h, k, found, err := holdByKeyOrSession(ctx, tx, key, sessionID); err != nil {
		return Hold{}, err
	} else if found {
		if same(h, k) {
			return h, nil
		}
		return Hold{}, ErrIdempotencyConflict
	}

	var owned bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM charging_sessions cs JOIN wallets w ON w.user_id = cs.user_id
		                WHERE cs.id = $1 AND w.id = $2)`, sessionID, walletID).Scan(&owned); err != nil {
		return Hold{}, fmt.Errorf("wallet: checking session: %w", err)
	}
	if !owned {
		return Hold{}, ErrSessionMismatch
	}
	if amount > b.Available {
		return Hold{}, ErrInsufficientFunds
	}

	h, _, err := scanHold(tx.QueryRow(ctx, `
		INSERT INTO wallet_holds (wallet_id, session_id, amount, idempotency_key)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING
		RETURNING `+holdColumns+`, idempotency_key`, walletID, sessionID, amount, key))
	if errors.Is(err, pgx.ErrNoRows) {
		// A concurrent hold (for another wallet: this one is locked) took the
		// key or the session first.
		h, k, found, err := holdByKeyOrSession(ctx, tx, key, sessionID)
		if err != nil {
			return Hold{}, err
		}
		if found && same(h, k) {
			return h, nil
		}
		return Hold{}, ErrIdempotencyConflict
	}
	if err != nil {
		return Hold{}, fmt.Errorf("wallet: placing hold: %w", err)
	}
	return h, nil
}

// holdByKeyOrSession finds a hold with this key or for this session,
// preferring the one with the key.
func holdByKeyOrSession(ctx context.Context, tx pgx.Tx, key string, sessionID uuid.UUID) (Hold, string, bool, error) {
	h, k, err := scanHold(tx.QueryRow(ctx, `SELECT `+holdColumns+`, idempotency_key FROM wallet_holds
		WHERE idempotency_key = $1 OR session_id = $2
		ORDER BY (idempotency_key = $1) DESC LIMIT 1`, key, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Hold{}, "", false, nil
	}
	if err != nil {
		return Hold{}, "", false, fmt.Errorf("wallet: looking up hold: %w", err)
	}
	return h, k, true, nil
}

// lockHold locks the hold's wallet and then the hold, in that order, and
// returns the hold and whether it is released.
func lockHold(ctx context.Context, tx pgx.Tx, holdID uuid.UUID) (Hold, Balance, bool, error) {
	// wallet_id never changes (0003_wallet_guards), so it can be read unlocked.
	var walletID uuid.UUID
	err := tx.QueryRow(ctx, `SELECT wallet_id FROM wallet_holds WHERE id = $1`, holdID).Scan(&walletID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Hold{}, Balance{}, false, ErrHoldNotFound
	}
	if err != nil {
		return Hold{}, Balance{}, false, fmt.Errorf("wallet: reading hold: %w", err)
	}
	b, err := lockWallet(ctx, tx, walletID)
	if err != nil {
		return Hold{}, Balance{}, false, err
	}
	var (
		h        Hold
		released bool
	)
	err = tx.QueryRow(ctx, `SELECT `+holdColumns+`, released_at IS NOT NULL FROM wallet_holds WHERE id = $1 FOR UPDATE`,
		holdID).Scan(&h.ID, &h.WalletID, &h.SessionID, &h.Amount, &h.Consumed, &released)
	if err != nil {
		return Hold{}, Balance{}, false, fmt.Errorf("wallet: locking hold: %w", err)
	}
	return h, b, released, nil
}

// DeductAgainstHold charges up to amount (> 0) from the hold's wallet and
// consumes it from the hold. It takes min(amount, hold remaining, balance):
// never more than the hold has left, and never below zero even when a
// reversed top-up cut into the held money. It returns the amount taken; when
// nothing can be taken it is 0 with no entry. The charge entry names the
// hold's session.
//
// Idempotency: the cap is not known again on a replay, so an entry already
// written under key is the original when it is a charge on the same wallet and
// session that took no more than amount; anything else is
// ErrIdempotencyConflict. A replay consumes nothing.
func (s *Service) DeductAgainstHold(ctx context.Context, tx pgx.Tx, holdID uuid.UUID, amount int64, key string) (int64, Entry, error) {
	if err := checkKey(key); err != nil {
		return 0, Entry{}, err
	}
	if amount <= 0 {
		return 0, Entry{}, ErrInvalidAmount
	}
	h, b, released, err := lockHold(ctx, tx, holdID)
	if err != nil {
		return 0, Entry{}, err
	}
	isOriginal := func(e Entry) bool {
		return e.WalletID == h.WalletID && e.Type == TypeCharge && e.SessionID != nil && *e.SessionID == h.SessionID &&
			e.ReversesEntryID == nil && e.Amount < 0 && -e.Amount <= amount
	}
	if e, found, err := entryByKey(ctx, tx, key); err != nil {
		return 0, Entry{}, err
	} else if found {
		if isOriginal(e) {
			return -e.Amount, e, nil
		}
		return 0, Entry{}, ErrIdempotencyConflict
	}
	if released {
		return 0, Entry{}, ErrHoldReleased
	}

	take := min(amount, h.Amount-h.Consumed, b.Total)
	if take <= 0 {
		return 0, Entry{}, nil
	}
	sessionID := h.SessionID
	e, err := s.write(ctx, tx, b.Total, posting{
		walletID: h.WalletID, typ: TypeCharge, amount: -take, key: key,
		ref: Ref{SessionID: &sessionID},
	})
	if err != nil {
		return 0, Entry{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE wallet_holds SET consumed = consumed + $2 WHERE id = $1`, h.ID, take); err != nil {
		return 0, Entry{}, fmt.Errorf("wallet: consuming hold: %w", err)
	}
	return take, e, nil
}

// ReleaseHold ends the hold: what it did not consume is available again. A
// second release is a no-op.
func (s *Service) ReleaseHold(ctx context.Context, tx pgx.Tx, holdID uuid.UUID) error {
	h, _, released, err := lockHold(ctx, tx, holdID)
	if err != nil {
		return err
	}
	if released {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE wallet_holds SET released_at = $2 WHERE id = $1 AND released_at IS NULL`,
		h.ID, s.clock.Now()); err != nil {
		return fmt.Errorf("wallet: releasing hold: %w", err)
	}
	return nil
}
