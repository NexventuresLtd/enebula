// Package config loads the process configuration from environment variables.
// It never reads .env files (scripts/dev.sh exports .env.local) and never logs
// or prints secret values.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// DevJWTSecret is the development default for JWTSecret. ProductionProblems
// rejects it, so a production process cannot start with a forgeable token key.
const DevJWTSecret = "dev-only-change-me"

// MinJWTSecretLen is the shortest JWT_SECRET a production process accepts.
const MinJWTSecretLen = 32

// RefreshTokenLifetime is how long a refresh token lives (identity.RefreshTTL).
// TOKEN_RETENTION must not be shorter, or live sign-ins would be purged.
const RefreshTokenLifetime = 30 * 24 * time.Hour

// CommandGrace is added to OCPPCommandTimeout for the context a session
// command (RemoteStart, RemoteStop) runs under, so the gateway's own timer
// normally fires first. START_TIMEOUT must exceed the sum.
const CommandGrace = 5 * time.Second

// Config is the full runtime configuration. Defaults are tuned for development;
// ProductionProblems lists what must be changed before a production boot.
type Config struct {
	Env, HTTPAddr, OCPPAddr, PublicBaseURL, DatabaseURL, RedisURL, JWTSecret string

	CORSOrigins []string

	MinTopupRWF, LowBalanceStopRWF int64
	// VATRegistered: the issuer is VAT-registered, so receipts show VAT
	// (VAT_REGISTERED, default false). When false receipts print no VAT line.
	VATRegistered bool

	OfflineAfter, HeartbeatInterval, InterruptedGrace time.Duration

	ReconcileInterval time.Duration // payments reconciler cadence

	// Data retention (the public privacy text depends on these): the purge
	// pass cadence, and how long after use/expiry a one-time code, and after
	// expiry/revocation a sign-in token, is kept before it is deleted.
	RetentionInterval, OTPRetention, TokenRetention time.Duration

	OpsAdminEmail, OpsAdminPassword string

	AllowSimulatedChargers, OTPDevEcho, OCPPAllowInsecure bool

	// OCPPTrustedProxies are the reverse proxies (Nginx) whose
	// X-Forwarded-Proto and X-Forwarded-For the OCPP gateway believes. Not
	// secret: printed as is.
	OCPPTrustedProxies []netip.Prefix

	// TrustedProxies are the reverse proxies whose X-Forwarded-For the HTTP
	// API believes when it works out a client address (rate limits, logs).
	// Empty (the default) trusts no header: every client is its TCP peer.
	TrustedProxies []netip.Prefix

	// OCPPCommandTimeout bounds a CSMS-to-charger command (RemoteStart, ...).
	OCPPCommandTimeout time.Duration

	// OCPPMaxConnections caps concurrent charger connections (and upgrades
	// in progress); more are refused with 503.
	OCPPMaxConnections int

	// QRResolvePerMinute caps GET /qr/:token per client IP per minute.
	QRResolvePerMinute int

	// Customer password sign-in limits (R107(3)): POST /auth/login per client
	// IP and per phone number in each 15 minutes, POST /auth/register per
	// client IP and per phone number in each hour. Zero (a Config built by
	// hand) means the identity package's default.
	AuthLoginPerIP, AuthLoginPerPhone, AuthRegisterPerIP, AuthRegisterPerPhone int

	// AuthLifetime is how long a charging authorization's id_tag is valid
	// (the charger's StartTransaction must arrive within it).
	AuthLifetime time.Duration

	// StartTimeout: a session asked to start that has not begun charging
	// within it is failed and its hold released. Must be < AuthLifetime.
	StartTimeout time.Duration

	// MaxHoldRWF caps the wallet hold placed at authorization; 0 means no cap
	// (the whole available balance is held).
	MaxHoldRWF int64

	PaymentDefault string // "nexpay" | "simulator"

	// SimulatorPaymentDelay: how long a simulated top-up stays pending (development only).
	SimulatorPaymentDelay time.Duration

	// SMTP sends codes and notification e-mails; empty Host means none.
	SMTP struct{ Host, Port, Username, Password, From string }

	NexPay struct{ BaseURL, KeyID, PrivateKey, WebhookKey string }

	IntouchPay IntouchPay

	// Realtime (the client WebSocket, docs/realtime.md).
	WSTicketTTL       time.Duration // a socket ticket's lifetime (single use)
	WSMaxConnsPerUser int           // open sockets per user
	WSMaxConns        int           // open sockets in the process
	WSMaxLifetime     time.Duration // a socket is closed (clients reconnect) once this old
}

