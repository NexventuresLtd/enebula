package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/ratelimit"
)

// Customer password accounts (R107(3): there is no SMS provider, so a phone
// number and a password are the main way in).
//
// Sign-in answers invalid_credentials, with the same message after the same
// bcrypt work, for an unknown number, a wrong password, a locked or suspended
// account, a staff number and an account without a password: nothing about
// the account can be learnt from it. Registering a number that already has an
// account answers phone_taken and changes nothing (a small, accepted
// enumeration cost; no takeover).
//
// A password account starts with an unverified phone. The number becomes
// verified by a one-time code or by a successful mobile-money top-up paid from
// that same number (PhoneVerifier); until then the account cannot start a
// charging session (sessions: phone_unverified).
const (
	// PasswordLockAfter wrong passwords in a row lock the sign-in for
	// PasswordLockFor; every further PasswordLockAfter failures double the
	// lock, up to PasswordLockMax. A successful sign-in resets the count.
	PasswordLockAfter = 5
	PasswordLockFor   = 15 * time.Minute
	PasswordLockMax   = 24 * time.Hour

	loginWindow    = 15 * time.Minute
	registerWindow = time.Hour

	defaultLoginPerIP       = 20
	defaultLoginPerPhone    = 10
	defaultRegisterPerIP    = 5
	defaultRegisterPerPhone = 3

	// passwordChangesPerUser per loginWindow on POST /auth/password.
	passwordChangesPerUser = 10

	maxFullNameChars = 120
)

var (
	// errLoginFailed is the one answer of every failed password sign-in.
	errLoginFailed = httpx.NewError(http.StatusUnauthorized, "invalid_credentials",
		"The phone number or password is not correct.")
	errPhoneTaken = httpx.NewError(http.StatusConflict, "phone_taken",
		"This phone number already has an account. Sign in instead.")
	errCurrentPasswordRequired = httpx.NewError(http.StatusBadRequest, "current_password_required",
		"Enter your current password to change it.")
	errInvalidCurrentPassword = httpx.NewError(http.StatusForbidden, "invalid_current_password",
		"Your current password is not correct.")
	errPasswordUnchanged = httpx.NewError(http.StatusUnprocessableEntity, "password_unchanged",
		"Choose a new password that is different from the current one.")
	errInvalidFullName = httpx.NewError(http.StatusUnprocessableEntity, "invalid_full_name",
		"Your name can be at most 120 characters.")
	errPasswordChangeRequired = httpx.NewError(http.StatusForbidden, "password_change_required",
		"Choose a new password to continue.")

	// errOTPOff: no SMS sender is configured and the development echo is off.
	// Rendered as 503 otp_unavailable by fail.
	errOTPOff = errors.New("identity: one-time codes are unavailable")
)

// AuthModes are the sign-in methods the API offers now (GET /config "auth").
type AuthModes struct {
	Password bool `json:"password"`
	OTP      bool `json:"otp"`
}

// AuthModesFrom reports the sign-in methods of the identity service mounted
// on this app; with none mounted, none.
func AuthModesFrom(c fiber.Ctx) AuthModes {
	s, ok := c.Locals(localsService).(*Service)
	if !ok || s == nil {
		return AuthModes{}
	}
	return AuthModes{Password: true, OTP: s.OTPAvailable()}
}

// OTPAvailable reports whether one-time codes can be used: a real SMS sender
// is configured, or the development LogSender with OTP_DEV_ECHO on (the code
// comes back in the API reply; never in production).
func (s *Service) OTPAvailable() bool {
	switch {
	case s.sender == nil:
		return false
	case isLogSender(s.sender):
		return s.cfg.OTPDevEcho && !s.cfg.IsProduction()
	}
	return true
}

func positiveOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// softLimit applies one password-endpoint limit. Unlike the OTP limits it
// fails open when Redis is unreachable (logged): the per-account lockout in
// the database still bounds guessing, and sign-in must not depend on Redis.
func (s *Service) softLimit(ctx context.Context, name, key string, n int, window time.Duration) error {
	if s.rdb == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, limiterTimeout)
	defer cancel()
	ok, retry, err := ratelimit.Allow(ctx, s.rdb, name, key, n, window)
	if err != nil {
		s.log.Warn().Err(err).Str("limiter", name).Msg("identity: limiter unavailable; allowing")
		return nil
	}
	if !ok {
		return &RateLimitedError{RetryAfter: retry}
	}
	return nil
}

