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
	errPasswordManaged = httpx.NewError(http.StatusConflict, "password_managed",
		"This account's password is set by the server configuration.")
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
	Email    bool `json:"email"`
	Passkey  bool `json:"passkey"`
}

// AuthModesFrom reports the sign-in methods of the identity service mounted
// on this app; with none mounted, none.
func AuthModesFrom(c fiber.Ctx) AuthModes {
	s, ok := c.Locals(localsService).(*Service)
	if !ok || s == nil {
		return AuthModes{}
	}
	return AuthModes{Password: true, OTP: s.OTPAvailable(), Email: s.EmailAvailable(), Passkey: s.webauthn != nil}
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
// fails open when Redis is unreachable (R117): the per-account lockout in the
// database still bounds guessing, and sign-in must not depend on Redis. The
// warning is logged at most once a minute.
func (s *Service) softLimit(ctx context.Context, name, key string, n int, window time.Duration) error {
	if s.rdb == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, limiterTimeout)
	defer cancel()
	ok, retry, err := ratelimit.Allow(ctx, s.rdb, name, key, n, window)
	if err != nil {
		now := s.clock.Now().Unix()
		if last := s.limiterWarn.Load(); now-last >= 60 && s.limiterWarn.CompareAndSwap(last, now) {
			s.log.Warn().Err(err).Str("limiter", name).Msg("identity: sign-in limiter unavailable; allowing (logged once a minute)")
		}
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
		s.burn(password)
		return false
	}
	if s.compareHook != nil {
		s.compareHook(true, hash)
	}
	return bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
}

// burn spends the time of one comparison, for answers that must not be
// faster than a wrong password.
func (s *Service) burn(password string) {
	if len(password) > PasswordMaxBytes {
		password = password[:PasswordMaxBytes]
	}
	if s.compareHook != nil {
		s.compareHook(false, s.dummy)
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
		p, err := principalFor(ctx, tx, id, RoleCustomer)
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, p, uuid.New())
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

// passwordAttempt is an account whose password may be tried now: the attempt
// has already been counted (claimAttempt).
type passwordAttempt struct {
	id         uuid.UUID
	hash       string
	suspended  bool
	failed     int // failures in a row, this attempt included
	phone      string
	mustChange bool
}

// lockedNow reports whether this attempt was the one that locked the sign-in.
func (a passwordAttempt) lockedNow() bool { return a.failed%PasswordLockAfter == 0 }

// claimAttempt counts one password attempt for the customer account matched
// by where (a users column = $1) BEFORE any comparison, in one statement:
// the account must be a customer's (or, with staff, a staff member's), have a
// password and not be locked at now. If
// this is the PasswordLockAfter-th attempt in a row it also locks the sign-in
// (lockDuration), so every later claim finds it locked: concurrent guesses get
// at most PasswordLockAfter real comparisons (I1). found is false for an
// unknown, locked, staff or password-less account. A correct password then
// resets the count, lock included.
func (s *Service) claimAttempt(ctx context.Context, where string, arg any, staff bool, now time.Time) (passwordAttempt, bool, error) {
	var a passwordAttempt
	err := s.pool.QueryRow(ctx, `
		UPDATE users SET password_failed_attempts = password_failed_attempts + 1,
		       password_locked_until = CASE WHEN (password_failed_attempts + 1) % $3 = 0
		           THEN $2::timestamptz + make_interval(secs => least($4 * power(2, (password_failed_attempts + 1) / $3 - 1), $5))
		           ELSE password_locked_until END
		WHERE `+where+` = $1 AND (role <> 'customer') = $6 AND password_hash IS NOT NULL
		  AND (password_locked_until IS NULL OR password_locked_until <= $2)
		RETURNING id, password_hash, suspended, password_failed_attempts, coalesce(phone, ''), must_change_password`,
		arg, now, PasswordLockAfter, PasswordLockFor.Seconds(), PasswordLockMax.Seconds(), staff).
		Scan(&a.id, &a.hash, &a.suspended, &a.failed, &a.phone, &a.mustChange)
	if errors.Is(err, pgx.ErrNoRows) {
		return passwordAttempt{}, false, nil
	}
	if err != nil {
		return passwordAttempt{}, false, fmt.Errorf("identity: counting a password attempt: %w", err)
	}
	return a, true, nil
}

// failed finishes a wrong-password attempt: the claim already counted it and,
// on the locking attempt, locked; that lock gets its one audit row (single
// failures are not audited, so guessing cannot flood the table).
func (s *Service) failed(ctx context.Context, a passwordAttempt) error {
	if !a.lockedNow() {
		return nil
	}
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, uuid.Nil, "auth.login_locked", "user:"+a.id.String(),
			map[string]any{"failed_attempts": a.failed, "locked_minutes": int(lockDuration(a.failed) / time.Minute)})
	})
}

