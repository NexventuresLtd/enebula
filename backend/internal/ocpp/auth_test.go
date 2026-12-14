package ocpp

import (
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
)

// refusedWith dials and returns the HTTP answer of a refused upgrade.
func (h *harness) refusedWith(path string, header http.Header, protocols ...string) (int, string, http.Header) {
	h.t.Helper()
	ws, resp, err := h.raw(path, header, protocols...)
	if err == nil {
		_ = ws.Close()
		h.t.Fatalf("%s: upgrade was accepted", path)
	}
	require.NotNil(h.t, resp, "%s: %v", path, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

func TestUnregisteredCharger401(t *testing.T) {
	h := newHarness(t).start()
	status, body, hdr := h.refusedWith("/ocpp/GHOST-99", basic("GHOST-99", "whatever-password"))
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "Unauthorized\n", body)
	assert.Contains(t, hdr.Get("WWW-Authenticate"), "Basic")

	// Nothing is stored about an unknown identity, and it is never logged.
	h.flush()
	assert.Zero(t, h.count(`SELECT count(*) FROM charger_events`))
	assert.Zero(t, h.count(`SELECT count(*) FROM charger_connections`))
	assert.NotContains(t, h.logs.String(), "GHOST-99")
	assert.Contains(t, h.logs.String(), "unknown_identity_failures")
}

func TestWrongPassword401(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	status, body, hdr := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, "not-the-password"))
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "Unauthorized\n", body)
	assert.Contains(t, hdr.Get("WWW-Authenticate"), "Basic")

	h.flush()
	var payload string
	require.NoError(t, h.pool.QueryRow(h.ctx, `SELECT payload::text FROM charger_events
		WHERE charger_id = $1 AND action = 'auth_failed' AND direction = 'in' AND simulated`, f.id).Scan(&payload))
	assert.Equal(t, "{}", payload, "no credentials or request data stored")
	assert.NotContains(t, h.logs.String(), "not-the-password")
	assert.False(t, h.g.reg.current(f.id) != nil)
}

func TestAuth_UnknownIdentityAndWrongPasswordAnswerAlike(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	before := h.ver.n.Load()
	s1, b1, h1 := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, "wrong"))
	s2, b2, h2 := h.refusedWith("/ocpp/NO-SUCH-CP", basic("NO-SUCH-CP", "wrong"))
	assert.Equal(t, s1, s2)
	assert.Equal(t, b1, b2)
	assert.Equal(t, h1.Get("WWW-Authenticate"), h2.Get("WWW-Authenticate"))
	assert.Equal(t, int64(2), h.ver.n.Load()-before, "one password check each: the same work")

	// Missing credentials and a username other than the path identity are 401 too.
	s3, _, _ := h.refusedWith("/ocpp/"+f.identity, nil)
	assert.Equal(t, http.StatusUnauthorized, s3)
	s4, _, _ := h.refusedWith("/ocpp/"+f.identity, basic("SOMEONE-ELSE", f.password))
	assert.Equal(t, http.StatusUnauthorized, s4, "username must equal the identity")
}

func TestAuth_PathAndIdentityTricks(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	auth := basic(f.identity, f.password)
	for _, p := range []string{"/ocpp/", "/ocpp/" + f.identity + "/", "/ocpp/" + f.identity + "/x", "/ocpp/%2e%2e",
		"/ocpp/" + strings.Replace(f.identity, "-", "%2D", 1), "/ocpp//" + f.identity, "/other/" + f.identity,
		"/ocpp/a%20b", "/OCPP/" + f.identity} {
		status, _, _ := h.refusedWith(p, auth)
		assert.Equal(t, http.StatusNotFound, status, p)
	}
	// A case variant is another identity: unknown, so 401.
	lower := strings.ToLower(f.identity)
	status, _, _ := h.refusedWith("/ocpp/"+lower, basic(lower, f.password))
	assert.Equal(t, http.StatusUnauthorized, status)
	status, _, _ = h.refusedWith("/ocpp/"+lower, auth)
	assert.Equal(t, http.StatusUnauthorized, status)
}

func TestAuth_DisabledChargerRefused(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true, disabled: true})
	status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password))
	assert.Equal(t, http.StatusForbidden, status)
}

