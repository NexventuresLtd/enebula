package identity

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/mail"
)

// Purposes of an e-mailed code.
const (
	codeLogin = "login"
	codeReset = "reset"
	codeLink  = "link"

	mailTimeout = 30 * time.Second
)

var (
	errEmailOff     = errors.New("identity: e-mail is not configured")
	errInvalidEmail = httpx.NewError(http.StatusBadRequest, "invalid_email", "Enter a valid e-mail address.")
	errEmailTaken   = httpx.NewError(http.StatusConflict, "email_taken", "This e-mail address belongs to another account.")
	errEmailCode    = httpx.NewError(http.StatusUnauthorized, "otp_invalid", "That code is not correct or has expired.")
	errEmailLocked  = httpx.NewError(http.StatusLocked, "otp_locked", "Too many wrong codes. Request a new code.")
)

// EmailAvailable reports whether codes can be e-mailed: SMTP is configured, or
// the development echo is on (never in production).
func (s *Service) EmailAvailable() bool {
	return s.mail != nil || (s.cfg.OTPDevEcho && !s.cfg.IsProduction())
}

func normalizeEmail(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	a, err := netmail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 || !strings.Contains(raw[strings.LastIndex(raw, "@")+1:], ".") {
		return "", errInvalidEmail
	}
	return strings.ToLower(raw), nil
}

func (s *Service) hashEmailCode(email, purpose, code string) string {
	m := hmac.New(sha256.New, s.otpKey)
	m.Write([]byte("email:" + purpose + ":" + email + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

// deliver sends m in the background, so the answer of a request never depends
// on the mail server or on whether there was anyone to write to.
func (s *Service) deliver(m mail.Message) {
	if s.mail == nil || m.To == "" {
		return
	}
	s.mailWG.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), mailTimeout)
		defer cancel()
		if err := s.mail.Send(ctx, m); err != nil {
			s.log.Warn().Err(err).Msg("identity: e-mail not sent")
		}
	})
}

// WaitMail blocks until the e-mails being sent are done.
func (s *Service) WaitMail() { s.mailWG.Wait() }

func (s *Service) limitEmail(ctx context.Context, email, ip string) error {
	if err := s.limit(ctx, "email_ip", ip, OTPPerIPPerHour); err != nil {
		return err
	}
	return s.limit(ctx, "email_addr", s.phoneKey(email), OTPPerPhonePerHour)
}

