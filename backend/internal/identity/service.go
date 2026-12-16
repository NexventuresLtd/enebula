// Package identity signs people in and decides what they may do: customer
// login by phone number and bcrypt password (password.go) or by SMS one-time
// code when an SMS sender is configured, staff login by email and bcrypt password,
// HS256 access tokens, rotating refresh tokens with reuse detection, and the
// role-based access matrix (rbac.go) enforced by Require.
package identity

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/mail"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/ratelimit"
)

// OTP and password policy.
const (
	OTPTTL             = 5 * time.Minute
	OTPMaxAttempts     = 5  // wrong codes before a code is burned
	OTPPerPhonePerHour = 5  // OTP requests per normalised phone
	OTPPerIPPerHour    = 20 // OTP requests per client IP
	DefaultBcryptCost  = 12

	limiterTimeout = time.Second
)

// Errors returned by the service. They are *httpx.APIError values, so a
// handler can return them as they are. Messages are safe to show.
var (
	errInvalidPhone       = httpx.NewError(http.StatusBadRequest, "invalid_phone", "Enter a valid phone number, for example 0788 123 456.")
	errOTPInvalid         = httpx.NewError(http.StatusUnauthorized, "otp_invalid", "That code is not correct. Check the SMS and try again.")
	errOTPExpired         = httpx.NewError(http.StatusUnauthorized, "otp_expired", "That code has expired. Request a new one.")
	errOTPLocked          = httpx.NewError(http.StatusLocked, "otp_locked", "Too many wrong codes. Request a new code.")
	errRefreshInvalid     = httpx.NewError(http.StatusUnauthorized, "refresh_invalid", "Your session has ended. Please sign in again.")
	errRefreshReuse       = httpx.NewError(http.StatusUnauthorized, "refresh_reuse_detected", "Your session has ended for your security. Please sign in again.")
	errInvalidCredentials = httpx.NewError(http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect.")
	errSuspended          = httpx.NewError(http.StatusForbidden, "account_suspended", "This account is suspended. Contact info@enebularw.com.")
	errUseStaffLogin      = httpx.NewError(http.StatusForbidden, "use_staff_login", "This number belongs to a staff account. Sign in with your email and password.")

	// errOpsEmailTaken stops the boot rather than take over an account. It
	// names neither the email nor the account's role.
	errOpsEmailTaken = errors.New("identity: OPS_ADMIN_EMAIL belongs to an existing account that is not a super_admin; refusing to take it over (use another email or fix the account by hand)")

	// errUnavailable marks failures of a dependency the request cannot be
	// served safely without (the OTP limiter's Redis, the SMS gateway).
	errUnavailable = errors.New("identity: dependency unavailable")
)

// RateLimitedError is returned when an OTP limit is reached.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return "identity: rate limited" }

// Options are NewService's collaborators.
type Options struct {
	Cfg   config.Config
	Pool  *pgxpool.Pool
	Redis *redis.Client // required in production (OTP and sign-in limits); optional in development
	Clock clock.Clock   // defaults to clock.Real
	// Sender delivers one-time codes. nil means none is configured: one-time
	// codes are unavailable (otp_unavailable) and customers sign in with a
	// password. The development LogSender enables them only with
	// OTP_DEV_ECHO (see OTPAvailable).
	Sender Sender
	Logger *zerolog.Logger // defaults to the global logger
	// Mail sends codes and security notices. nil means SMTP is not configured.
	Mail mail.Sender

	// BcryptCost is the cost for new password hashes, the upgrade threshold
	// and the unknown-email dummy hash. Zero means DefaultBcryptCost (12);
	// tests lower it for speed.
	BcryptCost int
}

// Service implements sign-in and token handling.
type Service struct {
	cfg    config.Config
	pool   *pgxpool.Pool
	rdb    *redis.Client
	clock  clock.Clock
	sender Sender
	log    zerolog.Logger
	tokens tokens

	mail       mail.Sender
	mailWG     sync.WaitGroup
	webauthn   *webauthn.WebAuthn // nil: passkeys unavailable
	ceremonies sync.Map           // passkey challenges without Redis (development)

	otpKey   []byte // HMAC key for stored OTP hashes
	limitKey []byte // HMAC key turning phone numbers into limiter keys

	cost  int    // bcrypt cost for new hashes and the upgrade threshold
	dummy []byte // hash at cost, compared against for unknown emails so they take as long as a wrong password

	compareHook func(real bool, hash []byte) // tests: called before every customer password comparison
	limiterWarn atomic.Int64                 // unix seconds of the last "limiter unavailable" warning

	// Password sign-in limits (config AUTH_*; the defaults when zero).
	loginPerIP, loginPerPhone, registerPerIP, registerPerPhone int
}

// NewService checks its options and builds the service. It refuses a
// LogSender in production, and production without Redis.
func NewService(o Options) (*Service, error) {
	switch {
	case o.Sender != nil && isLogSender(o.Sender) && o.Cfg.IsProduction():
		return nil, errors.New("identity: LogSender only logs codes and must not be used in production; configure an SMS sender")
	case o.Pool == nil:
		return nil, errors.New("identity: a database pool is required")
	case o.Cfg.JWTSecret == "":
		return nil, errors.New("identity: JWT_SECRET is empty")
	case o.Redis == nil && o.Cfg.IsProduction():
		return nil, errors.New("identity: Redis is required in production for the OTP rate limits")
	case o.BcryptCost != 0 && (o.BcryptCost < bcrypt.MinCost || o.BcryptCost > bcrypt.MaxCost):
		return nil, fmt.Errorf("identity: BcryptCost must be between %d and %d", bcrypt.MinCost, bcrypt.MaxCost)
	}
	cost := o.BcryptCost
	if cost == 0 {
		cost = DefaultBcryptCost
	}
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("enebula-timing-equaliser"), cost)
	if err != nil {
		return nil, fmt.Errorf("identity: dummy hash: %w", err)
	}
	l := log.Logger
	if o.Logger != nil {
		l = *o.Logger
	}
	clk := o.Clock
	if clk == nil {
		clk = clock.Real
	}
	if o.Redis == nil {
		l.Warn().Msg("identity: no Redis client; OTP requests are not rate limited (development only)")
	}
	secret := []byte(o.Cfg.JWTSecret)
	return &Service{
		cfg: o.Cfg, pool: o.Pool, rdb: o.Redis, clock: clk, sender: o.Sender, log: l,
		tokens:   tokens{key: secret, clock: clk},
		otpKey:   derive(secret, "enebula otp v1"),
		limitKey: derive(secret, "enebula ratelimit phone v1"),
		cost:     cost,
		dummy:    dummyHash,
		mail:     o.Mail,
		webauthn: newWebAuthn(o.Cfg.PublicBaseURL, o.Cfg.CORSOrigins),

		loginPerIP:       positiveOr(o.Cfg.AuthLoginPerIP, defaultLoginPerIP),
		loginPerPhone:    positiveOr(o.Cfg.AuthLoginPerPhone, defaultLoginPerPhone),
		registerPerIP:    positiveOr(o.Cfg.AuthRegisterPerIP, defaultRegisterPerIP),
		registerPerPhone: positiveOr(o.Cfg.AuthRegisterPerPhone, defaultRegisterPerPhone),
	}, nil
}