// IntouchPay is the IntouchPay gateway's configuration (Airtel Money).
// AllowResubmit lets the reconciler re-send an ambiguous requestpayment once
// (default false: IntouchPay has no idempotency key).
type IntouchPay struct {
	Username, AccountNo, PartnerPassword, BaseURL, CallbackURL, CallbackSecret string
	AllowResubmit                                                              bool
}

// productionProblems: a partial credential set, or a configured IntouchPay
// without its callback URL or callback secret. Variable names only.
func (c IntouchPay) productionProblems() []string {
	var missing []string
	for _, f := range []struct{ name, v string }{
		{"INTOUCHPAY_USERNAME", c.Username}, {"INTOUCHPAY_ACCOUNT_NO", c.AccountNo}, {"INTOUCHPAY_PARTNER_PASSWORD", c.PartnerPassword},
	} {
		if f.v == "" {
			missing = append(missing, f.name)
		}
	}
	switch {
	case len(missing) == 3:
		return nil // IntouchPay is not used
	case len(missing) > 0:
		return []string{"IntouchPay is partially configured; also set " + strings.Join(missing, ", ") + " (or unset them all)"}
	}
	var p []string
	if c.CallbackURL == "" {
		p = append(p, "IntouchPay is configured but INTOUCHPAY_CALLBACK_URL is empty; the gateway could not report payments")
	}
	if c.CallbackSecret == "" {
		p = append(p, "IntouchPay is configured but INTOUCHPAY_CALLBACK_SECRET is empty; its callback would be unauthenticated")
	}
	return p
}

// Configured reports whether the credentials IntouchPay needs are all set.
func (c IntouchPay) Configured() bool {
	return c.Username != "" && c.AccountNo != "" && c.PartnerPassword != ""
}

// IsProduction reports whether the process runs outside development. Anything
// other than development, dev or test (case-insensitive, an empty value included)
// counts as production, so a typo fails safe.
func (c Config) IsProduction() bool {
	switch strings.ToLower(strings.TrimSpace(c.Env)) {
	case "development", "dev", "test":
		return false
	}
	return true
}

