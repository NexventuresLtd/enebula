package qr_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

const publicBase = "https://charge.example.test"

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
	st   *stations.Service
	tf   *tariff.Service
	qr   *qr.Service
	ids  *identity.Service
	sms  *smsBox
	app  *fiber.App
	seq  int
}

func newAPI(t *testing.T) *api {
	t.Helper()
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	logger := zerolog.New(io.Discard)
	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123456789",
		OfflineAfter: 90 * time.Second, PublicBaseURL: publicBase}
	box := &smsBox{last: map[string]string{}}
	ids, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Sender: box, Logger: &logger, BcryptCost: bcrypt.MinCost,
	})
	require.NoError(t, err)
	st, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	tf, err := tariff.NewService(tariff.Options{Pool: pool, Clock: clock.Real})
	require.NoError(t, err)
	qs, err := qr.NewService(qr.Options{Pool: pool})
	require.NoError(t, err)
	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Logger: &logger},
		identity.Mount(ids), stations.Mount(st), qr.Mount(qs, st, rdb))
	return &api{t: t, ctx: context.Background(), pool: pool, st: st, tf: tf, qr: qs, ids: ids, sms: box, app: app}
}

func randomPhone() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("+25078%07d", (uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]))%10000000)
}

func (a *api) user(role identity.Role, org *uuid.UUID) string {
	a.t.Helper()
	if role == identity.RoleCustomer {
		e164 := randomPhone()
		require.NoError(a.t, a.ids.RequestOTP(a.ctx, e164, "192.0.2.10"))
		a.sms.mu.Lock()
		code := a.sms.last[e164]
		a.sms.mu.Unlock()
		pair, err := a.ids.VerifyOTP(a.ctx, e164, code)
		require.NoError(a.t, err)
		return pair.AccessToken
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
	header http.Header
	raw    []byte
	body   map[string]any
}

func (r resp) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }
func (r resp) code() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (a *api) do(method, path, token string) resp {
	a.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := a.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
	require.NoError(a.t, err)
	return a.read(res)
}

func (a *api) read(res *http.Response) resp {
	a.t.Helper()
	raw, err := io.ReadAll(res.Body)
	require.NoError(a.t, err)
	_ = res.Body.Close()
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		require.NoError(a.t, json.Unmarshal(bytes.TrimSpace(raw), &out.body), "%s", raw)
	}
	return out
}

// site is an organization with a station, a charger and two connectors.
type site struct {
	org     stations.Organization
	station stations.Station
	charger stations.Charger
}

func (a *api) site(name string) site {
	a.t.Helper()
	org, err := a.st.CreateOrganization(a.ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(a.t, err)
	lat, lng := -1.9441, 30.0619
	st, err := a.st.CreateStation(a.ctx, stations.ScopeAll(), stations.StationInput{
		OrganizationID: org.ID, Name: name + " Station", Lat: &lat, Lng: &lng,
	})
	require.NoError(a.t, err)
	a.seq++
	ch, _, err := a.st.CreateCharger(a.ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: fmt.Sprintf("QR-CHARGER-%02d", a.seq), Protocol: "ocpp1.6", IsSimulated: true, RatedKW: 7,
		Connectors: []stations.ConnectorInput{
			{ConnectorNo: 1, Type: stations.ConnectorGBTAC}, {ConnectorNo: 2, Type: stations.ConnectorType2},
		},
	})
	require.NoError(a.t, err)
	return site{org: org, station: st, charger: ch}
}
