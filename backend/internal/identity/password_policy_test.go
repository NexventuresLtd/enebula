package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/httpx"
)

func TestCheckPassword(t *testing.T) {
	const e164 = "+250780000000"
	cases := []struct {
		name, pw, code string
	}{
		{"valid", "correct horse battery", ""},
		{"valid at 8 characters", "tq7#vbnx", ""},
		{"valid at 72 bytes", strings.Repeat("ab", 36), ""},
		{"valid multi-byte at 8 characters", "ñañañaña", ""},
		{"empty", "", "password_too_short"},
		{"7 characters", "tq7#vbn", "password_too_short"},
		{"73 bytes", strings.Repeat("a", 72) + "b", "password_too_long"},
		{"multi-byte: 37 characters but 74 bytes", strings.Repeat("é", 37), "password_too_long"},
		{"equals the phone (E.164)", "+250780000000", "password_is_phone"},
		{"equals the phone (digits)", "250780000000", "password_is_phone"},
		{"equals the phone (local)", "0780000000", "password_is_phone"},
		{"equals the phone (national)", "780000000", "password_is_phone"},
		{"equals the phone (spaced)", "0780 000 000", "password_is_phone"},
		{"another phone number is fine", "0780000001", ""},
		{"denylisted", "password123", "password_too_common"},
		{"denylisted, case-insensitive", "PassWord123", "password_too_common"},
		{"denylisted digits", "12345678", "password_too_common"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkPassword(c.pw, e164)
			if c.code == "" {
				assert.NoError(t, err)
				return
			}
			var ae *httpx.APIError
			require.ErrorAs(t, err, &ae)
			assert.Equal(t, c.code, ae.Code)
			assert.Equal(t, 422, ae.Status)
			if c.pw != "" {
				assert.NotContains(t, ae.Message, c.pw, "the password is never echoed")
			}
		})
	}
}

func TestCommonPasswordList(t *testing.T) {
	assert.GreaterOrEqual(t, len(commonPasswords), 200, "a few hundred entries")
	for pw := range commonPasswords {
		assert.Equal(t, strings.ToLower(pw), pw, "stored lower-case")
		assert.Equal(t, strings.TrimSpace(pw), pw)
		assert.NotEmpty(t, pw)
	}
	for _, pw := range []string{"password", "12345678", "qwerty123", "iloveyou", "kigali123", "rwanda123"} {
		assert.True(t, commonPasswords[pw], pw)
	}
}
