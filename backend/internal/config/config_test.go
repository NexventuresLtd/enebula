package config_test

import (
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/config"
)

// env builds a getenv function over a fixed map.
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := config.Load(env(nil))
	require.NoError(t, err)

	assert.Equal(t, "development", cfg.Env)
	assert.Equal(t, ":8000", cfg.HTTPAddr)
	assert.Equal(t, ":9000", cfg.OCPPAddr)
	assert.Equal(t, "http://localhost:5173", cfg.PublicBaseURL)
	assert.Equal(t, []string{"http://localhost:5173"}, cfg.CORSOrigins)
	assert.Equal(t, "redis://127.0.0.1:6379/7", cfg.RedisURL)
	assert.Equal(t, "dev-only-change-me", cfg.JWTSecret)
	assert.Empty(t, cfg.DatabaseURL)

	assert.Equal(t, int64(5000), cfg.MinTopupRWF)
	assert.Equal(t, int64(100), cfg.LowBalanceStopRWF)
	assert.Equal(t, 90*time.Second, cfg.OfflineAfter)
	assert.Equal(t, 30*time.Second, cfg.HeartbeatInterval)
	assert.Equal(t, 10*time.Minute, cfg.InterruptedGrace)
	assert.Equal(t, 5*time.Minute, cfg.ReconcileInterval)
	assert.Equal(t, time.Hour, cfg.RetentionInterval)
	assert.Equal(t, 24*time.Hour, cfg.OTPRetention)
	assert.Equal(t, 720*time.Hour, cfg.TokenRetention)

	assert.Equal(t, "admin@enebula.local", cfg.OpsAdminEmail)
	assert.Empty(t, cfg.OpsAdminPassword)
	assert.False(t, cfg.AllowSimulatedChargers)
	assert.False(t, cfg.OTPDevEcho)
	assert.False(t, cfg.OCPPAllowInsecure)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")},
		cfg.OCPPTrustedProxies)
	assert.Equal(t, 30*time.Second, cfg.OCPPCommandTimeout)
	assert.Equal(t, 1000, cfg.OCPPMaxConnections)
	assert.Equal(t, 60, cfg.QRResolvePerMinute)
	assert.Equal(t, 20, cfg.AuthLoginPerIP)
	assert.Equal(t, 10, cfg.AuthLoginPerPhone)
	assert.Equal(t, 5, cfg.AuthRegisterPerIP)
	assert.Equal(t, 3, cfg.AuthRegisterPerPhone)
	assert.Equal(t, 5*time.Minute, cfg.AuthLifetime)
	assert.Equal(t, 120*time.Second, cfg.StartTimeout)
	assert.Equal(t, int64(0), cfg.MaxHoldRWF, "0: a hold is the whole available balance")
	assert.Equal(t, 30*time.Second, cfg.WSTicketTTL)
	assert.Equal(t, 5, cfg.WSMaxConnsPerUser)
	assert.Equal(t, 10000, cfg.WSMaxConns)
	assert.Equal(t, time.Hour, cfg.WSMaxLifetime)

	assert.Equal(t, "nexpay", cfg.PaymentDefault)
	assert.Equal(t, "https://pay-api.nexventures.net", cfg.NexPay.BaseURL)
	assert.Empty(t, cfg.NexPay.KeyID)
	assert.Empty(t, cfg.NexPay.PrivateKey)
	assert.Empty(t, cfg.NexPay.WebhookKey)
	assert.Equal(t, "https://www.intouchpay.co.rw/api", cfg.IntouchPay.BaseURL)
	assert.Empty(t, cfg.IntouchPay.PartnerPassword)
	assert.Equal(t, 5*time.Second, cfg.SimulatorPaymentDelay)
	assert.False(t, cfg.IntouchPay.Configured())
	assert.False(t, cfg.IntouchPay.AllowResubmit, "IntouchPay is never re-sent by default")

	assert.False(t, cfg.IsProduction())
	assert.Empty(t, cfg.ProductionProblems())
}