func derive(secret []byte, label string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(label))
	return m.Sum(nil)
}

// ---------------------------------------------------------------------------
// OTP
// ---------------------------------------------------------------------------

// RequestOTP sends a one-time code to phone. ip is the client address for the
// per-IP limit. The result never depends on whether the phone is registered.
func (s *Service) RequestOTP(ctx context.Context, rawPhone, ip string) error {
	_, err := s.requestOTP(ctx, rawPhone, ip)
	return err
}

// requestOTP is RequestOTP returning the code, for the development echo.
func (s *Service) requestOTP(ctx context.Context, rawPhone, ip string) (string, error) {
	if !s.OTPAvailable() {
		return "", errOTPOff
	}
	e164, err := phone.Normalize(rawPhone)
	if err != nil {
		return "", errInvalidPhone
	}
	if err := s.limit(ctx, "otp_ip", ip, OTPPerIPPerHour); err != nil {
		return "", err
	}
	if err := s.limit(ctx, "otp_phone", s.phoneKey(e164), OTPPerPhonePerHour); err != nil {
		return "", err
	}

	code, err := randomCode()
	if err != nil {
		return "", err
	}
	now := s.clock.Now()
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// A new request invalidates any earlier unused code.
		if _, err := tx.Exec(ctx,
			`UPDATE otp_codes SET consumed_at = $2 WHERE phone = $1 AND consumed_at IS NULL`, e164, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO otp_codes (phone, code_hash, expires_at, created_at) VALUES ($1, $2, $3, $4)`,
			e164, s.hashOTP(e164, code), now.Add(OTPTTL), now)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("identity: storing OTP: %w", err)
	}

	text := fmt.Sprintf("Your Enebula Charge code is %s. It expires in %d minutes. Never share it.", code, int(OTPTTL/time.Minute))
	if err := s.sender.Send(ctx, e164, text); err != nil {
		s.log.Warn().Err(err).Str("to", phone.Mask(e164)).Msg("identity: OTP SMS failed")
		return "", fmt.Errorf("%w: SMS not sent", errUnavailable)
	}
	return code, nil
}

// VerifyOTP checks the latest code sent to phone. The fifth wrong code burns
// it (otp_locked until a new code is requested). On success the customer is
// created on first sign-in, with a customer profile and an empty wallet, and a
// new token family is started. OTP sign-in is for customers only: a correct
// code for a number owned by a staff account is consumed and answered with
// use_staff_login, with no tokens (SMS possession alone, e.g. after a SIM
// swap, must never yield staff access).
//
// The code proves control of the number, so the phone is marked verified
// (markVerifiedByOTP).
func (s *Service) VerifyOTP(ctx context.Context, rawPhone, code string) (TokenPair, error) {
	if !s.OTPAvailable() {
		return TokenPair{}, errOTPOff
	}
	e164, err := phone.Normalize(rawPhone)
	if err != nil {
		return TokenPair{}, errInvalidPhone
	}
	if !isSixDigits(code) {
		return TokenPair{}, errOTPInvalid
	}
	now := s.clock.Now()

	var (
		pair   TokenPair
		result error // a refusal that must still commit (attempt counts)
	)
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			id        uuid.UUID
			stored    string
			expiresAt time.Time
			attempts  int
		)
		err := tx.QueryRow(ctx, `
			SELECT id, code_hash, expires_at, attempts FROM otp_codes
			WHERE phone = $1 AND consumed_at IS NULL
			ORDER BY created_at DESC, id DESC LIMIT 1
			FOR UPDATE`, e164).Scan(&id, &stored, &expiresAt, &attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			result = errOTPInvalid
			return nil
		}
		if err != nil {
			return err
		}
		if attempts >= OTPMaxAttempts {
			result = errOTPLocked
			return nil
		}
		if !now.Before(expiresAt) {
			result = errOTPExpired
			return nil
		}
		if !hmac.Equal([]byte(s.hashOTP(e164, code)), []byte(stored)) {
			attempts++
			if _, err := tx.Exec(ctx, `UPDATE otp_codes SET attempts = $2 WHERE id = $1`, id, attempts); err != nil {
				return err
			}
			result = errOTPInvalid
			if attempts >= OTPMaxAttempts {
				result = errOTPLocked
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE otp_codes SET consumed_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}

		userID, role, suspended, err := ensureCustomer(ctx, tx, e164)
		if err != nil {
			return err
		}
		if role != RoleCustomer {
			result = errUseStaffLogin
			return nil
		}
		if suspended {
			result = errSuspended
			return nil
		}
		// Before the users row is locked by the update below: lock order
		// profile, then user (as the top-up credit's UnlockPIN, MarkVerified).
		if err := markVerifiedByOTP(ctx, tx, userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at = $2 WHERE id = $1`, userID, now); err != nil {
			return err
		}
		p, err := principalFor(ctx, tx, userID, role)
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, p, uuid.New())
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: verifying OTP: %w", err)
	}
	if result != nil {
		return TokenPair{}, result
	}
	return pair, nil
}

