package stations_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

// syncBuffer is a log sink safe for concurrent writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var sixDigits = regexp.MustCompile(`\b(\d{6})\b`)

type smsBox struct {
	mu   sync.Mutex
	last map[string]string
}

func (b *smsBox) Send(_ context.Context, e164, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last[e164] = sixDigits.FindString(text)
	return nil
}

type api struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *stations.Service
	tf   *tariff.Service
	ids  *identity.Service
	sms  *smsBox
	app  *fiber.App
	logs *syncBuffer
	seq  int
}

func newAPI(t *testing.T) *api {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	logs := &syncBuffer{}
	logger := zerolog.New(logs).Level(zerolog.DebugLevel)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789",
		OfflineAfter: 90 * time.Second, PublicBaseURL: "https://charge.example.test"}
	box := &smsBox{last: map[string]string{}}
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Sender: box, Logger: &logger,
		BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	tf, err := tariff.NewService(tariff.Options{Pool: pool, Clock: clock.Real})
	require.NoError(t, err)
	svc, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Logger: &logger},
		identity.Mount(ids), stations.Mount(svc), tariff.Mount(tf),
		stations.MountPublic(svc, geo.Detect(context.Background(), pool), rdb)) // production selection
	return &api{t: t, ctx: context.Background(), pool: pool, svc: svc, tf: tf, ids: ids, sms: box, app: app, logs: logs}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

// customer signs a customer in by OTP and returns the access token.
func (a *api) customer() string {
	a.t.Helper()
	e164 := randomPhone()
	require.NoError(a.t, a.ids.RequestOTP(a.ctx, e164, "192.0.2.10"))
	a.sms.mu.Lock()
	code := a.sms.last[e164]
	a.sms.mu.Unlock()
	pair, err := a.ids.VerifyOTP(a.ctx, e164, code)
	require.NoError(a.t, err)
	return pair.AccessToken
}

// user creates a staff-style user with role, a member of org when org is not
// nil, and returns its access token.
func (a *api) user(role identity.Role, org *uuid.UUID) string {
	a.t.Helper()
	if role == identity.RoleCustomer {
		return a.customer()
	}
	a.seq++
	email := fmt.Sprintf("%s-%d@example.test", role, a.seq)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	require.NoError(a.t, err)
	var id uuid.UUID
	require.NoError(a.t, a.pool.QueryRow(a.ctx,
		`INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3) RETURNING id`, email, role, string(hash)).Scan(&id))
	if org != nil {
		_, err := a.pool.Exec(a.ctx, `INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, $3)`,
			*org, id, role)
		require.NoError(a.t, err)
	}
	pair, err := a.ids.StaffLogin(a.ctx, email, "correct horse battery")
	require.NoError(a.t, err)
	return pair.AccessToken
}

func (a *api) admin() string { return a.user(identity.RoleSuperAdmin, nil) }

type resp struct {
	status int
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) list() []any          { d, _ := r.body["data"].([]any); return d }
func (r resp) meta() map[string]any { d, _ := r.body["meta"].(map[string]any); return d }
func (r resp) code() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}
func (r resp) message() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["message"].(string)
	return s
}

func (a *api) do(method, path, token string, body any) resp {
	a.t.Helper()
	var rd io.Reader
	if body != nil {
		var b []byte
		if s, ok := body.(string); ok {
			b = []byte(s)
		} else {
			var err error
			b, err = json.Marshal(body)
			require.NoError(a.t, err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := a.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
	require.NoError(a.t, err)
	raw, err := io.ReadAll(res.Body)
	require.NoError(a.t, err)
	out := resp{status: res.StatusCode, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(a.t, json.Unmarshal(raw, &out.body), "%s", raw)
	}
	return out
}

// fixture is one organization with a station, a charger (with its password)
// and a connector, created through the service.
type fixture struct {
	org       stations.Organization
	station   stations.Station
	charger   stations.Charger
	password  string
	connector stations.Connector
}

func (a *api) fixture(name string) fixture {
	a.t.Helper()
	org, err := a.svc.CreateOrganization(a.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(a.t, err)
	st, err := a.svc.CreateStation(a.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org.ID, Name: name + " Station", Lat: ptr(-1.9441), Lng: ptr(30.0619),
	})
	require.NoError(a.t, err)
	ch, pw, err := a.svc.CreateCharger(a.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: strings.ToUpper(strings.ReplaceAll(name, " ", "-")) + "-01", Protocol: "ocpp1.6",
		IsSimulated: true, RatedKW: 7, Connectors: []stations.ConnectorInput{{ConnectorNo: 1, Type: stations.ConnectorGBTAC}},
	})
	require.NoError(a.t, err)
	require.Len(a.t, ch.Connectors, 1)
	return fixture{org: org, station: st, charger: ch, password: pw, connector: ch.Connectors[0]}
}

func ptr[T any](v T) *T { return &v }
