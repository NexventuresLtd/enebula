package intouchpay_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay"
	"github.com/enebula/charge/internal/payments/intouchpay/intouchpaytest"
)

func withSecret(t *testing.T, secret string) *intouchpay.Provider {
	t.Helper()
	cfg := intouchpaytest.New(t).Config()
	cfg.CallbackSecret = secret
	p, err := intouchpay.New(cfg, nil, clock.Real)
	require.NoError(t, err)
	return p
}

func parse(p *intouchpay.Provider, q url.Values, body string) (payments.WebhookEvent, error) {
	return p.ParseWebhook(context.Background(), http.Header{}, q, []byte(body))
}

func key(k string) url.Values { return url.Values{"key": {k}} }

func TestIntouchPay_ProviderName(t *testing.T) {
	p := withSecret(t, "")
	assert.Equal(t, "intouchpay", p.Name())
	var _ payments.WebhookProvider = p
}

func TestCallback_WrongKeyRejected(t *testing.T) {
	p := withSecret(t, "s3cr3t")
	body := string(intouchpaytest.Callback("EBC-1", "1", "01"))
	for name, q := range map[string]url.Values{
		"missing":   nil,
		"empty":     key(""),
		"wrong":     key("s3cr3"),
		"longer":    key("s3cr3tt"),
		"different": key("guess"),
	} {
		_, err := parse(p, q, body)
		assert.ErrorIs(t, err, payments.ErrWebhookUnauthorized, name)
	}
	// verification comes first: a wrong key with garbage is still 401, not 400
	_, err := parse(p, key("nope"), "not json")
	assert.ErrorIs(t, err, payments.ErrWebhookUnauthorized)

	ev, err := parse(p, key("s3cr3t"), body)
	require.NoError(t, err)
	assert.Equal(t, "EBC-1", ev.Reference)
}

func TestCallback_EmptySecretAcceptsWithoutKey(t *testing.T) {
	// Development only: production refuses to boot with IntouchPay configured
	// and INTOUCHPAY_CALLBACK_SECRET empty (config.ProductionProblems).
	p := withSecret(t, "")
	_, err := parse(p, nil, string(intouchpaytest.Callback("EBC-1", "1", "01")))
	require.NoError(t, err)
}

func TestCallback_KeyComparedInConstantTime(t *testing.T) {
	src, err := os.ReadFile("callback.go")
	require.NoError(t, err)
	assert.Contains(t, string(src), "subtle.ConstantTimeCompare")
}

func TestCallback_ParsesTheGatewayShapes(t *testing.T) {
	p := withSecret(t, "")
	for name, body := range map[string]string{
		"jsonpayload envelope": `{"jsonpayload":{"requesttransactionid":"EBC-1","transactionid":"6004994884","responsecode":"01","status":"Successfull"}}`,
		"flat body":            `{"requesttransactionid":"EBC-1","transactionid":"6004994884","responsecode":"01"}`,
		"numeric fields":       `{"jsonpayload":{"requesttransactionid":"EBC-1","transactionid":6004994884,"responsecode":2001}}`,
		"padded reference":     `{"jsonpayload":{"requesttransactionid":"  EBC-1 ","responsecode":" 01 "}}`,
	} {
		ev, err := parse(p, nil, body)
		require.NoError(t, err, name)
		assert.Equal(t, "EBC-1", ev.Reference, name)
		assert.Equal(t, payments.StatusSuccessful, ev.Status, name)
		assert.True(t, ev.NeedsConfirmation, "%s: a success claim is confirmed by a signed poll before any credit", name)
		assert.False(t, ev.Ignore, name)
	}
}

func TestCallback_EventIDIsPrefixedAndStable(t *testing.T) {
	p := withSecret(t, "")
	ev, err := parse(p, nil, string(intouchpaytest.Callback("EBC-1", "1", "01")))
	require.NoError(t, err)
	assert.Equal(t, "intouchpay:EBC-1:successful", ev.EventID)
	again, err := parse(p, nil, string(intouchpaytest.Callback("EBC-1", "other-id", "2001")))
	require.NoError(t, err)
	assert.Equal(t, ev.EventID, again.EventID, "a redelivery is the same event")

	failed, err := parse(p, nil, string(intouchpaytest.Callback("EBC-1", "1", "1005")))
	require.NoError(t, err)
	assert.Equal(t, "intouchpay:EBC-1:failed", failed.EventID)
	assert.Equal(t, payments.StatusFailed, failed.Status)
	assert.Equal(t, "insufficient_funds", failed.FailureCode)
	assert.True(t, failed.NeedsConfirmation, "a failure claim is confirmed by polling too")
	assert.True(t, strings.HasPrefix(failed.EventID, "intouchpay:"))
}

func TestCallback_PendingIsAcknowledgedWithoutEffect(t *testing.T) {
	p := withSecret(t, "")
	for _, code := range []string{"1000", "", "4242"} {
		ev, err := parse(p, nil, string(intouchpaytest.Callback("EBC-1", "1", code)))
		require.NoError(t, err, code)
		assert.True(t, ev.Ignore, "%q: a pending (or unknown) callback changes nothing", code)
	}
}

func TestCallback_Malformed(t *testing.T) {
	p := withSecret(t, "")
	for name, body := range map[string]string{
		"missing reference": `{"jsonpayload":{"responsecode":"01"}}`,
		"blank reference":   `{"jsonpayload":{"requesttransactionid":"  ","responsecode":"01"}}`,
		"not json":          `requesttransactionid=EBC-1&responsecode=01`,
		"array":             `[1,2]`,
		"payload not obj":   `{"jsonpayload":"x"}`,
		"trailing data":     `{"requesttransactionid":"EBC-1","responsecode":"01"} {}`,
		"huge reference":    `{"requesttransactionid":"` + strings.Repeat("A", 200) + `","responsecode":"01"}`,
		"control chars":     `{"requesttransactionid":"EBC-\u0001","responsecode":"01"}`,
	} {
		_, err := parse(p, nil, body)
		assert.ErrorIs(t, err, payments.ErrWebhookMalformed, name)
	}
}