// PasswordLogin signs a customer in with phone and password. Every failure is
// errLoginFailed (see the package comment on password accounts); an
// unparsable number is invalid_phone, which reveals nothing about accounts.
// Every attempt runs the same claim statement and exactly one bcrypt
// comparison (the dummy one when no account may be tried), so the paths cost
// the same; only the failure that sets a lock writes one audit row more.
func (s *Service) PasswordLogin(ctx context.Context, rawPhone, password string) (TokenPair, error) {
	e164, err := phone.Normalize(rawPhone)
	if err != nil {
		return TokenPair{}, errInvalidPhone
	}
	if err := s.softLimit(ctx, "login_phone", s.phoneKey(e164), s.loginPerPhone, loginWindow); err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	a, found, err := s.claimAttempt(ctx, "phone", e164, false, now)
	if err != nil {
		return TokenPair{}, err
	}
	if !found {
		s.burn(password)
		return TokenPair{}, errLoginFailed
	}
	if !s.matches([]byte(a.hash), password) {
		if err := s.failed(ctx, a); err != nil {
			return TokenPair{}, err
		}
		return TokenPair{}, errLoginFailed
	}
	if a.suspended {
		return TokenPair{}, errLoginFailed
	}

	var newHash string
	if cost, err := bcrypt.Cost([]byte(a.hash)); err != nil || cost < s.cost {
		if newHash, err = s.hashPassword(password); err != nil {
			return TokenPair{}, err
		}
	}
	var (
		pair   TokenPair
		result error
	)
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Only if the password is still the one compared above: a one-time
		// code claim or a password change in between wins, and the old
		// password gets no session.
		tag, err := tx.Exec(ctx, `
			UPDATE users SET password_failed_attempts = 0, password_locked_until = NULL, last_login_at = $2,
			       password_hash = coalesce(nullif($3, ''), password_hash)
			WHERE id = $1 AND password_hash = $4`, a.id, now, newHash, a.hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			result = errLoginFailed
			return nil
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
	if result != nil {
		return TokenPair{}, result
	}
	return pair, nil
}

// lockDuration is the lock after n failures in a row (n a multiple of
// PasswordLockAfter): PasswordLockFor, doubled for every further round, at
// most PasswordLockMax. claimAttempt computes the same in SQL.
func lockDuration(n int) time.Duration {
	d := PasswordLockFor
	for round := n / PasswordLockAfter; round > 1 && d < PasswordLockMax; round-- {
		d *= 2
	}
	return min(d, PasswordLockMax)
}

// ChangePassword sets the caller's password (customers and staff alike; not
// the operations account, whose password comes from OPS_ADMIN_PASSWORD at
// every start: 409 password_managed). A customer without one (an OTP account) sets it without a current password; otherwise the current one is
// required and checked (wrong answers count towards the sign-in lock). The new
// password follows the policy and, when there was one, differs from it. On
// success must_change_password is cleared, every session of the user is
// revoked (refresh families and, through token_version, every access token
// issued before) and a new session is returned.
func (s *Service) ChangePassword(ctx context.Context, p Principal, current *string, newPassword string) (TokenPair, error) {
	if err := s.softLimit(ctx, "password_change_user", p.UserID.String(), passwordChangesPerUser, loginWindow); err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	var (
		phoneE164  string
		email      string
		oldHash    *string
		mustChange bool
	)
	err := s.pool.QueryRow(ctx, `SELECT coalesce(phone, ''), coalesce(email::text, ''), password_hash, must_change_password
		FROM users WHERE id = $1 AND role = $2`, p.UserID, p.Role).Scan(&phoneE164, &email, &oldHash, &mustChange)
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenPair{}, errForbidden
	}
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: password change: %w", err)
	}
	if p.Role != RoleCustomer {
		if s.PasswordManaged(email) {
			return TokenPair{}, errPasswordManaged
		}
		if oldHash == nil {
			return TokenPair{}, errForbidden // staff always have a password; never set a first one here
		}
	}
	if oldHash != nil {
		if current == nil || *current == "" {
			return TokenPair{}, errCurrentPasswordRequired
		}
		// The current password is checked like a sign-in: claimed first, so
		// a stolen access token cannot guess faster than the lock allows.
		a, found, err := s.claimAttempt(ctx, "id", p.UserID, p.Role != RoleCustomer, now)
		if err != nil {
			return TokenPair{}, err
		}
		switch {
		case !found:
			s.burn(*current)
			return TokenPair{}, errInvalidCurrentPassword
		case !s.matches([]byte(a.hash), *current):
			if err := s.failed(ctx, a); err != nil {
				return TokenPair{}, err
			}
			return TokenPair{}, errInvalidCurrentPassword
		}
		// Right: the claimed attempt must not count (nor lock).
		if _, err := s.pool.Exec(ctx, `UPDATE users SET password_failed_attempts = 0, password_locked_until = NULL
			WHERE id = $1`, a.id); err != nil {
			return TokenPair{}, fmt.Errorf("identity: password change: %w", err)
		}
		if newPassword == *current {
			return TokenPair{}, errPasswordUnchanged
		}
		oldHash, mustChange = &a.hash, a.mustChange
	}
	if err := checkPassword(newPassword, phoneE164); err != nil {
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
		// Only if the password is still the one checked above and the
		// caller's token is still current: a concurrent change or one-time
		// code claim wins and this one is refused.
		tag, err := tx.Exec(ctx, `
			UPDATE users SET password_hash = $2, password_changed_at = $3, must_change_password = false,
			       password_failed_attempts = 0, password_locked_until = NULL
			WHERE id = $1 AND password_hash IS NOT DISTINCT FROM $4 AND token_version = $5`,
			p.UserID, hash, now, oldHash, p.TokenVersion)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			result = errInvalidCurrentPassword
			return nil
		}
		revoked, err := revokeSessions(ctx, tx, p.UserID, now)
		if err != nil {
			return err
		}
		if err := audit.Write(ctx, tx, p.UserID, "auth.password_change", "user:"+p.UserID.String(), map[string]any{
			"first_password": oldHash == nil, "forced": mustChange, "revoked_sessions": revoked,
		}); err != nil {
			return err
		}
		pr, err := principalFor(ctx, tx, p.UserID, p.Role) // the bumped token version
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

