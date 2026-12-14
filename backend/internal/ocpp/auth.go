package ocpp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// pathPrefix is where chargers connect: /ocpp/{chargerIdentity}.
const pathPrefix = "/ocpp/"

// identityPattern is the chargers.identity column's format. It is checked on
// the escaped path, so any percent-encoding ("%2e%2e", "%2F"), a trailing
// slash or a further path segment can never match: there is no decoding or
// normalisation step to trick. The match against the database is exact
// (case-sensitive).
var identityPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// Auth-failure limiter (per client IP, in Redis).
const (
	authFailPrefix = "ebc:ocpp:authfail:"
	authFailLimit  = 20
	authFailWindow = 10 * time.Minute
	redisTimeout   = time.Second
	authTimeout    = 10 * time.Second
)

// chargerRow is what the upgrade needs to know about the charger.
type chargerRow struct {
	id                 uuid.UUID
	enabled, simulated bool
}

// refusal is an HTTP answer to a refused upgrade. Bodies are the bare status
// text, the same for every cause that shares a status.
type refusal struct {
	status     int
	retryAfter time.Duration
}

func refuse(w http.ResponseWriter, f refusal) {
	if f.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Enebula OCPP", charset="UTF-8"`)
	}
	if f.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((f.retryAfter+time.Second-1)/time.Second)))
	}
	http.Error(w, http.StatusText(f.status), f.status)
}

// admission is an accepted upgrade request.
type admission struct {
	charger   chargerRow
	identity  string
	clientIP  string
	userAgent string
}

// admit runs every check that happens before the WebSocket upgrade, in this
// order: path, subprotocol, charger lookup, the auth-failure limiter (no
// password work for a blocked key), transport security, credentials, then
// the charger's own state. Unknown identity and wrong password do the same
// work (one charger lookup, one limiter read, one bcrypt comparison) and get
// the same 401.
//
// The limiter key is the client IP plus the charger id for a known identity
// (chargers behind one NAT do not block each other), or the IP plus
// "unknown" for any unknown identity (never the identity string itself).
func (g *Gateway) admit(r *http.Request) (admission, *refusal) {
	ctx, cancel := context.WithTimeout(r.Context(), authTimeout)
	defer cancel()

	escaped := r.URL.EscapedPath()
	identity, ok := strings.CutPrefix(escaped, pathPrefix)
	if !ok || !identityPattern.MatchString(identity) || r.Method != http.MethodGet {
		return admission{}, &refusal{status: http.StatusNotFound}
	}
	if !offersSubprotocol(r, subprotocolOCPP16) {
		return admission{}, &refusal{status: http.StatusBadRequest}
	}
	ch, lookupErr := g.lookupCharger(ctx, identity)
	if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
		g.log.Error().Err(lookupErr).Msg("ocpp: charger lookup failed")
		return admission{}, &refusal{status: http.StatusServiceUnavailable}
	}
	known := lookupErr == nil
	ip := g.clientIP(r)
	limitKey := authFailPrefix + ip + ":unknown"
	if known {
		limitKey = authFailPrefix + ip + ":" + ch.id.String()
	}
	if wait, blocked := g.authBlocked(ctx, limitKey); blocked {
		return admission{}, &refusal{status: http.StatusTooManyRequests, retryAfter: wait}
	}
	if !g.secureTransport(r) {
		// Counted, so refused requests cannot grow charger_events without bound.
		g.authFailed(limitKey)
		if known {
			g.recordRefusal(ch, identity, "insecure_transport_refused")
		}
		return admission{}, &refusal{status: http.StatusForbidden}
	}

	user, password, hasAuth := r.BasicAuth()
	if !hasAuth {
		return admission{}, &refusal{status: http.StatusUnauthorized}
	}
	// Always one bcrypt comparison (the verifier uses a dummy hash for an
	// unknown identity), even when the username is not the path identity.
	good, err := g.verifier.VerifyChargerPassword(ctx, identity, password)
	if err != nil {
		g.log.Error().Err(err).Msg("ocpp: password check failed")
		return admission{}, &refusal{status: http.StatusServiceUnavailable}
	}
	if !good || user != identity || !known {
		g.authFailed(limitKey)
		if known {
			g.recordRefusal(ch, identity, "auth_failed")
		} else {
			// Never store or log an unknown identity: only how many there were.
			n := g.unknownAuthFailures.Add(1)
			g.log.Warn().Int64("unknown_identity_failures", n).Msg("ocpp: authentication failed for an unknown charger")
		}
		return admission{}, &refusal{status: http.StatusUnauthorized}
	}
	if !ch.enabled {
		g.recordRefusal(ch, identity, "disabled_refused")
		return admission{}, &refusal{status: http.StatusForbidden}
	}
	if ch.simulated && !g.cfg.AllowSimulatedChargers {
		g.recordRefusal(ch, identity, "simulated_refused")
		return admission{}, &refusal{status: http.StatusForbidden}
	}
	return admission{charger: ch, identity: identity, clientIP: ip, userAgent: cleanText(r.UserAgent(), 200)}, nil
}

