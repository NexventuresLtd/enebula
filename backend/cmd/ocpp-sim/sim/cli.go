package sim

import (
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Options is what the command line asks for.
type Options struct {
	Config      SimConfig
	ShowVersion bool
	LogLevel    string
	// PasswordEnv names the environment variable the password was read from.
	PasswordEnv string
}

// envNamePattern is what a --password-env value must look like. A password
// typed there by mistake will rarely match, and is then never echoed back.
var envNamePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

// PasswordEnvFor is the default name of the environment variable holding the
// password of charger id: DOVE-01 -> DOVE_01_OCPP_PASSWORD.
func PasswordEnvFor(id string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(id) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String() + "_OCPP_PASSWORD"
}

// ParseArgs reads the command line. Every flag can also be set by an
// OCPP_SIM_* environment variable (the flag wins), for the dev runner. The
// password is never a flag: --password-env names the variable that holds it.
func ParseArgs(args []string, getenv func(string) string, out io.Writer) (Options, error) {
	cfg := DefaultConfig()
	env := func(name string) string { return strings.TrimSpace(getenv("OCPP_SIM_" + name)) }
	str := func(name, def string) string {
		if v := env(name); v != "" {
			return v
		}
		return def
	}
	var envErr error
	bad := func(name string, err error) {
		if envErr == nil {
			envErr = fmt.Errorf("OCPP_SIM_%s: %w", name, err)
		}
	}
	intEnv := func(name string, def int) int {
		v := env(name)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			bad(name, errors.New("not a whole number"))
			return def
		}
		return n
	}
	int64Env := func(name string, def int64) int64 {
		v := env(name)
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			bad(name, errors.New("not a whole number"))
			return def
		}
		return n
	}
	durEnv := func(name string, def time.Duration) time.Duration {
		v := env(name)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			bad(name, errors.New("not a duration like 10s or 100ms"))
			return def
		}
		return d
	}

	fs := flag.NewFlagSet("ocpp-sim", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // a bad flag is reported once, by the caller; only -h prints the usage
	fs.Usage = func() {
		_, _ = fmt.Fprintf(out, "ocpp-sim: a SIMULATED OCPP 1.6J charger (vendor %s). Not hardware.\n\nUsage: ocpp-sim [flags]\n\n"+
			"Every flag can also be set by the environment variable OCPP_SIM_<FLAG> (upper case, - as _); the flag wins.\n"+
			"The password is read from the environment variable named by --password-env; it is never a flag.\n\n", Vendor)
		fs.PrintDefaults()
	}
	url := fs.String("url", str("URL", cfg.URL), "gateway base URL; the identity is appended (ws://host:9000/ocpp -> .../ocpp/<id>)")
	id := fs.String("id", str("ID", cfg.ID), "charge point identity (Basic-auth user and path segment)")
	passEnv := fs.String("password-env", env("PASSWORD_ENV"), "name of the environment variable holding the OCPP password (default <ID>_OCPP_PASSWORD)")
	connectors := fs.Int("connectors", intEnv("CONNECTORS", cfg.Connectors), "number of connectors")
	powerKW := fs.String("power-kw", str("POWER_KW", "7"), "delivered power in kW, up to three decimals (7.4 is exact)")
	meterStart := fs.Int64("meter-start-wh", int64Env("METER_START_WH", cfg.MeterStartWh), "initial Energy.Active.Import.Register in Wh")
	meterInterval := fs.Duration("meter-interval", durEnv("METER_INTERVAL", cfg.MeterInterval), "time between MeterValues in a transaction")
	scenario := fs.String("scenario", str("SCENARIO", string(cfg.Scenario)), "normal | fault | drop")
	plugIn := fs.Duration("plug-in-delay", durEnv("PLUG_IN_DELAY", cfg.PlugInDelay), "simulated time from an accepted RemoteStart to the car being plugged in")
	dropAfter := fs.Duration("drop-after", durEnv("DROP_AFTER", cfg.DropAfter), "scenario drop: cut the socket this long into a transaction")
	unplug := fs.Duration("unplug-delay", durEnv("UNPLUG_DELAY", cfg.UnplugDelay), "time a connector stays Finishing before it is Available again")
	resetPause := fs.Duration("reset-pause", durEnv("RESET_PAUSE", cfg.ResetPause), "pause between closing and reopening the socket on Reset")
	heartbeat := fs.Duration("heartbeat-override", durEnv("HEARTBEAT_OVERRIDE", 0), "use this heartbeat interval instead of the one the gateway sends (tests)")
	stateFile := fs.String("state-file", env("STATE_FILE"), "keep the meter registers in this file so a restart continues them")
	caFile := fs.String("ca-file", env("CA_FILE"), "PEM file of an extra CA to trust for wss:// URLs (default: the system roots)")
	logLevel := fs.String("log-level", str("LOG_LEVEL", "info"), "debug | info | warn | error")
	version := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			fs.Usage()
		}
		return Options{}, err
	}
	if envErr != nil {
		return Options{}, envErr
	}
	if fs.NArg() > 0 {
		// Not echoed: a stray argument may well be a password.
		return Options{}, errors.New("unexpected argument (the password is never an argument: set the variable named by --password-env)")
	}
	if *version {
		return Options{ShowVersion: true}, nil
	}

	watts, err := ParseKW(*powerKW)
	if err != nil {
		return Options{}, fmt.Errorf("--power-kw: %w", err)
	}
	cfg.URL, cfg.ID, cfg.Connectors, cfg.PowerW, cfg.MeterStartWh = *url, *id, *connectors, watts, *meterStart
	cfg.MeterInterval, cfg.Scenario, cfg.PlugInDelay, cfg.DropAfter = *meterInterval, Scenario(strings.ToLower(*scenario)), *plugIn, *dropAfter
	cfg.UnplugDelay, cfg.ResetPause, cfg.HeartbeatOverride, cfg.StateFile = *unplug, *resetPause, *heartbeat, *stateFile

	if *caFile != "" {
		pem, err := os.ReadFile(*caFile)
		if err != nil {
			return Options{}, errors.New("--ca-file could not be read")
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return Options{}, errors.New("--ca-file holds no PEM certificate")
		}
		cfg.RootCAs = pool
	}

	name := *passEnv
	if name == "" {
		name = PasswordEnvFor(cfg.ID)
	}
	if !envNamePattern.MatchString(name) {
		return Options{}, errors.New("--password-env must be the NAME of an environment variable (like DOVE_01_OCPP_PASSWORD), not the password itself")
	}
	check := cfg
	check.Password = "-" // validated separately below, so its absence does not hide another problem
	if err := check.withDefaults().Validate(); err != nil {
		return Options{}, err
	}
	cfg.Password = getenv(name)
	if cfg.Password == "" {
		return Options{}, fmt.Errorf("the environment variable %s is empty or not set: it must hold the charger's OCPP password", name)
	}
	return Options{Config: cfg, LogLevel: strings.ToLower(*logLevel), PasswordEnv: name}, nil
}