// ensureCustomer returns the user with this phone, creating a customer (with
// profile and wallet) if there is none. Concurrent first sign-ins converge on
// one row through the unique phone constraint.
func ensureCustomer(ctx context.Context, tx pgx.Tx, e164 string) (uuid.UUID, Role, bool, error) {
	if _, err := tx.Exec(ctx,
		`INSERT INTO users (phone, role) VALUES ($1, 'customer') ON CONFLICT (phone) DO NOTHING`, e164); err != nil {
		return uuid.Nil, "", false, err
	}
	var (
		id        uuid.UUID
		role      string
		suspended bool
	)
	if err := tx.QueryRow(ctx, `SELECT id, role, suspended FROM users WHERE phone = $1`, e164).
		Scan(&id, &role, &suspended); err != nil {
		return uuid.Nil, "", false, err
	}
	if Role(role) == RoleCustomer {
		if _, err := tx.Exec(ctx,
			`INSERT INTO customer_profiles (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, id); err != nil {
			return uuid.Nil, "", false, err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO wallets (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, id); err != nil {
			return uuid.Nil, "", false, err
		}
	}
	return id, Role(role), suspended, nil
}

// limit applies one OTP limit. Without Redis (development only) it allows;
// a Redis failure refuses the request rather than sending unlimited SMS.
func (s *Service) limit(ctx context.Context, name, key string, n int) error {
	if s.rdb == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, limiterTimeout)
	defer cancel()
	ok, retry, err := ratelimit.Allow(ctx, s.rdb, name, key, n, time.Hour)
	if err != nil {
		s.log.Error().Err(err).Str("limiter", name).Msg("identity: OTP limiter unavailable; refusing")
		return fmt.Errorf("%w: rate limiter", errUnavailable)
	}
	if !ok {
		return &RateLimitedError{RetryAfter: retry}
	}
	return nil
}

// phoneKey turns a phone number into a limiter key that does not reveal it.
func (s *Service) phoneKey(e164 string) string {
	m := hmac.New(sha256.New, s.limitKey)
	m.Write([]byte(e164))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// hashOTP is HMAC-SHA256(otpKey, phone ":" code), hex. Binding the phone
// means a stored hash is useless for any other number.
func (s *Service) hashOTP(e164, code string) string {
	m := hmac.New(sha256.New, s.otpKey)
	m.Write([]byte(e164 + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func isSixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Tokens
// ---------------------------------------------------------------------------

// issue creates an access token and a refresh token in family.
func (s *Service) issue(ctx context.Context, q db.Querier, p Principal, family uuid.UUID) (TokenPair, error) {
	access, err := s.tokens.issue(p)
	if err != nil {
		return TokenPair{}, err
	}
	rt, hash, err := newRefreshToken()
	if err != nil {
		return TokenPair{}, err
	}
	now := s.clock.Now()
	if _, err := q.Exec(ctx, `
		INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5)`, p.UserID, family, hash, now.Add(RefreshTTL), now); err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: rt, ExpiresIn: int(AccessTTL / time.Second)}, nil
}

// Refresh rotates a refresh token: the presented token is marked used and a
// new one in the same family is returned with a fresh access token.
// Presenting a token that was already used revokes the whole family
// (refresh_reuse_detected): one of the two holders is not the user.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (TokenPair, error) {
	if refreshToken == "" {
		return TokenPair{}, errRefreshInvalid
	}
	now := s.clock.Now()
	var (
		pair   TokenPair
		result error
	)
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			id, userID, family uuid.UUID
			expiresAt          time.Time
			usedAt, revokedAt  *time.Time
		)
		err := tx.QueryRow(ctx, `
			SELECT id, user_id, family_id, expires_at, used_at, revoked_at
			FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE`, hashRefresh(refreshToken)).
			Scan(&id, &userID, &family, &expiresAt, &usedAt, &revokedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			result = errRefreshInvalid
			return nil
		}
		if err != nil {
			return err
		}
		if revokedAt != nil {
			result = errRefreshInvalid
			return nil
		}
		if usedAt != nil {
			s.log.Warn().Str("user_id", userID.String()).Msg("identity: refresh token reuse; revoking the family")
			result = errRefreshReuse
			return revokeFamily(ctx, tx, family, now)
		}
		if !now.Before(expiresAt) {
			result = errRefreshInvalid
			return nil
		}
		// A family revoked by a concurrent reuse detection stays dead, even
		// for a token inserted while that revocation was running.
		var familyRevoked bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM refresh_tokens WHERE family_id = $1 AND revoked_at IS NOT NULL)`, family).
			Scan(&familyRevoked); err != nil {
			return err
		}
		if familyRevoked {
			result = errRefreshInvalid
			return revokeFamily(ctx, tx, family, now)
		}

		var (
			role      string
			suspended bool
		)
		if err := tx.QueryRow(ctx, `SELECT role, suspended FROM users WHERE id = $1`, userID).
			Scan(&role, &suspended); err != nil {
			return err
		}
		if suspended {
			result = errSuspended
			return revokeFamily(ctx, tx, family, now)
		}
		if _, err := tx.Exec(ctx, `UPDATE refresh_tokens SET used_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}
		p, err := principalFor(ctx, tx, userID, Role(role))
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, p, family)
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: refreshing: %w", err)
	}
	if result != nil {
		return TokenPair{}, result
	}
	return pair, nil
}

// Logout revokes the family of refreshToken. Unknown tokens are ignored.
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = $2
		WHERE family_id = (SELECT family_id FROM refresh_tokens WHERE token_hash = $1)
		  AND revoked_at IS NULL`, hashRefresh(refreshToken), s.clock.Now())
	if err != nil {
		return fmt.Errorf("identity: logout: %w", err)
	}
	return nil
}