// matches compares password with hash. A password longer than bcrypt's limit
// can never match (none is ever stored); it still costs one comparison.
func (s *Service) matches(hash []byte, password string) bool {
	if len(password) > PasswordMaxBytes {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password[:PasswordMaxBytes]))
		return false
	}
	return bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
}

// burn spends the time of one comparison, for answers that must not be
// faster than a wrong password.
func (s *Service) burn(password string) {
	if len(password) > PasswordMaxBytes {
		password = password[:PasswordMaxBytes]
	}
	_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
}

func (s *Service) hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return "", fmt.Errorf("identity: hashing password: %w", err)
	}
	return string(h), nil
}

// Register creates a customer with phone and password (and an optional name),
// with a profile and an empty wallet, unverified, and signs them in. A number
// that already has an account (customer or staff, verified or not) is
// errPhoneTaken and nothing changes.
func (s *Service) Register(ctx context.Context, rawPhone, password, fullName string) (TokenPair, error) {
	e164, err := phone.Normalize(rawPhone)
	if err != nil {
		return TokenPair{}, errInvalidPhone
	}
	if err := s.softLimit(ctx, "register_phone", s.phoneKey(e164), s.registerPerPhone, registerWindow); err != nil {
		return TokenPair{}, err
	}
	fullName = strings.TrimSpace(fullName)
	if !utf8.ValidString(fullName) || utf8.RuneCountInString(fullName) > maxFullNameChars {
		return TokenPair{}, errInvalidFullName
	}
	if err := checkPassword(password, e164); err != nil {
		return TokenPair{}, err
	}
	hash, err := s.hashPassword(password)
	if err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	var (
		pair   TokenPair
		result error
	)
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `
			INSERT INTO users (phone, role, password_hash, password_changed_at, last_login_at)
			VALUES ($1, 'customer', $2, $3, $3)
			ON CONFLICT (phone) DO NOTHING RETURNING id`, e164, hash, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			result = errPhoneTaken
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO customer_profiles (user_id, full_name) VALUES ($1, $2)`, id, fullName); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO wallets (user_id) VALUES ($1)`, id); err != nil {
			return err
		}
		if err := audit.Write(ctx, tx, id, "auth.register", "user:"+id.String(), map[string]any{"method": "password"}); err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, Principal{UserID: id, Role: RoleCustomer}, uuid.New())
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: registering: %w", err)
	}
	if result != nil {
		return TokenPair{}, result
	}
	return pair, nil
}

// passwordAccount is what a password check needs to know about a user.
type passwordAccount struct {
	id          uuid.UUID
	role        Role
	hash        *string
	suspended   bool
	lockedUntil *time.Time
	phone       string
	mustChange  bool
}

func (a passwordAccount) locked(now time.Time) bool {
	return a.lockedUntil != nil && now.Before(*a.lockedUntil)
}

const passwordAccountColumns = `id, role, password_hash, suspended, password_locked_until, coalesce(phone, ''), must_change_password`

func scanPasswordAccount(row pgx.Row) (passwordAccount, error) {
	var (
		a    passwordAccount
		role string
	)
	err := row.Scan(&a.id, &role, &a.hash, &a.suspended, &a.lockedUntil, &a.phone, &a.mustChange)
	a.role = Role(role)
	return a, err
}