func TestLoad_EnvNames(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"ENEBULA_ENV":                 "production",
		"HTTP_ADDR":                   ":8100",
		"OCPP_ADDR":                   ":9100",
		"PUBLIC_BASE_URL":             "https://charge.example.rw",
		"DATABASE_URL":                "postgres://u:p@h/db",
		"REDIS_URL":                   "redis://r:6379/3",
		"JWT_SECRET":                  "s3cret",
		"CORS_ORIGINS":                "https://a.example.rw, https://b.example.rw,,",
		"MIN_TOPUP_RWF":               "7000",
		"LOW_BALANCE_STOP_RWF":        "250",
		"OFFLINE_AFTER":               "2m",
		"HEARTBEAT_INTERVAL":          "45s",
		"INTERRUPTED_GRACE":           "15m",
		"OPS_ADMIN_EMAIL":             "ops@example.rw",
		"OPS_ADMIN_PASSWORD":          "pw",
		"ALLOW_SIMULATED_CHARGERS":    "true",
		"OTP_DEV_ECHO":                "1",
		"OCPP_ALLOW_INSECURE":         "true",
		"PAYMENT_DEFAULT":             "simulator",
		"NEXPAY_BASE_URL":             "http://localhost:8099",
		"NEXPAY_KEY_ID":               "key-1",
		"NEXPAY_PRIVATE_KEY":          "/keys/nexpay.pem",
		"NEXPAY_WEBHOOK_KEY":          "whk",
		"INTOUCHPAY_USERNAME":         "iu",
		"INTOUCHPAY_ACCOUNT_NO":       "ia",
		"INTOUCHPAY_PARTNER_PASSWORD": "ip",
		"INTOUCHPAY_BASE_URL":         "https://ip.example/api",
		"INTOUCHPAY_CALLBACK_URL":     "https://charge.example.rw/cb",
		"INTOUCHPAY_CALLBACK_SECRET":  "cbs",
		"SIMULATOR_PAYMENT_DELAY":     "2s",
		"INTOUCHPAY_ALLOW_RESUBMIT":   "true",
		"OCPP_TRUSTED_PROXIES":        "10.0.0.0/8, 192.168.1.7,,fd00::/8",
		"TRUSTED_PROXIES":             "172.18.0.0/16",
		"OCPP_COMMAND_TIMEOUT":        "45s",
		"OCPP_MAX_CONNECTIONS":        "250",
		"QR_RESOLVE_PER_MINUTE":       "12",
		"AUTH_LOGIN_PER_IP":           "40",
		"AUTH_LOGIN_PER_PHONE":        "8",
		"AUTH_REGISTER_PER_IP":        "6",
		"AUTH_REGISTER_PER_PHONE":     "2",
		"AUTH_LIFETIME":               "4m",
		"START_TIMEOUT":               "90s",
		"MAX_HOLD_RWF":                "20000",
		"WS_TICKET_TTL":               "20s",
		"WS_MAX_CONNS_PER_USER":       "3",
		"WS_MAX_CONNS":                "500",
		"WS_MAX_LIFETIME":             "30m",
		"RETENTION_INTERVAL":          "30m",
		"OTP_RETENTION":               "12h",
		"TOKEN_RETENTION":             "800h",
	}))
	require.NoError(t, err)

	assert.Equal(t, "production", cfg.Env)
	assert.Equal(t, ":8100", cfg.HTTPAddr)
	assert.Equal(t, ":9100", cfg.OCPPAddr)
	assert.Equal(t, "https://charge.example.rw", cfg.PublicBaseURL)
	assert.Equal(t, "postgres://u:p@h/db", cfg.DatabaseURL)
	assert.Equal(t, "redis://r:6379/3", cfg.RedisURL)
	assert.Equal(t, "s3cret", cfg.JWTSecret)
	assert.Equal(t, []string{"https://a.example.rw", "https://b.example.rw"}, cfg.CORSOrigins)
	assert.Equal(t, int64(7000), cfg.MinTopupRWF)
	assert.Equal(t, int64(250), cfg.LowBalanceStopRWF)
	assert.Equal(t, 2*time.Minute, cfg.OfflineAfter)
	assert.Equal(t, 45*time.Second, cfg.HeartbeatInterval)
	assert.Equal(t, 15*time.Minute, cfg.InterruptedGrace)
	assert.Equal(t, 30*time.Minute, cfg.RetentionInterval)
	assert.Equal(t, 12*time.Hour, cfg.OTPRetention)
	assert.Equal(t, 800*time.Hour, cfg.TokenRetention)
	assert.Equal(t, "ops@example.rw", cfg.OpsAdminEmail)
	assert.Equal(t, "pw", cfg.OpsAdminPassword)
	assert.True(t, cfg.AllowSimulatedChargers)
	assert.True(t, cfg.OTPDevEcho)
	assert.True(t, cfg.OCPPAllowInsecure)
	assert.Equal(t, "simulator", cfg.PaymentDefault)
	assert.Equal(t, "http://localhost:8099", cfg.NexPay.BaseURL)
	assert.Equal(t, "key-1", cfg.NexPay.KeyID)
	assert.Equal(t, "/keys/nexpay.pem", cfg.NexPay.PrivateKey)
	assert.Equal(t, "whk", cfg.NexPay.WebhookKey)
	assert.Equal(t, "iu", cfg.IntouchPay.Username)
	assert.Equal(t, "ia", cfg.IntouchPay.AccountNo)
	assert.Equal(t, "ip", cfg.IntouchPay.PartnerPassword)
	assert.Equal(t, "https://ip.example/api", cfg.IntouchPay.BaseURL)
	assert.Equal(t, "https://charge.example.rw/cb", cfg.IntouchPay.CallbackURL)
	assert.Equal(t, "cbs", cfg.IntouchPay.CallbackSecret)
	assert.Equal(t, 2*time.Second, cfg.SimulatorPaymentDelay)
	assert.True(t, cfg.IntouchPay.Configured())
	assert.True(t, cfg.IntouchPay.AllowResubmit)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.7/32"),
		netip.MustParsePrefix("fd00::/8")}, cfg.OCPPTrustedProxies, "a bare address is a single-host prefix")
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}, cfg.TrustedProxies)
	assert.Equal(t, 45*time.Second, cfg.OCPPCommandTimeout)
	assert.Equal(t, 250, cfg.OCPPMaxConnections)
	assert.Equal(t, 12, cfg.QRResolvePerMinute)
	assert.Equal(t, 40, cfg.AuthLoginPerIP)
	assert.Equal(t, 8, cfg.AuthLoginPerPhone)
	assert.Equal(t, 6, cfg.AuthRegisterPerIP)
	assert.Equal(t, 2, cfg.AuthRegisterPerPhone)
	assert.Equal(t, 4*time.Minute, cfg.AuthLifetime)
	assert.Equal(t, 90*time.Second, cfg.StartTimeout)
	assert.Equal(t, int64(20000), cfg.MaxHoldRWF)
	assert.Equal(t, 20*time.Second, cfg.WSTicketTTL)
	assert.Equal(t, 3, cfg.WSMaxConnsPerUser)
	assert.Equal(t, 500, cfg.WSMaxConns)
	assert.Equal(t, 30*time.Minute, cfg.WSMaxLifetime)
}

