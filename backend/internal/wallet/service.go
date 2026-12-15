// Package wallet keeps the customers' prepaid RWF: an append-only ledger whose
// entries always sum to the wallet balance, holds that reserve part of a
// wallet for one charging session, and the 4-digit wallet PIN.
//
// Rules every money function follows:
//
//   - It runs in the caller's pgx.Tx, so a ledger entry commits or rolls back
//     together with whatever caused it (a payment, a session tick).
//   - It locks the wallet row (SELECT … FOR UPDATE) before reading or writing
//     anything else of that wallet, holds included. One lock order for every
//     function means concurrent calls on a wallet queue instead of deadlocking.
//     (Lock order across tables: wallet, then its holds, then the customer
//     profile; nothing locks a profile and then a wallet.)
//   - It takes an idempotency key. The same key with the same wallet, type and
//     amount returns the original entry and writes nothing; the same key used
//     for anything else is ErrIdempotencyConflict. Keys are global.
//   - The balance never goes negative (also a database CHECK), and it changes
//     only together with a ledger entry carrying the new balance.
package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
)

// Currency is the only currency a wallet holds.
const Currency = "RWF"

// DefaultBcryptCost is the PIN hash cost unless Options.BcryptCost says otherwise.
const DefaultBcryptCost = 12

// Entry types (wallet_ledger_entries.type).
const (
	TypeDeposit    = "deposit"
	TypeCharge     = "charge"
	TypeRefund     = "refund"
	TypeReversal   = "reversal"
	TypeAdjustment = "adjustment"
)

// Errors. Handlers translate the ones a customer can cause; the rest are
// programming or data errors for the calling module.
var (
	ErrInvalidAmount         = errors.New("wallet: amount must be a positive whole number of RWF")
	ErrMissingKey            = errors.New("wallet: an idempotency key is required")
	ErrInsufficientFunds     = errors.New("wallet: insufficient funds")
	ErrBalanceOverflow       = errors.New("wallet: balance would overflow")
	ErrIdempotencyConflict   = errors.New("wallet: idempotency key already used for a different operation")
	ErrWalletNotFound        = errors.New("wallet: wallet not found")
	ErrEntryNotFound         = errors.New("wallet: ledger entry not found")
	ErrAlreadyReversed       = errors.New("wallet: entry already reversed")
	ErrCannotReverseReversal = errors.New("wallet: a reversal cannot be reversed")
	ErrHoldNotFound          = errors.New("wallet: hold not found")
	ErrHoldReleased          = errors.New("wallet: hold already released")
	ErrSessionMismatch       = errors.New("wallet: session not found for the wallet's owner")
	ErrLedgerMismatch        = errors.New("wallet: ledger does not match balance")
)

// Ref links an entry to what caused it. All fields are optional.
type Ref struct {
	PaymentID, SessionID *uuid.UUID
	Note                 string
	CreatedBy            *uuid.UUID // the staff member behind an adjustment
}

// Entry is one ledger row. Amount is signed: credits > 0, debits < 0.
type Entry struct {
	ID              int64
	WalletID        uuid.UUID
	Type            string
	Amount          int64
	BalanceAfter    int64
	Key             string `json:"-"` // internal: never sent to clients
	Note            string
	PaymentID       *uuid.UUID
	SessionID       *uuid.UUID
	ReversesEntryID *int64
	CreatedAt       time.Time
}

// Hold reserves part of a wallet for a session; remaining = Amount − Consumed.
type Hold struct {
	ID, WalletID, SessionID uuid.UUID
	Amount, Consumed        int64
}

// Balance is a wallet's money. Held is what open holds still reserve;
// Available = Total − Held, never shown below 0 (reversing a refunded top-up
// may have cut into held money, see Reverse).
type Balance struct{ Total, Held, Available int64 }

// Options are NewService's collaborators.
type Options struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock // defaults to clock.Real

	// BcryptCost is the PIN hash cost. Zero means DefaultBcryptCost (12);
	// tests lower it for speed.
	BcryptCost int
}

// Service implements the wallet.
type Service struct {
	pool  *pgxpool.Pool
	clock clock.Clock
	cost  int
}

// NewService checks its options and builds the service.
func NewService(o Options) (*Service, error) {
	switch {
	case o.Pool == nil:
		return nil, errors.New("wallet: a database pool is required")
	case o.BcryptCost != 0 && (o.BcryptCost < bcrypt.MinCost || o.BcryptCost > bcrypt.MaxCost):
		return nil, fmt.Errorf("wallet: BcryptCost must be between %d and %d", bcrypt.MinCost, bcrypt.MaxCost)
	}
	cost := o.BcryptCost
	if cost == 0 {
		cost = DefaultBcryptCost
	}
	clk := o.Clock
	if clk == nil {
		clk = clock.Real
	}
	return &Service{pool: o.Pool, clock: clk, cost: cost}, nil
}