func (g *Gateway) lookupCharger(ctx context.Context, identity string) (chargerRow, error) {
	var ch chargerRow
	err := g.pool.QueryRow(ctx, `SELECT id, enabled, is_simulated FROM chargers WHERE identity = $1`, identity).
		Scan(&ch.id, &ch.enabled, &ch.simulated)
	return ch, err
}

// recordRefusal writes a charger_events row about a refused connection of a
// KNOWN charger (identity is the stored one, checked against the pattern).
// No credentials or request data are stored.
func (g *Gateway) recordRefusal(ch chargerRow, identity, action string) {
	id := ch.id
	g.events.add(eventRow{chargerID: &id, identity: identity, direction: "in", action: action,
		payload: []byte(`{}`), simulated: ch.simulated})
}

func offersSubprotocol(r *http.Request, want string) bool {
	for _, p := range websocket.Subprotocols(r) {
		if p == want {
			return true
		}
	}
	return false
}

// remoteAddr is the TCP peer's address.
func remoteAddr(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

func (g *Gateway) fromTrustedProxy(r *http.Request) bool {
	a, ok := remoteAddr(r)
	if !ok {
		return false
	}
	for _, p := range g.cfg.OCPPTrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientIP is the charger's address: the TCP peer, or, behind a trusted
// proxy, the right-most valid X-Forwarded-For entry (the one the proxy
// added). Only the IP is kept, never a port.
func (g *Gateway) clientIP(r *http.Request) string {
	peer, ok := remoteAddr(r)
	if !ok {
		return "unknown"
	}
	if g.fromTrustedProxy(r) {
		parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(parts) - 1; i >= 0; i-- {
			if a, err := netip.ParseAddr(strings.TrimSpace(parts[i])); err == nil {
				return a.Unmap().String()
			}
		}
	}
	return peer.String()
}

// secureTransport is the R80 rule. The gateway itself speaks plain HTTP (TLS
// ends at Nginx), so a plain upgrade is accepted only outside production, when
// OCPP_ALLOW_INSECURE is set (itself a production problem), or from a trusted
// proxy that says the charger's side was HTTPS.
func (g *Gateway) secureTransport(r *http.Request) bool {
	if !g.cfg.IsProduction() || g.cfg.OCPPAllowInsecure {
		return true
	}
	return g.fromTrustedProxy(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// authBlocked reports whether the limiter key has too many failures. No
// Redis, or a Redis error, allows the attempt (fail open: chargers must keep
// connecting). A counter found without an expiry (left by a failure between
// INCR and EXPIRE) is given one, so no block is ever permanent.
func (g *Gateway) authBlocked(ctx context.Context, key string) (time.Duration, bool) {
	if g.rdb == nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	n, err := g.rdb.Get(ctx, key).Int()
	if errors.Is(err, redis.Nil) {
		return 0, false
	}
	if err != nil {
		g.log.Warn().Err(err).Msg("ocpp: auth-failure limiter unavailable; allowing the attempt")
		return 0, false
	}
	if n < authFailLimit {
		return 0, false
	}
	ttl, err := g.rdb.PTTL(ctx, key).Result()
	if err == nil && ttl < 0 { // -1: no expiry
		_ = g.rdb.PExpire(ctx, key, authFailWindow).Err()
		ttl = authFailWindow
	}
	if err != nil || ttl <= 0 {
		ttl = authFailWindow
	}
	return ttl, true
}

// authFailed counts one failure for key. INCR and the expiry (set only if
// the key has none, so the window starts at the first failure) run in one
// MULTI/EXEC: either both apply or neither does.
func (g *Gateway) authFailed(key string) {
	if g.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	_, err := g.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Incr(ctx, key)
		p.ExpireNX(ctx, key, authFailWindow)
		return nil
	})
	if err != nil {
		g.log.Warn().Err(err).Msg("ocpp: could not count an authentication failure")
	}
}