// PasswordManaged reports whether the account with this email has its password
// set from OPS_ADMIN_PASSWORD at every start (EnsureOpsAdmin), so changing it
// in the app would be undone by the next restart.
func (s *Service) PasswordManaged(email string) bool {
	ops := strings.TrimSpace(s.cfg.OpsAdminEmail)
	return s.cfg.OpsAdminPassword != "" && ops != "" && strings.EqualFold(strings.TrimSpace(email), ops)
}

// SetTemporaryPassword gives userID (customer or staff) a password that an
// administrator hands over: the user must replace it before anything else
// works (must_change_password), a sign-in lock is lifted and every session is
// revoked, access tokens included. hash comes from HashPassword. It runs in
// the caller's transaction, after the caller checked who may do this to whom
// and locked the row; it returns how many signed-in devices ended.
func SetTemporaryPassword(ctx context.Context, tx pgx.Tx, userID uuid.UUID, hash string, now time.Time) (int, error) {
	if _, err := tx.Exec(ctx, `
		UPDATE users SET password_hash = $2, password_changed_at = $3, must_change_password = true,
		       password_failed_attempts = 0, password_locked_until = NULL
		WHERE id = $1`, userID, hash, now); err != nil {
		return 0, err
	}
	// A recovered account must not stay open to a passkey someone else added.
	if _, err := tx.Exec(ctx, `DELETE FROM passkeys WHERE user_id = $1`, userID); err != nil {
		return 0, err
	}
	return revokeSessions(ctx, tx, userID, now)
}

// RevokeAllSessions signs userID out everywhere: every access token issued
// so far is refused from the next request (token_version is bumped) and every
// refresh family is revoked. It runs on q, so it commits with the caller's
// change. The admin-assisted recovery (Task 18) calls it with the temporary
// password; suspending an account should too.
func RevokeAllSessions(ctx context.Context, q db.Querier, userID uuid.UUID, now time.Time) error {
	_, err := revokeSessions(ctx, q, userID, now)
	return err
}

// revokeSessions is RevokeAllSessions returning how many refresh families
// (signed-in devices) ended.
func revokeSessions(ctx context.Context, q db.Querier, userID uuid.UUID, now time.Time) (int, error) {
	if _, err := q.Exec(ctx, `UPDATE users SET token_version = token_version + 1 WHERE id = $1`, userID); err != nil {
		return 0, err
	}
	var n int
	err := q.QueryRow(ctx, `
		WITH r AS (UPDATE refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL RETURNING family_id)
		SELECT count(DISTINCT family_id) FROM r`, userID, now).Scan(&n)
	return n, err
}

// markVerifiedByOTP records that a correct one-time code proved control of the
// customer's number, inside VerifyOTP's transaction. The first proof on an
// account registered with a password (by someone who never proved the
// number) hands the account to the code's holder (R116): the password, the
// wallet PIN and the name set without that proof are dropped and every
// session is revoked, access tokens included (token_version), so the
// registrant cannot set a new password or PIN with a token still in hand. The
// balance and the payment history (payer numbers shown masked) stay with the
// account.
//
// Lock order: the customer profile first, then the users row, the same order
// as a top-up credit (wallet.UnlockPIN, then PhoneVerifier.MarkVerified). The
// caller must not have locked the users row before.
func markVerifiedByOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM customer_profiles WHERE user_id = $1 FOR UPDATE`, userID); err != nil {
		return err
	}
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
			UPDATE customer_profiles SET pin_hash = NULL, pin_failed_attempts = 0, pin_locked_at = NULL, pin_updated_at = NULL,
			       full_name = ''
			WHERE user_id = $1`, userID); err != nil {
			return err
		}
		revoked, err := revokeSessions(ctx, tx, userID, now)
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
