package identity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
)

const (
	passkeyTTL     = 5 * time.Minute
	maxPasskeys    = 10
	maxPasskeyName = 60
)

var (
	errPasskeyOff     = errors.New("identity: passkeys are not available")
	errPasskeyFailed  = httpx.NewError(http.StatusUnauthorized, "passkey_failed", "The passkey could not be verified. Try again or use your password.")
	errPasskeyExists  = httpx.NewError(http.StatusConflict, "passkey_exists", "This passkey is already registered.")
	errPasskeyLimit   = httpx.NewError(http.StatusConflict, "passkey_limit", "Remove a passkey before adding another.")
	errPasskeyUnknown = httpx.NewError(http.StatusNotFound, "not_found", "We could not find that.")
)

// Passkey is one registered passkey, as its owner sees it.
type Passkey struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// newWebAuthn derives the relying party from the web app's address. It is nil
// when the address cannot be one (no host, or an IP address).
func newWebAuthn(publicURL string, origins []string) *webauthn.WebAuthn {
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	all := []string{strings.TrimRight(publicURL, "/")}
	for _, o := range origins {
		if o != all[0] {
			all = append(all, o)
		}
	}
	w, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Enebula Charge", RPOrigins: all})
	if err != nil {
		return nil
	}
	return w
}

type passkeyUser struct {
	id    uuid.UUID
	name  string
	creds []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.id[:] }
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Service) passkeyUser(ctx context.Context, id uuid.UUID) (passkeyUser, error) {
	u := passkeyUser{id: id}
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(email::text, phone) FROM users WHERE id = $1`, id).Scan(&u.name); err != nil {
		return u, err
	}
	rows, err := s.pool.Query(ctx, `SELECT credential FROM passkeys WHERE user_id = $1`, id)
	if err != nil {
		return u, err
	}
	u.creds, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (webauthn.Credential, error) {
		var raw []byte
		var c webauthn.Credential
		if err := r.Scan(&raw); err != nil {
			return c, err
		}
		return c, json.Unmarshal(raw, &c)
	})
	return u, err
}

// --- challenges -------------------------------------------------------------

// A ceremony's challenge is kept server side and can be used once.
func (s *Service) saveCeremony(ctx context.Context, kind string, data *webauthn.SessionData) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	key := "ebc:passkey:" + kind + ":" + id
	if s.rdb != nil {
		if err := s.rdb.Set(ctx, key, raw, passkeyTTL).Err(); err != nil {
			return "", fmt.Errorf("%w: passkey challenge", errUnavailable)
		}
		return id, nil
	}
	// Development without Redis only (production requires it).
	s.ceremonies.Store(key, raw)
	return id, nil
}

func (s *Service) takeCeremony(ctx context.Context, kind, id string) (webauthn.SessionData, error) {
	var data webauthn.SessionData
	key := "ebc:passkey:" + kind + ":" + id
	var raw []byte
	if s.rdb != nil {
		v, err := s.rdb.GetDel(ctx, key).Bytes()
		if err != nil {
			return data, errPasskeyFailed
		}
		raw = v
	} else {
		v, ok := s.ceremonies.LoadAndDelete(key)
		if !ok {
			return data, errPasskeyFailed
		}
		raw = v.([]byte)
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return data, errPasskeyFailed
	}
	return data, nil
}

// --- registration -----------------------------------------------------------

// BeginPasskey starts adding a passkey. An account with a password must give
// it, so a borrowed session cannot plant a lasting way in.
func (s *Service) BeginPasskey(ctx context.Context, p Principal, password string) (string, *protocol.CredentialCreation, error) {
	if s.webauthn == nil {
		return "", nil, errPasskeyOff
	}
	if err := s.softLimit(ctx, "passkey_add_user", p.UserID.String(), passwordChangesPerUser, loginWindow); err != nil {
		return "", nil, err
	}
	var has bool
	if err := s.pool.QueryRow(ctx, `SELECT password_hash IS NOT NULL FROM users WHERE id = $1`, p.UserID).Scan(&has); err != nil {
		return "", nil, err
	}
	if has {
		a, found, err := s.claimAttempt(ctx, "id", p.UserID, p.Role != RoleCustomer, s.clock.Now())
		if err != nil {
			return "", nil, err
		}
		if !found || !s.matches([]byte(a.hash), password) {
			if found {
				if err := s.failed(ctx, a); err != nil {
					return "", nil, err
				}
			}
			return "", nil, errInvalidCurrentPassword
		}
		if _, err := s.pool.Exec(ctx, `UPDATE users SET password_failed_attempts = 0, password_locked_until = NULL WHERE id = $1`, p.UserID); err != nil {
			return "", nil, err
		}
	}
	u, err := s.passkeyUser(ctx, p.UserID)
	if err != nil {
		return "", nil, err
	}
	if len(u.creds) >= maxPasskeys {
		return "", nil, errPasskeyLimit
	}
	exclude := make([]protocol.CredentialDescriptor, len(u.creds))
	for i, c := range u.creds {
		exclude[i] = c.Descriptor()
	}
	opts, data, err := s.webauthn.BeginRegistration(u,
		webauthn.WithExclusions(exclude),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		}))
	if err != nil {
		return "", nil, err
	}
	id, err := s.saveCeremony(ctx, "add:"+p.UserID.String(), data)
	return id, opts, err
}

// FinishPasskey stores the new passkey.
func (s *Service) FinishPasskey(ctx context.Context, p Principal, ceremony, name string, response []byte) (Passkey, error) {
	var out Passkey
	if s.webauthn == nil {
		return out, errPasskeyOff
	}
	data, err := s.takeCeremony(ctx, "add:"+p.UserID.String(), ceremony)
	if err != nil {
		return out, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(response))
	if err != nil {
		return out, errPasskeyFailed
	}
	u, err := s.passkeyUser(ctx, p.UserID)
	if err != nil {
		return out, err
	}
	cred, err := s.webauthn.CreateCredential(u, data, parsed)
	if err != nil {
		s.log.Info().Err(err).Msg("identity: passkey registration refused")
		return out, errPasskeyFailed
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return out, err
	}
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) {
		name = ""
	}
	if r := []rune(name); len(r) > maxPasskeyName {
		name = string(r[:maxPasskeyName])
	}
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO passkeys (user_id, credential_id, credential, name, created_at)
			VALUES ($1, $2, $3::jsonb, $4, $5) RETURNING id, name, created_at`,
			p.UserID, cred.ID, string(raw), name, s.clock.Now()).Scan(&out.ID, &out.Name, &out.CreatedAt)
		if _, dup := db.IsUniqueViolation(err); dup {
			return errPasskeyExists
		}
		if err != nil {
			return err
		}
		return audit.Write(ctx, tx, p.UserID, "auth.passkey_add", "user:"+p.UserID.String(), nil)
	})
	if err == nil {
		s.notifySecurity(ctx, p.UserID, "passkey")
	}
	return out, err
}

