package wallet

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/db"
)

// MaxPINAttempts wrong PINs in a row lock the wallet until a successful top-up
// (UnlockPIN). The PIN lives on customer_profiles.
const MaxPINAttempts = 3

// pinPattern is exactly four ASCII digits (Go's \d never matches other scripts).
var pinPattern = regexp.MustCompile(`^\d{4}$`)

// PIN errors.
var (
	ErrPINFormat = errors.New("wallet: the PIN must be exactly 4 digits")
	ErrNoPIN     = errors.New("wallet: no PIN set")
	ErrWrongPIN  = errors.New("wallet: wrong PIN")
	ErrPinLocked = errors.New("wallet: PIN locked after too many wrong attempts")
	ErrPINExists = errors.New("wallet: a PIN is already set; changing it needs the current PIN")
	ErrNoProfile = errors.New("wallet: customer profile not found")
)

// PINStatus is what a customer may know about their PIN.
type PINStatus struct{ HasPIN, Locked bool }

// PINStatus reports whether userID has a PIN and whether it is locked.
func (s *Service) PINStatus(ctx context.Context, userID uuid.UUID) (PINStatus, error) {
	var st PINStatus
	err := s.pool.QueryRow(ctx, `SELECT pin_hash IS NOT NULL, pin_locked_at IS NOT NULL
		FROM customer_profiles WHERE user_id = $1`, userID).Scan(&st.HasPIN, &st.Locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return PINStatus{}, ErrNoProfile
	}
	if err != nil {
		return PINStatus{}, fmt.Errorf("wallet: reading PIN status: %w", err)
	}
	return st, nil
}

// SetPIN sets userID's first PIN (^\d{4}$, stored as bcrypt). A customer who
// already has one changes it with ChangePIN: ErrPINExists.
func (s *Service) SetPIN(ctx context.Context, userID uuid.UUID, pin string) error {
	if !pinPattern.MatchString(pin) {
		return ErrPINFormat
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), s.cost)
	if err != nil {
		return fmt.Errorf("wallet: hashing PIN: %w", err)
	}
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var has bool
		err := tx.QueryRow(ctx, `SELECT pin_hash IS NOT NULL FROM customer_profiles WHERE user_id = $1 FOR UPDATE`,
			userID).Scan(&has)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoProfile
		}
		if err != nil {
			return fmt.Errorf("wallet: reading PIN: %w", err)
		}
		if has {
			return ErrPINExists
		}
		_, err = tx.Exec(ctx, `UPDATE customer_profiles
			SET pin_hash = $2, pin_failed_attempts = 0, pin_locked_at = NULL, pin_updated_at = $3
			WHERE user_id = $1`, userID, string(hash), s.clock.Now())
		return err
	})
}

// VerifyPIN checks pin and returns how many attempts are left: 3 after a
// correct PIN (the counter resets), 2 or 1 with ErrWrongPIN, and 0 with
// ErrPinLocked on the third wrong PIN and on every attempt while locked (the
// correct PIN included). ErrNoPIN when there is no PIN (or no such user). A
// malformed PIN is ErrPINFormat and is not counted: it cannot be the PIN.
//
// The profile row is locked for the whole check, so concurrent guesses are
// counted one by one and none can slip past the lock.
func (s *Service) VerifyPIN(ctx context.Context, userID uuid.UUID, pin string) (attemptsLeft int, err error) {
	if !pinPattern.MatchString(pin) {
		return 0, ErrPINFormat
	}
	var result error
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		attemptsLeft, result, err = s.attempt(ctx, tx, userID, pin)
		return err // a wrong PIN still commits its count
	})
	if err != nil {
		return 0, err
	}
	return attemptsLeft, result
}