func TestSimulatedChargerRefusedWhenNotAllowed(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.AllowSimulatedChargers = false }).start()
	sim := h.charger(chargerOpt{simulated: true})
	status, _, _ := h.refusedWith("/ocpp/"+sim.identity, basic(sim.identity, sim.password))
	assert.Equal(t, http.StatusForbidden, status)
	h.flush()
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'simulated_refused'`, sim.id))

	real := h.charger(chargerOpt{})
	h.connect(real) // a real charger still connects
}

func TestAuth_WrongSubprotocolRefusedWithoutUpgrade(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	for _, protos := range [][]string{{"ocpp2.0.1"}, {"ocpp1.5", "soap"}} {
		status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password), protos...)
		assert.Equal(t, http.StatusBadRequest, status, protos)
	}
	// No subprotocol at all.
	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	_, resp, err := d.Dial("ws://"+h.g.Addr()+"/ocpp/"+f.identity, basic(f.identity, f.password))
	require.Error(t, err)
	require.NotNil(t, resp)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	h.flush()
	assert.Zero(t, h.count(`SELECT count(*) FROM charger_connections`))
}

func TestAuth_PlainWebSocketInProduction(t *testing.T) {
	prod := func(c *config.Config) { c.Env = "production"; c.AllowSimulatedChargers = false }
	h := newHarness(t, prod).start()
	f := h.charger(chargerOpt{})
	auth := basic(f.identity, f.password)

	status, _, _ := h.refusedWith("/ocpp/"+f.identity, auth)
	assert.Equal(t, http.StatusForbidden, status, "plain ws from a non-proxy is refused in production")
	hdr := auth.Clone()
	hdr.Set("X-Forwarded-Proto", "http")
	status, _, _ = h.refusedWith("/ocpp/"+f.identity, hdr)
	assert.Equal(t, http.StatusForbidden, status)
	h.flush()
	assert.Equal(t, 2, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'insecure_transport_refused'`, f.id))
	_, _, _ = h.refusedWith("/ocpp/UNKNOWN-CP", basic("UNKNOWN-CP", "x"))
	h.flush()
	assert.Equal(t, 2, h.count(`SELECT count(*) FROM charger_events`), "nothing for an unknown identity")

	hdr.Set("X-Forwarded-Proto", "https") // from 127.0.0.1, a trusted proxy by default
	ws, resp, err := h.raw("/ocpp/"+f.identity, hdr)
	require.NoError(t, err)
	_ = resp.Body.Close()
	_ = ws.Close()

	// The same header from an address that is not a trusted proxy is refused.
	h2 := newHarness(t, prod, func(c *config.Config) {
		c.OCPPTrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	}).start()
	f2 := h2.charger(chargerOpt{})
	hdr2 := basic(f2.identity, f2.password)
	hdr2.Set("X-Forwarded-Proto", "https")
	status, _, _ = h2.refusedWith("/ocpp/"+f2.identity, hdr2)
	assert.Equal(t, http.StatusForbidden, status)

	// OCPP_ALLOW_INSECURE (itself a production problem) lets it through.
	h3 := newHarness(t, prod, func(c *config.Config) { c.OCPPAllowInsecure = true }).start()
	f3 := h3.charger(chargerOpt{})
	h3.connect(f3)
}

func TestAuth_FailureLimiter(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	for i := 0; i < authFailLimit; i++ {
		status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, "wrong"))
		require.Equal(t, http.StatusUnauthorized, status, i)
	}
	before := h.ver.n.Load()
	status, _, hdr := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, f.password))
	assert.Equal(t, http.StatusTooManyRequests, status, "blocked even with the right password")
	assert.NotEmpty(t, hdr.Get("Retry-After"))
	assert.Equal(t, before, h.ver.n.Load(), "no password work for a blocked address")
	assert.True(t, h.mr.Exists(authFailPrefix+"127.0.0.1:"+f.id.String()))

	// After the window the address may try again.
	h.mr.FastForward(authFailWindow + time.Second)
	h.connect(f)
}

func TestAuth_LimiterFailsOpenWithoutRedis(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	h.mr.Close() // Redis is down
	status, _, _ := h.refusedWith("/ocpp/"+f.identity, basic(f.identity, "wrong"))
	assert.Equal(t, http.StatusUnauthorized, status, "still a normal 401, not a 5xx")
	h.connect(f)
	assert.Contains(t, h.logs.String(), "limiter unavailable")

	h2 := newHarness(t)
	h2.g.rdb = nil // no Redis configured at all
	h2.start()
	f2 := h2.charger(chargerOpt{simulated: true})
	for i := 0; i < authFailLimit+2; i++ {
		status, _, _ := h2.refusedWith("/ocpp/"+f2.identity, basic(f2.identity, "wrong"))
		require.Equal(t, http.StatusUnauthorized, status)
	}
	h2.connect(f2)
}

func TestAuth_ClientIPBehindTrustedProxy(t *testing.T) {
	h := newHarness(t)
	r, _ := http.NewRequest(http.MethodGet, "/ocpp/X", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Add("X-Forwarded-For", "203.0.113.9, 198.51.100.7")
	assert.Equal(t, "198.51.100.7", h.g.clientIP(r), "the proxy's own entry, not a client-supplied one")
	r.RemoteAddr = "192.0.2.1:5555" // not a proxy: the header is ignored
	assert.Equal(t, "192.0.2.1", h.g.clientIP(r))
	r.RemoteAddr = "[::ffff:127.0.0.1]:1"
	r.Header.Set("X-Forwarded-For", "garbage")
	assert.Equal(t, "127.0.0.1", h.g.clientIP(r))
}
