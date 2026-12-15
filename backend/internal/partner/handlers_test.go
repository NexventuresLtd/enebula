package partner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/partner"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

// now is 12:00 in Kigali (UTC+2) on Wednesday 16 December 2026.
var now = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

type noSMS struct{}

func (noSMS) Send(context.Context, string, string) error { return nil }

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	ids  *identity.Service
	st   *stations.Service
	app  *fiber.App
	seq  int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := dbtest.New(t)
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	logger := zerolog.Nop()
	clk := clock.NewFake(now)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789"}
	ids, err := identity.NewService(identity.Options{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Sender: noSMS{},
		Logger: &logger, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	st, err := stations.NewService(stations.Options{Pool: pool, Clock: clk, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	svc, err := partner.NewService(partner.Options{Pool: pool, Clock: clk, Stations: st, OfflineAfter: 90 * time.Second})
	require.NoError(t, err)
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clk, Logger: &logger},
		identity.Mount(ids), partner.Mount(svc))
	return &env{t: t, ctx: context.Background(), pool: pool, clk: clk, ids: ids, st: st, app: app}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, sql, args...)
	require.NoError(e.t, err)
}

func (e *env) token(role identity.Role, org *uuid.UUID) string {
	e.t.Helper()
	e.seq++
	email := fmt.Sprintf("staff-%d@example.test", e.seq)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(e.t, err)
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3) RETURNING id`, email, role, string(hash)).Scan(&id))
	if org != nil {
		e.exec(`INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, $3)`, *org, id, role)
	}
	pair, err := e.ids.StaffLogin(e.ctx, email, "correct horse battery")
	require.NoError(e.t, err)
	return pair.AccessToken
}

// hotel is one organization with a station and a two-connector charger.
type hotel struct {
	org     uuid.UUID
	charger stations.Charger
	token   string
}

func (e *env) hotel(name string) hotel {
	e.t.Helper()
	org, err := e.st.CreateOrganization(e.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(e.t, err)
	lat, lng := -1.9441, 30.0619
	st, err := e.st.CreateStation(e.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org.ID, Name: name + " Station", Lat: &lat, Lng: &lng})
	require.NoError(e.t, err)
	ch, _, err := e.st.CreateCharger(e.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: strings.ToUpper(name) + "-01", Protocol: "ocpp1.6", RatedKW: 7,
		Connectors: []stations.ConnectorInput{{ConnectorNo: 1, Type: stations.ConnectorGBTAC},
			{ConnectorNo: 2, Type: stations.ConnectorGBTAC}}})
	require.NoError(e.t, err)
	return hotel{org: org.ID, charger: ch, token: e.token(identity.RolePartnerAdmin, &org.ID)}
}

func (e *env) customer(phone string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx,
		`INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id`, phone).Scan(&id))
	return id
}

// terms are the brief's: 10 kWh cost 3500 and owe 1770 + 500 + 1050 = 3320.
var terms = tariff.Snapshot{SellPerKWh: 350, BuyPerKWh: 150, HostFeePerSession: 500, VATBps: 1800, RevenueShareBps: 3000}

type row struct {
	user      uuid.UUID
	state     string // default completed
	stopped   time.Time
	terms     tariff.Snapshot // default terms
	unbilled  int64
	simulated bool
}

// session inserts a 10 kWh session costing 3500 on the hotel's connector 1.
func (e *env) session(h hotel, r row) uuid.UUID {
	e.t.Helper()
	if r.state == "" {
		r.state = "completed"
	}
	if r.terms == (tariff.Snapshot{}) {
		r.terms = terms
	}
	var stopped *time.Time
	started := now.Add(-time.Hour)
	if !r.stopped.IsZero() {
		stopped, started = &r.stopped, r.stopped.Add(-time.Hour)
	}
	var id uuid.UUID
	require.NoError(e.t, e.pool.QueryRow(e.ctx, `INSERT INTO charging_sessions (user_id, connector_id, state, energy_wh,
		cost_rwf, unbilled_rwf, tariff_snapshot, simulated, started_at, stopped_at, created_at)
		VALUES ($1, $2, $3, 10000, 3500, $4, $5, $6, $7, $8, $7) RETURNING id`,
		r.user, h.charger.Connectors[0].ID, r.state, r.unbilled, r.terms, r.simulated, started, stopped).Scan(&id))
	return id
}

func (e *env) get(path, token string) (int, string, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/partner"+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := e.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	require.NoError(e.t, err)
	defer func() { _ = res.Body.Close() }()
	var raw json.RawMessage
	require.NoError(e.t, json.NewDecoder(res.Body).Decode(&raw))
	var body map[string]any
	require.NoError(e.t, json.Unmarshal(raw, &body))
	return res.StatusCode, string(raw), body
}

func (e *env) list(path, token string) []map[string]any {
	e.t.Helper()
	code, raw, body := e.get(path, token)
	require.Equal(e.t, 200, code, raw)
	out := []map[string]any{}
	items, ok := body["data"].([]any)
	require.True(e.t, ok, "data is a list: %s", raw)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

func (e *env) summary(token string) map[string]any {
	e.t.Helper()
	code, raw, body := e.get("/summary", token)
	require.Equal(e.t, 200, code, raw)
	return body["data"].(map[string]any)
}

func counts(sum map[string]any) [4]int {
	var out [4]int
	for i, p := range []string{"today", "week", "month", "year"} {
		out[i] = int(sum[p].(map[string]any)["sessions"].(float64))
	}
	return out
}

func amounts(m map[string]any) [4]int {
	return [4]int{int(m["utility_rwf"].(float64)), int(m["host_fee_rwf"].(float64)),
		int(m["revenue_share_rwf"].(float64)), int(m["total_rwf"].(float64))}
}

func TestPartnerCannotSeeOtherOrg(t *testing.T) {
	e := newEnv(t)
	a, b := e.hotel("Alpha"), e.hotel("Bravo")
	cust := e.customer("+250788000123")
	mine := e.session(a, row{user: cust, stopped: now.Add(-time.Hour)})
	e.session(b, row{user: cust, stopped: now.Add(-time.Hour)})
	e.session(b, row{user: cust, state: "charging"})

	got := e.list("/sessions", a.token)
	require.Len(t, got, 1)
	assert.Equal(t, mine.String(), got[0]["id"])
	ch := e.list("/chargers", a.token)
	require.Len(t, ch, 1)
	assert.Equal(t, "ALPHA-01", ch[0]["identity"])
	assert.Equal(t, [4]int{1, 1, 1, 1}, counts(e.summary(a.token)))
	for _, p := range []string{"/summary", "/chargers", "/sessions"} {
		_, raw, _ := e.get(p, a.token)
		assert.NotContains(t, strings.ToLower(raw), "bravo", p)
	}

	// A partner with no organization sees nothing.
	none := e.token(identity.RolePartnerStaff, nil)
	assert.Empty(t, e.list("/sessions", none))
	assert.Empty(t, e.list("/chargers", none))
	assert.Equal(t, [4]int{}, counts(e.summary(none)))

	// Enebula admins see the network; roles without partner:read do not pass.
	assert.Len(t, e.list("/chargers", e.token(identity.RoleSuperAdmin, nil)), 2)
	support := e.token(identity.RoleSupportAgent, nil)
	for _, p := range []string{"/summary", "/chargers", "/sessions"} {
		code, _, _ := e.get(p, "")
		assert.Equal(t, 401, code, p)
		code, _, _ = e.get(p, support)
		assert.Equal(t, 403, code, p)
	}
}

func TestPartnerResponsesNeverContainSellPrice(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	e.session(h, row{user: cust, stopped: now.Add(-time.Hour)})
	e.session(h, row{user: cust, state: "charging"})

	// Exactly the documented fields, so a new one must be added here on purpose.
	allowed := map[string]bool{}
	for _, k := range strings.Fields(`as_of timezone today week month year from sessions energy_wh utility_rwf
		host_fee_rwf revenue_share_rwf total_rwf simulated id identity name station_id station_name rated_kw online
		last_seen_at connectors connector_no type status active_session state customer_phone started_at
		charger_identity charger_name billing stop_reason stopped_at created_at`) {
		allowed[k] = true
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				assert.True(t, allowed[k], "%s has undocumented field %q", path, k)
				walk(path+"."+k, y)
			}
		case []any:
			for _, y := range x {
				walk(path, y)
			}
		case float64:
			assert.NotContains(t, []float64{350, 3500, 3000}, x, "%s is the sell price, cost or share rate", path)
		}
	}
	for _, p := range []string{"/summary", "/chargers", "/sessions"} {
		_, raw, body := e.get(p, h.token)
		walk(p, body["data"])
		for _, s := range []string{"cost", "sell", "price", "bps", "snapshot", "tariff"} {
			assert.NotContains(t, raw, s, p)
		}
	}
}

func TestPeriodBoundaries_KigaliMidnight(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return v
	}
	for _, s := range []string{
		"2026-12-15T22:30:00Z", // 00:30 Wednesday in Kigali: today
		"2026-12-15T21:59:59Z", // Tuesday: this week
		"2026-12-13T22:00:00Z", // Monday 00:00: this week
		"2026-12-13T21:59:59Z", // Sunday: this month
		"2026-11-30T22:00:00Z", // 1 December 00:00: this month
		"2026-11-30T21:59:59Z", // November: this year
		"2025-12-31T22:00:00Z", // 1 January 00:00: this year
		"2025-12-31T21:59:59Z", // last year: nowhere
	} {
		e.session(h, row{user: cust, stopped: at(s)})
	}
	assert.Equal(t, [4]int{1, 3, 5, 7}, counts(e.summary(h.token)))

	// 22:30 UTC is already the next Kigali day, on the injected clock too.
	e.clk.Set(at("2026-12-16T22:30:00Z"))
	e.session(h, row{user: cust, stopped: at("2026-12-16T22:10:00Z")})
	sum := e.summary(e.token(identity.RolePartnerAdmin, &h.org))
	assert.Equal(t, [4]int{1, 4, 6, 8}, counts(sum))
	assert.Equal(t, "2026-12-16T22:00:00Z", sum["today"].(map[string]any)["from"])
}

// The week holding 1 January starts before the year does.
func TestPeriodBoundaries_WeekAcrossNewYear(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	e.session(h, row{user: e.customer("+250788000123"), stopped: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)})
	e.clk.Set(time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC))
	assert.Equal(t, [4]int{0, 1, 0, 0}, counts(e.summary(e.token(identity.RolePartnerAdmin, &h.org))))
}

func TestRevenueShareSnapshotUsed(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	// Today's agreement is different from both sessions' terms.
	e.exec(`INSERT INTO partner_agreements (organization_id, buy_per_kwh, host_fee_per_session, revenue_share_bps, valid_from)
		VALUES ($1, 999, 999, 9999, $2)`, h.org, now.Add(-24*time.Hour))
	e.session(h, row{user: cust, stopped: now.Add(-time.Hour)})
	older := terms
	older.RevenueShareBps = 1000
	e.session(h, row{user: cust, stopped: now.Add(-2 * time.Hour), terms: older})

	got := e.list("/sessions", h.token)
	require.Len(t, got, 2)
	assert.Equal(t, [4]int{1770, 500, 1050, 3320}, amounts(got[0]["billing"].(map[string]any)))
	assert.Equal(t, [4]int{1770, 500, 350, 2620}, amounts(got[1]["billing"].(map[string]any)))
	assert.Equal(t, [4]int{3540, 1000, 1400, 5940}, amounts(e.summary(h.token)["today"].(map[string]any)))
}

// The utility amount uses the agreement's VAT as it was at authorization, not
// the customer tariff's (1800 here) and not a later agreement's.
func TestUtilityVAT_FromAgreementSnapshot(t *testing.T) {
	for _, c := range []struct {
		name     string
		vat      int
		old      bool // authorized before the snapshot had the field
		utility  int
		hasField bool
	}{
		{"differs from the tariff", 500, false, 1575, true},
		{"zero is a rate", 0, false, 1500, true},
		{"old snapshot uses vat_bps", 500, true, 1770, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			h := e.hotel("Alpha")
			agree := func(vat int, from time.Time) {
				e.exec(`INSERT INTO partner_agreements (organization_id, buy_per_kwh, host_fee_per_session,
					revenue_share_bps, vat_bps, valid_from) VALUES ($1, 150, 500, 3000, $2, $3)`, h.org, vat, from)
			}
			e.exec(`WITH t AS (INSERT INTO tariffs (name, scope, organization_id) VALUES ('T', 'organization', $1) RETURNING id)
				INSERT INTO tariff_versions (tariff_id, sell_per_kwh, vat_bps, max_session_minutes, max_session_wh, valid_from)
				SELECT id, 350, 1800, 240, 60000, $2 FROM t`, h.org, now.Add(-48*time.Hour))
			agree(c.vat, now.Add(-24*time.Hour))
			authorizedAt := now.Add(-2 * time.Hour)
			snap, err := tariff.Resolve(e.ctx, e.pool, h.charger.Connectors[0].ID, authorizedAt)
			require.NoError(t, err)
			if c.old {
				snap.UtilityVATBps = nil
			}
			id := e.session(h, row{user: e.customer("+250788000123"), stopped: now.Add(-time.Hour), terms: snap})
			var has bool
			require.NoError(t, e.pool.QueryRow(e.ctx,
				`SELECT tariff_snapshot ? 'utility_vat_bps' FROM charging_sessions WHERE id = $1`, id).Scan(&has))
			assert.Equal(t, c.hasField, has)

			// The agreement changes after authorization.
			agree(10000, authorizedAt.Add(time.Minute))
			current, err := tariff.Resolve(e.ctx, e.pool, h.charger.Connectors[0].ID, now)
			require.NoError(t, err)
			require.EqualValues(t, 10000, current.UtilityVAT())

			want := [4]int{c.utility, 500, 1050, c.utility + 1550}
			assert.Equal(t, want, amounts(e.list("/sessions", h.token)[0]["billing"].(map[string]any)))
			assert.Equal(t, want, amounts(e.summary(h.token)["today"].(map[string]any)))
		})
	}
}

// The share is of what the customer paid, not of a cost that was never collected.
func TestRevenueShare_ExcludesUnbilled(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	e.session(h, row{user: e.customer("+250788000123"), stopped: now.Add(-time.Hour), unbilled: 500})
	want := [4]int{1770, 500, 900, 3170}
	assert.Equal(t, want, amounts(e.list("/sessions", h.token)[0]["billing"].(map[string]any)))
	assert.Equal(t, want, amounts(e.summary(h.token)["today"].(map[string]any)))
}

func TestOnlyCompletedSessionsCount(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	e.session(h, row{user: cust, state: "failed", stopped: now.Add(-time.Hour)})
	e.session(h, row{user: cust, state: "reconciliation_pending", stopped: now.Add(-time.Hour)})
	got := e.list("/sessions", h.token)
	require.Len(t, got, 2)
	for _, s := range got {
		assert.Nil(t, s["billing"])
	}
	sum := e.summary(h.token)
	assert.Equal(t, [4]int{}, counts(sum))
	assert.Equal(t, [4]int{}, amounts(sum["year"].(map[string]any)))
}

func TestSimulatedSessions_FlaggedAndSeparated(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	e.session(h, row{user: cust, stopped: now.Add(-time.Hour)})
	e.session(h, row{user: cust, stopped: now.Add(-2 * time.Hour)})
	e.session(h, row{user: cust, stopped: now.Add(-3 * time.Hour), simulated: true})

	got := e.list("/sessions", h.token)
	require.Len(t, got, 3)
	assert.Equal(t, []any{false, false, true}, []any{got[0]["simulated"], got[1]["simulated"], got[2]["simulated"]})
	sum := e.summary(h.token)
	for _, p := range []string{"today", "week", "month", "year"} {
		all := sum[p].(map[string]any)
		sim := all["simulated"].(map[string]any)
		assert.EqualValues(t, 3, all["sessions"])
		assert.EqualValues(t, 30000, all["energy_wh"])
		assert.Equal(t, [4]int{5310, 1500, 3150, 9960}, amounts(all))
		assert.EqualValues(t, 1, sim["sessions"])
		assert.EqualValues(t, 10000, sim["energy_wh"])
		assert.Equal(t, [4]int{1770, 500, 1050, 3320}, amounts(sim))
	}
}

func TestPhoneMasked(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788456123")
	e.session(h, row{user: cust, stopped: now.Add(-2 * time.Hour)})
	live := e.session(h, row{user: cust, state: "charging"})
	e.exec(`UPDATE chargers SET connected = true, last_seen_at = $2 WHERE id = $1`, h.charger.ID, now.Add(-time.Second))
	e.exec(`UPDATE connectors SET ocpp_status = 'Charging' WHERE id = $1`, h.charger.Connectors[0].ID)

	const masked = "+250 78* *** 123"
	for _, s := range e.list("/sessions", h.token) {
		assert.Equal(t, masked, s["customer_phone"])
	}
	ch := e.list("/chargers", h.token)[0]
	assert.Equal(t, true, ch["online"])
	assert.Equal(t, "Alpha Station", ch["station_name"])
	conns := ch["connectors"].([]any)
	require.Len(t, conns, 2)
	one, two := conns[0].(map[string]any), conns[1].(map[string]any)
	assert.Equal(t, "charging", one["status"])
	active := one["active_session"].(map[string]any)
	assert.Equal(t, live.String(), active["id"])
	assert.Equal(t, masked, active["customer_phone"])
	assert.EqualValues(t, 10000, active["energy_wh"])
	assert.Nil(t, two["active_session"])
	for _, p := range []string{"/chargers", "/sessions"} {
		_, raw, _ := e.get(p, h.token)
		assert.NotContains(t, raw, "788456", p)
	}
}

func TestSessions_Paged(t *testing.T) {
	e := newEnv(t)
	h := e.hotel("Alpha")
	cust := e.customer("+250788000123")
	e.session(h, row{user: cust, stopped: now.Add(-time.Hour)})
	old := e.session(h, row{user: cust, stopped: now.Add(-2 * time.Hour)})
	code, raw, body := e.get("/sessions?limit=1&offset=1", h.token)
	require.Equal(t, 200, code, raw)
	assert.Equal(t, map[string]any{"total": 2.0, "limit": 1.0, "offset": 1.0}, body["meta"])
	assert.Equal(t, old.String(), body["data"].([]any)[0].(map[string]any)["id"])
	code, _, _ = e.get("/sessions?limit=0", h.token)
	assert.Equal(t, 400, code)
}
