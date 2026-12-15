package realtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/enebula/charge/internal/identity"
)

// DefaultTicketTTL is how long an unused ticket stays valid.
const DefaultTicketTTL = 30 * time.Second

// ticketKeyPrefix namespaces tickets in the shared Redis (DB 7, ebc:).
const ticketKeyPrefix = "ebc:ws:ticket:"

// ticketLen is the length of a ticket: 32 random bytes, base64url.
var ticketLen = base64.RawURLEncoding.EncodedLen(32)

// ErrInvalidTicket: unknown, expired, already used or malformed.
var ErrInvalidTicket = errors.New("realtime: invalid ticket")

// Tickets issues and consumes single-use socket tickets. Redis holds only a
// hash of each ticket (a dump of Redis yields no usable ticket), bound to
// the user and role it was issued to.
type Tickets struct {
	rdb *redis.Client
	ttl time.Duration
}

// NewTickets builds the ticket store; ttl <= 0 means DefaultTicketTTL.
func NewTickets(rdb *redis.Client, ttl time.Duration) (*Tickets, error) {
	if rdb == nil {
		return nil, errors.New("realtime: tickets need Redis")
	}
	if ttl <= 0 {
		ttl = DefaultTicketTTL
	}
	return &Tickets{rdb: rdb, ttl: ttl}, nil
}

// TTL is the tickets' lifetime.
func (t *Tickets) TTL() time.Duration { return t.ttl }

func ticketKey(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return ticketKeyPrefix + hex.EncodeToString(sum[:])
}

// Issue creates a ticket for p. The ticket itself is returned once and
// never stored or logged.
func (t *Tickets) Issue(ctx context.Context, p identity.Principal) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("realtime: ticket entropy: %w", err)
	}
	ticket := base64.RawURLEncoding.EncodeToString(b)
	ok, err := t.rdb.SetNX(ctx, ticketKey(ticket), fmt.Sprintf("%s|%s|%d", p.UserID, p.Role, p.TokenVersion), t.ttl).Result()
	if err != nil {
		return "", fmt.Errorf("realtime: storing ticket: %w", err)
	}
	if !ok {
		return "", errors.New("realtime: ticket collision")
	}
	return ticket, nil
}

// Consume redeems a ticket (GETDEL: at most once, even under concurrency)
// and returns the user, role and token version it was issued to (no
// organization: the caller reads the current principal).
func (t *Tickets) Consume(ctx context.Context, ticket string) (identity.Principal, error) {
	if len(ticket) != ticketLen || strings.Trim(ticket, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return identity.Principal{}, ErrInvalidTicket
	}
	v, err := t.rdb.GetDel(ctx, ticketKey(ticket)).Result()
	if errors.Is(err, redis.Nil) {
		return identity.Principal{}, ErrInvalidTicket
	}
	if err != nil {
		return identity.Principal{}, fmt.Errorf("realtime: reading ticket: %w", err)
	}
	parts := strings.Split(v, "|")
	if len(parts) != 3 {
		return identity.Principal{}, ErrInvalidTicket
	}
	id, perr := uuid.Parse(parts[0])
	version, verr := strconv.Atoi(parts[2])
	if perr != nil || verr != nil {
		return identity.Principal{}, ErrInvalidTicket
	}
	return identity.Principal{UserID: id, Role: identity.Role(parts[1]), TokenVersion: version}, nil
}