func TestIntouchPay_Configured(t *testing.T) {
	full := config.IntouchPay{Username: "u", AccountNo: "a", PartnerPassword: "p"}
	assert.True(t, full.Configured())
	for name, mut := range map[string]func(*config.IntouchPay){
		"no username": func(c *config.IntouchPay) { c.Username = "" },
		"no account":  func(c *config.IntouchPay) { c.AccountNo = "" },
		"no password": func(c *config.IntouchPay) { c.PartnerPassword = "" },
	} {
		c := full
		mut(&c)
		assert.False(t, c.Configured(), name)
	}
}

func TestLoad_LegacyEnvironmentFallback(t *testing.T) {
	t.Run("ENVIRONMENT alone is honoured, so a migrated production deployment is not boxed as development", func(t *testing.T) {
		cfg, err := config.Load(env(map[string]string{"ENVIRONMENT": "production"}))
		require.NoError(t, err)
		assert.Equal(t, "production", cfg.Env)
		assert.True(t, cfg.IsProduction())
		assert.NotEmpty(t, cfg.ProductionProblems(), "default secrets must be refused")
	})

	t.Run("ENEBULA_ENV wins when both are set", func(t *testing.T) {
		cfg, err := config.Load(env(map[string]string{"ENEBULA_ENV": "development", "ENVIRONMENT": "production"}))
		require.NoError(t, err)
		assert.Equal(t, "development", cfg.Env)
		assert.False(t, cfg.IsProduction())

		cfg, err = config.Load(env(map[string]string{"ENEBULA_ENV": "production", "ENVIRONMENT": "development"}))
		require.NoError(t, err)
		assert.Equal(t, "production", cfg.Env)
	})

	t.Run("ENVIRONMENT=dev alone is development", func(t *testing.T) {
		cfg, err := config.Load(env(map[string]string{"ENVIRONMENT": "dev"}))
		require.NoError(t, err)
		assert.Equal(t, "dev", cfg.Env)
		assert.False(t, cfg.IsProduction())
		assert.Empty(t, cfg.ProductionProblems())
	})

	t.Run("an empty ENEBULA_ENV does not mask ENVIRONMENT", func(t *testing.T) {
		cfg, err := config.Load(env(map[string]string{"ENEBULA_ENV": "  ", "ENVIRONMENT": "production"}))
		require.NoError(t, err)
		assert.Equal(t, "production", cfg.Env)
	})

	t.Run("neither set is development", func(t *testing.T) {
		cfg, err := config.Load(env(nil))
		require.NoError(t, err)
		assert.Equal(t, "development", cfg.Env)
	})
}

