// Package qr issues the opaque tokens printed on station and connector
// stickers. A token is 32 random bytes, base64url without padding (43
// characters); only its SHA-256 is stored, so the plain token exists only
// in the response that issues it. A target has at most one live token
// (qr_tokens_one_live_per_*); regenerating revokes the old one in the same
// transaction, and a revoked token resolves exactly like an unknown one.
package qr

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
)

// Kind is what a token identifies.
type Kind string

// The token kinds (qr_tokens_kind_valid).
const (
	KindStation   Kind = "station"
	KindConnector Kind = "connector"
)

// Target is what a token resolves to. A station token identifies a station
// (any of its connectors may be chosen when charging); a connector token one
// connector.
type Target struct {
	Kind Kind
	ID   uuid.UUID
}

// Errors.
var (
	// ErrNotFound: an unknown, malformed or revoked token, or an unknown
	// target. Callers must not tell these apart to a client.
	ErrNotFound = errors.New("qr: not found")
	// ErrConflict: Issue on a target that already has a live token (use
	// Regenerate).
	ErrConflict = errors.New("qr: target already has a live token")
	// ErrInvalidKind: neither station nor connector.
	ErrInvalidKind = errors.New("qr: kind must be station or connector")
)

const (
	tokenBytes = 32
	tokenLen   = 43 // base64url, no padding, of 32 bytes
)

// tokenEncoding decodes strictly: no padding, no stray trailing bits.
var tokenEncoding = base64.RawURLEncoding.Strict()

// targetColumn is the qr_tokens column and the table it references, per
// kind; both come from this fixed map, never from input.
var targetColumn = map[Kind]struct{ column, table string }{
	KindStation:   {"station_id", "stations"},
	KindConnector: {"connector_id", "connectors"},
}

// Options configure the service.
type Options struct {
	Pool *pgxpool.Pool
}

// Service issues and resolves tokens.
type Service struct {
	pool *pgxpool.Pool
}

// NewService builds the service.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil {
		return nil, errors.New("qr: a database pool is required")
	}
	return &Service{pool: o.Pool}, nil
}

// QRURL is the URL a sticker encodes: publicBase + "/c/" + token.
func QRURL(publicBase, token string) string {
	return strings.TrimRight(publicBase, "/") + "/c/" + token
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func newToken() (token string, hash []byte, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("qr: random token: %w", err)
	}
	token = tokenEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

// wellFormed: exactly 43 base64url characters decoding to 32 bytes.
func wellFormed(token string) bool {
	if len(token) != tokenLen {
		return false
	}
	for i := 0; i < len(token); i++ {
		switch b := token[i]; {
		case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9', b == '-', b == '_':
		default:
			return false
		}
	}
	raw, err := tokenEncoding.DecodeString(token)
	return err == nil && len(raw) == tokenBytes
}

// Issue creates the first token of a target. A target that already has a
// live token is ErrConflict; an unknown target ErrNotFound.
func (s *Service) Issue(ctx context.Context, kind Kind, targetID uuid.UUID) (string, error) {
	var token string
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		token, err = insertToken(ctx, tx, kind, targetID, nil)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// Regenerate revokes the target's live token, if any, and issues a new one,
// in one transaction.
func (s *Service) Regenerate(ctx context.Context, kind Kind, targetID uuid.UUID) (string, error) {
	return s.regenerate(ctx, kind, targetID, uuid.Nil)
}

// RegenerateBy is Regenerate on behalf of actor, recorded in audit_logs
// (action qr.issue, target kind:id) in the same transaction. The token is
// never part of the record.
func (s *Service) RegenerateBy(ctx context.Context, kind Kind, targetID, actor uuid.UUID) (string, error) {
	return s.regenerate(ctx, kind, targetID, actor)
}

func (s *Service) regenerate(ctx context.Context, kind Kind, targetID, actor uuid.UUID) (string, error) {
	col, ok := targetColumn[kind]
	if !ok {
		return "", ErrInvalidKind
	}
	var token string
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the target so concurrent regenerations take turns (the second
		// then revokes the first's token instead of colliding with it).
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM `+col.table+` WHERE id = $1 FOR NO KEY UPDATE`, targetID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE qr_tokens SET revoked_at = now()
			WHERE kind = $1 AND `+col.column+` = $2 AND revoked_at IS NULL`, string(kind), targetID); err != nil {
			return err
		}
		var by *uuid.UUID
		if actor != uuid.Nil {
			by = &actor
		}
		if token, err = insertToken(ctx, tx, kind, targetID, by); err != nil {
			return err
		}
		if actor == uuid.Nil {
			return nil
		}
		return audit.Write(ctx, tx, actor, "qr.issue", string(kind)+":"+targetID.String(),
			map[string]string{"kind": string(kind), "target_id": targetID.String()})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func insertToken(ctx context.Context, q db.Querier, kind Kind, targetID uuid.UUID, by *uuid.UUID) (string, error) {
	col, ok := targetColumn[kind]
	if !ok {
		return "", ErrInvalidKind
	}
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	_, err = q.Exec(ctx, `INSERT INTO qr_tokens (kind, `+col.column+`, token_hash, created_by)
		VALUES ($1, $2, $3, $4)`, string(kind), targetID, hash, by)
	if _, dup := db.IsUniqueViolation(err); dup {
		return "", ErrConflict
	}
	if _, fk := db.IsForeignKeyViolation(err); fk {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("qr: issue: %w", err)
	}
	return token, nil
}

// Resolve returns the target of a live token. Unknown, malformed and revoked
// tokens are all ErrNotFound; a malformed one never reaches the database.
func (s *Service) Resolve(ctx context.Context, token string) (Target, error) {
	return resolve(ctx, s.pool, token)
}

func resolve(ctx context.Context, q db.Querier, token string) (Target, error) {
	if !wellFormed(token) {
		return Target{}, ErrNotFound
	}
	var (
		kind               string
		station, connector *uuid.UUID
	)
	err := q.QueryRow(ctx, `SELECT kind, station_id, connector_id FROM qr_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL`, hashToken(token)).Scan(&kind, &station, &connector)
	if errors.Is(err, pgx.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("qr: resolve: %w", err)
	}
	switch {
	case Kind(kind) == KindStation && station != nil:
		return Target{Kind: KindStation, ID: *station}, nil
	case Kind(kind) == KindConnector && connector != nil:
		return Target{Kind: KindConnector, ID: *connector}, nil
	}
	return Target{}, ErrNotFound // impossible under qr_tokens_target_matches_kind
}
