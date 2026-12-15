package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/stations"
)

// customerSearchLimit caps a customer search.
const customerSearchLimit = 100

// CustomerSummary is a search result. The phone is masked everywhere in the
// admin API: staff who need to reach a customer search by the number they
// were given.
type CustomerSummary struct {
	ID         uuid.UUID `json:"id"`
	Phone      string    `json:"phone"`
	Email      *string   `json:"email"`
	FullName   string    `json:"full_name"`
	Suspended  bool      `json:"suspended"`
	BalanceRWF *int64    `json:"balance_rwf"` // the wallet balance; null for an organization's caller
	CreatedAt  time.Time `json:"created_at"`
}

// likeEscape escapes LIKE wildcards (with \ as the escape character).
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// phonePrefix turns a partial number into an E.164 prefix ("078812" ->
// "+25078812"); ok is false when q is not a number.
func phonePrefix(q string) (string, bool) {
	d := strings.ReplaceAll(q, " ", "")
	plus := strings.HasPrefix(d, "+")
	d = strings.TrimPrefix(d, "+")
	if len(d) < 3 {
		return "", false
	}
	for _, r := range d {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	switch {
	case plus:
		return "+" + d, true
	case strings.HasPrefix(d, "250"):
		return "+" + d, true
	case strings.HasPrefix(d, "0"):
		return "+250" + d[1:], true
	}
	return "+250" + d, true
}

// SearchCustomers finds customers visible in sc by phone (a full number in
// any spelling, or a prefix) or by name or email (case-insensitive substring,
// wildcards taken literally). An empty query lists the newest customers. At
// most 100. An organization sees only the customers who charged at its
// stations.
func (s *Service) SearchCustomers(ctx context.Context, sc stations.Scope, q string) ([]CustomerSummary, error) {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) > 100 {
		return nil, invalid("q must be at most 100 characters")
	}
	where := "TRUE"
	args := []any{}
	if q != "" {
		if e164, err := phone.Normalize(q); err == nil {
			args = append(args, e164)
			where = "u.phone = $1"
		} else if prefix, ok := phonePrefix(q); ok {
			args = append(args, likeEscape(prefix)+"%")
			where = `u.phone LIKE $1 ESCAPE '\'`
		} else {
			args = append(args, "%"+likeEscape(q)+"%")
			where = `(cp.full_name ILIKE $1 ESCAPE '\' OR u.email::text ILIKE $1 ESCAPE '\')`
		}
	}
	where += " AND " + customerInScope(sc, "u.id", &args)
	args = append(args, customerSearchLimit)
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, coalesce(u.phone, ''), u.email::text, coalesce(cp.full_name, ''), u.suspended,
		       coalesce(w.balance, 0), u.created_at
		FROM users u LEFT JOIN customer_profiles cp ON cp.user_id = u.id LEFT JOIN wallets w ON w.user_id = u.id
		WHERE u.role = 'customer' AND `+where+fmt.Sprintf(` ORDER BY u.created_at DESC, u.id LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("admin: customer search: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (CustomerSummary, error) {
		var c CustomerSummary
		err := r.Scan(&c.ID, &c.Phone, &c.Email, &c.FullName, &c.Suspended, &c.BalanceRWF, &c.CreatedAt)
		c.Phone = maskPhone(c.Phone)
		c.CreatedAt = c.CreatedAt.UTC()
		if !sc.All() {
			c.BalanceRWF = nil
		}
		return c, err
	})
}

func maskPhone(e164 string) string {
	if e164 == "" {
		return ""
	}
	return phone.Mask(e164)
}