// RequestEmailCode sends a sign-in or password-reset code to the account with
// this address. The answer is the same when there is no such account; code is
// empty then. Sign-in by code is for customers only, as with SMS.
func (s *Service) RequestEmailCode(ctx context.Context, rawEmail, purpose, lang, ip string) (string, error) {
	if !s.EmailAvailable() {
		return "", errEmailOff
	}
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return "", err
	}
	if err := s.limitEmail(ctx, email, ip); err != nil {
		return "", err
	}
	var id uuid.UUID
	err = s.pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1 AND NOT suspended
		AND ($2 <> 'login' OR role = 'customer')`, email, purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("identity: e-mail code: %w", err)
	}
	if purpose == codeReset && s.PasswordManaged(email) {
		return "", nil
	}
	return s.newEmailCode(ctx, id, email, purpose, lang)
}

func (s *Service) newEmailCode(ctx context.Context, userID uuid.UUID, email, purpose, lang string) (string, error) {
	code, err := randomCode()
	if err != nil {
		return "", err
	}
	now := s.clock.Now()
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// A new request invalidates any earlier unused code.
		if _, err := tx.Exec(ctx, `UPDATE email_codes SET consumed_at = $3
			WHERE email = $1 AND purpose = $2 AND consumed_at IS NULL`, email, purpose, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO email_codes (email, purpose, user_id, code_hash, expires_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, email, purpose, userID, s.hashEmailCode(email, purpose, code), now.Add(OTPTTL), now)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("identity: storing e-mail code: %w", err)
	}
	s.deliver(mail.Code(email, lang, purpose, code, int(OTPTTL/time.Minute)))
	return code, nil
}

// useEmailCode checks and consumes the latest code, then runs fn in the same
// transaction. A wrong code is counted even though nothing else happens; an
// error from fn rolls everything back, so the code can be used again.
func (s *Service) useEmailCode(ctx context.Context, email, purpose, code string, fn func(pgx.Tx, uuid.UUID) error) error {
	if !isSixDigits(code) {
		return errEmailCode
	}
	now := s.clock.Now()
	var refusal error
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			id, userID uuid.UUID
			stored     string
			expiresAt  time.Time
			attempts   int
		)
		err := tx.QueryRow(ctx, `SELECT id, user_id, code_hash, expires_at, attempts FROM email_codes
			WHERE email = $1 AND purpose = $2 AND consumed_at IS NULL
			ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE`, email, purpose).
			Scan(&id, &userID, &stored, &expiresAt, &attempts)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			refusal = errEmailCode
			return nil
		case err != nil:
			return err
		case attempts >= OTPMaxAttempts:
			refusal = errEmailLocked
			return nil
		case !now.Before(expiresAt):
			refusal = errEmailCode
			return nil
		case !hmac.Equal([]byte(s.hashEmailCode(email, purpose, code)), []byte(stored)):
			refusal = errEmailCode
			_, err := tx.Exec(ctx, `UPDATE email_codes SET attempts = attempts + 1 WHERE id = $1`, id)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE email_codes SET consumed_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}
		return fn(tx, userID)
	})
	if err != nil {
		return err
	}
	return refusal
}

// startSession issues a new token family for a user who has just proved who
// they are. A suspended account gets nothing.
func (s *Service) startSession(ctx context.Context, tx pgx.Tx, userID uuid.UUID, method string) (TokenPair, error) {
	var (
		role      string
		suspended bool
	)
	if err := tx.QueryRow(ctx, `UPDATE users SET last_login_at = $2 WHERE id = $1 RETURNING role, suspended`,
		userID, s.clock.Now()).Scan(&role, &suspended); err != nil {
		return TokenPair{}, err
	}
	if suspended {
		return TokenPair{}, errSuspended
	}
	if err := audit.Write(ctx, tx, userID, "auth.login", "user:"+userID.String(), map[string]any{"method": method}); err != nil {
		return TokenPair{}, err
	}
	p, err := principalFor(ctx, tx, userID, Role(role))
	if err != nil {
		return TokenPair{}, err
	}
	return s.issue(ctx, tx, p, uuid.New())
}

// VerifyEmailLogin signs a customer in with an e-mailed code.
func (s *Service) VerifyEmailLogin(ctx context.Context, rawEmail, code string) (TokenPair, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return TokenPair{}, err
	}
	var pair TokenPair
	err = s.useEmailCode(ctx, email, codeLogin, code, func(tx pgx.Tx, id uuid.UUID) error {
		var customer bool
		if err := tx.QueryRow(ctx, `SELECT role = 'customer' FROM users WHERE id = $1 AND email = $2`, id, email).Scan(&customer); err != nil {
			return err
		}
		if !customer {
			return errUseStaffLogin
		}
		pair, err = s.startSession(ctx, tx, id, "email_code")
		return err
	})
	return pair, err
}

// ResetPassword sets a new password for whoever proves they read the account's
// e-mail. Every session and passkey is revoked, then a new session starts.
func (s *Service) ResetPassword(ctx context.Context, rawEmail, code, newPassword string) (TokenPair, error) {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return TokenPair{}, err
	}
	var (
		pair TokenPair
		lang string
	)
	err = s.useEmailCode(ctx, email, codeReset, code, func(tx pgx.Tx, id uuid.UUID) error {
		var phoneE164 string
		if err := tx.QueryRow(ctx, `SELECT coalesce(phone, ''), email_language FROM users WHERE id = $1 AND email = $2`, id, email).
			Scan(&phoneE164, &lang); err != nil {
			return err
		}
		if err := checkPassword(newPassword, phoneE164); err != nil {
			return err
		}
		hash, err := s.hashPassword(newPassword)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, password_changed_at = $3, must_change_password = false,
			password_failed_attempts = 0, password_locked_until = NULL, token_version = token_version + 1 WHERE id = $1`,
			id, hash, now); err != nil {
			return err
		}
		if _, err := RevokeAllRefreshTokens(ctx, tx, id, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM passkeys WHERE user_id = $1`, id); err != nil {
			return err
		}
		if err := audit.Write(ctx, tx, id, "auth.password_reset", "user:"+id.String(), nil); err != nil {
			return err
		}
		pair, err = s.startSession(ctx, tx, id, "password_reset")
		return err
	})
	if err != nil {
		return TokenPair{}, err
	}
	s.deliver(mail.Security(email, lang, "changed", s.cfg.PublicBaseURL))
	return pair, nil
}

// RequestEmailLink sends a code to an address a customer wants on their account.
func (s *Service) RequestEmailLink(ctx context.Context, userID uuid.UUID, rawEmail, lang, ip string) (string, error) {
	if !s.EmailAvailable() {
		return "", errEmailOff
	}
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return "", err
	}
	if err := s.limitEmail(ctx, email, ip); err != nil {
		return "", err
	}
	return s.newEmailCode(ctx, userID, email, codeLink, lang)
}

// ConfirmEmailLink puts the proven address on the account.
func (s *Service) ConfirmEmailLink(ctx context.Context, userID uuid.UUID, rawEmail, code, lang string) error {
	email, err := normalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	return s.useEmailCode(ctx, email, codeLink, code, func(tx pgx.Tx, id uuid.UUID) error {
		if id != userID {
			return errEmailCode
		}
		_, err := tx.Exec(ctx, `UPDATE users SET email = $2, email_language = $3 WHERE id = $1`, id, email, mail.Lang(lang))
		if _, dup := db.IsUniqueViolation(err); dup {
			return errEmailTaken
		}
		if err != nil {
			return err
		}
		return audit.Write(ctx, tx, id, "auth.email_link", "user:"+id.String(), nil)
	})
}

// notifySecurity tells the account's address, if it has one, about a change.
func (s *Service) notifySecurity(ctx context.Context, userID uuid.UUID, kind string) {
	var email, lang string
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(email::text, ''), email_language FROM users WHERE id = $1`, userID).
		Scan(&email, &lang); err != nil {
		s.log.Warn().Err(err).Msg("identity: could not look up where to send a security notice")
		return
	}
	s.deliver(mail.Security(email, lang, kind, s.cfg.PublicBaseURL))
}
