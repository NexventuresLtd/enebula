package sim

import (
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
)

// Vendor is the chargePointVendor every simulated charger reports. The
// gateway rejects it from a charger that is not flagged is_simulated, so a
// simulator can never pose as hardware.
const Vendor = "EnebulaSim"

// Scenario selects how the simulated charger misbehaves.
type Scenario string

const (
	// ScenarioNormal: every transaction runs until the CSMS stops it.
	ScenarioNormal Scenario = "normal"
	// ScenarioFault: after the first MeterValues of a transaction the connector
	// reports Faulted (GroundFailure), energy stops, the transaction is stopped
	// with reason EmergencyStop and the connector stays Faulted until a Reset.
	ScenarioFault Scenario = "fault"
	// ScenarioDrop: DropAfter into a transaction the socket is closed abruptly;
	// the charger reconnects with exponential backoff, boots again and replays
	// what it queued while offline, in order, with the original timestamps.
	ScenarioDrop Scenario = "drop"
)

// Defaults (also the CLI defaults).
const (
	DefaultURL           = "ws://127.0.0.1:9000/ocpp"
	DefaultID            = "DOVE-01"
	DefaultConnectors    = 1
	DefaultPowerW        = 7000
	DefaultMeterInterval = 10 * time.Second
	DefaultPlugInDelay   = 3 * time.Second
	DefaultDropAfter     = 15 * time.Second
	DefaultUnplugDelay   = 2 * time.Second
	DefaultResetPause    = 3 * time.Second
	DefaultVersion       = "dev"

	defaultHeartbeat      = 30 * time.Second // when the CSMS sends interval 0
	defaultBackoffBase    = time.Second
	defaultBackoffMax     = 30 * time.Second
	defaultStableAfter    = 10 * time.Second
	defaultRetryInterval  = 10 * time.Second
	defaultRequestTimeout = 30 * time.Second
	defaultFlushWait      = 5 * time.Second

	maxConnectors = 16
	maxPowerW     = 350_000
	maxMeterWh    = 2_000_000_000 // keeps the register inside a 32-bit OCPP integer for a long time
)

// SimConfig configures one simulated charge point.
type SimConfig struct {
	// URL is the gateway base ("ws://127.0.0.1:9000/ocpp"); the identity is
	// appended ("/DOVE-01"). Credentials never belong in the URL.
	URL string
	// ID is the charge point identity (the Basic-auth user and the last path
	// segment).
	ID string
	// Password is the Basic-auth password. It is only ever read from an
	// environment variable by the CLI, never logged, and redacted when the
	// config is formatted.
	Password string

	Connectors    int
	PowerW        int64 // delivered power in W (the CLI takes kW with up to three decimals)
	MeterStartWh  int64
	MeterInterval time.Duration
	Scenario      Scenario
	// PlugInDelay is the simulated time between an accepted RemoteStart and the
	// car being plugged in (StatusNotification Preparing, then StartTransaction).
	PlugInDelay time.Duration
	// DropAfter is how far into a transaction the drop scenario cuts the socket.
	DropAfter time.Duration
	// UnplugDelay is how long a connector stays Finishing before it is Available.
	UnplugDelay time.Duration
	// ResetPause is the pause between closing and reopening the socket on Reset.
	ResetPause time.Duration
	// HeartbeatOverride, when positive, replaces the interval the CSMS sends in
	// the BootNotification confirmation (tests).
	HeartbeatOverride time.Duration
	// StateFile, when set, persists the meter registers so a restart continues
	// them. Active transactions are not restored.
	StateFile string
	// Version is shown as the firmware: "sim-<Version>".
	Version string

	// RootCAs, when set, replaces the system roots for wss:// URLs (a private CA).
	RootCAs *x509.CertPool

	// Log receives one JSON line per protocol event. The zero value discards.
	Log zerolog.Logger
	// Clock supplies time and timers; nil means the system clock.
	Clock Clock
	// Rand supplies the backoff jitter in [0,1); nil means math/rand.
	Rand func() float64

	// Reconnect backoff (defaults 1 s doubling to 30 s) and the connection age
	// after which the backoff starts over (default 10 s).
	BackoffBase, BackoffMax, StableAfter time.Duration
	// RetryInterval is the wait before a transaction message the CSMS answered
	// with an error is sent again (3 attempts); RequestTimeout is how long a
	// request waits for its answer.
	RetryInterval, RequestTimeout time.Duration
	// FlushWait bounds how long a soft Reset waits for queued messages to leave.
	FlushWait time.Duration
}

// DefaultConfig is the configuration the CLI starts from. The password and the
// logger are left to the caller.
func DefaultConfig() SimConfig {
	return SimConfig{
		URL: DefaultURL, ID: DefaultID, Connectors: DefaultConnectors, PowerW: DefaultPowerW,
		MeterInterval: DefaultMeterInterval, Scenario: ScenarioNormal, PlugInDelay: DefaultPlugInDelay,
		DropAfter: DefaultDropAfter, UnplugDelay: DefaultUnplugDelay, ResetPause: DefaultResetPause,
		Version: DefaultVersion,
	}
}