// PasswordLogin signs a customer in with phone and password. Every failure is
// errLoginFailed (see the package comment on password accounts); an
// unparsable number is invalid_phone, which reveals nothing about accounts.
func (s *Service) PasswordLogin(ctx context.Context, rawPhone, password string) (TokenPair, error) {
	e164, err := phone.Normalize(rawPhone)
	if err != nil {
		return TokenPair{}, errInvalidPhone
	}
	if err := s.softLimit(ctx, "login_phone", s.phoneKey(e164), s.loginPerPhone, loginWindow); err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	a, err := scanPasswordAccount(s.pool.QueryRow(ctx,
		`SELECT `+passwordAccountColumns+` FROM users WHERE phone = $1`, e164))
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return TokenPair{}, fmt.Errorf("identity: password login: %w", err)
	}
	if !found || a.role != RoleCustomer || a.hash == nil || a.locked(now) {
		s.burn(password)
		return TokenPair{}, errLoginFailed
	}
	if !s.matches([]byte(*a.hash), password) {
		if err := s.recordFailure(ctx, a.id, now); err != nil {
			return TokenPair{}, err
		}
		return TokenPair{}, errLoginFailed
	}
	if a.suspended {
		return TokenPair{}, errLoginFailed
	}

	var newHash string
	if cost, err := bcrypt.Cost([]byte(*a.hash)); err != nil || cost < s.cost {
		if newHash, err = s.hashPassword(password); err != nil {
			return TokenPair{}, err
		}
	}
	var pair TokenPair
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE users SET password_failed_attempts = 0, password_locked_until = NULL, last_login_at = $2,
			       password_hash = coalesce(nullif($3, ''), password_hash)
			WHERE id = $1`, a.id, now, newHash); err != nil {
			return err
		}
		if err := audit.Write(ctx, tx, a.id, "auth.login", "user:"+a.id.String(), map[string]any{"method": "password"}); err != nil {
			return err
		}
		p, err := principalFor(ctx, tx, a.id, RoleCustomer)
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, p, uuid.New())
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: password login: %w", err)
	}
	return pair, nil
}

// recordFailure counts one wrong password for userID and, on every
// PasswordLockAfter-th failure in a row, locks the sign-in (progressively
// longer) and writes one audit row. Single failures are not audited, so a
// guessing run cannot flood the table.
func (s *Service) recordFailure(ctx context.Context, userID uuid.UUID, now time.Time) error {
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `
			UPDATE users SET password_failed_attempts = password_failed_attempts + 1
			WHERE id = $1 RETURNING password_failed_attempts`, userID).Scan(&n); err != nil {
			return err
		}
		if n%PasswordLockAfter != 0 {
			return nil
		}
		d := lockDuration(n)
		if _, err := tx.Exec(ctx, `UPDATE users SET password_locked_until = $2 WHERE id = $1`, userID, now.Add(d)); err != nil {
			return err
		}
		return audit.Write(ctx, tx, uuid.Nil, "auth.login_locked", "user:"+userID.String(),
			map[string]any{"failed_attempts": n, "locked_minutes": int(d / time.Minute)})
	})
	if err != nil {
		return fmt.Errorf("identity: recording a failed password: %w", err)
	}
	return nil
}

// lockDuration is the lock after n failures in a row (n a multiple of
// PasswordLockAfter): PasswordLockFor, doubled for every further round, at
// most PasswordLockMax.
func lockDuration(n int) time.Duration {
	d := PasswordLockFor
	for round := n / PasswordLockAfter; round > 1 && d < PasswordLockMax; round-- {
		d *= 2
	}
	return min(d, PasswordLockMax)
}

// ChangePassword sets the caller's password. A customer without one (an OTP
// account) sets it without a current password; otherwise the current one is
// required and checked (wrong answers count towards the sign-in lock). The new
// password follows the policy and, when there was one, differs from it. On
// success must_change_password is cleared, every refresh family of the user
// is revoked and a new session is returned.
func (s *Service) ChangePassword(ctx context.Context, p Principal, current *string, newPassword string) (TokenPair, error) {
	if p.Role != RoleCustomer {
		return TokenPair{}, errForbidden
	}
	if err := s.softLimit(ctx, "password_change_user", p.UserID.String(), passwordChangesPerUser, loginWindow); err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	a, err := scanPasswordAccount(s.pool.QueryRow(ctx,
		`SELECT `+passwordAccountColumns+` FROM users WHERE id = $1`, p.UserID))
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenPair{}, errUnauthorized
	}
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: password change: %w", err)
	}
	if a.role != RoleCustomer {
		return TokenPair{}, errForbidden
	}
	if a.hash != nil {
		switch {
		case current == nil || *current == "":
			return TokenPair{}, errCurrentPasswordRequired
		case a.locked(now):
			s.burn(*current)
			return TokenPair{}, errInvalidCurrentPassword
		case !s.matches([]byte(*a.hash), *current):
			if err := s.recordFailure(ctx, a.id, now); err != nil {
				return TokenPair{}, err
			}
			return TokenPair{}, errInvalidCurrentPassword
		case newPassword == *current:
			return TokenPair{}, errPasswordUnchanged
		}
	}
	if err := checkPassword(newPassword, a.phone); err != nil {
		return TokenPair{}, err
	}
	hash, err := s.hashPassword(newPassword)
	if err != nil {
		return TokenPair{}, err
	}

	var (
		pair   TokenPair
		result error
	)
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Only if the password is still the one checked above: a concurrent
		// change wins and this one is refused.
		tag, err := tx.Exec(ctx, `
			UPDATE users SET password_hash = $2, password_changed_at = $3, must_change_password = false,
			       password_failed_attempts = 0, password_locked_until = NULL
			WHERE id = $1 AND password_hash IS NOT DISTINCT FROM $4`, a.id, hash, now, a.hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			result = errInvalidCurrentPassword
			return nil
		}
		revoked, err := revokeAllFamilies(ctx, tx, a.id, now)
		if err != nil {
			return err
		}
		if err := audit.Write(ctx, tx, a.id, "auth.password_change", "user:"+a.id.String(), map[string]any{
			"first_password": a.hash == nil, "forced": a.mustChange, "revoked_sessions": revoked,
		}); err != nil {
			return err
		}
		pr, err := principalFor(ctx, tx, a.id, RoleCustomer)
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, pr, uuid.New())
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: password change: %w", err)
	}
	if result != nil {
		return TokenPair{}, result
	}
	return pair, nil
}

// revokeAllFamilies revokes every live refresh token of userID and returns
// how many families (signed-in devices) that ended.
func revokeAllFamilies(ctx context.Context, q db.Querier, userID uuid.UUID, now time.Time) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		WITH r AS (UPDATE refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL RETURNING family_id)
		SELECT count(DISTINCT family_id) FROM r`, userID, now).Scan(&n)
	return n, err
}