// RevokeAllRefreshTokens revokes every refresh token family of userID, on the
// caller's Querier (so it commits with the change that requires it: a role
// change, a suspension). It returns how many tokens it revoked. Access tokens
// already issued stop working on their own: Require re-reads the user's role
// and suspension on every request.
func RevokeAllRefreshTokens(ctx context.Context, q db.Querier, userID uuid.UUID, at time.Time) (int64, error) {
	tag, err := q.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`, userID, at)
	if err != nil {
		return 0, fmt.Errorf("identity: revoking refresh tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}

// HashPassword returns the bcrypt hash of a staff password at the service's
// cost, for accounts created by an administrator. An empty password is refused.
func (s *Service) HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("identity: empty password")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return "", fmt.Errorf("identity: hashing password: %w", err)
	}
	return string(h), nil
}

func revokeFamily(ctx context.Context, q db.Querier, family uuid.UUID, now time.Time) error {
	_, err := q.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = $2 WHERE family_id = $1 AND revoked_at IS NULL`, family, now)
	return err
}

// principalFor builds the principal for userID, with the user's organization
// (the earliest membership) when there is one and the current token version.
// Inside a transaction that bumped the version it reads the new one.
func principalFor(ctx context.Context, q db.Querier, userID uuid.UUID, role Role) (Principal, error) {
	p := Principal{UserID: userID, Role: role}
	err := q.QueryRow(ctx, `
		SELECT u.token_version,
		       (SELECT m.organization_id FROM organization_members m
		        WHERE m.user_id = u.id ORDER BY m.created_at, m.organization_id LIMIT 1)
		FROM users u WHERE u.id = $1`, userID).Scan(&p.TokenVersion, &p.OrgID)
	if err != nil {
		return Principal{}, err
	}
	return p, nil
}