// ChangePIN replaces the PIN after checking current, which counts as a
// verification attempt (so a wrong current PIN can lock the wallet). Refused
// with ErrPinLocked while locked; returns the attempts left like VerifyPIN.
func (s *Service) ChangePIN(ctx context.Context, userID uuid.UUID, current, newPIN string) (attemptsLeft int, err error) {
	if !pinPattern.MatchString(newPIN) || !pinPattern.MatchString(current) {
		return 0, ErrPINFormat
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPIN), s.cost)
	if err != nil {
		return 0, fmt.Errorf("wallet: hashing PIN: %w", err)
	}
	var result error
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		attemptsLeft, result, err = s.attempt(ctx, tx, userID, current)
		if err != nil || result != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE customer_profiles
			SET pin_hash = $2, pin_failed_attempts = 0, pin_updated_at = $3 WHERE user_id = $1`,
			userID, string(hash), s.clock.Now())
		return err
	})
	if err != nil {
		return 0, err
	}
	return attemptsLeft, result
}

// attempt checks pin against the locked profile row and records the outcome.
// result is the customer-facing outcome; err is a database failure.
func (s *Service) attempt(ctx context.Context, tx pgx.Tx, userID uuid.UUID, pin string) (left int, result, err error) {
	var (
		hash     *string
		attempts int
		locked   bool
	)
	err = tx.QueryRow(ctx, `SELECT pin_hash, pin_failed_attempts, pin_locked_at IS NOT NULL
		FROM customer_profiles WHERE user_id = $1 FOR UPDATE`, userID).Scan(&hash, &attempts, &locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoPIN, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("wallet: reading PIN: %w", err)
	}
	if hash == nil {
		return 0, ErrNoPIN, nil
	}
	if locked {
		return 0, ErrPinLocked, nil
	}

	switch err := bcrypt.CompareHashAndPassword([]byte(*hash), []byte(pin)); {
	case err == nil:
		if attempts != 0 {
			if _, err := tx.Exec(ctx, `UPDATE customer_profiles SET pin_failed_attempts = 0 WHERE user_id = $1`, userID); err != nil {
				return 0, nil, fmt.Errorf("wallet: resetting PIN attempts: %w", err)
			}
		}
		return MaxPINAttempts, nil, nil
	case !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
		return 0, nil, fmt.Errorf("wallet: checking PIN: %w", err) // a corrupt hash: fail, never pass
	}

	attempts = min(attempts+1, MaxPINAttempts)
	if attempts >= MaxPINAttempts {
		if _, err := tx.Exec(ctx, `UPDATE customer_profiles SET pin_failed_attempts = $2, pin_locked_at = $3
			WHERE user_id = $1`, userID, attempts, s.clock.Now()); err != nil {
			return 0, nil, fmt.Errorf("wallet: locking PIN: %w", err)
		}
		return 0, ErrPinLocked, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE customer_profiles SET pin_failed_attempts = $2 WHERE user_id = $1`,
		userID, attempts); err != nil {
		return 0, nil, fmt.Errorf("wallet: counting PIN attempt: %w", err)
	}
	return MaxPINAttempts - attempts, ErrWrongPIN, nil
}

// UnlockPIN clears the lock and the attempt counter, in the caller's
// transaction. Payments call it on a successful top-up (parity P3); it is also
// for staff use. Lock order: callers holding the wallet lock may call it (the
// wallet before the profile, never the reverse).
func (s *Service) UnlockPIN(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE customer_profiles SET pin_failed_attempts = 0, pin_locked_at = NULL
		WHERE user_id = $1 AND (pin_failed_attempts <> 0 OR pin_locked_at IS NOT NULL)`, userID); err != nil {
		return fmt.Errorf("wallet: unlocking PIN: %w", err)
	}
	return nil
}

// ClearPIN removes userID's PIN, its failed attempts and its lock, in the
// caller's transaction (an admin reset, audited by the caller). The customer
// then sets a new PIN with SetPIN. ErrNoProfile when there is no profile.
func (s *Service) ClearPIN(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE customer_profiles
		SET pin_hash = NULL, pin_failed_attempts = 0, pin_locked_at = NULL, pin_updated_at = $2
		WHERE user_id = $1`, userID, s.clock.Now())
	if err != nil {
		return fmt.Errorf("wallet: clearing PIN: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoProfile
	}
	return nil
}
