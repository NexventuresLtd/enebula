package sim

import (
	"bytes"
	"encoding/base64"
	"encoding/pem"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseKW(t *testing.T) {
	ok := map[string]int64{"7": 7000, "7.4": 7400, "7.40": 7400, "22": 22000, "22.0": 22000, "0.5": 500, ".5": 500,
		"0.001": 1, "11.123": 11123, "7.": 7000, " 7.4 ": 7400, "350": 350000}
	for in, want := range ok {
		got, err := ParseKW(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", ".", "abc", "-7", "+7", "7.1234", "1e3", "0", "0.000", "7,4", "7 4", "99999999999999999999"} {
		_, err := ParseKW(in)
		assert.Error(t, err, in)
	}
}

func TestModelAndSerial(t *testing.T) {
	assert.Equal(t, "Sim-7kW", modelFor(7000))
	assert.Equal(t, "Sim-7.4kW", modelFor(7400))
	assert.Equal(t, "Sim-22kW", modelFor(22000))
	assert.Equal(t, "Sim-0.5kW", modelFor(500))
	assert.Equal(t, "Sim-7.05kW", modelFor(7050))
	assert.Equal(t, "SIM-DOVE-01", serialFor("DOVE-01"))
	assert.Len(t, serialFor(strings.Repeat("X", 64)), 25, "OCPP serial numbers are at most 25 characters")
	assert.LessOrEqual(t, len(modelFor(350_000)), 20)
}

func TestMeter_IntegerArithmeticIsExact(t *testing.T) {
	// 7.4 kW: 7400 W. One hour is exactly 7400 Wh; ten seconds is 20 Wh and a bit.
	m := meter{powerW: 7400}
	m.start(t0)
	assert.EqualValues(t, 20, m.read(t0.Add(10*time.Second)), "20.55 Wh is floored, not rounded")
	assert.EqualValues(t, 7400, m.read(t0.Add(time.Hour)))

	// Many short deliveries add up to exactly what one long delivery gives.
	long := meter{powerW: 7400}
	long.start(t0)
	short := meter{powerW: 7400}
	for i := 0; i < 3600; i++ { // one second at a time, each its own delivery
		short.start(t0.Add(time.Duration(i) * time.Second))
		short.stop(t0.Add(time.Duration(i+1) * time.Second))
	}
	assert.Equal(t, long.read(t0.Add(time.Hour)), short.read(t0.Add(time.Hour)), "no drift from flooring each piece")
	assert.EqualValues(t, 7400, short.read(t0.Add(time.Hour)))

	// A starting register is kept and added to.
	m = meter{powerW: 11000, wh: 123456, high: 123456}
	m.start(t0)
	assert.EqualValues(t, 123456+11000, m.read(t0.Add(time.Hour)))
}

func TestMeter_NeverGoesDown(t *testing.T) {
	m := meter{powerW: 36000}
	m.start(t0)
	assert.EqualValues(t, 10, m.read(t0.Add(time.Second)))
	assert.EqualValues(t, 10, m.read(t0), "an earlier time cannot lower a reading already given")
	m.stop(t0.Add(2 * time.Second))
	assert.EqualValues(t, 20, m.read(t0.Add(time.Hour)), "not delivering: the register stands still")
	m.stop(t0.Add(3 * time.Second))
	assert.EqualValues(t, 20, m.read(t0.Add(time.Hour)))
}

func TestBackoff_ExponentialWithCapAndJitterBounds(t *testing.T) {
	// Without jitter reduction (rnd = 1): 1, 2, 4, 8, 16, 30, 30...
	b := newBackoff(time.Second, 30*time.Second, func() float64 { return 1 })
	var got []time.Duration
	for i := 0; i < 8; i++ {
		got = append(got, b.next())
	}
	assert.Equal(t, []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}, durationsInSeconds(got))

	// Lowest jitter is half the nominal delay: never zero, so never a hot loop.
	b = newBackoff(time.Second, 30*time.Second, func() float64 { return 0 })
	assert.Equal(t, 500*time.Millisecond, b.next())
	assert.Equal(t, time.Second, b.next())

	// Random jitter stays within [nominal/2, nominal] and never above the cap.
	b = newBackoff(time.Second, 30*time.Second, nil)
	for i := 0; i < 200; i++ {
		nominal := b.nominal()
		d := b.next()
		assert.GreaterOrEqual(t, d, nominal/2)
		assert.LessOrEqual(t, d, nominal)
		assert.LessOrEqual(t, d, 30*time.Second)
	}

	// A stable connection starts it over.
	b.reset()
	assert.Equal(t, time.Second, b.nominal())
}

func durationsInSeconds(in []time.Duration) []time.Duration {
	out := make([]time.Duration, len(in))
	for i, d := range in {
		out[i] = d / time.Second
	}
	return out
}

func TestConfig_FormattingNeverShowsThePassword(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Password = "s3cret-value"
	for _, s := range []string{fmt.Sprint(cfg), fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), fmt.Sprintf("%s", cfg)} {
		assert.NotContains(t, s, "s3cret-value")
	}
}

