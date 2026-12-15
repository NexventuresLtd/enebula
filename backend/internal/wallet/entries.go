package wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// entryColumns is the select list scanEntry reads.
const entryColumns = `id, wallet_id, type, amount, balance_after, idempotency_key, note,
	payment_id, session_id, reverses_entry_id, created_at`

func scanEntry(row pgx.Row) (Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.WalletID, &e.Type, &e.Amount, &e.BalanceAfter, &e.Key, &e.Note,
		&e.PaymentID, &e.SessionID, &e.ReversesEntryID, &e.CreatedAt)
	return e, err
}

// limitKind says what a debit may not exceed.
type limitKind int

const (
	limitTotal     limitKind = iota // the balance (never below zero)
	limitAvailable                  // the balance minus open holds
)

// posting is one entry to write.
type posting struct {
	walletID uuid.UUID
	typ      string
	amount   int64 // signed
	key      string
	ref      Ref
	reverses *int64
	limit    limitKind // for debits
}

// matches reports whether an entry found under p's key is p itself.
func (p posting) matches(e Entry) bool {
	return e.WalletID == p.walletID && e.Type == p.typ && e.Amount == p.amount &&
		equalPtr(e.ReversesEntryID, p.reverses)
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func checkKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrMissingKey
	}
	return nil
}

// Deposit credits amount (> 0), e.g. a successful top-up.
func (s *Service) Deposit(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, amount int64, key string, ref Ref) (Entry, error) {
	if amount <= 0 {
		return Entry{}, ErrInvalidAmount
	}
	return s.post(ctx, tx, posting{walletID: walletID, typ: TypeDeposit, amount: amount, key: key, ref: ref})
}

// Deduct debits amount (> 0) as a charge. It may only spend what is
// available: money held for a session is spent through DeductAgainstHold.
func (s *Service) Deduct(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, amount int64, key string, ref Ref) (Entry, error) {
	if amount <= 0 {
		return Entry{}, ErrInvalidAmount
	}
	return s.post(ctx, tx, posting{walletID: walletID, typ: TypeCharge, amount: -amount, key: key, ref: ref, limit: limitAvailable})
}

// Refund credits amount (> 0) back to the wallet, e.g. after an overcharge.
// The schema requires refund entries to be positive, so a refund is never a
// debit (money leaving Enebula is out of scope for this stretch).
func (s *Service) Refund(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, amount int64, key string, ref Ref) (Entry, error) {
	if amount <= 0 {
		return Entry{}, ErrInvalidAmount
	}
	return s.post(ctx, tx, posting{walletID: walletID, typ: TypeRefund, amount: amount, key: key, ref: ref})
}

// Adjust applies a signed staff correction (non-zero). A negative adjustment
// may only take what is available: never money held for a session.
func (s *Service) Adjust(ctx context.Context, tx pgx.Tx, walletID uuid.UUID, signed int64, key string, ref Ref) (Entry, error) {
	if signed == 0 || signed == math.MinInt64 {
		return Entry{}, ErrInvalidAmount
	}
	return s.post(ctx, tx, posting{walletID: walletID, typ: TypeAdjustment, amount: signed, key: key, ref: ref, limit: limitAvailable})
}