// Load builds a Config from getenv (normally os.Getenv). Unset or empty
// variables take the development default. The environment variable name is the
// UPPER_SNAKE of the field path (Env is the one exception):
//
//	Env                         ENEBULA_ENV, else the legacy ENVIRONMENT, else development
//	HTTPAddr                    HTTP_ADDR
//	OCPPAddr                    OCPP_ADDR
//	PublicBaseURL               PUBLIC_BASE_URL
//	DatabaseURL                 DATABASE_URL
//	RedisURL                    REDIS_URL
//	JWTSecret                   JWT_SECRET
//	CORSOrigins                 CORS_ORIGINS  (comma separated list of exact origins)
//	MinTopupRWF                 MIN_TOPUP_RWF
//	LowBalanceStopRWF           LOW_BALANCE_STOP_RWF
//	VATRegistered               VAT_REGISTERED  (bool, default false: receipts show no VAT)
//	OfflineAfter                OFFLINE_AFTER  (Go duration, e.g. 90s)
//	HeartbeatInterval           HEARTBEAT_INTERVAL
//	InterruptedGrace            INTERRUPTED_GRACE
//	ReconcileInterval           RECONCILE_INTERVAL  (Go duration, default 5m)
//	RetentionInterval           RETENTION_INTERVAL  (Go duration, default 1h; purge pass cadence)
//	OTPRetention                OTP_RETENTION       (Go duration, default 24h; one-time codes, after use or expiry)
//	TokenRetention              TOKEN_RETENTION     (Go duration, default 720h = 30 days; sign-in tokens, after expiry or revocation)
//	OpsAdminEmail               OPS_ADMIN_EMAIL
//	OpsAdminPassword            OPS_ADMIN_PASSWORD
//	AllowSimulatedChargers      ALLOW_SIMULATED_CHARGERS  (bool)
//	OTPDevEcho                  OTP_DEV_ECHO              (bool)
//	OCPPAllowInsecure           OCPP_ALLOW_INSECURE       (bool)
//	OCPPTrustedProxies          OCPP_TRUSTED_PROXIES  (comma separated CIDRs or addresses,
//	                            default 127.0.0.1/32,::1/128)
//	TrustedProxies              TRUSTED_PROXIES  (comma separated CIDRs or addresses; default none.
//	                            Set to the reverse proxy's address, e.g. the nginx container network)
//	OCPPCommandTimeout          OCPP_COMMAND_TIMEOUT  (Go duration, default 30s)
//	OCPPMaxConnections          OCPP_MAX_CONNECTIONS  (whole number, 1 or more, default 1000)
//	QRResolvePerMinute          QR_RESOLVE_PER_MINUTE  (whole number, 1 or more, default 60; per client IP)
//	AuthLoginPerIP              AUTH_LOGIN_PER_IP  (whole number, 1 or more, default 20; per 15 min)
//	AuthLoginPerPhone           AUTH_LOGIN_PER_PHONE  (whole number, 1 or more, default 10; per 15 min)
//	AuthRegisterPerIP           AUTH_REGISTER_PER_IP  (whole number, 1 or more, default 5; per hour)
//	AuthRegisterPerPhone        AUTH_REGISTER_PER_PHONE  (whole number, 1 or more, default 3; per hour)
//	AuthLifetime                AUTH_LIFETIME  (Go duration, default 5m)
//	StartTimeout                START_TIMEOUT  (Go duration, default 120s; must be < AUTH_LIFETIME
//	                            and > OCPP_COMMAND_TIMEOUT + CommandGrace)
//	MaxHoldRWF                  MAX_HOLD_RWF  (whole RWF, default 0 = no cap)
//	PaymentDefault              PAYMENT_DEFAULT  (nexpay | simulator)
//	SimulatorPaymentDelay       SIMULATOR_PAYMENT_DELAY  (Go duration, default 5s)
//	SMTP.Host                   EMAIL_SMTP_SERVER      (empty: e-mail is off)
//	SMTP.Port                   EMAIL_SMTP_PORT        (default 587 with STARTTLS; 465 is TLS from the start)
//	SMTP.From                   EMAIL_SENDER_EMAIL
//	SMTP.Password               EMAIL_SENDER_PASSWORD
//	SMTP.Username               EMAIL_LOGIN            (default the sender address)
//	NexPay.BaseURL              NEXPAY_BASE_URL
//	NexPay.KeyID                NEXPAY_KEY_ID
//	NexPay.PrivateKey           NEXPAY_PRIVATE_KEY  (file path or PEM)
//	NexPay.WebhookKey           NEXPAY_WEBHOOK_KEY
//	IntouchPay.Username         INTOUCHPAY_USERNAME
//	IntouchPay.AccountNo        INTOUCHPAY_ACCOUNT_NO
//	IntouchPay.PartnerPassword  INTOUCHPAY_PARTNER_PASSWORD
//	IntouchPay.BaseURL          INTOUCHPAY_BASE_URL
//	IntouchPay.CallbackURL      INTOUCHPAY_CALLBACK_URL  (the key is appended from the secret)
//	IntouchPay.CallbackSecret   INTOUCHPAY_CALLBACK_SECRET
//	IntouchPay.AllowResubmit    INTOUCHPAY_ALLOW_RESUBMIT  (bool, default false)
//	WSTicketTTL                 WS_TICKET_TTL  (Go duration, default 30s, at most 5m)
//	WSMaxConnsPerUser           WS_MAX_CONNS_PER_USER  (whole number, 1 or more, default 5)
//	WSMaxConns                  WS_MAX_CONNS  (whole number, 1 or more, default 10000)
//	WSMaxLifetime               WS_MAX_LIFETIME  (Go duration, default 1h, at least 1m)
//
// ENEBULA_ENV is the primary name for Env (a bare ENV is a shell startup-file
// variable). The legacy Python app and its deployment files used ENVIRONMENT,
// so it is honoured when ENEBULA_ENV is unset or blank; when both are set,
// ENEBULA_ENV wins. Without the fallback a migrated production deployment
// would silently boot as development and skip ProductionProblems.
//
// Errors name the offending variable but never echo its value.
func Load(getenv func(string) string) (Config, error) {
	r := reader{getenv: getenv}
	var c Config

	c.Env = r.str("ENEBULA_ENV", r.str("ENVIRONMENT", "development"))
	c.HTTPAddr = r.str("HTTP_ADDR", ":8000")
	c.OCPPAddr = r.str("OCPP_ADDR", ":9000")
	c.PublicBaseURL = r.str("PUBLIC_BASE_URL", "http://localhost:5173")
	c.DatabaseURL = r.str("DATABASE_URL", "")
	c.RedisURL = r.str("REDIS_URL", "redis://127.0.0.1:6379/7")
	c.JWTSecret = r.str("JWT_SECRET", DevJWTSecret)
	c.CORSOrigins = r.origins("CORS_ORIGINS", []string{"http://localhost:5173"})

	c.MinTopupRWF = r.nonNegInt("MIN_TOPUP_RWF", 5000)
	if c.MinTopupRWF < 1 {
		r.fail("MIN_TOPUP_RWF", "must be at least 1 RWF")
	}
	c.LowBalanceStopRWF = r.nonNegInt("LOW_BALANCE_STOP_RWF", 100)
	c.VATRegistered = r.boolean("VAT_REGISTERED")
	c.OfflineAfter = r.duration("OFFLINE_AFTER", 90*time.Second)
	c.HeartbeatInterval = r.duration("HEARTBEAT_INTERVAL", 30*time.Second)
	c.InterruptedGrace = r.duration("INTERRUPTED_GRACE", 10*time.Minute)
	c.ReconcileInterval = r.duration("RECONCILE_INTERVAL", 5*time.Minute)
	c.RetentionInterval = r.duration("RETENTION_INTERVAL", time.Hour)
	c.OTPRetention = r.duration("OTP_RETENTION", 24*time.Hour)
	c.TokenRetention = r.duration("TOKEN_RETENTION", 720*time.Hour)
	if c.TokenRetention < RefreshTokenLifetime {
		r.fail("TOKEN_RETENTION", "must be at least the refresh token lifetime (720h), or live sign-ins would be deleted")
	}

	c.OpsAdminEmail = r.str("OPS_ADMIN_EMAIL", "admin@enebula.local")
	c.OpsAdminPassword = r.str("OPS_ADMIN_PASSWORD", "")
	c.AllowSimulatedChargers = r.boolean("ALLOW_SIMULATED_CHARGERS")
	c.OTPDevEcho = r.boolean("OTP_DEV_ECHO")
	c.OCPPAllowInsecure = r.boolean("OCPP_ALLOW_INSECURE")
	c.OCPPTrustedProxies = r.prefixes("OCPP_TRUSTED_PROXIES", []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")})
	c.TrustedProxies = r.prefixes("TRUSTED_PROXIES", nil)
	c.OCPPCommandTimeout = r.duration("OCPP_COMMAND_TIMEOUT", 30*time.Second)
	c.OCPPMaxConnections = r.positiveInt("OCPP_MAX_CONNECTIONS", 1000)
	c.QRResolvePerMinute = r.positiveInt("QR_RESOLVE_PER_MINUTE", 60)
	c.AuthLoginPerIP = r.positiveInt("AUTH_LOGIN_PER_IP", 20)
	c.AuthLoginPerPhone = r.positiveInt("AUTH_LOGIN_PER_PHONE", 10)
	c.AuthRegisterPerIP = r.positiveInt("AUTH_REGISTER_PER_IP", 5)
	c.AuthRegisterPerPhone = r.positiveInt("AUTH_REGISTER_PER_PHONE", 3)
	c.AuthLifetime = r.duration("AUTH_LIFETIME", 5*time.Minute)
	c.StartTimeout = r.duration("START_TIMEOUT", 120*time.Second)
	c.MaxHoldRWF = r.nonNegInt("MAX_HOLD_RWF", 0)
	if c.StartTimeout >= c.AuthLifetime {
		r.fail("START_TIMEOUT", "must be shorter than AUTH_LIFETIME")
	}
	if c.StartTimeout <= c.OCPPCommandTimeout+CommandGrace {
		r.fail("START_TIMEOUT", fmt.Sprintf("must be longer than OCPP_COMMAND_TIMEOUT plus %s, so a session is never failed while its RemoteStart may still be accepted", CommandGrace))
	}

	c.PaymentDefault = r.str("PAYMENT_DEFAULT", "nexpay")
	if c.PaymentDefault != "nexpay" && c.PaymentDefault != "simulator" {
		r.fail("PAYMENT_DEFAULT", `must be "nexpay" or "simulator"`)
	}
	c.SimulatorPaymentDelay = r.duration("SIMULATOR_PAYMENT_DELAY", 5*time.Second)
	c.SMTP.Host = r.str("EMAIL_SMTP_SERVER", "")
	c.SMTP.Port = r.str("EMAIL_SMTP_PORT", "587")
	c.SMTP.From = r.str("EMAIL_SENDER_EMAIL", "")
	c.SMTP.Password = r.str("EMAIL_SENDER_PASSWORD", "")
	c.SMTP.Username = r.str("EMAIL_LOGIN", c.SMTP.From)
	c.NexPay.BaseURL = r.str("NEXPAY_BASE_URL", "https://pay-api.nexventures.net")
	c.NexPay.KeyID = r.str("NEXPAY_KEY_ID", "")
	c.NexPay.PrivateKey = r.str("NEXPAY_PRIVATE_KEY", "")
	c.NexPay.WebhookKey = r.str("NEXPAY_WEBHOOK_KEY", "")

	c.IntouchPay.Username = r.str("INTOUCHPAY_USERNAME", "")
	c.IntouchPay.AccountNo = r.str("INTOUCHPAY_ACCOUNT_NO", "")
	c.IntouchPay.PartnerPassword = r.str("INTOUCHPAY_PARTNER_PASSWORD", "")
	c.IntouchPay.BaseURL = r.str("INTOUCHPAY_BASE_URL", "https://www.intouchpay.co.rw/api")
	c.IntouchPay.CallbackURL = r.str("INTOUCHPAY_CALLBACK_URL", "")
	c.IntouchPay.CallbackSecret = r.str("INTOUCHPAY_CALLBACK_SECRET", "")
	c.IntouchPay.AllowResubmit = r.boolean("INTOUCHPAY_ALLOW_RESUBMIT")

	c.WSTicketTTL = r.duration("WS_TICKET_TTL", 30*time.Second)
	if c.WSTicketTTL > 5*time.Minute {
		r.fail("WS_TICKET_TTL", "must be at most 5m: a ticket is only a handshake credential")
	}
	c.WSMaxConnsPerUser = r.positiveInt("WS_MAX_CONNS_PER_USER", 5)
	c.WSMaxConns = r.positiveInt("WS_MAX_CONNS", 10000)
	c.WSMaxLifetime = r.duration("WS_MAX_LIFETIME", time.Hour)
	if c.WSMaxLifetime < time.Minute {
		r.fail("WS_MAX_LIFETIME", "must be at least 1m")
	}

	if r.err != nil {
		return Config{}, r.err
	}
	return c, nil
}

const redacted = "[redacted]"

// configPlain has Config's fields without its methods, so String can format it.
type configPlain Config

// shownAsIs is the allow-list of configuration printed unmasked: names that
// are not secret and not personal data. Every other string or string-list
// field prints [redacted] (when set), including any field added later; the
// database and Redis URLs print as scheme://host only.
var shownAsIs = map[string]bool{
	"Env": true, "HTTPAddr": true, "OCPPAddr": true, "PublicBaseURL": true, "PaymentDefault": true,
	"CORSOrigins": true, "NexPay.BaseURL": true, "NexPay.KeyID": true, "IntouchPay.BaseURL": true,
}

// hostOnly are the connection URLs reduced to scheme://host.
var hostOnly = map[string]bool{"DatabaseURL": true, "RedisURL": true}

// String keeps secrets and personal data out of every %v / %+v / %s output:
// it is secret-by-default (see shownAsIs), walking the fields by reflection.
func (c Config) String() string {
	m := configPlain(c)
	redact(reflect.ValueOf(&m).Elem(), "")
	return fmt.Sprintf("config.Config%+v", m)
}

// redact masks v's string and []string fields in place (recursively into
// structs). Slices are replaced, never written through: the copy shares
// their backing arrays with the caller's Config.
func redact(v reflect.Value, prefix string) {
	for i := 0; i < v.NumField(); i++ {
		path := prefix + v.Type().Field(i).Name
		f := v.Field(i)
		switch {
		case shownAsIs[path] || !f.CanSet():
		case f.Kind() == reflect.String && hostOnly[path]:
			f.SetString(urlHostOnly(f.String()))
		case f.Kind() == reflect.String:
			f.SetString(mask(f.String()))
		case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String:
			if f.Len() > 0 {
				f.Set(reflect.ValueOf([]string{redacted}).Convert(f.Type()))
			}
		case f.Kind() == reflect.Struct:
			redact(f, path+".")
		}
	}
}

// GoString implements fmt.GoStringer (%#v) with the same masking.
func (c Config) GoString() string { return c.String() }

func mask(s string) string {
	if s == "" {
		return ""
	}
	return redacted
}

// urlHostOnly reduces a connection URL to scheme://host; anything that does
// not parse as one is redacted whole.
func urlHostOnly(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return redacted
	}
	return u.Scheme + "://" + u.Host
}

