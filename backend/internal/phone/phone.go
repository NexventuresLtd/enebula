// Package phone normalises phone numbers once, at the edge, to E.164 and
// answers the questions the rest of the platform asks about them: which
// Rwandan mobile network a number is on and how NexPay wants it written.
package phone

import (
	"errors"
	"strings"

	"github.com/nyaruka/phonenumbers"
)

// DefaultRegion is assumed for numbers written without a country code.
const DefaultRegion = "RW"

// ErrInvalid is returned for anything that is not a valid phone number.
var ErrInvalid = errors.New("phone: not a valid phone number")

// Normalize parses raw (Rwandan local forms such as 0788123456 or 788123456,
// 250788123456, or any international number written with a leading +) and
// returns it in E.164 form, e.g. +250788123456. Garbage, and numbers that are
// not valid for their country, return ErrInvalid.
func Normalize(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 32 {
		return "", ErrInvalid
	}
	// "250788123456" (country code without the +) is common in Rwanda; the
	// library would read it as a 12-digit national number and reject it.
	if digitsOnly(s) && len(s) == 12 && strings.HasPrefix(s, "250") {
		s = "+" + s
	}
	num, err := phonenumbers.Parse(s, DefaultRegion)
	if err != nil || !phonenumbers.IsValidNumber(num) {
		return "", ErrInvalid
	}
	return phonenumbers.Format(num, phonenumbers.E164), nil
}

// Network names the Rwandan mobile network of an E.164 number: "mtn" for
// 078/079, "airtel" for 072/073, "" for anything else (landlines, foreign
// numbers, garbage).
func Network(e164 string) string {
	if !strings.HasPrefix(e164, "+250") || len(e164) != 13 || !digitsOnly(e164[1:]) {
		return ""
	}
	switch e164[4:6] {
	case "78", "79":
		return "mtn"
	case "72", "73":
		return "airtel"
	}
	return ""
}

// ForNexPay writes an E.164 number the way NexPay expects it: digits only,
// country code first ("+250788123456" -> "250788123456").
func ForNexPay(e164 string) string { return strings.TrimPrefix(e164, "+") }

// ForIntouchPay writes a number the way IntouchPay expects its MSISDN: no
// '+', no spaces ("+250728123456" -> "250728123456"), as legacy sent it.
func ForIntouchPay(e164 string) string {
	return strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(e164), "+"), " ", "")
}

// Mask hides the middle of a number for logs and partner screens:
// "+250788123456" -> "+25078*****56".
func Mask(e164 string) string {
	if len(e164) < 8 {
		return "***"
	}
	return e164[:6] + strings.Repeat("*", len(e164)-8) + e164[len(e164)-2:]
}

func digitsOnly(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
