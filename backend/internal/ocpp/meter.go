package ocpp

import (
	"math"
	"strings"
)

// OCPP 1.6 measurands the gateway turns into numbers. Every other measurand
// (Voltage, SoC, Current.Import, ...) is ignored here; the raw sample set is
// still stored in the MeterValues charger_events row.
const (
	measurandEnergy = "Energy.Active.Import.Register"
	measurandPower  = "Power.Active.Import"
)

// reading is one usable sampled value, normalised to Wh (energy) or W (power).
type reading struct {
	measurand string // measurandEnergy | measurandPower
	value     int64
	unit      string // "Wh" | "W" (charger_meter_values_unit_valid)
}

// sampledValue is the part of an OCPP 1.6 SampledValue the parser needs,
// independent of the library's types (the 2.0.1 seam reuses it).
type sampledValue struct {
	Value, Measurand, Unit, Phase, Location, Format string
}

// parseSampledValue turns one sampled value into a reading, or reports false
// for anything that is not a plain, total, import energy or power value.
//
//   - measurand: empty means Energy.Active.Import.Register (OCPP 1.6 default);
//   - format SignedData is skipped (the value is not a number);
//   - phase-specific values are skipped: a total (no phase) is what we bill,
//     and per-phase values would collide on the dedupe key;
//   - location EV is skipped (only the charger's own meter counts);
//   - energy unit Wh (also the default) or kWh; power unit W or kW (an empty
//     unit on power is read as W: the spec's Wh default is meaningless there);
//   - the value is a plain decimal ("12.345"), parsed without floating point;
//     kWh and kW are scaled by 1000 exactly, and any part below one Wh/W is
//     truncated (so "12.3456" kWh is 12345 Wh and "1500.9" Wh is 1500 Wh).
//     Negative values, exponents and overflow are refused.
//
// VENDOR UNKNOWN: the pilot hardware's measurands, units, phases and number
// formats are unverified (docs/02); this follows the OCPP 1.6 specification.
func parseSampledValue(sv sampledValue) (reading, bool) {
	if sv.Format == "SignedData" || sv.Phase != "" || sv.Location == "EV" {
		return reading{}, false
	}
	measurand := sv.Measurand
	if measurand == "" {
		measurand = measurandEnergy
	}
	var mult int64
	var unit string
	switch measurand {
	case measurandEnergy:
		unit = "Wh"
		switch sv.Unit {
		case "", "Wh":
			mult = 1
		case "kWh":
			mult = 1000
		default:
			return reading{}, false
		}
	case measurandPower:
		unit = "W"
		switch sv.Unit {
		case "", "W":
			mult = 1
		case "kW":
			mult = 1000
		default:
			return reading{}, false
		}
	default:
		return reading{}, false
	}
	v, ok := parseScaledDecimal(sv.Value, mult)
	if !ok {
		return reading{}, false
	}
	return reading{measurand: measurand, value: v, unit: unit}, true
}

// parseScaledDecimal parses a non-negative plain decimal and multiplies it by
// mult (1 or 1000), truncating what is left below 1. Integer arithmetic only.
func parseScaledDecimal(s string, mult int64) (int64, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "+")
	if s == "" || len(s) > 40 {
		return 0, false
	}
	intPart, frac, hasDot := strings.Cut(s, ".")
	if intPart == "" && (!hasDot || frac == "") {
		return 0, false
	}
	var whole int64
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return 0, false
		}
		d := int64(r - '0')
		if whole > (math.MaxInt64-d)/10 {
			return 0, false
		}
		whole = whole*10 + d
	}
	for _, r := range frac {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	if whole > math.MaxInt64/mult {
		return 0, false
	}
	out := whole * mult
	// The fraction contributes its first digits(mult) digits, scaled.
	scale := mult
	for i := 0; i < len(frac) && scale > 1; i++ {
		scale /= 10
		add := int64(frac[i]-'0') * scale
		if out > math.MaxInt64-add {
			return 0, false
		}
		out += add
	}
	return out, true
}