func TestConfig_Validate(t *testing.T) {
	good := DefaultConfig()
	good.Password = "x"
	require.NoError(t, good.withDefaults().Validate())

	bad := map[string]func(*SimConfig){
		"id":          func(c *SimConfig) { c.ID = "../etc" },
		"id empty":    func(c *SimConfig) { c.ID = "" },
		"scheme":      func(c *SimConfig) { c.URL = "http://127.0.0.1:9000/ocpp" },
		"credentials": func(c *SimConfig) { c.URL = "ws://DOVE-01:secret@127.0.0.1:9000/ocpp" },
		"query":       func(c *SimConfig) { c.URL = "ws://127.0.0.1:9000/ocpp?x=1" },
		"password":    func(c *SimConfig) { c.Password = "" },
		"connectors":  func(c *SimConfig) { c.Connectors = 99 },
		"power":       func(c *SimConfig) { c.PowerW = 0 },
		"power high":  func(c *SimConfig) { c.PowerW = 10_000_000 },
		"meter start": func(c *SimConfig) { c.MeterStartWh = -1 },
		"interval":    func(c *SimConfig) { c.MeterInterval = 0 },
		"plug-in":     func(c *SimConfig) { c.PlugInDelay = -time.Second },
		"scenario":    func(c *SimConfig) { c.Scenario = "chaos" },
	}
	for name, mutate := range bad {
		c := good
		mutate(&c)
		err := c.withDefaults().Validate()
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), "secret", name+": credentials in the URL must not be echoed")
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParseArgs_DefaultsAndPasswordFromEnvironment(t *testing.T) {
	opts, err := ParseArgs(nil, env(map[string]string{"DOVE_01_OCPP_PASSWORD": "pw"}), &bytes.Buffer{})
	require.NoError(t, err)
	c := opts.Config
	assert.Equal(t, "ws://127.0.0.1:9000/ocpp", c.URL)
	assert.Equal(t, "DOVE-01", c.ID)
	assert.Equal(t, "pw", c.Password)
	assert.Equal(t, 1, c.Connectors)
	assert.EqualValues(t, 7000, c.PowerW)
	assert.EqualValues(t, 0, c.MeterStartWh)
	assert.Equal(t, 10*time.Second, c.MeterInterval)
	assert.Equal(t, ScenarioNormal, c.Scenario)
	assert.Equal(t, 3*time.Second, c.PlugInDelay)
	assert.Equal(t, 15*time.Second, c.DropAfter)
	assert.Equal(t, "DOVE_01_OCPP_PASSWORD", opts.PasswordEnv)
}