// ProductionProblems lists every reason this configuration is unsafe for a
// production boot; an empty result means it may start. It returns nothing in
// development. Messages name the variable to fix and never include its value.
// It mirrors legacy/app/config.py check_production_safety (parity row P13).
func (c Config) ProductionProblems() []string {
	if !c.IsProduction() {
		return nil
	}
	var p []string
	switch {
	case c.JWTSecret == "" || c.JWTSecret == DevJWTSecret:
		p = append(p, "JWT_SECRET is empty or still the development default; set a strong unique value")
	case len(c.JWTSecret) < MinJWTSecretLen:
		p = append(p, fmt.Sprintf("JWT_SECRET is shorter than %d characters; set a longer random value", MinJWTSecretLen))
	}
	if c.DatabaseURL == "" {
		p = append(p, "DATABASE_URL is empty; production needs PostgreSQL")
	}
	if c.OpsAdminPassword == "" {
		p = append(p, "OPS_ADMIN_PASSWORD is empty; set it to enable the ops console")
	}
	switch c.PaymentDefault {
	case "nexpay":
		if c.NexPay.KeyID == "" {
			p = append(p, "PAYMENT_DEFAULT is nexpay but NEXPAY_KEY_ID is empty")
		}
		if c.NexPay.PrivateKey == "" {
			p = append(p, "PAYMENT_DEFAULT is nexpay but NEXPAY_PRIVATE_KEY is empty")
		}
	case "simulator":
		p = append(p, "PAYMENT_DEFAULT is simulator; the simulator must not run in production")
	}
	p = append(p, c.IntouchPay.productionProblems()...)
	if c.AllowSimulatedChargers {
		p = append(p, "ALLOW_SIMULATED_CHARGERS is true; simulated chargers must not connect in production")
	}
	if c.OTPDevEcho {
		p = append(p, "OTP_DEV_ECHO is true; one-time codes must not be returned by the API in production")
	}
	if c.OCPPAllowInsecure {
		p = append(p, "OCPP_ALLOW_INSECURE is true; unauthenticated chargers must not connect in production")
	}
	return p
}