// WalletFor returns userID's wallet. Identity creates it on the first OTP
// sign-in.
func WalletFor(ctx context.Context, q db.Querier, userID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM wallets WHERE user_id = $1`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrWalletNotFound
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("wallet: finding wallet: %w", err)
	}
	return id, nil
}

// Balance returns the wallet's balance, read in one statement so total and
// held are consistent with each other.
func (s *Service) Balance(ctx context.Context, walletID uuid.UUID) (Balance, error) {
	var b Balance
	err := s.pool.QueryRow(ctx, `
		SELECT w.balance,
		       (SELECT coalesce(sum(h.amount - h.consumed), 0)::bigint
		          FROM wallet_holds h WHERE h.wallet_id = w.id AND h.released_at IS NULL)
		  FROM wallets w WHERE w.id = $1`, walletID).Scan(&b.Total, &b.Held)
	if errors.Is(err, pgx.ErrNoRows) {
		return Balance{}, ErrWalletNotFound
	}
	if err != nil {
		return Balance{}, fmt.Errorf("wallet: reading balance: %w", err)
	}
	b.Available = max(b.Total-b.Held, 0)
	return b, nil
}

// lockWallet locks the wallet row and returns its balance. It is the first
// statement of every money function on a wallet.
//
// The hold sum is read by a second statement on purpose: under READ COMMITTED
// a statement's snapshot is taken when it starts, so a sum computed in the
// locking statement could miss a hold committed by the transaction it waited
// for. The second statement starts after the lock is granted and sees every
// committed hold change (all of which take this lock first).
func lockWallet(ctx context.Context, tx pgx.Tx, walletID uuid.UUID) (Balance, error) {
	var b Balance
	err := tx.QueryRow(ctx, `SELECT balance FROM wallets WHERE id = $1 FOR UPDATE`, walletID).Scan(&b.Total)
	if errors.Is(err, pgx.ErrNoRows) {
		return Balance{}, ErrWalletNotFound
	}
	if err != nil {
		return Balance{}, fmt.Errorf("wallet: locking wallet: %w", err)
	}
	if err := tx.QueryRow(ctx, `
		SELECT coalesce(sum(amount - consumed), 0)::bigint
		  FROM wallet_holds WHERE wallet_id = $1 AND released_at IS NULL`, walletID).Scan(&b.Held); err != nil {
		return Balance{}, fmt.Errorf("wallet: reading holds: %w", err)
	}
	b.Available = max(b.Total-b.Held, 0)
	return b, nil
}

// Verify checks the ledger against the balance: the entries sum to it, and
// the newest entry's balance_after equals it. It returns ErrLedgerMismatch
// (wrapped with the figures) when they disagree.
func (s *Service) Verify(ctx context.Context, walletID uuid.UUID) error {
	var (
		balance, sum int64
		last         *int64
	)
	err := s.pool.QueryRow(ctx, `
		SELECT w.balance,
		       (SELECT coalesce(sum(e.amount), 0)::bigint FROM wallet_ledger_entries e WHERE e.wallet_id = w.id),
		       (SELECT e.balance_after FROM wallet_ledger_entries e WHERE e.wallet_id = w.id ORDER BY e.id DESC LIMIT 1)
		  FROM wallets w WHERE w.id = $1`, walletID).Scan(&balance, &sum, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrWalletNotFound
	}
	if err != nil {
		return fmt.Errorf("wallet: verifying: %w", err)
	}
	lastAfter := int64(0)
	if last != nil {
		lastAfter = *last
	}
	if sum != balance || lastAfter != balance {
		return fmt.Errorf("%w: balance %d, ledger sum %d, last balance_after %d", ErrLedgerMismatch, balance, sum, lastAfter)
	}
	return nil
}

// Ledger lists the wallet's entries, newest first, and the total count.
func (s *Service) Ledger(ctx context.Context, walletID uuid.UUID, limit, offset int) ([]Entry, int64, error) {
	var total int64
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM wallet_ledger_entries WHERE wallet_id = $1`, walletID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("wallet: counting entries: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+entryColumns+` FROM wallet_ledger_entries
		WHERE wallet_id = $1 ORDER BY id DESC LIMIT $2 OFFSET $3`, walletID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("wallet: listing entries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Entry, error) { return scanEntry(r) })
	if err != nil {
		return nil, 0, fmt.Errorf("wallet: listing entries: %w", err)
	}
	return out, total, nil
}