// CustomerDetail is everything support needs about one customer, without
// secrets: no PIN hash, no idempotency keys, a masked phone. Wallet, ledger
// and payments are network matters: an organization's caller gets only the
// customer and their sessions at its stations.
type CustomerDetail struct {
	Customer struct {
		CustomerSummary
		SuspendedAt *time.Time `json:"suspended_at"`
		LastLoginAt *time.Time `json:"last_login_at"`
		// PhoneVerifiedAt is null until a code or a top-up from the number
		// proved it; until then no charging session starts.
		PhoneVerifiedAt    *time.Time `json:"phone_verified_at"`
		HasPassword        bool       `json:"has_password"`
		MustChangePassword bool       `json:"must_change_password"`
		SignInLockedUntil  *time.Time `json:"sign_in_locked_until"`
		PIN                struct {
			HasPIN bool `json:"has_pin"`
			Locked bool `json:"locked"`
		} `json:"pin"`
	} `json:"customer"`
	Wallet   *WalletView   `json:"wallet"`
	Ledger   []LedgerEntry `json:"ledger"`
	Sessions []Session     `json:"sessions"`
	Payments []PaymentView `json:"payments"`
}

// WalletView is a wallet's money.
type WalletView struct {
	ID           uuid.UUID `json:"id"`
	BalanceRWF   int64     `json:"balance_rwf"`
	HeldRWF      int64     `json:"held_rwf"`
	AvailableRWF int64     `json:"available_rwf"`
}

// LedgerEntry is a wallet ledger row as staff see it.
type LedgerEntry struct {
	ID              int64      `json:"id"`
	Type            string     `json:"type"`
	AmountRWF       int64      `json:"amount_rwf"`
	BalanceAfterRWF int64      `json:"balance_after_rwf"`
	Note            string     `json:"note"`
	PaymentID       *uuid.UUID `json:"payment_id"`
	SessionID       *uuid.UUID `json:"session_id"`
	ReversesEntryID *int64     `json:"reverses_entry_id"`
	CreatedBy       *uuid.UUID `json:"created_by"`
	CreatedAt       time.Time  `json:"created_at"`
}

// PaymentView is a payment as staff see it (masked phone).
type PaymentView struct {
	ID              uuid.UUID `json:"id"`
	Reference       string    `json:"reference"`
	Provider        string    `json:"provider"`
	Channel         string    `json:"channel"`
	AmountRWF       int64     `json:"amount_rwf"`
	CreditedRWF     *int64    `json:"credited_rwf"`
	Status          string    `json:"status"`
	FailureCode     *string   `json:"failure_code"`
	Phone           string    `json:"phone"`
	CreatedAt       time.Time `json:"created_at"`
	StatusChangedAt time.Time `json:"status_changed_at"`
}

// detailRows is how many ledger entries, sessions and payments the detail shows.
const detailRows = 20