// String and GoString redact the password so a formatted config is safe to log.
func (c SimConfig) String() string {
	return fmt.Sprintf("SimConfig{URL:%s ID:%s Connectors:%d PowerW:%d Scenario:%s Password:[redacted]}",
		c.URL, c.ID, c.Connectors, c.PowerW, c.Scenario)
}

// GoString implements fmt.GoStringer (the %#v form).
func (c SimConfig) GoString() string { return c.String() }

// identityPattern is the gateway's chargers.identity format.
var identityPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// withDefaults fills the fields that cannot sensibly be zero.
func (c SimConfig) withDefaults() SimConfig {
	if c.Connectors == 0 {
		c.Connectors = DefaultConnectors
	}
	if c.Scenario == "" {
		c.Scenario = ScenarioNormal
	}
	if c.DropAfter <= 0 {
		c.DropAfter = DefaultDropAfter
	}
	if c.Version == "" {
		c.Version = DefaultVersion
	}
	if c.BackoffBase <= 0 {
		c.BackoffBase = defaultBackoffBase
	}
	if c.BackoffMax <= 0 {
		c.BackoffMax = defaultBackoffMax
	}
	if c.StableAfter <= 0 {
		c.StableAfter = defaultStableAfter
	}
	if c.RetryInterval <= 0 {
		c.RetryInterval = defaultRetryInterval
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = defaultRequestTimeout
	}
	if c.FlushWait <= 0 {
		c.FlushWait = defaultFlushWait
	}
	if c.Clock == nil {
		c.Clock = realClock{}
	}
	return c
}

// Validate reports the first problem with the configuration.
func (c SimConfig) Validate() error {
	if !identityPattern.MatchString(c.ID) {
		return errors.New("the charger id must be 1 to 64 characters of letters, digits and . _ : -")
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return errors.New("the gateway URL must look like ws://host:port/ocpp or wss://host/ocpp")
	}
	if u.User != nil {
		return errors.New("the gateway URL must not contain credentials: the password comes from an environment variable (--password-env)")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("the gateway URL must not contain a query or a fragment")
	}
	if c.Password == "" {
		return errors.New("no OCPP password: set the environment variable named by --password-env")
	}
	if c.Connectors < 1 || c.Connectors > maxConnectors {
		return fmt.Errorf("connectors must be between 1 and %d", maxConnectors)
	}
	if c.PowerW < 1 || c.PowerW > maxPowerW {
		return fmt.Errorf("power must be between 0.001 and %d kW", maxPowerW/1000)
	}
	if c.MeterStartWh < 0 || c.MeterStartWh > maxMeterWh {
		return fmt.Errorf("meter-start-wh must be between 0 and %d", maxMeterWh)
	}
	if c.MeterInterval <= 0 {
		return errors.New("meter-interval must be positive")
	}
	for _, f := range []struct {
		name string
		d    time.Duration
	}{{"plug-in-delay", c.PlugInDelay}, {"unplug-delay", c.UnplugDelay}, {"reset-pause", c.ResetPause},
		{"heartbeat-override", c.HeartbeatOverride}} {
		if f.d < 0 {
			return fmt.Errorf("%s must not be negative", f.name)
		}
	}
	switch c.Scenario {
	case "", ScenarioNormal, ScenarioFault, ScenarioDrop:
	default:
		return fmt.Errorf("scenario must be normal, fault or drop (got %q)", string(c.Scenario))
	}
	return nil
}

// baseURL is the URL without a trailing slash (the library appends "/<id>").
func (c SimConfig) baseURL() string { return strings.TrimRight(c.URL, "/") }

// ParseKW converts a decimal kW value ("7", "7.4", "22.0") to whole watts
// without floating point. At most three decimals are accepted, so the result
// is exact.
func ParseKW(s string) (int64, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" {
		return 0, errors.New("power is empty")
	}
	if len(frac) > 3 {
		return 0, fmt.Errorf("power %q has more than three decimals (watts are the finest unit)", s)
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("power %q is not a plain decimal number of kW", s)
			}
		}
	}
	var w int64
	if whole != "" {
		n, err := strconv.ParseInt(whole, 10, 64)
		if err != nil || n > math.MaxInt64/1000 {
			return 0, fmt.Errorf("power %q is out of range", s)
		}
		w = n * 1000
	}
	if frac != "" {
		n, _ := strconv.ParseInt(frac+strings.Repeat("0", 3-len(frac)), 10, 64)
		w += n
	}
	if w <= 0 {
		return 0, fmt.Errorf("power %q must be positive", s)
	}
	return w, nil
}

// modelFor is the BootNotification model: "Sim-7kW", "Sim-7.4kW".
func modelFor(powerW int64) string {
	if powerW%1000 == 0 {
		return fmt.Sprintf("Sim-%dkW", powerW/1000)
	}
	kw := strconv.FormatInt(powerW/1000, 10) + "." + fmt.Sprintf("%03d", powerW%1000)
	return "Sim-" + strings.TrimRight(kw, "0") + "kW"
}

// serialFor is the BootNotification serial number: the identity, marked as
// simulated, within OCPP's 25 characters.
func serialFor(id string) string {
	s := "SIM-" + id
	if len(s) > 25 {
		s = s[:25]
	}
	return s
}