func TestLoad_RejectsInvalidValues(t *testing.T) {
	cases := map[string]struct {
		key, val string
	}{
		"bad integer":             {"MIN_TOPUP_RWF", "five thousand"},
		"negative minimum":        {"MIN_TOPUP_RWF", "-1"},
		"zero minimum":            {"MIN_TOPUP_RWF", "0"},
		"retention under refresh": {"TOKEN_RETENTION", "719h"},
		"bad http proxy":          {"TRUSTED_PROXIES", "not-an-ip"},
		"negative low stop":       {"LOW_BALANCE_STOP_RWF", "-5"},
		"bad duration":            {"OFFLINE_AFTER", "soon"},
		"zero duration":           {"HEARTBEAT_INTERVAL", "0s"},
		"bad simulator delay":     {"SIMULATOR_PAYMENT_DELAY", "later"},
		"bad allow resubmit":      {"INTOUCHPAY_ALLOW_RESUBMIT", "sometimes"},
		"bad bool":                {"OTP_DEV_ECHO", "maybe"},
		"unknown payment":         {"PAYMENT_DEFAULT", "nexpya"},
		"wildcard cors":           {"CORS_ORIGINS", "*"},
		"wildcard subdomain":      {"CORS_ORIGINS", "https://*.example.rw"},
		"bad trusted proxy":       {"OCPP_TRUSTED_PROXIES", "127.0.0.1/32,not-a-cidr"},
		"bad proxy mask":          {"OCPP_TRUSTED_PROXIES", "10.0.0.0/33"},
		"bad command timeout":     {"OCPP_COMMAND_TIMEOUT", "-5s"},
		"zero max connections":    {"OCPP_MAX_CONNECTIONS", "0"},
		"bad max connections":     {"OCPP_MAX_CONNECTIONS", "many"},
		"zero qr resolve limit":   {"QR_RESOLVE_PER_MINUTE", "0"},
		"bad auth lifetime":       {"AUTH_LIFETIME", "0s"},
		"bad start timeout":       {"START_TIMEOUT", "never"},
		"bad retention interval":  {"RETENTION_INTERVAL", "0s"},
		"bad otp retention":       {"OTP_RETENTION", "-1h"},
		"bad token retention":     {"TOKEN_RETENTION", "a month"},
		"negative max hold":       {"MAX_HOLD_RWF", "-1"},
		"start timeout too long":  {"START_TIMEOUT", "5m"},
		"bad ticket ttl":          {"WS_TICKET_TTL", "0s"},
		"ticket ttl too long":     {"WS_TICKET_TTL", "10m"},
		"zero ws per user":        {"WS_MAX_CONNS_PER_USER", "0"},
		"bad ws max conns":        {"WS_MAX_CONNS", "lots"},
		"ws lifetime too short":   {"WS_MAX_LIFETIME", "30s"},
		"zero login ip limit":     {"AUTH_LOGIN_PER_IP", "0"},
		"bad login phone limit":   {"AUTH_LOGIN_PER_PHONE", "lots"},
		"zero register ip limit":  {"AUTH_REGISTER_PER_IP", "0"},
		"bad register phone":      {"AUTH_REGISTER_PER_PHONE", "-2"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(env(map[string]string{tc.key: tc.val}))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.key)
		})
	}
}