// Customer returns one customer's detail; errNotFound for anyone who is not
// a customer or not visible in sc.
func (s *Service) Customer(ctx context.Context, sc stations.Scope, id uuid.UUID) (CustomerDetail, error) {
	var d CustomerDetail
	c := &d.Customer
	var walletID *uuid.UUID
	args := []any{id}
	visible := customerInScope(sc, "u.id", &args)
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, coalesce(u.phone, ''), u.email::text, coalesce(cp.full_name, ''), u.suspended,
		       coalesce(w.balance, 0), u.created_at, u.suspended_at, u.last_login_at,
		       coalesce(cp.pin_hash IS NOT NULL, false), coalesce(cp.pin_locked_at IS NOT NULL, false), w.id,
		       u.phone_verified_at, u.password_hash IS NOT NULL, u.must_change_password, u.password_locked_until
		FROM users u LEFT JOIN customer_profiles cp ON cp.user_id = u.id LEFT JOIN wallets w ON w.user_id = u.id
		WHERE u.id = $1 AND u.role = 'customer' AND `+visible, args...).Scan(&c.ID, &c.Phone, &c.Email, &c.FullName, &c.Suspended,
		&c.BalanceRWF, &c.CreatedAt, &c.SuspendedAt, &c.LastLoginAt, &c.PIN.HasPIN, &c.PIN.Locked, &walletID,
		&c.PhoneVerifiedAt, &c.HasPassword, &c.MustChangePassword, &c.SignInLockedUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerDetail{}, errNotFound
	}
	if err != nil {
		return CustomerDetail{}, fmt.Errorf("admin: customer: %w", err)
	}
	c.Phone = maskPhone(c.Phone)
	c.CreatedAt = c.CreatedAt.UTC()
	if c.SignInLockedUntil != nil && !c.SignInLockedUntil.After(s.clock.Now()) {
		c.SignInLockedUntil = nil // a lock that ended
	}
	d.Ledger = []LedgerEntry{}
	d.Payments = []PaymentView{}
	if d.Sessions, _, err = listSessions(ctx, s.pool, sc, "", id, detailRows, 0); err != nil {
		return CustomerDetail{}, err
	}
	if !sc.All() {
		c.BalanceRWF = nil
		return d, nil
	}
	if walletID != nil {
		b, err := s.wallet.Balance(ctx, *walletID)
		if err != nil {
			return CustomerDetail{}, err
		}
		d.Wallet = &WalletView{ID: *walletID, BalanceRWF: b.Total, HeldRWF: b.Held, AvailableRWF: b.Available}
		rows, err := s.pool.Query(ctx, `SELECT id, type, amount, balance_after, note, payment_id, session_id,
			reverses_entry_id, created_by, created_at FROM wallet_ledger_entries WHERE wallet_id = $1
			ORDER BY id DESC LIMIT $2`, *walletID, detailRows)
		if err != nil {
			return CustomerDetail{}, err
		}
		if d.Ledger, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (LedgerEntry, error) {
			var e LedgerEntry
			err := r.Scan(&e.ID, &e.Type, &e.AmountRWF, &e.BalanceAfterRWF, &e.Note, &e.PaymentID, &e.SessionID,
				&e.ReversesEntryID, &e.CreatedBy, &e.CreatedAt)
			return e, err
		}); err != nil {
			return CustomerDetail{}, err
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT id, reference, provider, channel, amount, credited_amount, status,
		failure_code, coalesce(phone, ''), created_at, status_changed_at FROM payments WHERE user_id = $1
		ORDER BY created_at DESC, id DESC LIMIT $2`, id, detailRows)
	if err != nil {
		return CustomerDetail{}, err
	}
	if d.Payments, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PaymentView, error) {
		var p PaymentView
		err := r.Scan(&p.ID, &p.Reference, &p.Provider, &p.Channel, &p.AmountRWF, &p.CreditedRWF, &p.Status,
			&p.FailureCode, &p.Phone, &p.CreatedAt, &p.StatusChangedAt)
		p.Phone = maskPhone(p.Phone)
		return p, err
	}); err != nil {
		return CustomerDetail{}, err
	}
	return d, nil
}

func (s *Service) handleSearchCustomers(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	list, err := s.SearchCustomers(c.Context(), sc, c.Query("q"))
	if err != nil {
		return err
	}
	return httpx.OK(c, list, fiber.Map{"total": len(list), "limit": customerSearchLimit})
}

func (s *Service) handleCustomer(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	d, err := s.Customer(c.Context(), sc, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, d)
}

// lockCustomer locks a customer's user row in tx; errNotFound for anyone who
// is not a customer.
//
// Every lock on users here is FOR NO KEY UPDATE, never FOR UPDATE: a
// transaction that already holds the wallet (a settlement writing the
// receipt, an authorization inserting the session) needs FOR KEY SHARE on the
// customer for its foreign keys, which FOR UPDATE would block while this
// transaction waits for that wallet: a deadlock. It still excludes every
// other writer of the row.
func lockCustomer(ctx context.Context, tx pgx.Tx, id uuid.UUID) (suspended bool, err error) {
	err = tx.QueryRow(ctx, `SELECT suspended FROM users WHERE id = $1 AND role = 'customer' FOR NO KEY UPDATE`, id).Scan(&suspended)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errNotFound
	}
	return suspended, err
}
