package ocpp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSampledValue_UnitsExactWithoutFloats(t *testing.T) {
	cases := []struct {
		name string
		in   sampledValue
		want reading
		ok   bool
	}{
		{"kWh decimal is exact", sampledValue{Value: "12.345", Unit: "kWh"}, reading{measurandEnergy, 12345, "Wh"}, true},
		{"kWh integer", sampledValue{Value: "7", Unit: "kWh", Measurand: measurandEnergy}, reading{measurandEnergy, 7000, "Wh"}, true},
		{"kWh one decimal", sampledValue{Value: "0.1", Unit: "kWh"}, reading{measurandEnergy, 100, "Wh"}, true},
		{"kWh below one Wh truncates", sampledValue{Value: "12.3456", Unit: "kWh"}, reading{measurandEnergy, 12345, "Wh"}, true},
		{"Wh integer", sampledValue{Value: "1500", Unit: "Wh"}, reading{measurandEnergy, 1500, "Wh"}, true},
		{"Wh fraction truncates", sampledValue{Value: "1500.9", Unit: "Wh"}, reading{measurandEnergy, 1500, "Wh"}, true},
		{"default measurand and unit are energy Wh", sampledValue{Value: "42"}, reading{measurandEnergy, 42, "Wh"}, true},
		{"leading plus and spaces", sampledValue{Value: " +3.5 ", Unit: "kWh"}, reading{measurandEnergy, 3500, "Wh"}, true},
		{"power W", sampledValue{Value: "7200", Unit: "W", Measurand: measurandPower}, reading{measurandPower, 7200, "W"}, true},
		{"power kW", sampledValue{Value: "7.2", Unit: "kW", Measurand: measurandPower}, reading{measurandPower, 7200, "W"}, true},
		{"power without unit is W", sampledValue{Value: "11", Measurand: measurandPower}, reading{measurandPower, 11, "W"}, true},
		{"other measurand ignored", sampledValue{Value: "230", Unit: "V", Measurand: "Voltage"}, reading{}, false},
		{"export energy ignored", sampledValue{Value: "5", Measurand: "Energy.Active.Export.Register"}, reading{}, false},
		{"per phase ignored", sampledValue{Value: "5", Phase: "L1"}, reading{}, false},
		{"EV location ignored", sampledValue{Value: "5", Location: "EV"}, reading{}, false},
		{"signed data ignored", sampledValue{Value: "AAEC", Format: "SignedData"}, reading{}, false},
		{"wrong unit for energy", sampledValue{Value: "5", Unit: "W"}, reading{}, false},
		{"wrong unit for power", sampledValue{Value: "5", Unit: "kWh", Measurand: measurandPower}, reading{}, false},
		{"negative refused", sampledValue{Value: "-5"}, reading{}, false},
		{"exponent refused", sampledValue{Value: "1e3"}, reading{}, false},
		{"empty refused", sampledValue{Value: ""}, reading{}, false},
		{"lone dot refused", sampledValue{Value: "."}, reading{}, false},
		{"two dots refused", sampledValue{Value: "1.2.3"}, reading{}, false},
		{"overflow refused", sampledValue{Value: "9223372036854775807", Unit: "kWh"}, reading{}, false},
		{"huge Wh refused", sampledValue{Value: "99999999999999999999"}, reading{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseSampledValue(tc.in)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRedactPayload_IdTagsAndSize(t *testing.T) {
	out := redactPayload(json.RawMessage(`{"connectorId":1,"idTag":"0123456789abcdef","meterStart":12345678901234567,
		"idTagInfo":{"status":"Accepted","parentIdTag":"fedcba9876543210"},"note":"a\u0000b"}`))
	s := string(out)
	assert.NotContains(t, s, "0123456789abcdef")
	assert.NotContains(t, s, "fedcba9876543210")
	assert.Contains(t, s, tagDigest("0123456789abcdef"))
	assert.Contains(t, s, "12345678901234567", "numbers are kept exactly")
	assert.NotContains(t, s, `\u0000`, "NUL is removed (PostgreSQL refuses it)")
	assert.Equal(t, tagDigest("x"), tagDigest("x"), "stable, so events can be correlated")

	big := redactPayload(json.RawMessage(`{"data":"` + strings.Repeat("x", maxEventPayload+10) + `"}`))
	var m map[string]any
	require.NoError(t, json.Unmarshal(big, &m))
	assert.Equal(t, true, m["_truncated"])
	assert.LessOrEqual(t, len(big), 100)
}

func TestCleanTextAndAction(t *testing.T) {
	assert.Equal(t, "ab", cleanText("a\x00b\n", 10))
	assert.Equal(t, "abc", cleanText("abcdef", 3))
	assert.Equal(t, "ok", cleanText("o\xffk", 10), "invalid UTF-8 dropped")
	assert.Equal(t, "BootNotification", cleanAction("BootNotification"))
	assert.Equal(t, "invalid", cleanAction("Boot'; DROP TABLE x;--"))
	assert.Equal(t, "invalid", cleanAction(strings.Repeat("A", 65)))
}

func TestTokenBucket(t *testing.T) {
	b := tokenBucket{rate: floodRate, burst: floodBurst, tokens: floodBurst, last: t0}
	for i := 0; i < floodBurst; i++ {
		ok, _ := b.allow(t0)
		require.True(t, ok, i)
	}
	ok, abusive := b.allow(t0)
	assert.False(t, ok)
	assert.False(t, abusive)
	for i := 0; i < floodTolerance; i++ {
		_, abusive = b.allow(t0)
	}
	assert.True(t, abusive, "sustained refusal closes the connection")
	ok, _ = b.allow(t0.Add(100 * time.Millisecond)) // 100 ms refills 5 tokens
	assert.True(t, ok)

	// Refusals spread out (a token now and then) still add up within the window.
	b = tokenBucket{rate: floodRate, burst: floodBurst, tokens: 0, last: t0}
	at := t0
	for i := 0; i < floodTolerance*2 && !abusive; i++ {
		at = at.Add(time.Millisecond)
		_, abusive = b.allow(at)
	}
	assert.True(t, abusive)
}