// verifyAccess checks an access token and the user's current state: the user
// must still exist, not be suspended and still hold the token's role. The
// organization is read fresh from the database, and so is
// must_change_password (returned for Require's gate). The token's version must
// equal users.token_version: a bump (password change, OTP claim, admin
// recovery) rejects every older access token with 401 (R116).
func (s *Service) verifyAccess(ctx context.Context, tok string) (Principal, bool, error) {
	p, err := s.tokens.parse(tok)
	if err != nil {
		return Principal{}, false, errUnauthorized
	}
	cur, mustChange, err := s.currentPrincipal(ctx, p.UserID)
	if err != nil {
		return Principal{}, false, err
	}
	if cur.Role != p.Role || cur.TokenVersion != p.TokenVersion {
		return Principal{}, false, errUnauthorized
	}
	return cur, mustChange, nil
}

// PrincipalOf reads userID's current principal (role, organization and token
// version) for a caller that authenticated the user some other way, such as
// the realtime socket's single-use ticket, and re-checks it while the socket
// is open. It answers like Require: 401 unauthorized for a user that no longer
// exists, 403 account_suspended for a suspended one, 403
// password_change_required for a user who must change their password. The
// caller compares TokenVersion with the one it was given: a difference means
// the sign-in was revoked (R116).
func (s *Service) PrincipalOf(ctx context.Context, userID uuid.UUID) (Principal, error) {
	p, mustChange, err := s.currentPrincipal(ctx, userID)
	if err != nil {
		return Principal{}, err
	}
	if mustChange {
		return Principal{}, errPasswordChangeRequired
	}
	return p, nil
}