// reader accumulates the first error so Load stays a flat list of fields.
type reader struct {
	getenv func(string) string
	err    error
}

func (r *reader) fail(key, why string) {
	if r.err == nil {
		r.err = fmt.Errorf("config: %s %s", key, why)
	}
}

func (r *reader) raw(key string) string { return strings.TrimSpace(r.getenv(key)) }

func (r *reader) str(key, def string) string {
	if v := r.raw(key); v != "" {
		return v
	}
	return def
}

func (r *reader) nonNegInt(key string, def int64) int64 {
	v := r.raw(key)
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		r.fail(key, "must be a whole number of RWF, zero or more")
		return def
	}
	return n
}

func (r *reader) positiveInt(key string, def int) int {
	v := r.raw(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		r.fail(key, "must be a whole number, 1 or more")
		return def
	}
	return n
}

func (r *reader) duration(key string, def time.Duration) time.Duration {
	v := r.raw(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.fail(key, "must be a positive duration such as 90s or 10m")
		return def
	}
	return d
}

func (r *reader) boolean(key string) bool {
	v := r.raw(key)
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(key, "must be true or false")
		return false
	}
	return b
}

// prefixes parses a comma separated list of CIDR prefixes; a bare address is
// a single-host prefix. Any invalid entry fails Load (naming the variable).
func (r *reader) prefixes(key string, def []netip.Prefix) []netip.Prefix {
	v := r.raw(key)
	if v == "" {
		return def
	}
	var out []netip.Prefix
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			r.fail(key, "must list CIDR prefixes or IP addresses, comma separated")
			return def
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out
}

// origins parses a comma separated origin list. Wildcards are refused because
// the API sends credentialed (cookie) CORS responses.
func (r *reader) origins(key string, def []string) []string {
	v := r.raw(key)
	if v == "" {
		return def
	}
	var out []string
	for _, o := range strings.Split(v, ",") {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		if strings.Contains(o, "*") {
			r.fail(key, "must list exact origins, wildcards are not allowed")
			return def
		}
		out = append(out, strings.TrimRight(o, "/"))
	}
	return out
}