// TestLoad_StartTimeoutBelowAuthLifetime: a session that has not started by
// START_TIMEOUT is failed while its id_tag is still valid, so a late
// StartTransaction can never be accepted for a session already given up.
func TestLoad_StartTimeoutBelowAuthLifetime(t *testing.T) {
	_, err := config.Load(env(map[string]string{"AUTH_LIFETIME": "2m", "START_TIMEOUT": "2m"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "START_TIMEOUT")
	assert.Contains(t, err.Error(), "AUTH_LIFETIME")

	cfg, err := config.Load(env(map[string]string{"AUTH_LIFETIME": "3m", "START_TIMEOUT": "2m59s"}))
	require.NoError(t, err)
	assert.Equal(t, 3*time.Minute, cfg.AuthLifetime)
}

// TestLoad_StartTimeoutAboveCommandTimeout: START_TIMEOUT must outlast a
// RemoteStart still in flight (OCPP_COMMAND_TIMEOUT plus the command grace),
// or a session could be failed while its command may still be accepted.
func TestLoad_StartTimeoutAboveCommandTimeout(t *testing.T) {
	_, err := config.Load(env(map[string]string{"OCPP_COMMAND_TIMEOUT": "60s", "START_TIMEOUT": "65s"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "START_TIMEOUT")
	assert.Contains(t, err.Error(), "OCPP_COMMAND_TIMEOUT")

	cfg, err := config.Load(env(map[string]string{"OCPP_COMMAND_TIMEOUT": "60s", "START_TIMEOUT": "66s"}))
	require.NoError(t, err)
	assert.Equal(t, 66*time.Second, cfg.StartTimeout)
	assert.Equal(t, 5*time.Second, config.CommandGrace)
}

// prodOK is a production configuration with nothing wrong with it.
func prodOK() config.Config {
	var c config.Config
	c.Env = "production"
	c.DatabaseURL = "postgres://enebula@db/enebula"
	c.JWTSecret = "a-long-random-production-secret-0123456789"
	c.OpsAdminPassword = "correct horse battery staple"
	c.PaymentDefault = "nexpay"
	c.NexPay.KeyID = "key-1"
	c.NexPay.PrivateKey = "/keys/nexpay.pem"
	return c
}

func TestProductionProblems(t *testing.T) {
	t.Run("a correct production config has no problems", func(t *testing.T) {
		assert.Empty(t, prodOK().ProductionProblems())
	})

	cases := []struct {
		name   string
		mutate func(*config.Config)
		want   string // substring expected in exactly one problem
	}{
		{"default JWT secret", func(c *config.Config) { c.JWTSecret = "dev-only-change-me" }, "JWT_SECRET"},
		{"empty JWT secret", func(c *config.Config) { c.JWTSecret = "" }, "JWT_SECRET"},
		{"JWT secret shorter than 32 characters", func(c *config.Config) { c.JWTSecret = "0123456789abcdef0123456789abcde" }, "JWT_SECRET"},
		{"empty database URL", func(c *config.Config) { c.DatabaseURL = "" }, "DATABASE_URL"},
		{"empty NexPay webhook key is allowed", func(c *config.Config) { c.NexPay.WebhookKey = "" }, ""},
		{"empty ops admin password", func(c *config.Config) { c.OpsAdminPassword = "" }, "OPS_ADMIN_PASSWORD"},
		{"nexpay without key id", func(c *config.Config) { c.NexPay.KeyID = "" }, "NEXPAY_KEY_ID"},
		{"nexpay without private key", func(c *config.Config) { c.NexPay.PrivateKey = "" }, "NEXPAY_PRIVATE_KEY"},
		{"simulated chargers", func(c *config.Config) { c.AllowSimulatedChargers = true }, "ALLOW_SIMULATED_CHARGERS"},
		{"otp dev echo", func(c *config.Config) { c.OTPDevEcho = true }, "OTP_DEV_ECHO"},
		{"ocpp insecure", func(c *config.Config) { c.OCPPAllowInsecure = true }, "OCPP_ALLOW_INSECURE"},
		{"simulator payments", func(c *config.Config) { c.PaymentDefault = "simulator" }, "PAYMENT_DEFAULT"},
		{"intouchpay without callback secret", func(c *config.Config) {
			c.IntouchPay = config.IntouchPay{Username: "u", AccountNo: "a", PartnerPassword: "p", CallbackURL: "https://x/cb"}
		}, "INTOUCHPAY_CALLBACK_SECRET"},
		{"intouchpay without callback url", func(c *config.Config) {
			c.IntouchPay = config.IntouchPay{Username: "u", AccountNo: "a", PartnerPassword: "p", CallbackSecret: "s"}
		}, "INTOUCHPAY_CALLBACK_URL"},
		{"intouchpay partially configured", func(c *config.Config) {
			c.IntouchPay = config.IntouchPay{Username: "u", AccountNo: "a"}
		}, "INTOUCHPAY_PARTNER_PASSWORD"},
		{"intouchpay with everything is fine", func(c *config.Config) {
			c.IntouchPay = config.IntouchPay{Username: "u", AccountNo: "a", PartnerPassword: "p", CallbackSecret: "s", CallbackURL: "https://x/cb"}
		}, ""},
		{"no intouchpay at all needs no callback secret", func(c *config.Config) { c.IntouchPay = config.IntouchPay{} }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := prodOK()
			tc.mutate(&c)
			problems := c.ProductionProblems()
			if tc.want == "" {
				assert.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1, "problems: %v", problems)
			assert.Contains(t, problems[0], tc.want)
		})
	}

	t.Run("every problem is reported, not just the first", func(t *testing.T) {
		var c config.Config
		c.Env = "production"
		c.JWTSecret = "dev-only-change-me"
		c.PaymentDefault = "nexpay"
		c.AllowSimulatedChargers = true
		c.OTPDevEcho = true
		c.OCPPAllowInsecure = true
		// JWT, database URL, ops password, nexpay key id, nexpay private key, 3 dev switches
		assert.Len(t, c.ProductionProblems(), 8)
	})

	t.Run("a partial IntouchPay config names the variables, never the values", func(t *testing.T) {
		c := prodOK()
		c.IntouchPay = config.IntouchPay{Username: "visible-user-1", PartnerPassword: "secret-pw-2"}
		problems := c.ProductionProblems()
		require.Len(t, problems, 1)
		assert.Contains(t, problems[0], "INTOUCHPAY_ACCOUNT_NO")
		assert.NotContains(t, problems[0], "visible-user-1")
		assert.NotContains(t, problems[0], "secret-pw-2")
	})

	t.Run("problems never echo secret values", func(t *testing.T) {
		c := prodOK()
		c.JWTSecret = "dev-only-change-me"
		c.NexPay.PrivateKey = ""
		c.NexPay.WebhookKey = "super-secret-webhook-key"
		for _, p := range c.ProductionProblems() {
			assert.NotContains(t, p, "super-secret-webhook-key")
		}
		short := prodOK()
		short.JWTSecret = "short-but-secret-value"
		short.DatabaseURL = ""
		for _, p := range short.ProductionProblems() {
			assert.NotContains(t, p, "short-but-secret-value")
		}
	})

	t.Run("development tolerates everything", func(t *testing.T) {
		for _, e := range []string{"development", "dev", "test", "DEV", " Test "} {
			var c config.Config
			c.Env = e
			c.JWTSecret = "dev-only-change-me"
			c.PaymentDefault = "simulator"
			c.AllowSimulatedChargers = true
			c.OTPDevEcho = true
			c.OCPPAllowInsecure = true
			assert.False(t, c.IsProduction(), e)
			assert.Empty(t, c.ProductionProblems(), e)
		}
	})

	t.Run("anything that is not development counts as production", func(t *testing.T) {
		for _, e := range []string{"production", "prod", "staging", "", "Production"} {
			c := config.Config{Env: e}
			assert.True(t, c.IsProduction(), "%q", e)
			assert.NotEmpty(t, c.ProductionProblems(), "%q", e)
		}
	})

	t.Run("a production config loaded from defaults is refused", func(t *testing.T) {
		cfg, err := config.Load(env(map[string]string{"ENEBULA_ENV": "production"}))
		require.NoError(t, err)
		joined := strings.Join(cfg.ProductionProblems(), "\n")
		assert.Contains(t, joined, "JWT_SECRET")
		assert.Contains(t, joined, "OPS_ADMIN_PASSWORD")
		assert.Contains(t, joined, "NEXPAY_KEY_ID")
		assert.Contains(t, joined, "DATABASE_URL")
	})
}

func TestConfig_StringMasksSecrets(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"DATABASE_URL":                "postgres://enebula:db-pass-123@db.internal:5432/enebula?sslmode=require",
		"REDIS_URL":                   "redis://:redis-pass-456@cache.internal:6379/7",
		"JWT_SECRET":                  "jwt-secret-789-abcdefghijklmnopqrstuvwxyz",
		"OPS_ADMIN_PASSWORD":          "ops-pass-000",
		"NEXPAY_KEY_ID":               "pk_test_visible",
		"NEXPAY_PRIVATE_KEY":          "-----BEGIN PRIVATE KEY-----\nnexpay-private-111\n-----END PRIVATE KEY-----",
		"NEXPAY_WEBHOOK_KEY":          "webhook-key-222",
		"INTOUCHPAY_PARTNER_PASSWORD": "intouch-pass-333",
		"INTOUCHPAY_CALLBACK_SECRET":  "intouch-secret-444",
		"INTOUCHPAY_CALLBACK_URL":     "https://charge.example.rw/api/v1/webhooks/intouchpay?key=cb-url-secret-555",
	}))
	require.NoError(t, err)
	secrets := []string{"db-pass-123", "enebula:", "redis-pass-456", "jwt-secret-789", "ops-pass-000",
		"nexpay-private-111", "webhook-key-222", "intouch-pass-333", "intouch-secret-444", "cb-url-secret-555"}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(format, cfg)
		for _, s := range secrets {
			assert.NotContains(t, out, s, "format %s leaks %q", format, s)
		}
		assert.Contains(t, out, "db.internal", "format %s keeps the database host", format)
		assert.Contains(t, out, "cache.internal", "format %s keeps the redis host", format)
		assert.Contains(t, out, "pk_test_visible", "format %s keeps non-secret fields", format)
		pout := fmt.Sprintf(format, &cfg)
		for _, s := range secrets {
			assert.NotContains(t, pout, s, "format %s on a pointer leaks %q", format, s)
		}
	}
}