// currentPrincipal reads userID's principal and must_change_password.
func (s *Service) currentPrincipal(ctx context.Context, userID uuid.UUID) (Principal, bool, error) {
	var (
		role       string
		suspended  bool
		mustChange bool
		version    int
		org        *uuid.UUID
	)
	err := s.pool.QueryRow(ctx, `
		SELECT u.role, u.suspended, u.must_change_password, u.token_version,
		       (SELECT m.organization_id FROM organization_members m
		        WHERE m.user_id = u.id ORDER BY m.created_at, m.organization_id LIMIT 1)
		FROM users u WHERE u.id = $1`, userID).Scan(&role, &suspended, &mustChange, &version, &org)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, false, errUnauthorized
	}
	if err != nil {
		return Principal{}, false, fmt.Errorf("identity: loading principal: %w", err)
	}
	if suspended {
		return Principal{}, false, errSuspended
	}
	return Principal{UserID: userID, Role: Role(role), OrgID: org, TokenVersion: version}, mustChange, nil
}

// ---------------------------------------------------------------------------
// Staff
// ---------------------------------------------------------------------------

// StaffLogin signs a staff member in with email and password. Unknown email
// and wrong password give the same error after the same bcrypt work. A hash
// weaker than the configured cost is upgraded on success.
func (s *Service) StaffLogin(ctx context.Context, email, password string) (TokenPair, error) {
	email = strings.TrimSpace(email)
	var (
		id        uuid.UUID
		role      string
		hash      string
		suspended bool
		found     bool
	)
	if email != "" {
		err := s.pool.QueryRow(ctx, `
			SELECT id, role, password_hash, suspended FROM users
			WHERE email = $1 AND password_hash IS NOT NULL`, email).Scan(&id, &role, &hash, &suspended)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return TokenPair{}, fmt.Errorf("identity: staff login: %w", err)
		default:
			found = true
		}
	}
	if !found {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
		return TokenPair{}, errInvalidCredentials
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil || Role(role) == RoleCustomer {
		return TokenPair{}, errInvalidCredentials
	}
	if suspended {
		return TokenPair{}, errSuspended
	}

	var newHash []byte
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost < s.cost {
		if newHash, err = bcrypt.GenerateFromPassword([]byte(password), s.cost); err != nil {
			return TokenPair{}, fmt.Errorf("identity: rehashing: %w", err)
		}
	}
	now := s.clock.Now()
	var pair TokenPair
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if newHash != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, id, string(newHash)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}
		p, err := principalFor(ctx, tx, id, Role(role))
		if err != nil {
			return err
		}
		pair, err = s.issue(ctx, tx, p, uuid.New())
		return err
	})
	if err != nil {
		return TokenPair{}, fmt.Errorf("identity: staff login: %w", err)
	}
	return pair, nil
}

