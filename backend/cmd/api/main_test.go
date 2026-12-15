package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/wallet"
)

func TestRedisClient_UnparsableURL(t *testing.T) {
	quiet := zerolog.Nop()
	bad := "not a redis url :secret@"

	_, err := redisClient(config.Config{Env: "production", RedisURL: bad}, quiet)
	require.Error(t, err, "production refuses to start without a usable Redis URL")
	assert.NotContains(t, err.Error(), "secret")

	rdb, err := redisClient(config.Config{Env: "development", RedisURL: bad}, quiet)
	assert.NoError(t, err, "development continues without Redis")
	assert.Nil(t, rdb)

	rdb, err = redisClient(config.Config{Env: "production", RedisURL: "redis://127.0.0.1:6379/7"}, quiet)
	require.NoError(t, err)
	require.NotNil(t, rdb)
	assert.Equal(t, 7, rdb.Options().DB)
	_ = rdb.Close()
}

func TestBootstrapIdentity_RefusesOpsEmailOwnedByNonAdmin(t *testing.T) {
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	quiet := zerolog.Nop()
	ctx := context.Background()

	const email = "manager@dove.test"
	_, err := pool.Exec(ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, 'partner_admin', 'x')`, email)
	require.NoError(t, err)

	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123", OpsAdminEmail: email, OpsAdminPassword: "pw"}
	_, err = bootstrapIdentity(ctx, cfg, pool, rdb, quiet)
	require.Error(t, err, "the API refuses to boot")
	assert.NotContains(t, err.Error(), email)

	var role string
	require.NoError(t, pool.QueryRow(ctx, `SELECT role FROM users WHERE email = $1`, email).Scan(&role))
	assert.Equal(t, "partner_admin", role)

	cfg.OpsAdminEmail = "ops@enebula.test"
	svc, err := bootstrapIdentity(ctx, cfg, pool, rdb, quiet)
	require.NoError(t, err)
	assert.NotNil(t, svc)
}

// R107(3): no SMS provider. One-time codes exist only in development with
// OTP_DEV_ECHO; production boots without a sender and offers passwords only.
func TestBootstrapIdentity_OTPOnlyWithDevEcho(t *testing.T) {
	pool := dbtest.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	quiet := zerolog.Nop()
	ctx := context.Background()

	cfg := config.Config{Env: "development", JWTSecret: "test-jwt-secret-0123456789abcdef0123"}
	svc, err := bootstrapIdentity(ctx, cfg, pool, rdb, quiet)
	require.NoError(t, err)
	assert.False(t, svc.OTPAvailable(), "development without the echo")

	cfg.OTPDevEcho = true
	svc, err = bootstrapIdentity(ctx, cfg, pool, rdb, quiet)
	require.NoError(t, err)
	assert.True(t, svc.OTPAvailable(), "development with the echo")

	cfg.Env = "production"
	svc, err = bootstrapIdentity(ctx, cfg, pool, rdb, quiet)
	require.NoError(t, err, "production boots without an SMS sender")
	assert.False(t, svc.OTPAvailable(), "and never echoes codes")
}

func TestBuildPayments(t *testing.T) {
	pool := dbtest.New(t)
	quiet := zerolog.Nop()
	ws, err := wallet.NewService(wallet.Options{Pool: pool})
	require.NoError(t, err)
	fake := nexpaytest.New(t)
	base := config.Config{Env: "development", PaymentDefault: "nexpay", MinTopupRWF: 5000}

	svc, err := buildPayments(base, pool, nil, ws, quiet, nil)
	require.NoError(t, err, "development without NEXPAY_KEY_ID still boots")
	assert.Nil(t, svc, "and answers 503 payments_unavailable")

	sim := base
	sim.PaymentDefault = "simulator"
	svc, err = buildPayments(sim, pool, nil, ws, quiet, nil)
	require.NoError(t, err)
	require.NotNil(t, svc, "the simulator collects in development")

	ok := base
	ok.NexPay.BaseURL, ok.NexPay.KeyID, ok.NexPay.PrivateKey = fake.URL(), fake.ClientKeyID(), fake.ClientPrivateKeyPEM()
	ok.NexPay.WebhookKey = fake.WebhookPublicKeyBase64()
	svc, err = buildPayments(ok, pool, nil, ws, quiet, nil)
	require.NoError(t, err)
	require.NotNil(t, svc)
	assert.True(t, svc.HasProvider())

	for name, mut := range map[string]func(*config.Config){
		"malformed webhook key": func(c *config.Config) { c.NexPay.WebhookKey = "not-base64!" },
		"missing private key":   func(c *config.Config) { c.NexPay.PrivateKey = "" },
		"bad base url":          func(c *config.Config) { c.NexPay.BaseURL = "ftp://x" },
	} {
		c := ok
		mut(&c)
		_, err := buildPayments(c, pool, nil, ws, quiet, nil)
		require.Error(t, err, "%s fails the boot", name)
	}
}

// TestBuildPayments_Registry is the channel routing matrix: MTN MoMo goes to
// the default provider (NexPay or the simulator); Airtel Money goes to
// IntouchPay when it is fully configured, else to the simulator when that is
// the default, else nowhere (channel_unavailable). Airtel never goes to NexPay.
func TestBuildPayments_Registry(t *testing.T) {
	pool := dbtest.New(t)
	quiet := zerolog.Nop()
	ws, err := wallet.NewService(wallet.Options{Pool: pool})
	require.NoError(t, err)
	fake := nexpaytest.New(t)
	gw := intouchpaytest.New(t)

	nexpayCfg := func(c *config.Config) {
		c.PaymentDefault = "nexpay"
		c.NexPay.BaseURL, c.NexPay.KeyID, c.NexPay.PrivateKey = fake.URL(), fake.ClientKeyID(), fake.ClientPrivateKeyPEM()
	}
	intouch := func(c *config.Config) { c.IntouchPay = gw.Config() }
	simCfg := func(c *config.Config) { c.PaymentDefault = "simulator" }
	devNoKey := func(c *config.Config) { c.PaymentDefault = "nexpay" }

	cases := []struct {
		name        string
		muts        []func(*config.Config)
		mtn, airtel string // "" = not registered; both "" = no service (503)
	}{
		{"nexpay + intouchpay", []func(*config.Config){nexpayCfg, intouch}, "nexpay", "intouchpay"},
		{"nexpay alone: airtel unavailable", []func(*config.Config){nexpayCfg}, "nexpay", ""},
		{"simulator on both channels", []func(*config.Config){simCfg}, "simulator", "simulator"},
		{"simulator + intouchpay", []func(*config.Config){simCfg, intouch}, "simulator", "intouchpay"},
		{"dev without nexpay key + intouchpay", []func(*config.Config){devNoKey, intouch}, "", "intouchpay"},
		{"none", []func(*config.Config){devNoKey}, "", ""},
		{"partial intouchpay is not registered", []func(*config.Config){nexpayCfg, intouch, func(c *config.Config) { c.IntouchPay.PartnerPassword = "" }}, "nexpay", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Config{Env: "development", MinTopupRWF: 5000, SimulatorPaymentDelay: 5 * time.Second}
			for _, m := range tc.muts {
				m(&c)
			}
			svc, err := buildPayments(c, pool, nil, ws, quiet, nil)
			require.NoError(t, err)
			if tc.mtn == "" && tc.airtel == "" {
				assert.Nil(t, svc, "no provider at all: 503 payments_unavailable")
				return
			}
			require.NotNil(t, svc)
			assert.Equal(t, tc.mtn, svc.ProviderFor(payments.ChannelMTNMoMo))
			assert.Equal(t, tc.airtel, svc.ProviderFor(payments.ChannelAirtelMoney))
		})
	}

	t.Run("the simulator is never built in production", func(t *testing.T) {
		c := config.Config{Env: "production", MinTopupRWF: 5000, PaymentDefault: "simulator", SimulatorPaymentDelay: time.Second}
		svc, err := buildPayments(c, pool, nil, ws, quiet, nil)
		require.Error(t, err)
		assert.Nil(t, svc)
	})

	t.Run("intouchpay errors never echo credentials", func(t *testing.T) {
		c := config.Config{Env: "development", MinTopupRWF: 5000, PaymentDefault: "nexpay"}
		c.IntouchPay = gw.Config()
		c.IntouchPay.BaseURL = "ftp://secretpw@x"
		_, err := buildPayments(c, pool, nil, ws, quiet, nil)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secretpw")
	})
}

// syncBuf is a log sink safe for concurrent writes.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestStartOCPP_ListensWiresRotationAndStops(t *testing.T) {
	pool := dbtest.New(t)
	logs := &syncBuf{}
	logger := zerolog.New(logs)
	st, err := stations.NewService(stations.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	cfg := config.Config{Env: "development", OCPPAddr: "127.0.0.1:0", OfflineAfter: 90 * time.Second,
		HeartbeatInterval: 30 * time.Second, OCPPCommandTimeout: time.Second}

	ctx, cancel := context.WithCancel(context.Background())
	done := startOCPP(ctx, newGateway(cfg, pool, nil, st, ocpp.NoopSink{}, logger), logger)
	require.Eventually(t, func() bool { return strings.Count(logs.String(), "ocpp gateway listening") == 1 },
		5*time.Second, 10*time.Millisecond, "one line with the listen address")
	assert.Contains(t, logs.String(), `"addr":"127.0.0.1:`)

	// The rotation hook is wired (a charger that is not connected: a no-op).
	org, err := st.CreateOrganization(ctx, stations.OrganizationInput{Name: "OCPP Wire", Kind: "partner", City: "Kigali"}, nil)
	require.NoError(t, err)
	lat, lng := -1.9, 30.1
	station, err := st.CreateStation(ctx, stations.ScopeAll(), stations.StationInput{OrganizationID: org.ID, Name: "S", Lat: &lat, Lng: &lng})
	require.NoError(t, err)
	ch, _, err := st.CreateCharger(ctx, stations.ScopeAll(), stations.ChargerInput{StationID: station.ID, Identity: "WIRE-01", RatedKW: 7})
	require.NoError(t, err)
	_, err = st.RotateCredentials(ctx, stations.ScopeAll(), ch.ID)
	require.NoError(t, err)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the gateway did not stop")
	}

	// A listen failure is returned, not swallowed.
	cfg.OCPPAddr = "256.0.0.1:1"
	st2, err := stations.NewService(stations.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	select {
	case err := <-startOCPP(ctx2, newGateway(cfg, pool, nil, st2, ocpp.NoopSink{}, zerolog.Nop()), zerolog.Nop()):
		require.Error(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("no listen error")
	}
}

func TestStartRetention_PurgesAtStartAndStopsCleanly(t *testing.T) {
	pool := dbtest.New(t)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO otp_codes (phone, code_hash, expires_at, created_at) VALUES ('+250788000002', 'h', now() - interval '3 days', now() - interval '3 days')`)
	require.NoError(t, err)
	cfg := config.Config{RetentionInterval: time.Hour, OTPRetention: 24 * time.Hour, TokenRetention: 720 * time.Hour}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	require.NoError(t, startRetention(ctx, &wg, pool, cfg, zerolog.Nop()))
	require.Eventually(t, func() bool {
		var n int
		_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM otp_codes`).Scan(&n)
		return n == 0
	}, 10*time.Second, 10*time.Millisecond, "the first pass runs at start")

	cancel()
	stopped := make(chan struct{})
	go func() { wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the retention worker did not stop")
	}

	require.Error(t, startRetention(context.Background(), &wg, pool, config.Config{}, zerolog.Nop()), "zero retention is refused")
}