func TestParseArgs_FlagsAndEnvironmentVariables(t *testing.T) {
	environ := map[string]string{
		"DOVE_02_OCPP_PASSWORD": "pw2", "OCPP_SIM_URL": "wss://gw.example/ocpp", "OCPP_SIM_ID": "DOVE-02",
		"OCPP_SIM_POWER_KW": "7.4", "OCPP_SIM_SCENARIO": "FAULT", "OCPP_SIM_METER_INTERVAL": "2s", "OCPP_SIM_CONNECTORS": "2",
	}
	opts, err := ParseArgs(nil, env(environ), &bytes.Buffer{})
	require.NoError(t, err)
	c := opts.Config
	assert.Equal(t, "wss://gw.example/ocpp", c.URL)
	assert.Equal(t, "DOVE-02", c.ID)
	assert.Equal(t, "pw2", c.Password, "the default variable follows the id")
	assert.EqualValues(t, 7400, c.PowerW)
	assert.Equal(t, ScenarioFault, c.Scenario)
	assert.Equal(t, 2*time.Second, c.MeterInterval)
	assert.Equal(t, 2, c.Connectors)

	// A flag wins over the environment.
	opts, err = ParseArgs([]string{"--id", "DOVE-03", "--password-env", "MY_PW", "--power-kw", "11", "--scenario", "drop",
		"--drop-after", "5s", "--meter-start-wh", "42", "--plug-in-delay", "0s", "--heartbeat-override", "1s", "--state-file", "/tmp/x.json"},
		env(map[string]string{"MY_PW": "pw3", "OCPP_SIM_ID": "DOVE-02", "OCPP_SIM_POWER_KW": "7.4"}), &bytes.Buffer{})
	require.NoError(t, err)
	c = opts.Config
	assert.Equal(t, "DOVE-03", c.ID)
	assert.Equal(t, "pw3", c.Password)
	assert.EqualValues(t, 11000, c.PowerW)
	assert.Equal(t, ScenarioDrop, c.Scenario)
	assert.Equal(t, 5*time.Second, c.DropAfter)
	assert.EqualValues(t, 42, c.MeterStartWh)
	assert.Equal(t, time.Duration(0), c.PlugInDelay)
	assert.Equal(t, time.Second, c.HeartbeatOverride)
	assert.Equal(t, "/tmp/x.json", c.StateFile)
	assert.Equal(t, "MY_PW", opts.PasswordEnv)
}