// EnsureOpsAdmin makes sure a super_admin with this email exists and signs in
// with this password (OPS_ADMIN_EMAIL / OPS_ADMIN_PASSWORD at startup). An
// empty password does nothing, and in particular does not disable an
// existing account. It creates the account, or updates the password of a
// row that is already super_admin (an unchanged password keeps its hash).
// It never takes over another account: if the email belongs to any other
// role (including an ops account that was deliberately demoted) it changes
// nothing and returns an error, and the API refuses to boot.
func (s *Service) EnsureOpsAdmin(ctx context.Context, email, password string) error {
	if password == "" {
		return nil
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return errors.New("identity: OPS_ADMIN_EMAIL is empty")
	}

	var (
		role string
		hash *string
	)
	err := s.pool.QueryRow(ctx, `SELECT role, password_hash FROM users WHERE email = $1`, email).Scan(&role, &hash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("identity: ops admin: %w", err)
	case Role(role) != RoleSuperAdmin:
		return errOpsEmailTaken
	case hash != nil && bcrypt.CompareHashAndPassword([]byte(*hash), []byte(password)) == nil:
		if cost, err := bcrypt.Cost([]byte(*hash)); err == nil && cost >= s.cost {
			return nil
		}
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(password), s.cost)
	if err != nil {
		return fmt.Errorf("identity: ops admin password: %w", err)
	}
	// The WHERE on the conflict branch guards the race with a concurrent
	// change of role: a non-super_admin row is never updated.
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO users (email, role, password_hash) VALUES ($1, 'super_admin', $2)
		ON CONFLICT (email) DO UPDATE SET password_hash = EXCLUDED.password_hash
		WHERE users.role = 'super_admin'`,
		email, string(newHash))
	if err != nil {
		return fmt.Errorf("identity: ops admin: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errOpsEmailTaken
	}
	s.log.Info().Msg("identity: ops admin account created or its password updated")
	return nil
}

// ---------------------------------------------------------------------------
// Profile
// ---------------------------------------------------------------------------

// Profile is what /auth/me and every sign-in reply return about the caller.
// PhoneVerified: the customer proved control of Phone (a one-time code or a
// top-up paid from it); until then no charging session can start.
// MustChangePassword: every customer endpoint but the password change answers
// password_change_required. HasPassword: a password is set (POST
// /auth/password then needs current_password).
type Profile struct {
	ID                 uuid.UUID    `json:"id"`
	Role               Role         `json:"role"`
	OrgID              *uuid.UUID   `json:"org_id"`
	Phone              *string      `json:"phone"`
	Email              *string      `json:"email"`
	FullName           string       `json:"full_name"`
	Permissions        []Permission `json:"permissions"`
	PhoneVerified      bool         `json:"phone_verified"`
	MustChangePassword bool         `json:"must_change_password"`
	HasPassword        bool         `json:"has_password"`
}

// Me returns p's profile.
func (s *Service) Me(ctx context.Context, p Principal) (Profile, error) {
	out := Profile{ID: p.UserID, Role: p.Role, OrgID: p.OrgID, Permissions: permissionsOf(p.Role)}
	err := s.pool.QueryRow(ctx, `
		SELECT u.phone, u.email::text, coalesce(cp.full_name, ''), u.phone_verified_at IS NOT NULL,
		       u.must_change_password, u.password_hash IS NOT NULL
		FROM users u LEFT JOIN customer_profiles cp ON cp.user_id = u.id
		WHERE u.id = $1`, p.UserID).Scan(&out.Phone, &out.Email, &out.FullName, &out.PhoneVerified,
		&out.MustChangePassword, &out.HasPassword)
	if err != nil {
		return Profile{}, fmt.Errorf("identity: profile: %w", err)
	}
	return out, nil
}