// nonSecret is the only configuration printed as is; every other string (and
// string list) field, including any added later, prints redacted.
var nonSecret = map[string]bool{
	"Env": true, "HTTPAddr": true, "OCPPAddr": true, "PublicBaseURL": true, "PaymentDefault": true,
	"CORSOrigins": true, "NexPay.BaseURL": true, "NexPay.KeyID": true, "IntouchPay.BaseURL": true,
}

// stringFields sets every string and []string field of v (recursively) to a
// unique marker and returns marker by field path.
func stringFields(v reflect.Value, prefix string, out map[string]string) {
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		path := prefix + f.Name
		fv := v.Field(i)
		switch {
		case fv.Kind() == reflect.String:
			out[path] = "MARK-" + strings.ReplaceAll(path, ".", "-") + "-Z"
			fv.SetString(out[path])
		case fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() == reflect.String:
			out[path] = "MARK-" + strings.ReplaceAll(path, ".", "-") + "-Z"
			fv.Set(reflect.ValueOf([]string{out[path]}))
		case fv.Kind() == reflect.Struct && fv.Type().PkgPath() != "time":
			stringFields(fv, path+".", out)
		}
	}
}

// TestConfig_StringShowsTrustedProxies: the proxy list is not secret; it
// prints as is (it is not a string field, so the masking never touches it).
func TestConfig_StringShowsTrustedProxies(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{"OCPP_TRUSTED_PROXIES": "10.1.2.0/24"}))
	require.NoError(t, err)
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.Contains(t, fmt.Sprintf(format, cfg), "10.1.2.0/24", format)
	}
}

func TestConfig_SecretByDefault(t *testing.T) {
	var c config.Config
	marks := map[string]string{}
	stringFields(reflect.ValueOf(&c).Elem(), "", marks)
	require.Greater(t, len(marks), 20, "every string field is covered")
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, out := range []string{fmt.Sprintf(format, c), fmt.Sprintf(format, &c)} {
			for path, mark := range marks {
				if nonSecret[path] {
					assert.Contains(t, out, mark, "%s: %s is not secret and is shown", format, path)
				} else {
					assert.NotContains(t, out, mark, "%s: %s must print redacted", format, path)
				}
			}
		}
	}
	assert.Equal(t, "MARK-CORSOrigins-Z", c.CORSOrigins[0], "masking never mutates the config")
}