// Reverse writes the mirror of entry entryID (amount negated, tied to it by
// reverses_entry_id, carrying its payment and session). An entry is reversed
// at most once (ErrAlreadyReversed), a reversal is never reversed
// (ErrCannotReverseReversal), and reversing a credit that has been spent is
// ErrInsufficientFunds.
func (s *Service) Reverse(ctx context.Context, tx pgx.Tx, entryID int64, key string) (Entry, error) {
	if err := checkKey(key); err != nil {
		return Entry{}, err
	}
	// Entries are immutable, so reading the target before locking is safe.
	target, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryColumns+` FROM wallet_ledger_entries WHERE id = $1`, entryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, ErrEntryNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("wallet: reading entry: %w", err)
	}
	if target.Type == TypeReversal {
		return Entry{}, ErrCannotReverseReversal
	}
	if target.Amount == math.MinInt64 { // cannot be negated; the balance CHECK makes it impossible anyway
		return Entry{}, ErrInvalidAmount
	}
	p := posting{
		walletID: target.WalletID, typ: TypeReversal, amount: -target.Amount, key: key,
		ref:      Ref{PaymentID: target.PaymentID, SessionID: target.SessionID, Note: fmt.Sprintf("Reversal of entry %d", target.ID)},
		reverses: &target.ID, limit: limitTotal,
	}
	return s.postChecked(ctx, tx, p, func() error {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM wallet_ledger_entries WHERE reverses_entry_id = $1)`, target.ID).Scan(&exists); err != nil {
			return fmt.Errorf("wallet: checking reversal: %w", err)
		}
		if exists {
			return ErrAlreadyReversed
		}
		return nil
	})
}

// post locks the wallet, honours the idempotency key, checks the funds and
// writes the entry.
func (s *Service) post(ctx context.Context, tx pgx.Tx, p posting) (Entry, error) {
	return s.postChecked(ctx, tx, p, nil)
}

// postChecked is post with an extra check run under the wallet lock, after
// the idempotency lookup.
func (s *Service) postChecked(ctx context.Context, tx pgx.Tx, p posting, check func() error) (Entry, error) {
	if err := checkKey(p.key); err != nil {
		return Entry{}, err
	}
	b, err := lockWallet(ctx, tx, p.walletID)
	if err != nil {
		return Entry{}, err
	}
	// A replay returns the original even when the funds would no longer
	// cover it, so the key is looked up before anything else.
	if e, found, err := entryByKey(ctx, tx, p.key); err != nil {
		return Entry{}, err
	} else if found {
		if p.matches(e) {
			return e, nil
		}
		return Entry{}, ErrIdempotencyConflict
	}
	if check != nil {
		if err := check(); err != nil {
			return Entry{}, err
		}
	}
	if p.amount < 0 {
		limit := b.Total
		if p.limit == limitAvailable {
			limit = b.Available
		}
		if -p.amount > limit {
			return Entry{}, ErrInsufficientFunds
		}
	}
	return s.write(ctx, tx, b.Total, p)
}

// write inserts the entry with balance_after = balance + amount and moves the
// wallet balance to it. The wallet must be locked. A concurrent insert of the
// same key (necessarily for another wallet, as this one is locked) leaves the
// other entry in place and is answered by comparing against it. The entry is
// dated by the service's clock, like the payment or session change it commits
// with: finance reports movements by this date.
func (s *Service) write(ctx context.Context, tx pgx.Tx, balance int64, p posting) (Entry, error) {
	if p.amount > 0 && balance > math.MaxInt64-p.amount {
		return Entry{}, ErrBalanceOverflow
	}
	after := balance + p.amount
	if after < 0 { // callers check first; this keeps the invariant local
		return Entry{}, ErrInsufficientFunds
	}
	e, err := scanEntry(tx.QueryRow(ctx, `
		INSERT INTO wallet_ledger_entries
		       (wallet_id, type, amount, balance_after, idempotency_key, payment_id, session_id,
		        reverses_entry_id, note, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING `+entryColumns,
		p.walletID, p.typ, p.amount, after, p.key, p.ref.PaymentID, p.ref.SessionID, p.reverses, p.ref.Note, p.ref.CreatedBy,
		s.clock.Now()))
	if errors.Is(err, pgx.ErrNoRows) {
		other, found, err := entryByKey(ctx, tx, p.key)
		if err != nil {
			return Entry{}, err
		}
		if found && p.matches(other) {
			return other, nil
		}
		return Entry{}, ErrIdempotencyConflict
	}
	if err != nil {
		return Entry{}, fmt.Errorf("wallet: writing entry: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE wallets SET balance = $2 WHERE id = $1`, p.walletID, after); err != nil {
		return Entry{}, fmt.Errorf("wallet: updating balance: %w", err)
	}
	return e, nil
}

// entryByKey finds the entry written under key, in any wallet.
func entryByKey(ctx context.Context, tx pgx.Tx, key string) (Entry, bool, error) {
	e, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryColumns+` FROM wallet_ledger_entries WHERE idempotency_key = $1`, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, fmt.Errorf("wallet: looking up idempotency key: %w", err)
	}
	return e, true, nil
}