// Passkeys lists the caller's passkeys.
func (s *Service) Passkeys(ctx context.Context, userID uuid.UUID) ([]Passkey, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, created_at, last_used_at FROM passkeys WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Passkey])
}

// RemovePasskey deletes one of the caller's passkeys.
func (s *Service) RemovePasskey(ctx context.Context, userID, id uuid.UUID) error {
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM passkeys WHERE id = $1 AND user_id = $2`, id, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errPasskeyUnknown
		}
		return audit.Write(ctx, tx, userID, "auth.passkey_remove", "user:"+userID.String(), nil)
	})
}

// --- sign-in ----------------------------------------------------------------

// BeginPasskeyLogin starts a sign-in; the device offers its own passkeys.
func (s *Service) BeginPasskeyLogin(ctx context.Context) (string, *protocol.CredentialAssertion, error) {
	if s.webauthn == nil {
		return "", nil, errPasskeyOff
	}
	opts, data, err := s.webauthn.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	id, err := s.saveCeremony(ctx, "login", data)
	return id, opts, err
}

// FinishPasskeyLogin signs in the owner of the passkey that answered.
func (s *Service) FinishPasskeyLogin(ctx context.Context, ceremony string, response []byte) (TokenPair, error) {
	if s.webauthn == nil {
		return TokenPair{}, errPasskeyOff
	}
	data, err := s.takeCeremony(ctx, "login", ceremony)
	if err != nil {
		return TokenPair{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(response))
	if err != nil {
		return TokenPair{}, errPasskeyFailed
	}
	var userID uuid.UUID
	_, cred, err := s.webauthn.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		id, err := uuid.FromBytes(handle)
		if err != nil {
			return nil, err
		}
		userID = id
		return s.passkeyUser(ctx, id)
	}, data, parsed)
	if err != nil || cred.Authenticator.CloneWarning {
		s.log.Info().AnErr("cause", err).Msg("identity: passkey sign-in refused")
		return TokenPair{}, errPasskeyFailed
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return TokenPair{}, err
	}
	var pair TokenPair
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE passkeys SET credential = $3::jsonb, last_used_at = $4
			WHERE credential_id = $1 AND user_id = $2`, cred.ID, userID, string(raw), s.clock.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errPasskeyFailed
		}
		pair, err = s.startSession(ctx, tx, userID, "passkey")
		return err
	})
	return pair, err
}