// markVerifiedByOTP records that a correct one-time code proved control of the
// customer's number, inside VerifyOTP's transaction. The first proof on an
// account registered with a password (by someone who never proved the
// number) hands the account to the code's holder: the password, every refresh
// family and the wallet PIN set without that proof are dropped.
func markVerifiedByOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time) error {
	var (
		verified    *time.Time
		hadPassword bool
	)
	if err := tx.QueryRow(ctx, `SELECT phone_verified_at, password_hash IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, userID).
		Scan(&verified, &hadPassword); err != nil {
		return err
	}
	if verified != nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET phone_verified_at = $2 WHERE id = $1`, userID, now); err != nil {
		return err
	}
	detail := map[string]any{"method": "otp"}
	if hadPassword {
		if _, err := tx.Exec(ctx, `
			UPDATE users SET password_hash = NULL, password_changed_at = NULL, must_change_password = false,
			       password_failed_attempts = 0, password_locked_until = NULL
			WHERE id = $1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE customer_profiles SET pin_hash = NULL, pin_failed_attempts = 0, pin_locked_at = NULL, pin_updated_at = NULL
			WHERE user_id = $1`, userID); err != nil {
			return err
		}
		revoked, err := revokeAllFamilies(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		detail["unproven_password_cleared"] = true
		detail["revoked_sessions"] = revoked
	}
	return audit.Write(ctx, tx, userID, "auth.phone_verified", "user:"+userID.String(), detail)
}

// PhoneVerifier marks a customer's phone verified when a mobile-money top-up
// paid from that same number succeeds: the payer approved the debit on the
// handset, which proves control of the number. The payments service calls it
// inside the transaction that credits the wallet.
type PhoneVerifier struct {
	Clock clock.Clock // defaults to clock.Real
}

// MarkVerified sets users.phone_verified_at for userID if phoneE164 is the
// account's own number, the account is a customer and it is not verified
// yet; anything else changes nothing. Idempotent. An audit row records the
// first verification.
func (v PhoneVerifier) MarkVerified(ctx context.Context, tx pgx.Tx, userID uuid.UUID, phoneE164 string) error {
	if phoneE164 == "" {
		return nil
	}
	clk := v.Clock
	if clk == nil {
		clk = clock.Real
	}
	tag, err := tx.Exec(ctx, `
		UPDATE users SET phone_verified_at = $3
		WHERE id = $1 AND phone = $2 AND role = 'customer' AND phone_verified_at IS NULL`,
		userID, phoneE164, clk.Now())
	if err != nil {
		return fmt.Errorf("identity: verifying phone: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	return audit.Write(ctx, tx, userID, "auth.phone_verified", "user:"+userID.String(), map[string]any{"method": "topup"})
}
