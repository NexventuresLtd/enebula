package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
)

// Token lifetimes.
const (
	AccessTTL  = 15 * time.Minute
	RefreshTTL = config.RefreshTokenLifetime
)

// TokenPair is what a successful sign-in or refresh yields. On the web the
// refresh token goes into the ebc_rt cookie and is left out of the JSON body.
type TokenPair struct {
	AccessToken, RefreshToken string
	ExpiresIn                 int // access token lifetime in seconds
}

// accessClaims are the access JWT's claims: sub (user id), role, org
// (optional), tv (token version, optional), iat and exp.
type accessClaims struct {
	Role string `json:"role"`
	Org  string `json:"org,omitempty"`
	TV   int    `json:"tv,omitempty"` // users.token_version at issue (absent = 0)
	jwt.RegisteredClaims
}

// tokens issues and verifies HS256 access JWTs using the injected clock.
type tokens struct {
	key   []byte
	clock clock.Clock
}

var errBadToken = errors.New("identity: invalid access token")

func (t tokens) issue(p Principal) (string, error) {
	now := t.clock.Now().Truncate(time.Second)
	c := accessClaims{
		Role: string(p.Role),
		TV:   p.TokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   p.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTTL)),
		},
	}
	if p.OrgID != nil {
		c.Org = p.OrgID.String()
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(t.key)
}

// parse verifies signature (HS256 only: alg=none and every other algorithm
// are refused before the key is used), expiry (required), iat not in the
// future, and nbf if present, all against the injected clock, then checks
// the claims' shape.
func (t tokens) parse(s string) (Principal, error) {
	var c accessClaims
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(t.clock.Now),
	)
	if _, err := parser.ParseWithClaims(s, &c, func(*jwt.Token) (any, error) { return t.key, nil }); err != nil {
		return Principal{}, errBadToken
	}
	if c.IssuedAt == nil {
		return Principal{}, errBadToken
	}
	id, err := uuid.Parse(c.Subject)
	if err != nil {
		return Principal{}, errBadToken
	}
	p := Principal{UserID: id, Role: Role(c.Role), TokenVersion: c.TV}
	if !validRole(p.Role) || c.TV < 0 {
		return Principal{}, errBadToken
	}
	if c.Org != "" {
		org, err := uuid.Parse(c.Org)
		if err != nil {
			return Principal{}, errBadToken
		}
		p.OrgID = &org
	}
	return p, nil
}

// newRefreshToken returns an opaque refresh token (32 random bytes,
// base64url) and the SHA-256 that is stored in its place.
func newRefreshToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	return tok, hashRefresh(tok), nil
}

func hashRefresh(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}
