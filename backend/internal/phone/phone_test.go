package phone_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/phone"
)

func TestPhoneNormalize(t *testing.T) {
	valid := []struct {
		raw, want, network string
	}{
		{"0788123456", "+250788123456", "mtn"},
		{"788123456", "+250788123456", "mtn"},
		{"+250 788 123 456", "+250788123456", "mtn"},
		{"250788123456", "+250788123456", "mtn"},
		{" 0791234567 ", "+250791234567", "mtn"},
		{"0721234567", "+250721234567", "airtel"},
		{"0731234567", "+250731234567", "airtel"},
		{"+254712345678", "+254712345678", ""},
	}
	for _, tc := range valid {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := phone.Normalize(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.network, phone.Network(got))
		})
	}

	for _, raw := range []string{"12345", "", "abc", "+", "07881234567890", "not a phone 0788"} {
		t.Run("invalid "+raw, func(t *testing.T) {
			_, err := phone.Normalize(raw)
			assert.Error(t, err)
		})
	}
}

func TestNetwork_OnlyRwandanPrefixes(t *testing.T) {
	assert.Equal(t, "mtn", phone.Network("+250788123456"))
	assert.Equal(t, "mtn", phone.Network("+250798123456"))
	assert.Equal(t, "airtel", phone.Network("+250728123456"))
	assert.Equal(t, "", phone.Network("+250222123456"), "a Rwandan landline is neither")
	assert.Equal(t, "", phone.Network("+254788123456"), "a Kenyan 78x number is not MTN Rwanda")
	assert.Equal(t, "", phone.Network("garbage"))
}

func TestForNexPay(t *testing.T) {
	assert.Equal(t, "250788123456", phone.ForNexPay("+250788123456"))
}

func TestMask(t *testing.T) {
	m := phone.Mask("+250788123456")
	assert.NotContains(t, m, "788123456")
	assert.Equal(t, "+25078*****56", m)
	assert.Equal(t, "***", phone.Mask("123"))
}