func TestParseArgs_ThePasswordIsNeverAnArgument(t *testing.T) {
	pw := map[string]string{"DOVE_01_OCPP_PASSWORD": "pw"}
	for _, args := range [][]string{{"--password", "hunter2"}, {"--password=hunter2"}, {"hunter2"}} {
		var out bytes.Buffer
		_, err := ParseArgs(args, env(pw), &out)
		require.Error(t, err, args)
		assert.NotContains(t, err.Error(), "hunter2", args)
		assert.NotContains(t, out.String(), "hunter2", args)
	}
	// --password-env takes a NAME: a password typed there is refused, and not echoed.
	_, err := ParseArgs([]string{"--password-env", "hunter2!"}, env(pw), &bytes.Buffer{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestParseArgs_Errors(t *testing.T) {
	pw := map[string]string{"DOVE_01_OCPP_PASSWORD": "pw"}
	cases := map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"no password":     {nil, nil, "DOVE_01_OCPP_PASSWORD is empty or not set"},
		"bad scenario":    {[]string{"--scenario", "chaos"}, pw, "scenario"},
		"bad power":       {[]string{"--power-kw", "7.4321"}, pw, "--power-kw"},
		"bad url":         {[]string{"--url", "http://x/ocpp"}, pw, "ws://"},
		"bad env number":  {nil, map[string]string{"DOVE_01_OCPP_PASSWORD": "pw", "OCPP_SIM_CONNECTORS": "two"}, "OCPP_SIM_CONNECTORS"},
		"bad env dur":     {nil, map[string]string{"DOVE_01_OCPP_PASSWORD": "pw", "OCPP_SIM_METER_INTERVAL": "soon"}, "OCPP_SIM_METER_INTERVAL"},
		"unknown flag":    {[]string{"--frobnicate"}, pw, "frobnicate"},
		"bad meter start": {[]string{"--meter-start-wh", "-5"}, pw, "meter-start-wh"},
	}
	for name, tc := range cases {
		_, err := ParseArgs(tc.args, env(tc.env), &bytes.Buffer{})
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}

func TestParseArgs_VersionAndHelp(t *testing.T) {
	opts, err := ParseArgs([]string{"--version"}, env(nil), &bytes.Buffer{})
	require.NoError(t, err)
	assert.True(t, opts.ShowVersion, "--version needs no password")

	var out bytes.Buffer
	_, err = ParseArgs([]string{"-h"}, env(nil), &out)
	assert.ErrorIs(t, err, flag.ErrHelp)
	assert.Contains(t, out.String(), "SIMULATED")
	assert.Contains(t, out.String(), "--password-env")
}

func TestParseArgs_CAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	dir := t.TempDir()
	good := dir + "/ca.pem"
	require.NoError(t, os.WriteFile(good, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	pw := map[string]string{"DOVE_01_OCPP_PASSWORD": "pw"}

	opts, err := ParseArgs([]string{"--ca-file", good, "--url", "wss://gw.example/ocpp"}, env(pw), &bytes.Buffer{})
	require.NoError(t, err)
	assert.NotNil(t, opts.Config.RootCAs)

	bad := dir + "/junk.pem"
	require.NoError(t, os.WriteFile(bad, []byte("not a certificate"), 0o600))
	_, err = ParseArgs([]string{"--ca-file", bad}, env(pw), &bytes.Buffer{})
	assert.ErrorContains(t, err, "no PEM certificate")
	_, err = ParseArgs([]string{"--ca-file", dir + "/missing.pem"}, env(pw), &bytes.Buffer{})
	assert.ErrorContains(t, err, "could not be read")
}

func TestPasswordEnvFor(t *testing.T) {
	assert.Equal(t, "DOVE_01_OCPP_PASSWORD", PasswordEnvFor("DOVE-01"))
	assert.Equal(t, "CP_1_A_OCPP_PASSWORD", PasswordEnvFor("cp.1:a"))
}

func TestState_RoundTripAndCorruption(t *testing.T) {
	path := t.TempDir() + "/state.json"
	regs, err := loadState(path)
	require.NoError(t, err)
	assert.Nil(t, regs, "no file yet is not an error")

	require.NoError(t, saveState(path, []int64{5002, 17}))
	regs, err = loadState(path)
	require.NoError(t, err)
	assert.Equal(t, []int64{5002, 17}, regs)
	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	for _, content := range []string{"not json", `{"version":9,"register_wh":[1]}`, `{"version":1,"register_wh":[-1]}`} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		_, err = loadState(path)
		assert.Error(t, err, content)
	}
}

// The logs: valid JSON, one line per protocol event, and never a secret.
func TestSim_LogsHaveNoSecrets(t *testing.T) {
	r := newRig(t).start()
	txID := r.startSession(1)
	r.tick()
	r.tick()
	require.Equal(t, "Accepted", r.csms.status("RemoteStopTransaction", map[string]any{"transactionId": txID}))
	r.csms.waitN("StopTransaction", 1)
	require.NoError(t, r.stop())

	out := r.logs.String()
	basic := base64.StdEncoding.EncodeToString([]byte(testID + ":" + testPassword))
	for _, secret := range []string{testPassword, testTag, basic, "Basic ", "idTag", "password"} {
		assert.NotContains(t, out, secret, "the log leaked %q", secret)
	}

	var sent, received []string
	for _, l := range r.logLines() {
		assert.Equal(t, true, l["simulated"], "every line says it is simulated")
		assert.Equal(t, "ocpp-sim", l["component"])
		if l["message"] != "ocpp message" {
			continue
		}
		action, _ := l["action"].(string)
		switch l["dir"] {
		case "out":
			sent = append(sent, action)
		case "in":
			received = append(received, action)
		}
		assert.NotContains(t, l, "payload", "payloads are never logged")
	}
	assert.Contains(t, sent, "BootNotification")
	assert.Contains(t, sent, "StartTransaction")
	assert.Contains(t, sent, "MeterValues")
	assert.Contains(t, sent, "StopTransaction")
	assert.Contains(t, received, "RemoteStartTransaction")
	assert.Contains(t, received, "RemoteStopTransaction")
	for _, l := range r.logLines() {
		if l["action"] == "StartTransaction" && l["dir"] == "out" {
			assert.EqualValues(t, 1, l["connector"])
		}
		if l["action"] == "MeterValues" && l["dir"] == "out" {
			assert.EqualValues(t, txID, l["transaction_id"], "the transaction id is logged")
		}
		if l["action"] == "RemoteStopTransaction" && l["dir"] == "in" {
			assert.EqualValues(t, txID, l["transaction_id"])
			assert.Equal(t, "Accepted", l["status"])
		}
	}
}
